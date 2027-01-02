package core

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const nativeCoverMaxBytes = 20 << 20
const nativeCoverCacheBytes = 128 << 20
const nativeCoverCacheEntries = 1500
const nativeCoverShardCacheEntries = 6000
const nativeCoverShardCacheBytes = 256 << 20
const nativeCoverCacheGlobalBytes = 768 << 20
const nativeCoverTTL = 30 * 24 * time.Hour
const nativeCoverNegativeTTL = 45 * time.Second

// 自动链预算 30s：单跳上限 6s，代理穿插（直连1,直连2,代理1,直连3,
// 代理2,…）至少能试到代理2；旧 18s 常在代理1 前就耗尽。
var nativeCoverChainBudget = 30 * time.Second
var nativeCoverChainAttempt = 6 * time.Second

// 手动刷新（用户点按钮接管）放宽链预算，走完全部直连+代理尝试。
// 自动 force 只绕负缓存，预算与首轮一致，不再借手动预算。
var nativeCoverManualChainBudget = 60 * time.Second

func nativeCoverBudget(addresses, proxies []string, manual bool) time.Duration {
	if manual {
		return nativeCoverManualChainBudget
	}
	if len(addresses) == 1 && len(proxies) == 0 {
		return 20 * time.Second
	}
	return nativeCoverChainBudget
}

type nativeCoverHTTPError struct{ status int }

func (err nativeCoverHTTPError) Error() string {
	return fmt.Sprintf("海报请求失败：HTTP %d", err.status)
}

func nativeCoverTransient(err error) bool {
	var httpErr nativeCoverHTTPError
	if errors.As(err, &httpErr) {
		return httpErr.status == http.StatusTooManyRequests || httpErr.status >= 500
	}
	return !errors.Is(err, errNativeCoverInvalid)
}

var errNativeCoverInvalid = errors.New("站源未返回有效海报")
var errNativeCoverAddressInvalid = errors.New("海报地址无效")

func nativeCoverNeedsRepair(err error) bool {
	if errors.Is(err, errNativeCoverInvalid) || errors.Is(err, errNativeCoverAddressInvalid) {
		return true
	}
	var httpErr nativeCoverHTTPError
	if errors.As(err, &httpErr) {
		return httpErr.status == http.StatusForbidden || httpErr.status == http.StatusNotFound || httpErr.status == http.StatusGone
	}
	return false
}

type nativeCoverEntry struct {
	source    string
	size      int64
	updatedAt time.Time
	usedAt    time.Time
}

type nativeCoverCall struct {
	source   string
	done     chan struct{}
	path     string
	err      error
	waiters  int
	cancel   context.CancelFunc
	finished bool
	// manual 标记这条在途请求走的是手动预算。手动请求撞上自动在途
	// 请求时不并入（预算不够），等它结束后再按手动预算走一轮。
	manual bool
}

type nativeCoverPreferred struct {
	Origin       string    `json:"origin"`
	Failures     int       `json:"failures"`
	BlockedUntil time.Time `json:"blockedUntil,omitempty"`
}

type nativeCoverCache struct {
	directory   string
	downloader  *Downloader
	mu          sync.Mutex
	entries     map[string]nativeCoverEntry
	pending     map[string]*nativeCoverCall
	slots       chan struct{}
	repairSlots chan struct{}
	repairs     map[string]*nativeCoverRepair
	size        int64
	sizes       map[string]int64
	counts      map[string]int
	generations map[string]int64
	failures    map[string]time.Time
	preferred   map[string]nativeCoverPreferred
	limit       int64
	entryLimit  int
	globalLimit int64
}

func nativeCoverSourceBucket(source string) string {
	source = canonicalProviderSource(source)
	if source == "" {
		return "unknown"
	}
	var builder strings.Builder
	for _, char := range source {
		if char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '-' || char == '_' {
			builder.WriteRune(char)
		} else {
			builder.WriteByte('_')
		}
	}
	if builder.Len() == 0 {
		return "unknown"
	}
	return builder.String()
}

func (cache *nativeCoverCache) sourceDirectory(source string) string {
	return filepath.Join(cache.directory, nativeCoverSourceBucket(source))
}

func (cache *nativeCoverCache) pathFor(source, key string) string {
	return filepath.Join(cache.sourceDirectory(source), key+".img")
}

func newNativeCoverCache(directory string, downloader *Downloader) *nativeCoverCache {
	cache := &nativeCoverCache{
		directory: filepath.Join(directory, "covers-v2"), downloader: downloader,
		entries: map[string]nativeCoverEntry{}, pending: map[string]*nativeCoverCall{},
		// 0.9.4：一屏往往有十几到几十张封面，6 个下载槽 + 15s 排队超时会让
		// 排在后面的慢图整批超时（用户看到「很多站源封面不加载 / 加载慢」）。
		// 放宽到 12 槽、60s 排队、3 个修复槽；并发由上层核心桥 8 路再收一道。
		slots: make(chan struct{}, 12), limit: nativeCoverCacheBytes,
		entryLimit: nativeCoverCacheEntries, globalLimit: nativeCoverCacheGlobalBytes,
		sizes: map[string]int64{}, counts: map[string]int{}, generations: map[string]int64{},
		failures: map[string]time.Time{}, preferred: map[string]nativeCoverPreferred{},
		repairSlots: make(chan struct{}, 3), repairs: map[string]*nativeCoverRepair{},
	}
	_ = os.RemoveAll(filepath.Join(directory, "covers-v1"))
	if data, err := os.ReadFile(filepath.Join(cache.directory, "preferred.json")); err == nil {
		_ = json.Unmarshal(data, &cache.preferred)
	}
	buckets, _ := os.ReadDir(cache.directory)
	for _, bucket := range buckets {
		if !bucket.IsDir() {
			continue
		}
		source := bucket.Name()
		files, _ := os.ReadDir(filepath.Join(cache.directory, source))
		for _, file := range files {
			if strings.HasPrefix(file.Name(), ".decode-") && !file.IsDir() {
				if info, err := file.Info(); err == nil && time.Since(info.ModTime()) > time.Hour {
					_ = os.Remove(filepath.Join(cache.directory, source, file.Name()))
				}
			}
			key, valid := strings.CutSuffix(file.Name(), ".img")
			if !valid || len(key) != 64 || file.IsDir() {
				continue
			}
			if _, err := hex.DecodeString(key); err != nil {
				continue
			}
			info, err := file.Info()
			if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > nativeCoverMaxBytes {
				continue
			}
			cache.entries[key] = nativeCoverEntry{source: source, size: info.Size(), updatedAt: info.ModTime(), usedAt: info.ModTime()}
			cache.size += info.Size()
			cache.sizes[source] += info.Size()
			cache.counts[source]++
		}
		cache.prune("", source)
	}
	cache.pruneGlobal("")
	// 封面缓存建好后后台拉一次远程域名改写表：纯本地剧库/离线启动、没有触发
	// 站源目录请求时，封面也能拿到最新的封面域名规则（拉不到就用内置兜底）。
	if downloader != nil {
		go downloader.refreshDomainRewrites(context.Background())
	}
	return cache
}

func nativeCoverReferer(downloader *Downloader, source, address string) string {
	if profile, found := maccmsAPIProfileFor(source); found {
		return profile.siteBase + "/"
	}
	if source == sourceCloudFront {
		if parsed, err := url.Parse(address); err == nil && (strings.HasSuffix(strings.ToLower(parsed.Hostname()), ".zdmhyg.cn") || strings.EqualFold(parsed.Hostname(), "pic.tuafjz.cn")) {
			return downloader.providerBaseURL(sourceHuangguoAI) + "/"
		}
	}
	if source == sourceHuangdou {
		if parsed, err := url.Parse(address); err == nil && huangdouMirrorHost(parsed.Hostname()) {
			return parsed.Scheme + "://" + parsed.Host + "/home"
		}
		downloader.providerMu.Lock()
		host := downloader.providerHosts[source]
		downloader.providerMu.Unlock()
		if host == "" {
			host = downloader.providerBaseURL(source)
		}
		return host + "/home"
	}
	return downloader.providerBaseURL(source) + "/"
}

func validNativeCoverURL(address *url.URL) bool {
	return address != nil && (address.Scheme == "https" || address.Scheme == "http") && address.Hostname() != "" && address.User == nil
}

func (cache *nativeCoverCache) loadAddress(ctx context.Context, drama nativeDrama, force, manual bool) (string, error) {
	drama.Cover = repairLegacyCoverURL(drama)
	rewriteSource := canonicalProviderSource(drama.Source)
	if rewriteSource == "" {
		rewriteSource = sourceFromDramaID(drama.ID)
	}
	// 封面域名走通用改写表（provider_domain_rewrites.go）：远程
	// config/domain_rewrites.json 可热更新封面域，拉不到时用内置兜底规则。
	// 放在这里而不是只在解析时改：旧快照/缓存里存的旧域名地址也能被救活
	// （黄果AI pic.tuafjz.cn → pic.efzstic.cn、黄果旧版相对路径封面基址等）。
	drama.Cover = applyDomainRewrite(rewriteSource, domainRewriteCover, drama.Cover)
	address, err := url.Parse(drama.Cover)
	if err != nil || !validNativeCoverURL(address) {
		return "", errNativeCoverAddressInvalid
	}
	source := nativeCoverSourceBucket(rewriteSource)
	referer := nativeCoverReferer(cache.downloader, source, drama.Cover)
	// 缓存键域名无关：只带源 bucket + 路径键，Referer 不入键，
	// 换镜像/封面域名都命中同一张缓存。
	digest := sha256.Sum256([]byte(source + "\x00" + coverCacheKeyAddress(source, drama.Cover)))
	key := hex.EncodeToString(digest[:])
	path := cache.pathFor(source, key)
	for {
		cache.mu.Lock()
		fallback := ""
		if entry, found := cache.entries[key]; found {
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Size() == entry.size {
				entry.usedAt = time.Now()
				cache.entries[key] = entry
				age := time.Since(entry.updatedAt)
				if !force && age >= 0 && age < nativeCoverTTL {
					cache.mu.Unlock()
					return path, nil
				}
				if !force {
					fallback = path
				}
			} else {
				delete(cache.entries, key)
				cache.size -= entry.size
				cache.sizes[entry.source] -= entry.size
				cache.counts[entry.source]--
			}
		}
		if !force && !manual && fallback == "" {
			if failedAt, found := cache.failures[key]; found && time.Since(failedAt) < nativeCoverNegativeTTL {
				cache.mu.Unlock()
				return "", errors.New("海报暂不可用")
			}
		}
		call := cache.pending[key]
		if call != nil && manual && !call.manual {
			// 手动撞上在途自动请求：不并入自动预算那条，等它结束——
			// 成功直接用，失败再按手动预算走一轮。
			call.waiters++
			cache.mu.Unlock()
			waitedPath, waitedErr := cache.waitCoverCall(ctx, call)
			if waitedErr == nil {
				return waitedPath, nil
			}
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			continue
		}
		if call == nil {
			if len(cache.pending) >= 512 {
				cache.mu.Unlock()
				return "", errors.New("海报正在加载，请稍后重试")
			}
			fetchCtx, cancel := context.WithCancel(context.Background())
			call = &nativeCoverCall{source: source, done: make(chan struct{}), cancel: cancel, manual: manual}
			cache.pending[key] = call
			go cache.fetch(fetchCtx, source, cache.generations[source], key, drama, referer, fallback, manual, call)
		}
		call.waiters++
		cache.mu.Unlock()
		return cache.waitCoverCall(ctx, call)
	}
}

// waitCoverCall 等一条在途封面请求结束；调用前须已在锁内给 call.waiters++。
func (cache *nativeCoverCache) waitCoverCall(ctx context.Context, call *nativeCoverCall) (string, error) {
	select {
	case <-ctx.Done():
		cache.mu.Lock()
		call.waiters--
		if call.waiters == 0 && !call.finished && call.cancel != nil {
			call.cancel()
		}
		cache.mu.Unlock()
		return "", ctx.Err()
	case <-call.done:
		cache.mu.Lock()
		call.waiters--
		cache.mu.Unlock()
		return call.path, call.err
	}
}

func nativeCoverOrigin(address string) string {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Host == "" {
		return ""
	}
	return strings.ToLower(parsed.Scheme) + "://" + strings.ToLower(parsed.Host)
}

func (cache *nativeCoverCache) savePreferred() {
	cache.mu.Lock()
	data, err := json.Marshal(cache.preferred)
	cache.mu.Unlock()
	if err != nil {
		return
	}
	_ = os.MkdirAll(cache.directory, 0o755)
	_ = writeNativeCacheFile(filepath.Join(cache.directory, "preferred.json"), data)
}

func (cache *nativeCoverCache) noteCoverOrigin(source, address string, success bool) {
	origin := nativeCoverOrigin(address)
	if origin == "" {
		return
	}
	cache.mu.Lock()
	current := cache.preferred[source]
	changed := false
	if success {
		if current.Origin != origin || current.Failures != 0 || !current.BlockedUntil.IsZero() {
			cache.preferred[source] = nativeCoverPreferred{Origin: origin}
			changed = true
		}
	} else if current.Origin == origin {
		current.Failures++
		if current.Failures >= 3 {
			current.BlockedUntil = time.Now().Add(5 * time.Minute)
			current.Failures = 0
		}
		cache.preferred[source] = current
		changed = true
	}
	cache.mu.Unlock()
	if changed {
		cache.savePreferred()
	}
}

// orderedCoverAddresses：preferred 完整 origin（协议+域名）排首；熔断中只降
// 到第二候选（不丢链尾），完整保留其余候选——404 等快速失败走完整个链是
// 廉价的，截断到 3 个会让「只能从非首选域名取到」的个别封面直接漏掉。
func (cache *nativeCoverCache) orderedCoverAddresses(source, raw string) []string {
	addresses := coverDownloadAddresses(source, raw)
	if len(addresses) < 2 {
		return addresses
	}
	cache.mu.Lock()
	preferred := cache.preferred[source]
	cache.mu.Unlock()
	if preferred.Origin == "" {
		return addresses
	}
	index := -1
	for i, address := range addresses {
		if nativeCoverOrigin(address) == preferred.Origin {
			index = i
			break
		}
	}
	if index < 0 {
		return addresses
	}
	ordered := append([]string(nil), addresses...)
	hit := ordered[index]
	ordered = append(ordered[:index], ordered[index+1:]...)
	if time.Now().Before(preferred.BlockedUntil) {
		if len(ordered) == 0 {
			return []string{hit}
		}
		// 熔断只降一位：仍排在第一个替代候选之后，预算内必能试到；
		// 放到链尾时多候选源（桃花 20 个）在自动预算内根本走不到它。
		return append([]string{ordered[0], hit}, ordered[1:]...)
	}
	return append([]string{hit}, ordered...)
}

// nativeCoverOriginFailure 判断一次失败是否属于「整个 origin 不可用」。
// 404/410/403/无效图片是单张封面的问题，不能拿来熔断首选域名，否则同一源
// 里几张坏封面就会把正常域名熔断 5 分钟，拖累整屏封面。
func nativeCoverOriginFailure(err error) bool {
	if err == nil || errors.Is(err, errNativeCoverInvalid) || errors.Is(err, errNativeCoverAddressInvalid) {
		return false
	}
	var httpErr nativeCoverHTTPError
	if errors.As(err, &httpErr) {
		return httpErr.status == http.StatusRequestTimeout || httpErr.status == http.StatusTooManyRequests || httpErr.status >= 500
	}
	return true
}

type nativeCoverAttempt struct {
	address  string
	referer  string
	proxy    bool
	template string
}

// nativeCoverChainError 携带每次尝试的 host+失败简述，供前端长按显示原因；
// Unwrap 保留最后一个原始错误，nativeCoverNeedsRepair 等类型判断不受影响。
type nativeCoverChainError struct {
	err     error
	details string
}

func (chainErr *nativeCoverChainError) Error() string {
	return "海报加载失败（" + chainErr.details + "）"
}

func (chainErr *nativeCoverChainError) Unwrap() error { return chainErr.err }

// nativeCoverAttemptBrief 把单次尝试错误压成一句简述（不带完整 URL，
// 代理地址里嵌着编码后的原地址，整串贴出来没法看）。
func nativeCoverAttemptBrief(err error) string {
	var httpErr nativeCoverHTTPError
	if errors.As(err, &httpErr) {
		return fmt.Sprintf("HTTP %d", httpErr.status)
	}
	if errors.Is(err, errNativeCoverInvalid) {
		return "返回的不是有效图片"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "超时"
	}
	if errors.Is(err, context.Canceled) {
		return "已取消"
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		err = urlErr.Err
	}
	brief := err.Error()
	if runes := []rune(brief); len(runes) > 60 {
		brief = string(runes[:60]) + "…"
	}
	return brief
}

func nativeCoverAttemptLabel(attempt nativeCoverAttempt) string {
	host := attempt.address
	if parsed, err := url.Parse(attempt.address); err == nil && parsed.Host != "" {
		host = parsed.Host
	}
	if attempt.proxy {
		return "代理 " + host
	}
	return host
}

// nativeCoverAttempts 构造尝试链：直连候选在前；代理模板非空时穿插——
// 前两个直连域名失败后交替 直连/代理（直连1,直连2,代理1,直连3,代理2,…），
// 单域名源为 直连,代理1,代理2,…。代理套原封面 URL（expandProxyTemplate，
// 与 JSON 兜底同一编码方式），referer 用原 referer。
// 单候选的 alt-scheme 尝试无代理时紧跟直连（旧行为），有代理时排链尾。
func nativeCoverAttempts(addresses []string, referer string, proxyTemplates []string, original string) []nativeCoverAttempt {
	direct := make([]nativeCoverAttempt, 0, len(addresses)+1)
	for _, address := range addresses {
		direct = append(direct, nativeCoverAttempt{address: address, referer: referer})
	}
	var altScheme *nativeCoverAttempt
	if len(addresses) == 1 {
		if parsed, err := url.Parse(addresses[0]); err == nil {
			alt := *parsed
			if alt.Scheme == "https" {
				alt.Scheme = "http"
			} else {
				alt.Scheme = "https"
			}
			altScheme = &nativeCoverAttempt{address: alt.String(), referer: referer}
		}
	}
	proxies := make([]nativeCoverAttempt, 0, len(proxyTemplates))
	for _, template := range proxyTemplates {
		address := expandProxyTemplate(template, original)
		if parsed, err := url.Parse(address); err != nil || parsed.Host == "" {
			continue
		}
		proxies = append(proxies, nativeCoverAttempt{address: address, referer: referer, proxy: true, template: template})
	}
	if len(proxies) == 0 {
		if altScheme != nil {
			direct = append(direct, *altScheme)
		}
		return direct
	}
	attempts := make([]nativeCoverAttempt, 0, len(direct)+len(proxies)+1)
	head := min(2, len(direct))
	attempts = append(attempts, direct[:head]...)
	rest := direct[head:]
	for i := 0; i < len(rest) || i < len(proxies); i++ {
		if i < len(proxies) {
			attempts = append(attempts, proxies[i])
		}
		if i < len(rest) {
			attempts = append(attempts, rest[i])
		}
	}
	if altScheme != nil {
		attempts = append(attempts, *altScheme)
	}
	return attempts
}

func (cache *nativeCoverCache) fetch(fetchCtx context.Context, source string, generation int64, key string, drama nativeDrama, referer, fallback string, manual bool, call *nativeCoverCall) {
	var data []byte
	var err error
	var attemptDetails []string
	queueCtx, queueCancel := context.WithTimeout(fetchCtx, 45*time.Second)
	select {
	case cache.slots <- struct{}{}:
		queueCancel()
		addresses := cache.orderedCoverAddresses(source, drama.Cover)
		// 封面代理穿插：开关开+黑洞源才取代理池（普通源纯直连）；
		// 前两个直连域名失败后交替尝试代理，见 nativeCoverAttempts。
		var proxyTemplates []string
		if proxyFallbackAllowed(source) {
			proxyTemplates = cache.downloader.orderedProxyPool(fetchCtx)
		}
		attempts := nativeCoverAttempts(addresses, referer, proxyTemplates, drama.Cover)
		// 自动（含自动 force 绕负缓存）走自动预算；只有用户手动刷新
		// 才走 60s 手动预算走完全部直连+代理尝试。
		budget := nativeCoverBudget(addresses, proxyTemplates, manual)
		deadline := time.Now().Add(budget)
		for attempt := 0; attempt < len(attempts); attempt++ {
			current := attempts[attempt]
			remaining := time.Until(deadline)
			if remaining <= 0 {
				err = context.DeadlineExceeded
				attemptDetails = append(attemptDetails, "链预算耗尽，未试完剩余候选")
				break
			}
			timeout := min(12*time.Second, remaining)
			if len(attempts) > 2 {
				timeout = min(nativeCoverChainAttempt, remaining)
			}
			ctx, cancel := context.WithTimeout(fetchCtx, timeout)
			data, err = cache.download(ctx, current.address, current.referer)
			cancel()
			if err == nil {
				if current.proxy {
					cache.downloader.rememberPreferredProxyTemplate(current.template)
				} else {
					cache.noteCoverOrigin(source, current.address, true)
				}
				break
			}
			attemptDetails = append(attemptDetails,
				nativeCoverAttemptLabel(current)+": "+nativeCoverAttemptBrief(err))
			if fetchCtx.Err() != nil {
				break
			}
			if !current.proxy && nativeCoverOriginFailure(err) {
				cache.noteCoverOrigin(source, current.address, false)
			}
			var httpErr nativeCoverHTTPError
			if !current.proxy && errors.As(err, &httpErr) && httpErr.status == http.StatusForbidden {
				if origin := nativeCoverOrigin(current.address); origin != "" && current.referer != origin+"/" {
					attempts = append(attempts[:attempt+1:attempt+1],
						append([]nativeCoverAttempt{{address: current.address, referer: origin + "/"}}, attempts[attempt+1:]...)...)
					continue
				}
			}
			// 单候选 4xx（非 403）且无代理可穿插时，alt-scheme 重试无意义，
			// 提前放弃（旧行为）；有代理时不能放弃——域名被墙常以
			// 403/404 形态出现，代理可能救回。
			if len(addresses) == 1 && len(proxyTemplates) == 0 && !current.proxy &&
				errors.As(err, &httpErr) &&
				httpErr.status != http.StatusForbidden && httpErr.status < 500 {
				break
			}
			if attempt == 0 && len(addresses) == 1 && !current.proxy {
				timer := time.NewTimer(300 * time.Millisecond)
				select {
				case <-fetchCtx.Done():
					timer.Stop()
					err = fetchCtx.Err()
				case <-timer.C:
				}
				if fetchCtx.Err() != nil {
					break
				}
			}
		}
		if err != nil && fetchCtx.Err() == nil && len(attemptDetails) > 0 {
			if len(attemptDetails) > 12 {
				attemptDetails = append(attemptDetails[:12],
					fmt.Sprintf("…其余 %d 次尝试略", len(attemptDetails)-12))
			}
			err = &nativeCoverChainError{err: err, details: strings.Join(attemptDetails, "；")}
		}
		<-cache.slots
	case <-queueCtx.Done():
		queueCancel()
		err = queueCtx.Err()
	}
	path := cache.pathFor(source, key)
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if err == nil {
		err = writeNativeCacheFile(path, data)
		if err == nil {
			if old, found := cache.entries[key]; found {
				cache.size -= old.size
				cache.sizes[old.source] -= old.size
				cache.counts[old.source]--
			}
			now := time.Now()
			cache.entries[key] = nativeCoverEntry{source: source, size: int64(len(data)), updatedAt: now, usedAt: now}
			cache.size += int64(len(data))
			cache.sizes[source] += int64(len(data))
			cache.counts[source]++
			cache.prune(key, source)
			cache.pruneGlobal(key)
			call.path = path
		}
	}
	if err != nil && fallback != "" {
		if _, statErr := os.Stat(fallback); statErr == nil {
			call.path, err = fallback, nil
		}
	}
	if err == nil {
		delete(cache.failures, key)
	} else if fetchCtx.Err() == nil && !errors.Is(err, context.Canceled) {
		cache.failures[key] = time.Now()
		if len(cache.failures) > 2000 {
			for failureKey := range cache.failures {
				delete(cache.failures, failureKey)
				break
			}
		}
	}
	call.err = err
	call.finished = true
	if call.cancel != nil {
		call.cancel()
	}
	delete(cache.pending, key)
	close(call.done)
	if err != nil {
		cache.downloader.recordDiagnostic(diagnosticEvent{Event: "cover_failed", Source: drama.Source, DramaID: drama.ID, Message: err.Error()})
	}
}

func (cache *nativeCoverCache) download(ctx context.Context, address, referer string) ([]byte, error) {
	request, err := http.NewRequestWithContext(context.WithValue(ctx, nativeCoverNetworkKey{}, true), http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", userAgent)
	request.Header.Set("Referer", referer)
	request.Header.Set("Accept", "image/webp,image/jpeg,image/png,image/gif,*/*;q=0.5")
	request.Header.Set("Sec-Fetch-Mode", "no-cors")
	request.Header.Set("Sec-Fetch-Dest", "image")
	applyHuangjuVideoHost(request)
	client := *cache.downloader.client
	client.CheckRedirect = func(request *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !validNativeCoverURL(request.URL) {
			return errors.New("海报重定向地址无效")
		}
		request.Header.Set("Referer", referer)
		applyHuangjuVideoHost(request)
		return nil
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, nativeCoverHTTPError{status: response.StatusCode}
	}
	if response.ContentLength > nativeCoverMaxBytes {
		return nil, errors.New("海报文件过大")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, nativeCoverMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > nativeCoverMaxBytes {
		return nil, errors.New("海报文件过大")
	}
	data = nativeDecodeCover(data)
	if !nativeIsCoverImage(data) {
		return nil, errNativeCoverInvalid
	}
	return data, nil
}

func nativeDecodeCover(data []byte) []byte {
	if nativeIsCoverImage(data) {
		return data
	}
	encrypted := data
	if bytes.HasPrefix(encrypted, []byte("Salted__")) && len(encrypted) > 16 {
		encrypted = encrypted[16:]
	}
	if len(encrypted) > 0 {
		block, err := aes.NewCipher([]byte("f5d965df75336270"))
		if err == nil {
			plain := make([]byte, (len(encrypted)+aes.BlockSize-1)/aes.BlockSize*aes.BlockSize)
			copy(plain, encrypted)
			cipher.NewCBCDecrypter(block, []byte("97b60394abc2fbe1")).CryptBlocks(plain, plain)
			plain = plain[:len(encrypted)]
			if unpadded, err := pkcs7Unpad(plain, aes.BlockSize); err == nil {
				plain = unpadded
			}
			if nativeIsCoverImage(plain) {
				return plain
			}
		}
	}
	for _, key := range [][]byte{[]byte("2019ysapp7527"), []byte("2020-zq3-888")} {
		plain := append([]byte(nil), data...)
		for index := 0; index < min(100, len(plain)); index++ {
			plain[index] ^= key[index%len(key)]
		}
		if nativeIsCoverImage(plain) {
			return plain
		}
	}
	return data
}

func nativeIsCoverImage(data []byte) bool {
	if isHEICImage(data) {
		return true
	}
	if bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) ||
		bytes.HasPrefix(data, []byte{0xff, 0xd8, 0xff}) || bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a")) {
		return true
	}
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return true
	}
	if len(data) >= 16 && string(data[4:8]) == "ftyp" {
		switch string(data[8:12]) {
		case "avif", "avis", "heic", "heix", "hevc", "hevx", "mif1":
			return true
		}
	}
	return false
}

func (cache *nativeCoverCache) removeEntry(key string) {
	entry, found := cache.entries[key]
	if !found {
		return
	}
	if err := os.Remove(cache.pathFor(entry.source, key)); err == nil || errors.Is(err, os.ErrNotExist) {
		cache.size -= entry.size
		cache.sizes[entry.source] -= entry.size
		cache.counts[entry.source]--
		delete(cache.entries, key)
	}
}

func (cache *nativeCoverCache) prune(keep, source string) {
	limit, entryLimit := cache.limit, cache.entryLimit
	if isShardCacheSource(source) {
		limit, entryLimit = nativeCoverShardCacheBytes, nativeCoverShardCacheEntries
	}
	if cache.sizes[source] <= limit && cache.counts[source] <= entryLimit {
		return
	}
	keys := make([]string, 0, cache.counts[source])
	for key, entry := range cache.entries {
		if key != keep && entry.source == source {
			keys = append(keys, key)
		}
	}
	sort.Slice(keys, func(i, j int) bool { return cache.entries[keys[i]].usedAt.Before(cache.entries[keys[j]].usedAt) })
	for _, key := range keys {
		if cache.sizes[source] <= limit && cache.counts[source] <= entryLimit {
			break
		}
		cache.removeEntry(key)
	}
}

func (cache *nativeCoverCache) pruneGlobal(keep string) {
	if cache.size <= cache.globalLimit {
		return
	}
	keys := make([]string, 0, len(cache.entries))
	for key := range cache.entries {
		if key != keep {
			keys = append(keys, key)
		}
	}
	sort.Slice(keys, func(i, j int) bool { return cache.entries[keys[i]].usedAt.Before(cache.entries[keys[j]].usedAt) })
	for _, key := range keys {
		if cache.size <= cache.globalLimit {
			break
		}
		cache.removeEntry(key)
	}
}

func (cache *nativeCoverCache) cancelExcept(keepSources []string) {
	keep := map[string]bool{}
	for _, source := range keepSources {
		keep[nativeCoverSourceBucket(source)] = true
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	for _, call := range cache.pending {
		if !keep[call.source] && call.cancel != nil {
			call.cancel()
		}
	}
}

func (cache *nativeCoverCache) clearSource(source string) (int, int64) {
	source = nativeCoverSourceBucket(source)
	cache.mu.Lock()
	defer cache.mu.Unlock()
	cache.generations[source]++
	for _, call := range cache.pending {
		if call.source == source && call.cancel != nil {
			call.cancel()
		}
	}
	for id, repair := range cache.repairs {
		if repair.source == source {
			delete(cache.repairs, id)
		}
	}
	files := cache.counts[source]
	bytes := cache.sizes[source]
	for key, entry := range cache.entries {
		if entry.source == source {
			delete(cache.entries, key)
		}
	}
	cache.size -= bytes
	delete(cache.sizes, source)
	delete(cache.counts, source)
	_ = os.RemoveAll(cache.sourceDirectory(source))
	return files, bytes
}
