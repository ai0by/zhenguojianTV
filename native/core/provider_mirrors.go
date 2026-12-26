package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Mutable source addresses live in the repository so an APK does not need to be
// rebuilt just because a provider changes its domain. Use jsDelivr instead of
// raw.githubusercontent.com because the latter is frequently slow or blocked on
// some networks. If this document cannot be fetched, providerBaseCandidates
// simply falls back to the built-in addresses compiled into the APK.
const providerMirrorConfigPath = "gh/ai0by/zhenguojianTV@main/config/source_mirrors.json"

// providerMirrorConfigURL 是首选地址，也是诊断文案里展示的那条。
const providerMirrorConfigURL = "https://cdn.jsdelivr.net/" + providerMirrorConfigPath

// providerMirrorConfigURLs 是真正依次尝试的地址池。
//
// 单地址会让「改配置不发版」在国内直接失效：2026-12 实测 cdn.jsdelivr.net
// 被 RST（直连、走代理都是 TLS 握手被重置），同一份内容从 fastly.jsdelivr.net
// 可以直连拿到。三条线路内容一致，谁先回用谁。
//
// fastly 排第一是因为它在国内可用、海外也是 jsDelivr 的正式 POP；
// cdn.jsdelivr.net 留在后面，它是官方默认域名，别处网络可能反而更快。
var providerMirrorConfigURLs = []string{
	"https://fastly.jsdelivr.net/" + providerMirrorConfigPath,
	providerMirrorConfigURL,
	"https://gcore.jsdelivr.net/" + providerMirrorConfigPath,
	// gh-proxy 直读 main 分支，不吃 jsDelivr 分支缓存：新站源地址
	// 刚登记时 cdn/gcore 还在返回旧文档（rc.12 实测旧文档缺新四站），
	// 靠这条线把最新地址列表顶上来。
	"https://gh-proxy.org/https://raw.githubusercontent.com/ai0by/zhenguojianTV/main/config/source_mirrors.json",
}

type providerMirrorDocument struct {
	Version    int                 `json:"version"`
	TTLSeconds int                 `json:"ttlSeconds"`
	Sources    map[string][]string `json:"sources"`
}

var providerMirrorCache struct {
	sync.Mutex
	expires time.Time
	sources map[string][]string
}

// providerSourceOrigins 记录"镜像域名 → 站源"的映射。
// 硬编码白名单只能认识内置域名，一旦 config/source_mirrors.json 里新增了
// 备用域名（红果、黄剧这类经常换域名的站源尤其需要），providerSourceForURL
// 就会认不出来，导致镜像机制形同虚设。这里把远程配置里的域名动态登记进来。
var providerSourceOrigins struct {
	sync.RWMutex
	hosts map[string]string
}

func rememberProviderOrigins(sources map[string][]string) {
	providerSourceOrigins.Lock()
	defer providerSourceOrigins.Unlock()
	if providerSourceOrigins.hosts == nil {
		providerSourceOrigins.hosts = map[string]string{}
	}
	for source, origins := range sources {
		canonical := canonicalProviderSource(source)
		if canonical == "" {
			canonical = source
		}
		for _, origin := range origins {
			parsed, err := url.Parse(origin)
			if err != nil || parsed.Hostname() == "" {
				continue
			}
			providerSourceOrigins.hosts[strings.ToLower(parsed.Hostname())] = canonical
		}
	}
}

func providerSourceForHost(host string) string {
	providerSourceOrigins.RLock()
	defer providerSourceOrigins.RUnlock()
	return providerSourceOrigins.hosts[host]
}

// rememberProviderOriginHost 登记单个「主机 → 站源」映射。
// 供运行时动态发现出来的线路域名使用（51 短剧每次下发的随机子域）。
func rememberProviderOriginHost(host, source string) {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return
	}
	canonical := canonicalProviderSource(source)
	if canonical == "" {
		canonical = source
	}
	providerSourceOrigins.Lock()
	if providerSourceOrigins.hosts == nil {
		providerSourceOrigins.hosts = map[string]string{}
	}
	providerSourceOrigins.hosts[host] = canonical
	providerSourceOrigins.Unlock()
}

// resetProviderMirrorCaches 清空进程级的远程镜像缓存与"域名 → 站源"映射。
// 这两份缓存都是包级变量、TTL 一小时，会跨用例共享：前一个用例写入的镜像
// 会改变后一个用例里 providerBaseURL / providerSourceForURL 的结果，导致
// 单跑通过、全量失败。测试用它在用例开始前恢复干净状态。
func resetProviderMirrorCaches() {
	providerMirrorCache.Lock()
	providerMirrorCache.expires = time.Time{}
	providerMirrorCache.sources = nil
	providerMirrorCache.Unlock()
	providerSourceOrigins.Lock()
	providerSourceOrigins.hosts = nil
	providerSourceOrigins.Unlock()
	resetDuanju51Discovery()
}

func validProviderMirrorOrigin(raw string) string {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	parsed, err := url.Parse(raw)
	// http origin 也放行：魔都接口 https 域名大陆 SNI 连接重置，
	// http 明文同域名实测直连可通（无 SNI 可打）；只放行 origin 形态，
	// 路径/query/user/fragment 的限制与 https 一致。反代模板仍只收 https。
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" {
		return ""
	}
	// 反代模板 `https://proxy.example/?url={url}`：允许作为镜像条目登记
	// （155 接口域名全被阻断，靠公共反代取数据；远程配置可热更新替换）。
	if parsed.Scheme == "https" && parsed.RawQuery == "url={url}" && (parsed.Path == "" || parsed.Path == "/") {
		if len(parsed.Host) > 253 {
			return ""
		}
		return parsed.Scheme + "://" + parsed.Host + "/?url={url}"
	}
	if parsed.RawQuery != "" {
		return ""
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return ""
	}
	if len(parsed.Host) > 253 {
		return ""
	}
	return parsed.Scheme + "://" + parsed.Host
}

func parseProviderMirrorDocument(body []byte) (map[string][]string, time.Duration) {
	var doc providerMirrorDocument
	if len(body) == 0 || len(body) > 64<<10 || json.Unmarshal(body, &doc) != nil || doc.Version != 1 {
		return nil, 0
	}
	ttl := time.Duration(doc.TTLSeconds) * time.Second
	if ttl < 10*time.Minute || ttl > 24*time.Hour {
		ttl = 6 * time.Hour
	}
	sources := make(map[string][]string)
	for source, values := range doc.Sources {
		if len(source) == 0 || len(source) > 64 {
			continue
		}
		seen := map[string]bool{}
		for _, raw := range values {
			origin := validProviderMirrorOrigin(raw)
			if origin == "" || seen[origin] {
				continue
			}
			seen[origin] = true
			sources[source] = append(sources[source], origin)
			if len(sources[source]) >= 32 {
				break
			}
		}
	}
	return sources, ttl
}

func (d *Downloader) remoteProviderMirrors(ctx context.Context) map[string][]string {
	now := time.Now()
	providerMirrorCache.Lock()
	if now.Before(providerMirrorCache.expires) {
		cached := providerMirrorCache.sources
		providerMirrorCache.Unlock()
		return cached
	}
	providerMirrorCache.Unlock()

	// 多线并行拉取，取地址最全的一份：jsDelivr 各边缘缓存新旧不一，
	// 第一条通就停会拿到缺新站源的旧文档，远程地址自动更新形同虚设
	// （rc.12 实测 fastly 已是新文档、cdn/gcore 仍是旧的）。
	fetchCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	type mirrorOutcome struct {
		sources map[string][]string
		ttl     time.Duration
	}
	outcomes := make(chan mirrorOutcome, len(providerMirrorConfigURLs))
	for _, endpoint := range providerMirrorConfigURLs {
		go func(endpoint string) {
			fetched, fetchedTTL := d.fetchProviderMirrorDocument(fetchCtx, endpoint)
			outcomes <- mirrorOutcome{sources: fetched, ttl: fetchedTTL}
		}(endpoint)
	}
	var sources map[string][]string
	var ttl time.Duration
	best := -1
	for range providerMirrorConfigURLs {
		outcome := <-outcomes
		total := 0
		for _, origins := range outcome.sources {
			total += len(origins)
		}
		if len(outcome.sources) > 0 && total > best {
			best = total
			sources, ttl = outcome.sources, outcome.ttl
		}
	}
	if len(sources) == 0 {
		providerMirrorCache.Lock()
		providerMirrorCache.expires = now.Add(10 * time.Minute)
		providerMirrorCache.Unlock()
		return nil
	}
	rememberProviderOrigins(sources)
	providerMirrorCache.Lock()
	providerMirrorCache.sources = sources
	providerMirrorCache.expires = now.Add(ttl)
	providerMirrorCache.Unlock()
	return sources
}

// fetchProviderMirrorDocument 从单条 CDN 线路拉取并解析镜像文档。
// 任何失败（连不上、非 2xx、内容非法）都返回 nil，由调用方换线路。
func (d *Downloader) fetchProviderMirrorDocument(ctx context.Context, endpoint string) (map[string][]string, time.Duration) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, 0
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	// 文档只有 1~2 KB，1.5 秒足够；给太长会让「被墙线路」把首屏拖住。
	resp, err := d.doCatalogRequestWithTimeout(req, 1500*time.Millisecond)
	if err != nil {
		return nil, 0
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, 0
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, (64<<10)+1))
	if err != nil || len(body) > 64<<10 {
		return nil, 0
	}
	sources, ttl := parseProviderMirrorDocument(body)
	if len(sources) == 0 {
		return nil, 0
	}
	return sources, ttl
}

// cachedProviderMirrorOrigin 只读取已缓存的远程镜像，不触发网络请求。
// 供 providerBaseURL 这类高频同步调用使用。
func cachedProviderMirrorOrigin(source string) string {
	if source == "" {
		return ""
	}
	providerMirrorCache.Lock()
	defer providerMirrorCache.Unlock()
	if !time.Now().Before(providerMirrorCache.expires) {
		return ""
	}
	if origins := providerMirrorCache.sources[source]; len(origins) > 0 {
		return origins[0]
	}
	return ""
}

// cachedProviderMirrorOrigins 只读已缓存的远程镜像列表，不触发网络请求。
func cachedProviderMirrorOrigins(source string) []string {
	if source == "" {
		return nil
	}
	providerMirrorCache.Lock()
	defer providerMirrorCache.Unlock()
	if !time.Now().Before(providerMirrorCache.expires) {
		return nil
	}
	return append([]string(nil), providerMirrorCache.sources[source]...)
}

// proxyTemplateForSource 取该源镜像池里的反代模板（远程缓存优先，
// 内置池兜底），供封面回退等非接口请求套用；远程换反代可热更新。
func proxyTemplateForSource(source string) string {
	canonical := canonicalProviderSource(source)
	origins := cachedProviderMirrorOrigins(canonical)
	if profile, found := maccmsAPIProfileFor(canonical); found {
		origins = append(origins, profile.builtins...)
	}
	for _, origin := range origins {
		if isMaccmsAPIProxyTemplate(origin) {
			return origin
		}
	}
	return ""
}

func (d *Downloader) providerBaseCandidates(ctx context.Context, source string, builtins []string) []string {
	seen := map[string]bool{}
	result := make([]string, 0, len(builtins)+8)
	add := func(raw string) {
		origin := validProviderMirrorOrigin(raw)
		if origin == "" || seen[origin] {
			return
		}
		seen[origin] = true
		result = append(result, origin)
	}
	d.providerMu.Lock()
	add(d.providerHosts[source])
	d.providerMu.Unlock()
	// 51 短剧的线路域名由官方配置随机下发，发现结果只读缓存（过期时后台刷新），
	// 不阻塞当前请求；内置 CloudFront 兜底保证首次请求可用。
	if canonicalProviderSource(source) == sourceDuanju51 {
		for _, origin := range d.duanju51DiscoveredOrigins() {
			add(origin)
		}
	}
	// 2026-12-23：野果旧域名 jihhwozu.cc 已整体失效，若设备上缓存着旧的
	// source_mirrors.json（TTL 1 小时），远程配置会把失效域名排在内置新域名前，
	// 首页 / payload 竞速把整个请求预算耗尽，表现就是「获取集数失败」。
	// 这里把新域名提到远程配置之前；新域名失效时会继续落到远程配置热更新。
	if canonicalProviderSource(source) == sourceYeguo {
		add(yeguoBaseURL)
		add("https://as.hcyhkokt.cc")
	}
	if remote := d.remoteProviderMirrors(ctx); remote != nil {
		for _, origin := range remote[source] {
			add(origin)
		}
	}
	for _, origin := range builtins {
		add(origin)
	}
	return result
}

func (d *Downloader) rememberProviderHost(source, origin string) {
	origin = validProviderMirrorOrigin(origin)
	if source == "" || origin == "" {
		return
	}
	d.providerMu.Lock()
	d.providerHosts[source] = origin
	d.providerMu.Unlock()
}

func (d *Downloader) providerURLCandidatesDynamic(ctx context.Context, rawURL string) []string {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" {
		return []string{rawURL}
	}
	source := providerSourceForURL(rawURL)
	fixed := providerURLCandidates(rawURL)
	if source == "" {
		return fixed
	}
	origins := make([]string, 0, len(fixed)+4)
	for _, candidate := range fixed {
		if value, err := url.Parse(candidate); err == nil && value.Host != "" {
			origins = append(origins, value.Scheme+"://"+value.Host)
		}
	}
	origins = d.providerBaseCandidates(ctx, source, origins)
	seen := map[string]bool{}
	result := make([]string, 0, len(origins)+len(fixed))
	add := func(candidate string) {
		if candidate == "" || seen[candidate] {
			return
		}
		seen[candidate] = true
		result = append(result, candidate)
	}
	for _, origin := range origins {
		// 反代模板只给 maccms 接口请求用，不能拿来做媒体域名 rehost。
		if strings.Contains(origin, "{url}") {
			continue
		}
		add(rehostProviderURL(parsed, origin))
	}
	for _, candidate := range fixed {
		add(candidate)
	}
	if len(result) == 0 {
		return []string{rawURL}
	}
	return result
}
