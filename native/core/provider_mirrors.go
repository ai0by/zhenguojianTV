package core

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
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
//
// 0.9.4 之后该文件改为 AES-256-GCM 加密文档（version=2）：只认 version=1
// 明文的旧版客户端解析失败会退回内置地址池，不再获得远程站源更新；只有
// 带解密逻辑的新版才能读到最新地址。加密不是安全边界（密钥随安装包分发），
// 作用是让老版本必须升级才能使用远程站源。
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

// providerMirrorSecret 派生远程站源地址文档的解密密钥。
// 与 scripts/source_mirrors_crypto.py 的 SECRET 必须一致：
// sha256(SECRET) 得到 AES-256 密钥，nonce 12 字节前置。
const providerMirrorSecret = "zhenguojianTV/source-mirrors/v2"

const (
	providerMirrorDocumentVersion = 2
	providerMirrorAlgorithm       = "aes-256-gcm"
)

// providerMirrorEnvelope 是加密文档的外层信封。旧版明文（version=1）没有
// algorithm / data 字段，会被 decryptProviderMirrorDocument 直接拒绝。
type providerMirrorEnvelope struct {
	Version   int    `json:"version"`
	Algorithm string `json:"algorithm"`
	Data      string `json:"data"`
}

type providerMirrorDocument struct {
	Revision   int64               `json:"revision"`
	TTLSeconds int                 `json:"ttlSeconds"`
	Sources    map[string][]string `json:"sources"`
}

func providerMirrorKey() [32]byte {
	return sha256.Sum256([]byte(providerMirrorSecret))
}

// decryptRemoteEnvelope 解开 version=2 AES-256-GCM 加密信封，返回明文 JSON。
// 远程站源池与域名改写表共用同一信封格式，只是密钥各自独立；任何格式不符
// （含旧版 version=1 明文）都返回错误，调用方换线路或退回内置规则。
func decryptRemoteEnvelope(body []byte, secret, label string) ([]byte, error) {
	if len(body) == 0 || len(body) > 64<<10 {
		return nil, errors.New(label + "为空或过大")
	}
	var envelope providerMirrorEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, errors.New(label + "不是合法 JSON")
	}
	if envelope.Version != providerMirrorDocumentVersion || envelope.Algorithm != providerMirrorAlgorithm || envelope.Data == "" {
		return nil, errors.New(label + "版本不受支持")
	}
	blob, err := base64.StdEncoding.DecodeString(envelope.Data)
	if err != nil {
		return nil, errors.New(label + "密文无效")
	}
	key := sha256.Sum256([]byte(secret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonceSize := aead.NonceSize()
	if len(blob) <= nonceSize {
		return nil, errors.New(label + "密文过短")
	}
	plain, err := aead.Open(nil, blob[:nonceSize], blob[nonceSize:], nil)
	if err != nil {
		return nil, errors.New(label + "解密失败")
	}
	return plain, nil
}

// decryptProviderMirrorDocument 解开 version=2 加密信封，返回明文 JSON。
func decryptProviderMirrorDocument(body []byte) ([]byte, error) {
	return decryptRemoteEnvelope(body, providerMirrorSecret, "远程站源配置")
}

var providerMirrorCache struct {
	sync.Mutex
	expires time.Time
	sources map[string][]string
	proxies []string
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
	providerMirrorCache.proxies = nil
	providerMirrorCache.Unlock()
	providerSourceOrigins.Lock()
	providerSourceOrigins.hosts = nil
	providerSourceOrigins.Unlock()
	resetDomainRewriteCache()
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
	// 反代模板：任意前缀 + {url}（?url= / ?quest= / ?link= / ? / 路径）。
	// 代理池存 _proxy_pool 组；旧的每源模板条目仍可解析，但候选构造会
	// 把模板从直连轮询里剔掉，只在代理阶段使用。
	if template := validProxyTemplate(raw); template != "" {
		return template
	}
	if strings.Contains(raw, "{url}") {
		return ""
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

func parseProviderMirrorDocument(body []byte) (map[string][]string, time.Duration, int64) {
	sources, _, ttl, revision := parseProviderMirrorDocumentFull(body)
	return sources, ttl, revision
}

// parseProviderMirrorDocumentFull 额外抽出 _proxy_pool 代理池模板组：
// 它不是站源，不进 sources、不登记域名归属，只供代理兜底阶段使用。
func parseProviderMirrorDocumentFull(body []byte) (map[string][]string, []string, time.Duration, int64) {
	plain, err := decryptProviderMirrorDocument(body)
	if err != nil || len(plain) == 0 || len(plain) > 64<<10 {
		return nil, nil, 0, 0
	}
	var doc providerMirrorDocument
	if json.Unmarshal(plain, &doc) != nil {
		return nil, nil, 0, 0
	}
	ttl := time.Duration(doc.TTLSeconds) * time.Second
	if ttl < 10*time.Minute || ttl > 24*time.Hour {
		ttl = 6 * time.Hour
	}
	sources := make(map[string][]string)
	var proxies []string
	for source, values := range doc.Sources {
		if source == proxyPoolGroupKey {
			seen := map[string]bool{}
			for _, raw := range values {
				if template := validProxyTemplate(raw); template != "" && !seen[template] {
					seen[template] = true
					proxies = append(proxies, template)
					if len(proxies) >= 32 {
						break
					}
				}
			}
			continue
		}
		if strings.HasPrefix(source, "_") {
			continue
		}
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
			// 单源上限 64：奶香香等大站官方域名+反代模板已到 33 条，
			// 原上限 32 会把池尾线路静默截掉（与内置池/配置不一致）。
			if len(sources[source]) >= 64 {
				break
			}
		}
	}
	return sources, proxies, ttl, doc.Revision
}

func (d *Downloader) remoteProviderMirrors(ctx context.Context) map[string][]string {
	// 域名改写表随镜像池一起刷新（后台并行，不阻塞镜像拉取）。
	go d.refreshDomainRewrites(context.Background())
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
		sources  map[string][]string
		proxies  []string
		ttl      time.Duration
		revision int64
	}
	outcomes := make(chan mirrorOutcome, len(providerMirrorConfigURLs))
	for _, endpoint := range providerMirrorConfigURLs {
		go func(endpoint string) {
			fetched, fetchedProxies, fetchedTTL, fetchedRevision := d.fetchProviderMirrorDocument(fetchCtx, endpoint)
			outcomes <- mirrorOutcome{sources: fetched, proxies: fetchedProxies, ttl: fetchedTTL, revision: fetchedRevision}
		}(endpoint)
	}
	var sources map[string][]string
	var proxies []string
	var ttl time.Duration
	bestRevision := int64(-1)
	best := -1
	for range providerMirrorConfigURLs {
		outcome := <-outcomes
		total := 0
		for _, origins := range outcome.sources {
			total += len(origins)
		}
		// 先比 revision 再比条数：池瘦身后新文档条数更少，只比条数会让
		// jsDelivr 旧边缘的旧文档（91 旧 15 条 / 鲨鱼旧 8 条）永远胜出，
		// 活线与反代被埋到竞速队尾（2026-12-26 真机实测打不开）。
		if len(outcome.sources) > 0 && (outcome.revision > bestRevision || outcome.revision == bestRevision && total > best) {
			bestRevision = outcome.revision
			best = total
			sources, proxies, ttl = outcome.sources, outcome.proxies, outcome.ttl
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
	providerMirrorCache.proxies = proxies
	providerMirrorCache.expires = now.Add(ttl)
	providerMirrorCache.Unlock()
	return sources
}

// fetchProviderMirrorDocument 从单条 CDN 线路拉取并解析镜像文档。
// 任何失败（连不上、非 2xx、内容非法）都返回 nil，由调用方换线路。
func (d *Downloader) fetchProviderMirrorDocument(ctx context.Context, endpoint string) (map[string][]string, []string, time.Duration, int64) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, nil, 0, 0
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	// 四条 CDN 线必须真并行：走全局并发闸门时第 4 条要等前面的释放，
	// 单条 1.5 秒上限会被排队放大，首个站源请求先白等数秒。
	req = req.WithContext(context.WithValue(req.Context(), skipCatalogGateKey{}, true))
	// 文档只有 1~2 KB，1.5 秒足够；给太长会让「被墙线路」把首屏拖住。
	resp, err := d.doCatalogRequestWithTimeout(req, 1500*time.Millisecond)
	if err != nil {
		return nil, nil, 0, 0
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, 0, 0
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, (64<<10)+1))
	if err != nil || len(body) > 64<<10 {
		return nil, nil, 0, 0
	}
	sources, proxies, ttl, revision := parseProviderMirrorDocumentFull(body)
	if len(sources) == 0 {
		return nil, nil, 0, 0
	}
	return sources, proxies, ttl, revision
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

// proxyTemplateForSource 取代理池首条模板；仅黑洞源且开关开启时返回，
// 普通源与开关关闭时恒为空。封面/播放不走代理，调用方只应套接口地址。
func proxyTemplateForSource(source string) string {
	if !proxyFallbackAllowed(source) {
		return ""
	}
	if pool := cachedProxyPool(); len(pool) > 0 {
		return pool[0]
	}
	return ""
}

func (d *Downloader) providerBaseCandidates(ctx context.Context, source string, builtins []string) []string {
	seen := map[string]bool{}
	result := make([]string, 0, len(builtins)+8)
	add := func(raw string) {
		origin := validProviderMirrorOrigin(raw)
		// 直连轮询只放普通地址：代理模板一律剔掉，轮询全失败后
		// 才由代理阶段逐个套用（普通源则永远不进代理阶段）。
		if origin == "" || seen[origin] || strings.Contains(origin, "{url}") {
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
	// 2026-12-23/29：野果换域名族（jihhwozu.cc → nmaebrfd.cc → zkhypxsi.cc），
	// 若设备上缓存着旧的 source_mirrors.json（TTL 1 小时），远程配置会把旧族排在
	// 内置新域名前，首页 / payload 竞速把整个请求预算耗尽，表现就是「获取集数失败」。
	// 这里把新域名族提到远程配置之前；新域名失效时会继续落到远程配置热更新。
	if canonicalProviderSource(source) == sourceYeguo {
		add(yeguoBaseURL)
		add("https://as.zkhypxsi.cc")
	}
	// 91/鲨鱼内置首线是用户大陆实测活线、第二条是反代。远程文档被
	// jsDelivr 旧边缘污染时，旧池死线会把这两条埋到第 10/16 位，
	// 竞速每 3 秒才顶一条、最多 4 路并行，60 秒 dispatch 预算内
	// 根本轮不到。先放内置前两条，远程新线紧随其后仍可热更新。
	if canonical := canonicalProviderSource(source); canonical == source91MD || canonical == sourceShayu {
		for _, origin := range builtins[:min(2, len(builtins))] {
			add(origin)
		}
	}
	if canonicalProviderSource(source) != sourceCloudFront {
		if remote := d.remoteProviderMirrors(ctx); remote != nil {
			for _, origin := range remote[source] {
				add(origin)
			}
		}
	} else {
		// 黄果旧版不吃远程镜像池（线路由官网脚本发现），但它的封面域改写
		// 规则仍要随镜像池刷新，否则只开旧版时封面域名换不了。
		go d.refreshDomainRewrites(context.Background())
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
