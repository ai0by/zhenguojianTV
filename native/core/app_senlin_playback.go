package core

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"
)

// 森林资源长视频播放策略（站源级试行）。
//
// 森林是单集长视频（可达 3 小时、1.5~3.4Mbps 单码率），与短剧的
// 「预缓存下一集」模型完全不匹配：当前集不落盘、缓冲只有 2MB、
// seek 后串行重下分片，实测手机上几乎放不了，而网页 hls.js
// 向前缓冲约 30 秒就很流畅。这里只对 senlin 生效三件事：
//  1. 剥离头尾拼接的异源分片（路径含 9622kb，约 27 秒高码率），
//     起播少下约 10MB，时长与进度映射也更准；
//  2. 当前集窗口预取：播放/seek 到哪，就并行预取其后约 16 个
//     分片（约 48 秒）落盘，隐藏 CDN 每片的高 TTFB；
//  3. 播放时下载过的分片顺手落盘（见 app_stream.go），拖回去
//     命中磁盘缓存。总量由分片缓存的 LRU 上限封顶淘汰。
//
// rc.3 实测更慢的修正（只留一套向前下载）：mpv 深缓冲
// （readahead 60 秒）与 Go 窗口预取同时向前拉同一批分片且
// 无在途去重，重复下载抢聚合带宽。现在向前下载只留 Go
// 预取（并行聚合吞吐更高、落盘可拖回），mpv 恢复浅缓冲
// （见 vertical_feed_screen.dart）；代理层 singleflight 让
// 播放器请求与预取共享同一份下载，seek 取消旧窗口预取，
// 预取让路播放器在途请求（首帧优先）。
// isLongVideoSource：单集长视频站源（森林/155/奶香香/魔都/Giri动漫），共用窗口预取、
// singleflight 与拼接广告剥离。厂长是逐集短剧，不在此列。
func isLongVideoSource(source string) bool {
	return source == sourceSenlin || source == source155 || source == sourceNaixx ||
		source == sourceModu || source == sourceModuR18 || source == sourceTaohua ||
		source == source91MD || source == sourceShayu || source == sourceGiri
}

const (
	senlinSpliceMarker      = "9622kb"
	senlinWindowSegments    = 16
	senlinPrefetchParallel  = 3
	senlinWindowRefillSlack = 8
	senlinFetchTimeout      = 45 * time.Second
	senlinPrefetchYieldMax  = 3 * time.Second
)

// senlinInflight 是一次在途分片下载（singleflight）。
// leader 下载完经 senlinFinishFetch 回填 asset/ok 并关闭 done；
// 等待方（播放器请求或预取）共享结果，失败则回落自行下载。
type senlinInflight struct {
	done         chan struct{}
	ctx          context.Context
	cancel       context.CancelFunc
	index        int
	fromPrefetch bool
	asset        nativeStreamAsset
	ok           bool
}

// senlinPlaybackStats 是诊断计数，日志里看去重是否真在省流量。
type senlinPlaybackStats struct {
	prefetchStarted   int
	prefetchStored    int
	prefetchCanceled  int
	dedupHits         int
	dedupBytesAvoided int64
}

// senlinBeginFetch 注册或加入一次在途下载。leader=true 表示调用方
// 负责真正下载并 senlinFinishFetch；否则等待 call.done 共享结果。
// 预取在排队时就注册，播放器请求排队中的分片也能加入共享。
func (session *nativeStreamSession) senlinBeginFetch(address string, index int, fromPrefetch bool) (*senlinInflight, bool) {
	session.mu.Lock()
	defer session.mu.Unlock()
	if call, exists := session.inflight[address]; exists {
		return call, false
	}
	ctx, cancel := context.WithTimeout(session.ctx, senlinFetchTimeout)
	call := &senlinInflight{
		done: make(chan struct{}), ctx: ctx, cancel: cancel,
		index: index, fromPrefetch: fromPrefetch,
	}
	session.inflight[address] = call
	return call, true
}

// senlinFinishFetch 回填 leader 结果并唤醒等待方。
func (session *nativeStreamSession) senlinFinishFetch(address string, call *senlinInflight, asset nativeStreamAsset, ok bool) {
	session.mu.Lock()
	if session.inflight[address] == call {
		delete(session.inflight, address)
	}
	session.mu.Unlock()
	call.asset = asset
	call.ok = ok
	call.cancel()
	close(call.done)
}

// stripSenlinSpliceSegments 剔除播放列表里拼接的异源分片。
//
// 只删分片行与其 EXTINF / PROGRAM-DATE-TIME；EXT-X-KEY、
// EXT-X-MAP、DISCONTINUITY 保留——密钥状态必须延续到后续正片，
// 多一个 discontinuity 对播放器无害。删完若一条正片都不剩，
// 返回原列表，避免把能播的流改成空列表。
func stripSenlinSpliceSegments(body string) string {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	// 奶香香广告段目录与正片不同（片头/中插/片尾同一支），155/森林
	// 广告段带 9622kb 标记。先统计分片目录，正片目录为众数；
	// 异目录段只在占少数时剔除，避免正片多 CDN 时误删。
	dirOf := func(text string) string {
		if idx := strings.LastIndex(text, "/"); idx >= 0 {
			return text[:idx]
		}
		return ""
	}
	dirCount := map[string]int{}
	segmentTotal := 0
	for _, line := range lines {
		text := strings.TrimSpace(line)
		if text != "" && !strings.HasPrefix(text, "#") {
			dirCount[dirOf(text)]++
			segmentTotal++
		}
	}
	mainDir, mainCount := "", 0
	for dir, count := range dirCount {
		if count > mainCount {
			mainDir, mainCount = dir, count
		}
	}
	stripForeign := segmentTotal >= 10 && mainCount*10 >= segmentTotal*7
	var output []string
	var pending []string
	kept, dropped := 0, 0
	flushPending := func(keepSegment bool) {
		for _, line := range pending {
			text := strings.TrimSpace(line)
			if !keepSegment &&
				(strings.HasPrefix(text, "#EXTINF:") ||
					strings.HasPrefix(text, "#EXT-X-PROGRAM-DATE-TIME:")) {
				continue
			}
			output = append(output, line)
		}
		pending = nil
	}
	for _, line := range lines {
		text := strings.TrimSpace(line)
		if text == "" || strings.HasPrefix(text, "#") {
			// 头部标签（EXTM3U / TARGETDURATION / PLAYLIST-TYPE 等）
			// 在第一个分片前直接输出；分片前的标签先攒着，
			// 等看到分片行再决定去留。
			if kept == 0 && dropped == 0 && len(pending) == 0 &&
				!strings.HasPrefix(text, "#EXTINF:") &&
				!strings.HasPrefix(text, "#EXT-X-KEY:") &&
				!strings.HasPrefix(text, "#EXT-X-MAP:") &&
				!strings.HasPrefix(text, "#EXT-X-DISCONTINUITY") {
				output = append(output, line)
				continue
			}
			pending = append(pending, line)
			continue
		}
		if strings.Contains(text, senlinSpliceMarker) ||
			(stripForeign && dirOf(text) != mainDir) {
			dropped++
			flushPending(false)
			continue
		}
		kept++
		flushPending(true)
		output = append(output, line)
	}
	// 尾部标签（ENDLIST 等）照常输出。
	output = append(output, pending...)
	if dropped == 0 || kept == 0 {
		return body
	}
	return strings.Join(output, "\n")
}

// senlinCancelPrefetchOutside 取消窗口 [keepStart, keepEnd) 之外
// 的在途预取（seek 后旧窗口、已播过的位置），把带宽让给新窗口
// 最近的分片。播放器自己发起的下载（fromPrefetch=false）不取消。
// 调用方须持有 session.mu。
func (session *nativeStreamSession) senlinCancelPrefetchOutsideLocked(keepStart, keepEnd int) {
	canceled := 0
	for _, call := range session.inflight {
		if call.fromPrefetch && (call.index < keepStart || call.index >= keepEnd) {
			call.cancel()
			canceled++
		}
	}
	if canceled > 0 {
		session.senlinStats.prefetchCanceled += canceled
		log.Printf("senlin prefetch canceled=%d totalCanceled=%d window=[%d,%d)",
			canceled, session.senlinStats.prefetchCanceled, keepStart, keepEnd)
	}
}

// senlinPrefetchWindow 并行预取 start 之后一个窗口的分片落盘。
//
// 播放器请求到第 i 片时调用（i 为当前片，预取 i+1 起）。
// 窗口还够用（距窗口尾 > slack）时直接返回，避免每片都触发；
// seek 到窗口外（前后都算）开新窗口并取消旧窗口在途预取，
// 优先最近片。目标分片排队时即注册 singleflight 在途表，
// 播放器请求到同一片共享下载；已在途/已落盘的跳过。
// worker 下载前让路播放器在途请求（首帧与当前片优先），
// 最多让 senlinPrefetchYieldMax 防饿死；单片下载带超时。
func (stream *nativeStreamServer) senlinPrefetchWindow(session *nativeStreamSession, start int) {
	if stream == nil || session == nil || !isLongVideoSource(session.source) {
		return
	}
	session.mu.Lock()
	seek := session.windowEnd > 0 && (start < session.windowStart || start >= session.windowEnd)
	if !seek && start+senlinWindowRefillSlack < session.windowEnd {
		session.mu.Unlock()
		return
	}
	end := start + 1 + senlinWindowSegments
	if end > len(session.segments) {
		end = len(session.segments)
	}
	if seek {
		session.windowStart = start
		session.windowEnd = end
	} else if end > session.windowEnd {
		session.windowEnd = end
	}
	// 已播过与窗口外的预取不再需要，取消让带宽。
	session.senlinCancelPrefetchOutsideLocked(start, session.windowEnd)
	type target struct {
		address string
		index   int
		call    *senlinInflight
	}
	var targets []target
	for index := start + 1; index < end; index++ {
		if index < 0 {
			continue
		}
		address := session.segments[index]
		if _, exists := session.inflight[address]; exists {
			continue
		}
		ctx, cancel := context.WithTimeout(session.ctx, senlinFetchTimeout)
		call := &senlinInflight{
			done: make(chan struct{}), ctx: ctx, cancel: cancel,
			index: index, fromPrefetch: true,
		}
		session.inflight[address] = call
		session.senlinStats.prefetchStarted++
		targets = append(targets, target{address, index, call})
	}
	session.mu.Unlock()
	if len(targets) == 0 {
		return
	}
	go func() {
		jobs := make(chan target)
		var workers sync.WaitGroup
		for range senlinPrefetchParallel {
			workers.Add(1)
			go func() {
				defer workers.Done()
				for job := range jobs {
					stream.senlinPrefetchOne(session, job.address, job.index, job.call)
				}
			}()
		}
		for _, job := range targets {
			select {
			case jobs <- job:
			case <-session.ctx.Done():
				// 会话结束：未派发的在途注册要收尾，免得等待方挂死。
				session.senlinFinishFetch(job.address, job.call, nativeStreamAsset{}, false)
			}
		}
		close(jobs)
		workers.Wait()
	}()
}

// senlinPrefetchOne 执行一个预取目标：让路、查缓存、下载落盘、
// 回填 singleflight。被 seek 取消或已落盘时以 ok=false/true
// 收尾，等待的播放器请求据此共享或回落自行下载。
func (stream *nativeStreamServer) senlinPrefetchOne(session *nativeStreamSession, address string, index int, call *senlinInflight) {
	// 让路播放器在途请求：当前片/首帧先下完，预取再跟上。
	yieldDeadline := time.Now().Add(senlinPrefetchYieldMax)
	for {
		session.mu.Lock()
		active := session.serveActive - session.senlinWaiters
		session.mu.Unlock()
		if active == 0 || time.Now().After(yieldDeadline) {
			break
		}
		select {
		case <-call.ctx.Done():
			session.senlinFinishFetch(address, call, nativeStreamAsset{}, false)
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
	if call.ctx.Err() != nil {
		session.senlinFinishFetch(address, call, nativeStreamAsset{}, false)
		return
	}
	if cached, ok := stream.media.load(address); ok {
		session.senlinFinishFetch(address, call, cached, true)
		return
	}
	asset, _, ok := stream.nativeFetchFull(call.ctx, session, nativeStreamAsset{address: address}, nil)
	if !ok {
		session.senlinFinishFetch(address, call, nativeStreamAsset{}, false)
		return
	}
	asset.source = session.source
	stream.media.store(asset)
	session.mu.Lock()
	session.senlinStats.prefetchStored++
	session.mu.Unlock()
	session.senlinFinishFetch(address, call, asset, true)
}
