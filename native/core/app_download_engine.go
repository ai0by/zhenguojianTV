package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// 统一下载引擎（快照同步 / 更新包共用的多线路下载底座）。
//
// 旧链路的三个硬伤在这里一起修掉：
//   - 线路串行试错：一条挂死要等满超时才轮到下一条。现在是竞速（hedged
//     racing）：首选线路先行，超过 HedgeDelay 还没拿到探针字节就并行启动
//     下一条，谁先交付探针量谁胜出，其余取消。探针量足够大（默认 512KB），
//     胜负由持续吞吐决定而不是只看首字节延迟；每条线路的历史吞吐用 EMA
//     记录，跨文件持续排序，越下越知道哪条线快。
//   - 整请求硬超时：底层 client.Timeout=45s 会把大文件在弱网下必然掐断。
//     这里克隆 client 并去掉 Timeout，改用「无字节进展超时」（stall，默认
//     20s 无数据判死）：只要还在出字节就一直下，挂死则快速判死换线。
//   - 单连接串行：胜出线路上按 1-2MB 动态分块、worker 池从任务队列窃取
//     （快 worker 多拿块，慢块不拖尾），块失败从已下偏移 Range 续传。
//
// 版本错配防护（多线路混下同一文件的最大风险）：分块**绑定胜出线路**，
// 同一文件的所有块只从同一条线路取，块响应还要校验 Content-Range 的
// 起点与总长、以及与探针一致的 ETag；任一不一致或整文件 sha256 校验
// 失败，都丢弃已下字节、整文件换下一条线路重下。绝不把不同线路的块
// 拼在一起 —— jsDelivr 与 gh-proxy 缓存版本不同，拼出来的文件必然校验
// 失败，混下只会白白浪费流量。
//
// 失败线路熔断：连续失败达到阈值后冷却一段时间，排序时沉底；全部线路
// 都在冷却时仍按冷却到期顺序尝试（用户主动同步不能因为熔断直接放弃）。
const (
	downloadDefaultWorkers    = 4
	downloadDefaultProbeSize  = 512 << 10
	downloadDefaultHedgeDelay = 1500 * time.Millisecond
	downloadDefaultStall      = 20 * time.Second
	downloadMinChunkSize      = 1 << 20
	downloadMaxChunkSize      = 2 << 20
	downloadChunkAttempts     = 4
	downloadBreakerThreshold  = 3
	downloadBreakerCooldown   = 30 * time.Second
)

// downloadRoute 是一条候选线路：Name 用于熔断/吞吐记录与错误汇总，
// URL 是同一文件在这条线路上的完整地址。调用方按优先级传入（首选在前）。
type downloadRoute struct {
	Name string
	URL  string
}

type downloadOptions struct {
	// MaxBytes 是文件大小上限，超过直接判该线路失败（0 表示不限）。
	MaxBytes int64
	// ExpectedSHA256 非空时整文件校验；不符则整文件换线重下。
	ExpectedSHA256 string
	// Workers 是分块并发数（默认 4）；ChunkSize 为 0 时按文件大小动态取
	// 1-2MB。ProbeSize/HedgeDelay/StallTimeout 为 0 时用默认值。
	Workers      int
	ChunkSize    int64
	ProbeSize    int64
	HedgeDelay   time.Duration
	StallTimeout time.Duration
	// MaxChunkAttempts 是单块（含续传）的尝试上限，默认 4。
	MaxChunkAttempts int
	Headers          map[string]string
	// Exclude 是本轮已排除的线路名（例如内容解密失败后换线重试）。
	Exclude map[string]bool
	// OnProgress 报告真实已下字节与总长（总长未知时为 0）。换线重下时
	// downloaded 会从新线路的进度重新计，调用方如需单调进度自行取 max。
	OnProgress func(downloaded, total int64)
}

type downloadResult struct {
	Data  []byte
	Route string
	Total int64
	// Throughput 是胜出线路本文件的平均吞吐（字节/秒）。
	Throughput float64
}

type downloadRouteHealth struct {
	throughput    float64
	failures      int
	cooldownUntil time.Time
}

// downloadEngine 跨文件保存线路健康状态（吞吐 EMA + 熔断），挂在
// nativeEngine 上复用；client 每次下载时传入并克隆（去掉硬超时），
// 这样单测替换 transport、运行时换代理都不受缓存 client 影响。
type downloadEngine struct {
	mu        sync.Mutex
	health    map[string]*downloadRouteHealth
	now       func() time.Time
	cooldown  time.Duration
	threshold int
}

func newDownloadEngine() *downloadEngine {
	return &downloadEngine{
		health:    map[string]*downloadRouteHealth{},
		now:       time.Now,
		cooldown:  downloadBreakerCooldown,
		threshold: downloadBreakerThreshold,
	}
}

func (engine *downloadEngine) healthFor(name string) *downloadRouteHealth {
	entry, ok := engine.health[name]
	if !ok {
		entry = &downloadRouteHealth{}
		engine.health[name] = entry
	}
	return entry
}

func (engine *downloadEngine) recordSuccess(name string, throughput float64) {
	if name == "" {
		return
	}
	engine.mu.Lock()
	defer engine.mu.Unlock()
	entry := engine.healthFor(name)
	entry.failures = 0
	entry.cooldownUntil = time.Time{}
	if throughput > 0 {
		if entry.throughput > 0 {
			entry.throughput = entry.throughput*0.7 + throughput*0.3
		} else {
			entry.throughput = throughput
		}
	}
}

func (engine *downloadEngine) recordFailure(name string) {
	if name == "" {
		return
	}
	engine.mu.Lock()
	defer engine.mu.Unlock()
	entry := engine.healthFor(name)
	entry.failures++
	if entry.failures >= engine.threshold {
		entry.cooldownUntil = engine.now().Add(engine.cooldown)
	}
}

// orderCandidates 按健康状态排序候选线路：首选线路（调用方排第一的，
// 快照场景是 index 来源线路，版本配对优先）只要没被熔断就钉在最前；
// 其余按「未冷却优先、历史吞吐高优先、原始优先级」排序。
func (engine *downloadEngine) orderCandidates(routes []downloadRoute, exclude map[string]bool) []downloadRoute {
	now := engine.now()
	type candidate struct {
		route      downloadRoute
		index      int
		cooling    bool
		throughput float64
	}
	engine.mu.Lock()
	candidates := make([]candidate, 0, len(routes))
	for index, route := range routes {
		if route.URL == "" || exclude[route.Name] {
			continue
		}
		entry := engine.health[route.Name]
		c := candidate{route: route, index: index}
		if entry != nil {
			c.cooling = now.Before(entry.cooldownUntil)
			c.throughput = entry.throughput
		}
		candidates = append(candidates, c)
	}
	engine.mu.Unlock()
	if len(candidates) == 0 {
		return nil
	}
	pinned := -1
	if !candidates[0].cooling {
		pinned = 0
	}
	rest := candidates
	if pinned == 0 {
		rest = candidates[1:]
	}
	sort.SliceStable(rest, func(i, j int) bool {
		if rest[i].cooling != rest[j].cooling {
			return !rest[i].cooling
		}
		if rest[i].throughput != rest[j].throughput {
			return rest[i].throughput > rest[j].throughput
		}
		return rest[i].index < rest[j].index
	})
	ordered := make([]downloadRoute, 0, len(candidates))
	if pinned == 0 {
		ordered = append(ordered, candidates[0].route)
	}
	for _, c := range rest {
		ordered = append(ordered, c.route)
	}
	return ordered
}

// dynamicChunkSize 按文件大小动态分块：目标是每 worker 约 4 个块可窃取，
// 块大小钳制在 1-2MB。小文件单块，大文件块数足够摊平尾部慢块。
func dynamicChunkSize(total int64, workers int) int64 {
	if workers <= 0 {
		workers = downloadDefaultWorkers
	}
	if total <= 0 {
		return downloadMinChunkSize
	}
	size := total / int64(workers*4)
	if size < downloadMinChunkSize {
		return downloadMinChunkSize
	}
	if size > downloadMaxChunkSize {
		return downloadMaxChunkSize
	}
	return size
}

func (options *downloadOptions) withDefaults() {
	if options.Workers <= 0 {
		options.Workers = downloadDefaultWorkers
	}
	if options.ProbeSize <= 0 {
		options.ProbeSize = downloadDefaultProbeSize
	}
	if options.HedgeDelay <= 0 {
		options.HedgeDelay = downloadDefaultHedgeDelay
	}
	if options.StallTimeout <= 0 {
		options.StallTimeout = downloadDefaultStall
	}
	if options.MaxChunkAttempts <= 0 {
		options.MaxChunkAttempts = downloadChunkAttempts
	}
}

// download 从多条线路竞速选优下载同一文件，失败整文件换线，
// 全部线路失败时返回汇总了每条线路首因的错误（不吞首因）。
func (engine *downloadEngine) download(ctx context.Context, client *http.Client, routes []downloadRoute, options downloadOptions) (downloadResult, error) {
	options.withDefaults()
	if client == nil {
		client = http.DefaultClient
	}
	// 克隆并去掉整请求硬超时：大文件弱网下 45s 必然掐断，
	// 改由 stall（无字节进展）判死，见 stallGuard。
	cloned := *client
	cloned.Timeout = 0
	client = &cloned

	candidates := engine.orderCandidates(routes, options.Exclude)
	if len(candidates) == 0 {
		return downloadResult{}, errors.New("没有可用的下载线路")
	}
	var failures []error
	for len(candidates) > 0 {
		if err := ctx.Err(); err != nil {
			failures = append(failures, err)
			break
		}
		winner, probeFailures, remaining, err := engine.raceProbe(ctx, client, candidates, options)
		for _, failure := range probeFailures {
			failures = append(failures, failure)
		}
		if err != nil {
			// 所有候选探针都失败（或 ctx 取消）：没有剩余线路可换。
			break
		}
		started := winner.started
		data, err := engine.fetchFromWinner(ctx, client, winner, options)
		if err == nil && options.ExpectedSHA256 != "" {
			sum := sha256.Sum256(data)
			if !strings.EqualFold(hex.EncodeToString(sum[:]), options.ExpectedSHA256) {
				err = errors.New("下载文件校验失败（sha256 不符）")
			}
		}
		if err != nil {
			engine.recordFailure(winner.route.Name)
			failures = append(failures, fmt.Errorf("%s 线路：%w", winner.route.Name, err))
			if ctx.Err() != nil {
				break
			}
			candidates = remaining
			continue
		}
		elapsed := time.Since(started).Seconds()
		throughput := 0.0
		if elapsed > 0 {
			throughput = float64(len(data)) / elapsed
		}
		engine.recordSuccess(winner.route.Name, throughput)
		if options.OnProgress != nil {
			options.OnProgress(int64(len(data)), int64(len(data)))
		}
		return downloadResult{Data: data, Route: winner.route.Name, Total: int64(len(data)), Throughput: throughput}, nil
	}
	if len(failures) == 0 {
		failures = append(failures, errors.New("下载失败"))
	}
	return downloadResult{}, errors.Join(failures...)
}

// downloadProbeOutcome 是一条线路探针的结果。胜出者保留 body（200 流式续读）或
// 前缀字节（206 分块续下）；落败者 body 已关闭。
type downloadProbeOutcome struct {
	route   downloadRoute
	body    io.ReadCloser
	cancel  context.CancelFunc
	prefix  []byte
	total   int64 // -1 未知
	ranged  bool  // 服务器支持 Range（206）
	etag    string
	started time.Time
	err     error
}

// raceProbe 竞速探针：首选先行，HedgeDelay 内没交付探针量就并行启动
// 下一条；探针快速失败则立即启动下一条。第一个交付探针量（或整文件）
// 的线路胜出，其余取消。返回胜出者、探针失败汇总、以及仍可用于整文件
// 换线的剩余候选（未启动 + 被取消的落败者，不含探针已失败的）。
func (engine *downloadEngine) raceProbe(ctx context.Context, client *http.Client, candidates []downloadRoute, options downloadOptions) (*downloadProbeOutcome, []error, []downloadRoute, error) {
	results := make(chan *downloadProbeOutcome, len(candidates))
	cancels := make([]context.CancelFunc, len(candidates))
	launched := make([]bool, len(candidates))
	next := 0
	launch := func() {
		if next >= len(candidates) {
			return
		}
		index := next
		next++
		launched[index] = true
		probeCtx, cancel := context.WithCancel(ctx)
		cancels[index] = cancel
		go func() {
			results <- engine.probe(probeCtx, cancel, client, candidates[index], options)
		}()
	}
	launch()
	ticker := time.NewTicker(options.HedgeDelay)
	defer ticker.Stop()
	failed := map[string]bool{}
	var failures []error
	pending := 1
	for pending > 0 {
		select {
		case <-ticker.C:
			if next < len(candidates) {
				launch()
				pending++
			}
		case outcome := <-results:
			pending--
			if outcome.err != nil {
				engine.recordFailure(outcome.route.Name)
				failed[outcome.route.Name] = true
				failures = append(failures, fmt.Errorf("%s 线路：%w", outcome.route.Name, outcome.err))
				if next < len(candidates) {
					launch()
					pending++
				}
				continue
			}
			// 胜出：取消其余探针，后台收尾关闭它们的 body，不阻塞下载。
			for index, cancel := range cancels {
				if cancel != nil && candidates[index].Name != outcome.route.Name {
					cancel()
				}
			}
			if pending > 0 {
				go func(count int) {
					for range count {
						loser := <-results
						if loser.body != nil {
							loser.body.Close()
						}
						if loser.cancel != nil {
							loser.cancel()
						}
					}
				}(pending)
			}
			remaining := make([]downloadRoute, 0, len(candidates))
			for index, route := range candidates {
				if route.Name == outcome.route.Name || failed[route.Name] {
					continue
				}
				_ = index
				remaining = append(remaining, route)
			}
			return outcome, failures, remaining, nil
		case <-ctx.Done():
			for _, cancel := range cancels {
				if cancel != nil {
					cancel()
				}
			}
			if pending > 0 {
				go func(count int) {
					for range count {
						loser := <-results
						if loser.body != nil {
							loser.body.Close()
						}
						if loser.cancel != nil {
							loser.cancel()
						}
					}
				}(pending)
			}
			failures = append(failures, ctx.Err())
			return nil, failures, nil, ctx.Err()
		}
	}
	return nil, failures, nil, errors.New("所有下载线路探针均失败")
}

// probe 发 Range 探针请求并读满探针量（或 EOF）。200 表示服务器不支持
// Range：保留 body 供胜出后流式续读；206 读完探针量即关 body，
// 后续分块重新发 Range（探针前缀保留，第一块从探针偏移续传）。
func (engine *downloadEngine) probe(ctx context.Context, cancel context.CancelFunc, client *http.Client, route downloadRoute, options downloadOptions) *downloadProbeOutcome {
	outcome := &downloadProbeOutcome{route: route, cancel: cancel, total: -1, started: time.Now()}
	guardCtx, guard := newStallGuard(ctx, options.StallTimeout)
	keepBody := false
	defer func() {
		if keepBody {
			guard.detach()
		} else {
			guard.close()
		}
	}()
	request, err := http.NewRequestWithContext(guardCtx, http.MethodGet, route.URL, nil)
	if err != nil {
		outcome.err = err
		return outcome
	}
	for name, value := range options.Headers {
		request.Header.Set(name, value)
	}
	request.Header.Set("Range", fmt.Sprintf("bytes=0-%d", options.ProbeSize-1))
	response, err := client.Do(request)
	if err != nil {
		outcome.err = guard.wrap(err)
		return outcome
	}
	outcome.etag = response.Header.Get("ETag")
	switch response.StatusCode {
	case http.StatusPartialContent:
		start, _, total, ok := parseContentRange(response.Header.Get("Content-Range"))
		if !ok || start != 0 {
			response.Body.Close()
			outcome.err = errors.New("探针响应 Content-Range 无效")
			return outcome
		}
		outcome.ranged = true
		outcome.total = total
	case http.StatusOK:
		outcome.total = response.ContentLength
	default:
		response.Body.Close()
		outcome.err = fmt.Errorf("HTTP %s", response.Status)
		return outcome
	}
	if options.MaxBytes > 0 && outcome.total > options.MaxBytes {
		response.Body.Close()
		outcome.err = errors.New("下载文件过大")
		return outcome
	}
	want := options.ProbeSize
	if outcome.total >= 0 && outcome.total < want {
		want = outcome.total
	}
	prefix, err := readUpTo(response.Body, want, guard, nil)
	outcome.prefix = prefix
	if err != nil {
		response.Body.Close()
		outcome.err = guard.wrap(err)
		return outcome
	}
	if outcome.ranged || (outcome.total >= 0 && int64(len(prefix)) >= outcome.total) {
		response.Body.Close()
	} else {
		// 200 且未读完：保留 body，胜出后从探针处流式续读。
		// body 绑定探针请求 ctx，guard 不能 cancel 它（detach 只停看门狗，
		// 流式续读阶段另有 stall guard 关 body 判死）。
		outcome.body = response.Body
		keepBody = true
	}
	if options.OnProgress != nil && outcome.total > 0 {
		options.OnProgress(int64(len(prefix)), outcome.total)
	}
	return outcome
}

// fetchFromWinner 在胜出线路上取完整文件：探针已含整文件直接返回；
// 支持 Range 则分块并行；不支持则流式续读（失败可 Range 续传重试）。
func (engine *downloadEngine) fetchFromWinner(ctx context.Context, client *http.Client, winner *downloadProbeOutcome, options downloadOptions) ([]byte, error) {
	defer func() {
		if winner.body != nil {
			winner.body.Close()
		}
		if winner.cancel != nil {
			winner.cancel()
		}
	}()
	if winner.total >= 0 && int64(len(winner.prefix)) >= winner.total {
		return winner.prefix[:winner.total], nil
	}
	if winner.ranged && winner.total > 0 {
		return engine.fetchChunked(ctx, client, winner, options)
	}
	return engine.fetchStreamed(ctx, client, winner, options)
}

// fetchChunked 分块并行下载：动态块大小、worker 池任务窃取、
// 块内 Range 续传。所有块绑定胜出线路（见文件头版本错配说明）。
func (engine *downloadEngine) fetchChunked(ctx context.Context, client *http.Client, winner *downloadProbeOutcome, options downloadOptions) ([]byte, error) {
	total := winner.total
	buffer := make([]byte, total)
	copy(buffer, winner.prefix)
	chunkSize := options.ChunkSize
	if chunkSize <= 0 {
		chunkSize = dynamicChunkSize(total, options.Workers)
	}
	chunkCount := int((total + chunkSize - 1) / chunkSize)
	downloaded := &atomic.Int64{}
	downloaded.Store(int64(len(winner.prefix)))
	chunkCtx, cancelChunks := context.WithCancel(ctx)
	defer cancelChunks()
	var nextChunk atomic.Int64
	var firstErr atomic.Value
	workers := options.Workers
	if workers > chunkCount {
		workers = chunkCount
	}
	var group sync.WaitGroup
	for range workers {
		group.Add(1)
		go func() {
			defer group.Done()
			for {
				index := int(nextChunk.Add(1) - 1)
				if index >= chunkCount {
					return
				}
				start := int64(index) * chunkSize
				end := start + chunkSize
				if end > total {
					end = total
				}
				have := int64(0)
				if int64(len(winner.prefix)) > start {
					have = min(int64(len(winner.prefix)), end) - start
				}
				if have >= end-start {
					continue
				}
				if err := engine.fetchChunk(chunkCtx, client, winner, buffer, start, end, have, downloaded, options); err != nil {
					if firstErr.CompareAndSwap(nil, err) {
						cancelChunks()
					}
					return
				}
			}
		}()
	}
	group.Wait()
	if value := firstErr.Load(); value != nil {
		return nil, value.(error)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return buffer, nil
}

// fetchChunk 下载单个块，失败从已下偏移续传（Range start+have），
// 指数退避重试；响应必须与探针同版本（Content-Range 总长 + ETag）。
func (engine *downloadEngine) fetchChunk(ctx context.Context, client *http.Client, winner *downloadProbeOutcome, buffer []byte, start, end, have int64, downloaded *atomic.Int64, options downloadOptions) error {
	var lastErr error
	for attempt := 0; attempt < options.MaxChunkAttempts; attempt++ {
		if attempt > 0 {
			backoff := time.Duration(attempt) * 200 * time.Millisecond
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(backoff):
			}
		}
		offset := start + have
		if offset >= end {
			return nil
		}
		written, err := engine.fetchChunkOnce(ctx, client, winner, buffer, offset, end, downloaded, options)
		have += written
		if err == nil && start+have >= end {
			return nil
		}
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		lastErr = err
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return fmt.Errorf("分块 %d-%d 下载失败：%w", start, end-1, lastErr)
}

func (engine *downloadEngine) fetchChunkOnce(ctx context.Context, client *http.Client, winner *downloadProbeOutcome, buffer []byte, offset, end int64, downloaded *atomic.Int64, options downloadOptions) (int64, error) {
	guardCtx, guard := newStallGuard(ctx, options.StallTimeout)
	defer guard.close()
	request, err := http.NewRequestWithContext(guardCtx, http.MethodGet, winner.route.URL, nil)
	if err != nil {
		return 0, err
	}
	for name, value := range options.Headers {
		request.Header.Set(name, value)
	}
	request.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", offset, end-1))
	response, err := client.Do(request)
	if err != nil {
		return 0, guard.wrap(err)
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusPartialContent:
		rangeStart, _, rangeTotal, ok := parseContentRange(response.Header.Get("Content-Range"))
		if !ok || rangeStart != offset {
			return 0, errors.New("分块响应 Content-Range 起点不符")
		}
		if rangeTotal >= 0 && winner.total >= 0 && rangeTotal != winner.total {
			return 0, errors.New("分块响应总长与探针不一致（线路版本已变化）")
		}
		if etag := response.Header.Get("ETag"); etag != "" && winner.etag != "" && etag != winner.etag {
			return 0, errors.New("分块响应 ETag 与探针不一致（线路版本已变化）")
		}
	case http.StatusOK:
		// 服务器忽略 Range 返回整文件：丢弃 offset 之前的字节，
		// 只取本块区间，保证正确性（浪费流量但不拼错版本）。
		if _, err := io.CopyN(io.Discard, &stallReader{reader: response.Body, guard: guard}, offset); err != nil {
			return 0, guard.wrap(err)
		}
	default:
		return 0, fmt.Errorf("HTTP %s", response.Status)
	}
	written, err := readInto(response.Body, buffer[offset:end], guard, func(n int64) {
		done := downloaded.Add(n)
		if options.OnProgress != nil {
			options.OnProgress(done, winner.total)
		}
	})
	return written, guard.wrap(err)
}

// fetchStreamed 流式续读（服务器不支持 Range 或总长未知时）。
// 中断后同线路 Range 续传重试：206 直接续，200 丢弃已下前缀再续。
func (engine *downloadEngine) fetchStreamed(ctx context.Context, client *http.Client, winner *downloadProbeOutcome, options downloadOptions) ([]byte, error) {
	data := append([]byte{}, winner.prefix...)
	body := winner.body
	winner.body = nil
	var lastErr error
	for attempt := 0; attempt < options.MaxChunkAttempts; attempt++ {
		if body == nil {
			if attempt > 0 {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(time.Duration(attempt) * 200 * time.Millisecond):
				}
			}
			resumed, err := engine.resumeStream(ctx, client, winner, int64(len(data)), options)
			if err != nil {
				lastErr = err
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				continue
			}
			body = resumed
		}
		current := body
		_, guard := newStallGuardHook(ctx, options.StallTimeout, func() { current.Close() })
		rest, err := readAllLimited(body, options.MaxBytes, int64(len(data)), guard, func(n int64) {
			if options.OnProgress != nil {
				options.OnProgress(int64(len(data))+n, winner.total)
			}
		})
		guard.close()
		body.Close()
		body = nil
		data = append(data, rest...)
		if err == nil {
			if winner.total >= 0 && int64(len(data)) != winner.total {
				lastErr = io.ErrUnexpectedEOF
				continue
			}
			return data, nil
		}
		lastErr = guard.wrap(err)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, fmt.Errorf("流式下载失败：%w", lastErr)
}

// resumeStream 同线路续传请求，返回定位到 offset 处的 body。
func (engine *downloadEngine) resumeStream(ctx context.Context, client *http.Client, winner *downloadProbeOutcome, offset int64, options downloadOptions) (io.ReadCloser, error) {
	guardCtx, guard := newStallGuard(ctx, options.StallTimeout)
	keepBody := false
	defer func() {
		if keepBody {
			guard.detach()
		} else {
			guard.close()
		}
	}()
	request, err := http.NewRequestWithContext(guardCtx, http.MethodGet, winner.route.URL, nil)
	if err != nil {
		return nil, err
	}
	for name, value := range options.Headers {
		request.Header.Set(name, value)
	}
	request.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	response, err := client.Do(request)
	if err != nil {
		return nil, guard.wrap(err)
	}
	switch response.StatusCode {
	case http.StatusPartialContent:
		rangeStart, _, _, ok := parseContentRange(response.Header.Get("Content-Range"))
		if !ok || rangeStart != offset {
			response.Body.Close()
			return nil, errors.New("续传响应 Content-Range 起点不符")
		}
		keepBody = true
		return response.Body, nil
	case http.StatusOK:
		if _, err := io.CopyN(io.Discard, &stallReader{reader: response.Body, guard: guard}, offset); err != nil {
			response.Body.Close()
			return nil, guard.wrap(err)
		}
		keepBody = true
		return response.Body, nil
	default:
		response.Body.Close()
		return nil, fmt.Errorf("HTTP %s", response.Status)
	}
}

// stallGuard 实现无字节进展超时：超过 stall 没有新字节就取消请求。
// 与整请求硬超时不同，慢但持续出字节的下载不会被掐断。
type stallGuard struct {
	cancel  context.CancelFunc
	onStall func()
	last    atomic.Int64
	stalled atomic.Bool
	stop    chan struct{}
	done    chan struct{}
	stall   time.Duration
}

func newStallGuard(parent context.Context, stall time.Duration) (context.Context, *stallGuard) {
	return newStallGuardHook(parent, stall, nil)
}

// newStallGuardHook 的 onStall 在判死时额外执行（流式续读时关 body
// 才能打断阻塞的 Read，因为那条 body 的请求 ctx 不归本 guard 管）。
func newStallGuardHook(parent context.Context, stall time.Duration, onStall func()) (context.Context, *stallGuard) {
	ctx, cancel := context.WithCancel(parent)
	guard := &stallGuard{cancel: cancel, onStall: onStall, stop: make(chan struct{}), done: make(chan struct{}), stall: stall}
	guard.last.Store(time.Now().UnixNano())
	go func() {
		defer close(guard.done)
		interval := stall / 4
		if interval > time.Second {
			interval = time.Second
		}
		if interval < 5*time.Millisecond {
			interval = 5 * time.Millisecond
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-guard.stop:
				return
			case now := <-ticker.C:
				if now.UnixNano()-guard.last.Load() > int64(stall) {
					guard.stalled.Store(true)
					cancel()
					if guard.onStall != nil {
						guard.onStall()
					}
					return
				}
			}
		}
	}()
	return ctx, guard
}

func (guard *stallGuard) touch() {
	guard.last.Store(time.Now().UnixNano())
}

func (guard *stallGuard) close() {
	close(guard.stop)
	<-guard.done
	guard.cancel()
}

// detach 只停看门狗、不取消请求 ctx：body 要保留给下一阶段续读时用。
func (guard *stallGuard) detach() {
	close(guard.stop)
	<-guard.done
}

// wrap 把 stall 触发的取消翻译成可读首因；父 ctx 取消原样保留。
func (guard *stallGuard) wrap(err error) error {
	if err == nil {
		return nil
	}
	if guard.stalled.Load() {
		return fmt.Errorf("%s 无数据进展，线路判死", guard.stall.Round(time.Second))
	}
	return err
}

type stallReader struct {
	reader io.Reader
	guard  *stallGuard
}

func (reader *stallReader) Read(buffer []byte) (int, error) {
	n, err := reader.reader.Read(buffer)
	if n > 0 {
		reader.guard.touch()
	}
	return n, err
}

// readUpTo 读满 want 字节或 EOF，返回已读部分。
func readUpTo(body io.Reader, want int64, guard *stallGuard, onBytes func(int64)) ([]byte, error) {
	buffer := make([]byte, 0, want)
	chunk := make([]byte, 64<<10)
	for int64(len(buffer)) < want {
		size := min(int64(len(chunk)), want-int64(len(buffer)))
		n, err := body.Read(chunk[:size])
		if n > 0 {
			guard.touch()
			buffer = append(buffer, chunk[:n]...)
			if onBytes != nil {
				onBytes(int64(n))
			}
		}
		if err == io.EOF {
			return buffer, nil
		}
		if err != nil {
			return buffer, err
		}
	}
	return buffer, nil
}

// readInto 把 body 读入目标切片（分块直写文件缓冲，零拷贝拼接）。
func readInto(body io.Reader, target []byte, guard *stallGuard, onBytes func(int64)) (int64, error) {
	var written int64
	for written < int64(len(target)) {
		n, err := body.Read(target[written:])
		if n > 0 {
			guard.touch()
			written += int64(n)
			if onBytes != nil {
				onBytes(int64(n))
			}
		}
		if err == io.EOF {
			if written < int64(len(target)) {
				return written, io.ErrUnexpectedEOF
			}
			return written, nil
		}
		if err != nil {
			return written, err
		}
	}
	return written, nil
}

func readAllLimited(body io.Reader, maxBytes, already int64, guard *stallGuard, onBytes func(int64)) ([]byte, error) {
	var data []byte
	chunk := make([]byte, 64<<10)
	var read int64
	for {
		n, err := body.Read(chunk)
		if n > 0 {
			guard.touch()
			data = append(data, chunk[:n]...)
			read += int64(n)
			if onBytes != nil {
				onBytes(read)
			}
			if maxBytes > 0 && already+int64(len(data)) > maxBytes {
				return data, errors.New("下载文件过大")
			}
		}
		if err == io.EOF {
			return data, nil
		}
		if err != nil {
			return data, err
		}
	}
}

// parseContentRange 解析 `bytes start-end/total`（total 可为 *）。
func parseContentRange(value string) (start, end, total int64, ok bool) {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(value, "bytes ") {
		return 0, 0, -1, false
	}
	rangePart, totalPart, found := strings.Cut(strings.TrimPrefix(value, "bytes "), "/")
	if !found {
		return 0, 0, -1, false
	}
	startPart, endPart, found := strings.Cut(rangePart, "-")
	if !found {
		return 0, 0, -1, false
	}
	var err error
	if start, err = strconv.ParseInt(strings.TrimSpace(startPart), 10, 64); err != nil {
		return 0, 0, -1, false
	}
	if end, err = strconv.ParseInt(strings.TrimSpace(endPart), 10, 64); err != nil {
		return 0, 0, -1, false
	}
	total = -1
	if totalPart = strings.TrimSpace(totalPart); totalPart != "*" {
		if total, err = strconv.ParseInt(totalPart, 10, 64); err != nil {
			return 0, 0, -1, false
		}
	}
	return start, end, total, true
}
