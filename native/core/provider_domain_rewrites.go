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

// 通用域名改写表：站方迁移播放/封面域名后，旧快照/收藏/缓存里的旧地址
// 按规则换到新域名（路径、查询不变）。规则放远程
// config/domain_rewrites.json，随镜像池一起拉取缓存，改规则不用发版；
// 远程没拉到时用内置兜底规则。远程规则与内置同键（source+kind+
// hostFrom+pathPrefix）时远程胜出，其余合并。
const domainRewriteConfigPath = "gh/ai0by/zhenguojianTV@main/config/domain_rewrites.json"

// domainRewriteSecret 派生远程域名改写表的解密密钥。
// 与 scripts/domain_rewrites_crypto.py 的 SECRET 必须一致：
// sha256(SECRET) 得到 AES-256 密钥，nonce 12 字节前置。密文信封格式与
// source_mirrors.json 相同（version=2），但只认 version=1 明文的旧版客户端
// 会退回内置规则，必须升级才能拿到最新改写表。
const domainRewriteSecret = "zhenguojianTV/domain-rewrites/v2"

var domainRewriteConfigURLs = []string{
	"https://fastly.jsdelivr.net/" + domainRewriteConfigPath,
	"https://cdn.jsdelivr.net/" + domainRewriteConfigPath,
	"https://gcore.jsdelivr.net/" + domainRewriteConfigPath,
	"https://gh-proxy.org/https://raw.githubusercontent.com/ai0by/zhenguojianTV/main/config/domain_rewrites.json",
}

const (
	domainRewritePlay  = "play"
	domainRewriteCover = "cover"
)

type domainRewriteRule struct {
	Source     string `json:"source"`
	HostFrom   string `json:"hostFrom"`
	HostTo     string `json:"hostTo"`
	Kind       string `json:"kind"`
	PathPrefix string `json:"pathPrefix,omitempty"`
	SchemeTo   string `json:"schemeTo,omitempty"`
}

type domainRewriteDocument struct {
	Version    int                 `json:"version"`
	Revision   int64               `json:"revision"`
	TTLSeconds int                 `json:"ttlSeconds"`
	Rules      []domainRewriteRule `json:"rules"`
}

// 内置兜底规则（与 config/domain_rewrites.json 保持一致）：
// 桃花播放 thm3u8.com→.org、.vip→.co（2026-12-26 主站公告）；
// 桃花分片域 aits1→aim3u8、thts4→thm3u8.co（2026-12-29 实测慢域换快域）；
// 鲨鱼 macrep 播放迁移（2026-12-26 公告 58 条，2609 按路径月份分流）
// 与封面旧域 sycdn→un（http）；森林封面死域→2604 别名；黑桃 vod→play；
// 155 播放 2612→b.v155p261209（实测更快，b.v155p.com 按 2026-12-09 公告迁移）；
// 奶香香播放 vostrely→bfkjnwevjvnxx（2026-12-29 公告），分片域 tsbfnxx→同域
// （443 直连实测比 :65 快）；桃花 AI 短剧封面 98jpg1.vip→jp98jpg5.bar
// （2026-12-29 实测同路径 200 / 108KB / 26~36MB/s，旧域 TLS 被重置）；
// 黄果AI 封面旧域 pic.tuafjz.cn 已 DNS 失效 → pic.efzstic.cn（2026-12-31 实测，
// 新站详情页/列表封面都是这个域）。黄果AI 封面、黄果旧版相对路径封面基址
// （legacyImageBaseURL）与 pic.zdmhyg.cn 都走本表：以后站方再换封面域，只改
// 远端 config/domain_rewrites.json（source+kind=cover），不用发版；内置规则是
// 拉不到远端时的本机保底。
var builtinDomainRewriteRules = []domainRewriteRule{
	{Source: sourceTaohua, HostFrom: "thm3u8.com", HostTo: "thm3u8.org", Kind: domainRewritePlay},
	{Source: sourceTaohua, HostFrom: "thm3u8.vip", HostTo: "thm3u8.co", Kind: domainRewritePlay},
	{Source: sourceTaohua, HostFrom: "aits1.vip", HostTo: "aim3u8.vip", Kind: domainRewritePlay},
	{Source: sourceTaohua, HostFrom: "thts4.top", HostTo: "thm3u8.co", Kind: domainRewritePlay},
	{Source: sourceTaohua, HostFrom: "98jpg1.vip", HostTo: "jp98jpg5.bar", Kind: domainRewriteCover},
	{Source: sourceShayu, HostFrom: "2603.sysl2026.com", HostTo: "2603.shayuv261209.com", Kind: domainRewritePlay},
	{Source: sourceShayu, HostFrom: "cdn2.shayubf3.com", HostTo: "cdn2.shayuv261209.com", Kind: domainRewritePlay},
	{Source: sourceShayu, HostFrom: "2609.sysl2026.com", HostTo: "2611.sysl2026.com", Kind: domainRewritePlay, PathPrefix: "/202611"},
	{Source: sourceShayu, HostFrom: "2609.sysl2026.com", HostTo: "2610.sysl2026.com", Kind: domainRewritePlay, PathPrefix: "/202610"},
	{Source: sourceShayu, HostFrom: "sycdn.kd-pic6669.com", HostTo: "un.shayu260522.top", Kind: domainRewriteCover, SchemeTo: "http"},
	{Source: sourceShayu, HostFrom: "un.shayu260522.top", HostTo: "un.shayu260522.top", Kind: domainRewriteCover, SchemeTo: "http"},
	{Source: sourceSenlin, HostFrom: "1028.slp261028.top", HostTo: "2604.senlin2026.com", Kind: domainRewriteCover},
	{Source: sourceSenlin, HostFrom: "1111.slp261111.top", HostTo: "2604.senlin2026.com", Kind: domainRewriteCover},
	{Source: sourceHeitao, HostFrom: "vod.djqiepian.app", HostTo: "play.djqiepian.app", Kind: domainRewritePlay},
	{Source: sourceHeitao, HostFrom: "vod.djqiepian.app", HostTo: "play.djqiepian.app", Kind: domainRewriteCover},
	{Source: source155, HostFrom: "2612.v155p.com", HostTo: "b.v155p261209.com", Kind: domainRewritePlay},
	{Source: source155, HostFrom: "b.v155p.com", HostTo: "b.v155p261209.com", Kind: domainRewritePlay},
	{Source: sourceNaixx, HostFrom: "vostrely.com", HostTo: "bfkjnwevjvnxx.com", Kind: domainRewritePlay},
	{Source: sourceNaixx, HostFrom: "tsbfnxx.com", HostTo: "bfkjnwevjvnxx.com", Kind: domainRewritePlay},
	{Source: sourceHuangguoAI, HostFrom: "pic.tuafjz.cn", HostTo: "pic.efzstic.cn", Kind: domainRewriteCover},
}

var domainRewriteCache struct {
	sync.Mutex
	expires time.Time
	rules   []domainRewriteRule
}

func validDomainRewriteHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" || len(host) > 253 || strings.ContainsAny(host, "/:?#@ ") {
		return false
	}
	return strings.Contains(host, ".")
}

func parseDomainRewriteDocument(body []byte) ([]domainRewriteRule, time.Duration, int64) {
	plain, err := decryptRemoteEnvelope(body, domainRewriteSecret, "远程域名改写配置")
	if err != nil {
		return nil, 0, 0
	}
	var doc domainRewriteDocument
	if json.Unmarshal(plain, &doc) != nil || doc.Version != 1 {
		return nil, 0, 0
	}
	ttl := time.Duration(doc.TTLSeconds) * time.Second
	if ttl < 10*time.Minute || ttl > 24*time.Hour {
		ttl = 6 * time.Hour
	}
	rules := make([]domainRewriteRule, 0, len(doc.Rules))
	for _, rule := range doc.Rules {
		rule.Source = canonicalProviderSource(strings.TrimSpace(rule.Source))
		rule.HostFrom = strings.ToLower(strings.TrimSpace(rule.HostFrom))
		rule.HostTo = strings.ToLower(strings.TrimSpace(rule.HostTo))
		rule.Kind = strings.ToLower(strings.TrimSpace(rule.Kind))
		if rule.Source == "" || !validDomainRewriteHost(rule.HostFrom) ||
			!validDomainRewriteHost(rule.HostTo) ||
			(rule.Kind != domainRewritePlay && rule.Kind != domainRewriteCover) ||
			(rule.SchemeTo != "" && rule.SchemeTo != "http" && rule.SchemeTo != "https") ||
			(rule.PathPrefix != "" && !strings.HasPrefix(rule.PathPrefix, "/")) {
			continue
		}
		rules = append(rules, rule)
		if len(rules) >= 256 {
			break
		}
	}
	if len(rules) == 0 {
		return nil, 0, 0
	}
	return rules, ttl, doc.Revision
}

// currentDomainRewriteRules 返回生效规则：内置兜底与远程合并，远程同键胜出。
func currentDomainRewriteRules() []domainRewriteRule {
	domainRewriteCache.Lock()
	remote := domainRewriteCache.rules
	domainRewriteCache.Unlock()
	if len(remote) == 0 {
		return builtinDomainRewriteRules
	}
	key := func(r domainRewriteRule) string {
		return r.Source + "|" + r.Kind + "|" + r.HostFrom + "|" + r.PathPrefix
	}
	merged := make(map[string]domainRewriteRule, len(builtinDomainRewriteRules)+len(remote))
	order := make([]string, 0, len(builtinDomainRewriteRules)+len(remote))
	for _, rule := range append(append([]domainRewriteRule{}, builtinDomainRewriteRules...), remote...) {
		k := key(rule)
		if _, exists := merged[k]; !exists {
			order = append(order, k)
		}
		merged[k] = rule
	}
	rules := make([]domainRewriteRule, 0, len(order))
	for _, k := range order {
		rules = append(rules, merged[k])
	}
	return rules
}

func matchDomainRewriteRule(rules []domainRewriteRule, source, kind, host, path string) *domainRewriteRule {
	var fallback *domainRewriteRule
	for i := range rules {
		rule := &rules[i]
		if rule.Source != source || rule.Kind != kind || rule.HostFrom != host {
			continue
		}
		if rule.PathPrefix == "" {
			fallback = rule
			continue
		}
		if strings.HasPrefix(path, rule.PathPrefix) {
			return rule
		}
	}
	return fallback
}

// applyDomainRewrite 按改写表换域名。kind 为 play/cover；
// pathPrefix 规则优先于无前缀规则。支持链式改写（旧域→过渡域→现役域），
// 最多 4 跳并防环：内置兜底把 pic.tuafjz.cn 换到 pic.efzstic.cn 后，远端还能
// 继续配 pic.efzstic.cn → 下一个域，旧快照里两代之前的地址也能一次到位。
func applyDomainRewrite(source, kind, raw string) string {
	canonical := canonicalProviderSource(source)
	if canonical == "" || strings.TrimSpace(raw) == "" {
		return raw
	}
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" {
		return raw
	}
	rules := currentDomainRewriteRules()
	changed := false
	visited := map[string]bool{}
	for hops := 0; hops < 4; hops++ {
		host := strings.ToLower(parsed.Hostname())
		if visited[host] {
			break
		}
		visited[host] = true
		rule := matchDomainRewriteRule(rules, canonical, kind, host, parsed.Path)
		if rule == nil {
			break
		}
		if rule.SchemeTo != "" {
			parsed.Scheme = rule.SchemeTo
			changed = true
		}
		if rule.HostTo != "" && rule.HostTo != host {
			if visited[rule.HostTo] {
				break
			}
			parsed.Host = rule.HostTo
			changed = true
		}
	}
	if !changed {
		return raw
	}
	return parsed.String()
}

// refreshDomainRewrites 随镜像池拉取远程改写表：多线并行、先比 revision。
// 缓存未过期直接返回；拉取失败保留旧规则/内置兜底，10 分钟后重试。
func (d *Downloader) refreshDomainRewrites(ctx context.Context) {
	now := time.Now()
	domainRewriteCache.Lock()
	if now.Before(domainRewriteCache.expires) {
		domainRewriteCache.Unlock()
		return
	}
	// 先占位防并发重复拉取，失败时改成 10 分钟重试。
	domainRewriteCache.expires = now.Add(time.Hour)
	domainRewriteCache.Unlock()

	fetchCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	type outcome struct {
		rules    []domainRewriteRule
		ttl      time.Duration
		revision int64
	}
	outcomes := make(chan outcome, len(domainRewriteConfigURLs))
	for _, endpoint := range domainRewriteConfigURLs {
		go func(endpoint string) {
			rules, ttl, revision := d.fetchDomainRewriteDocument(fetchCtx, endpoint)
			outcomes <- outcome{rules: rules, ttl: ttl, revision: revision}
		}(endpoint)
	}
	var best []domainRewriteRule
	var bestTTL time.Duration
	bestRevision := int64(-1)
	for range domainRewriteConfigURLs {
		result := <-outcomes
		if len(result.rules) > 0 && result.revision > bestRevision {
			best, bestTTL, bestRevision = result.rules, result.ttl, result.revision
		}
	}
	domainRewriteCache.Lock()
	if len(best) > 0 {
		domainRewriteCache.rules = best
		domainRewriteCache.expires = now.Add(bestTTL)
	} else {
		domainRewriteCache.expires = now.Add(10 * time.Minute)
	}
	domainRewriteCache.Unlock()
}

func (d *Downloader) fetchDomainRewriteDocument(ctx context.Context, endpoint string) ([]domainRewriteRule, time.Duration, int64) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, 0, 0
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	// 独立 client：不走目录请求闸门/站源代理，CDN 配置直连即可；
	// 也避免后台刷新污染站源请求计数与竞速。
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, 0
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, 0, 0
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, (64<<10)+1))
	if err != nil || len(body) > 64<<10 {
		return nil, 0, 0
	}
	return parseDomainRewriteDocument(body)
}

func resetDomainRewriteCache() {
	domainRewriteCache.Lock()
	domainRewriteCache.expires = time.Time{}
	domainRewriteCache.rules = nil
	domainRewriteCache.Unlock()
}
