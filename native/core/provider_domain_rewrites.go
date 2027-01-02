package core

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// 域名覆盖表：每源每类（play/cover）一组域名数组，URL 的 host 被数组
// 覆盖、路径不变，按数组顺序逐个试、哪个通走哪个，原 host 不在数组里
// 时排最后兜底。没有 from：站方换新域名族就是往数组前面加一条。
// 数组条目可带协议（http://un.example.com 强制 http）或路径前缀
// （2611.example.com/202611 只对该前缀路径生效，鲨鱼按月分流）。
// 配置放远程 config/domain_rewrites.json（加密信封），改数组不用发版；
// 远程没拉到时用内置兜底数组。远程同源同类数组整体覆盖内置。
const domainRewriteConfigPath = "gh/ai0by/zhenguojianTV@main/config/domain_rewrites.json"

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

type domainOverrideHosts struct {
	Play  []string `json:"play,omitempty"`
	Cover []string `json:"cover,omitempty"`
}

type domainRewriteDocument struct {
	Version    int                            `json:"version"`
	Revision   int64                          `json:"revision"`
	TTLSeconds int                            `json:"ttlSeconds"`
	Sources    map[string]domainOverrideHosts `json:"sources,omitempty"`
	// 旧版 from→to 规则（version=1），CDN 滞后时兼容转换：hostTo 收进
	// 对应源/类的数组，pathPrefix/schemeTo 编进条目。
	Rules []struct {
		Source     string `json:"source"`
		HostFrom   string `json:"hostFrom"`
		HostTo     string `json:"hostTo"`
		Kind       string `json:"kind"`
		PathPrefix string `json:"pathPrefix,omitempty"`
		SchemeTo   string `json:"schemeTo,omitempty"`
	} `json:"rules,omitempty"`
}

// 内置兜底数组（与 config/domain_rewrites.json 保持一致）。
var builtinDomainOverrides = map[string]domainOverrideHosts{
	sourceTaohua: {
		Play:  []string{"tjm3u8.cc", "thm3u8.org", "thm3u8.co", "aim3u8.vip"},
		Cover: []string{"thjpg27.cyou", "jp98jpg5.bar"},
	},
	sourceShayu: {
		Play: []string{
			"2603.shayuv261209.com", "cdn2.shayuv261209.com",
			"2611.sysl2026.com/202611", "2610.sysl2026.com/202610",
		},
		Cover: []string{"http://un.shayu260522.top"},
	},
	sourceSenlin: {
		Cover: []string{"2604.senlin2026.com", "2605.senlin2026.com"},
	},
	sourceHeitao: {
		Play:  []string{"play.djqiepian.app"},
		Cover: []string{"play.djqiepian.app"},
	},
	source155: {
		Play: []string{"b.v155p261209.com"},
	},
	sourceNaixx: {
		Play:  []string{"bfkjnwevjvnxx.com"},
		Cover: []string{"guzwiayz.com"},
	},
	sourceHuangguoAI: {
		Cover: []string{"pic.efzstic.cn"},
	},
}

var domainRewriteCache struct {
	sync.Mutex
	expires time.Time
	sources map[string]domainOverrideHosts
}

type domainOverrideEntry struct {
	scheme string
	host   string
	prefix string
}

func parseDomainOverrideEntry(raw string) (domainOverrideEntry, bool) {
	text := strings.ToLower(strings.TrimSpace(raw))
	entry := domainOverrideEntry{}
	if strings.HasPrefix(text, "http://") || strings.HasPrefix(text, "https://") {
		parts := strings.SplitN(text, "://", 2)
		entry.scheme, text = parts[0], parts[1]
	}
	if index := strings.Index(text, "/"); index >= 0 {
		entry.prefix = text[index:]
		text = text[:index]
	}
	entry.host = text
	if entry.host == "" || len(entry.host) > 253 ||
		strings.ContainsAny(entry.host, ":?#@ ") || !strings.Contains(entry.host, ".") {
		return domainOverrideEntry{}, false
	}
	return entry, true
}

func sanitizeDomainOverrideHosts(hosts []string) []string {
	out := make([]string, 0, len(hosts))
	seen := map[string]bool{}
	for _, raw := range hosts {
		entry, ok := parseDomainOverrideEntry(raw)
		if !ok {
			continue
		}
		text := entry.host + entry.prefix
		if entry.scheme != "" {
			text = entry.scheme + "://" + text
		}
		if seen[text] {
			continue
		}
		seen[text] = true
		out = append(out, text)
		if len(out) >= 16 {
			break
		}
	}
	return out
}

func parseDomainRewriteDocument(body []byte) (map[string]domainOverrideHosts, time.Duration, int64) {
	plain, err := decryptRemoteEnvelope(body, domainRewriteSecret, "远程域名覆盖配置")
	if err != nil {
		return nil, 0, 0
	}
	var doc domainRewriteDocument
	if json.Unmarshal(plain, &doc) != nil || (doc.Version != 1 && doc.Version != 2) {
		return nil, 0, 0
	}
	ttl := time.Duration(doc.TTLSeconds) * time.Second
	if ttl < 10*time.Minute || ttl > 24*time.Hour {
		ttl = 6 * time.Hour
	}
	sources := map[string]domainOverrideHosts{}
	for source, hosts := range doc.Sources {
		canonical := canonicalProviderSource(strings.TrimSpace(source))
		if canonical == "" {
			continue
		}
		clean := domainOverrideHosts{
			Play:  sanitizeDomainOverrideHosts(hosts.Play),
			Cover: sanitizeDomainOverrideHosts(hosts.Cover),
		}
		if len(clean.Play) == 0 && len(clean.Cover) == 0 {
			continue
		}
		sources[canonical] = clean
	}
	for _, rule := range doc.Rules {
		canonical := canonicalProviderSource(strings.TrimSpace(rule.Source))
		kind := strings.ToLower(strings.TrimSpace(rule.Kind))
		if canonical == "" || (kind != domainRewritePlay && kind != domainRewriteCover) {
			continue
		}
		entry := strings.ToLower(strings.TrimSpace(rule.HostTo))
		if rule.SchemeTo != "" {
			entry = strings.ToLower(rule.SchemeTo) + "://" + entry
		}
		entry += rule.PathPrefix
		hosts := sources[canonical]
		if kind == domainRewritePlay {
			hosts.Play = sanitizeDomainOverrideHosts(append(hosts.Play, entry))
		} else {
			hosts.Cover = sanitizeDomainOverrideHosts(append(hosts.Cover, entry))
		}
		sources[canonical] = hosts
	}
	if len(sources) == 0 {
		return nil, 0, 0
	}
	return sources, ttl, doc.Revision
}

// currentDomainOverrides 返回生效数组：远程同源同类整体覆盖内置，
// 远程没配的源/类用内置兜底。
func currentDomainOverrides() map[string]domainOverrideHosts {
	domainRewriteCache.Lock()
	remote := domainRewriteCache.sources
	domainRewriteCache.Unlock()
	if len(remote) == 0 {
		return builtinDomainOverrides
	}
	merged := make(map[string]domainOverrideHosts, len(builtinDomainOverrides)+len(remote))
	for source, hosts := range builtinDomainOverrides {
		merged[source] = hosts
	}
	for source, hosts := range remote {
		current := merged[source]
		if len(hosts.Play) > 0 {
			current.Play = hosts.Play
		}
		if len(hosts.Cover) > 0 {
			current.Cover = hosts.Cover
		}
		merged[source] = current
	}
	return merged
}

// domainOverrideURLs 生成覆盖候选：数组域名按序套原路径（带路径前缀的
// 条目只对匹配路径生效并排在无前缀条目前），原地址不在候选里时排最后。
// 该源/类没配数组时只返回原地址。
func domainOverrideURLs(source, kind, raw string) []string {
	canonical := canonicalProviderSource(source)
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if canonical == "" || err != nil || parsed.Host == "" ||
		net.ParseIP(parsed.Hostname()) != nil {
		return []string{raw}
	}
	hosts := currentDomainOverrides()[canonical]
	entries := hosts.Play
	if kind == domainRewriteCover {
		entries = hosts.Cover
	}
	if len(entries) == 0 {
		return []string{raw}
	}
	var prefixed, plain []string
	seen := map[string]bool{}
	add := func(list *[]string, candidate string) {
		if !seen[candidate] {
			seen[candidate] = true
			*list = append(*list, candidate)
		}
	}
	for _, text := range entries {
		entry, ok := parseDomainOverrideEntry(text)
		if !ok {
			continue
		}
		candidate := *parsed
		candidate.Host = entry.host
		if entry.scheme != "" {
			candidate.Scheme = entry.scheme
		}
		if entry.prefix != "" {
			if strings.HasPrefix(parsed.Path, entry.prefix) {
				add(&prefixed, candidate.String())
			}
			continue
		}
		add(&plain, candidate.String())
	}
	urls := append(prefixed, plain...)
	if len(urls) == 0 {
		return []string{raw}
	}
	if !seen[raw] {
		urls = append(urls, raw)
	}
	return urls
}

// applyDomainRewrite 取覆盖数组第一个候选（目录行/封面入口归一化用）；
// 真正逐个试在播放拉取与封面尝试链里走 domainOverrideURLs 全表。
func applyDomainRewrite(source, kind, raw string) string {
	return domainOverrideURLs(source, kind, raw)[0]
}

func (d *Downloader) refreshDomainRewrites(ctx context.Context) {
	now := time.Now()
	domainRewriteCache.Lock()
	if now.Before(domainRewriteCache.expires) {
		domainRewriteCache.Unlock()
		return
	}
	domainRewriteCache.expires = now.Add(time.Hour)
	domainRewriteCache.Unlock()

	fetchCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	type outcome struct {
		sources  map[string]domainOverrideHosts
		ttl      time.Duration
		revision int64
	}
	outcomes := make(chan outcome, len(domainRewriteConfigURLs))
	for _, endpoint := range domainRewriteConfigURLs {
		go func(endpoint string) {
			sources, ttl, revision := d.fetchDomainRewriteDocument(fetchCtx, endpoint)
			outcomes <- outcome{sources: sources, ttl: ttl, revision: revision}
		}(endpoint)
	}
	var best map[string]domainOverrideHosts
	var bestTTL time.Duration
	bestRevision := int64(-1)
	for range domainRewriteConfigURLs {
		result := <-outcomes
		if len(result.sources) > 0 && result.revision > bestRevision {
			best, bestTTL, bestRevision = result.sources, result.ttl, result.revision
		}
	}
	domainRewriteCache.Lock()
	if len(best) > 0 {
		domainRewriteCache.sources = best
		domainRewriteCache.expires = now.Add(bestTTL)
	} else {
		domainRewriteCache.expires = now.Add(10 * time.Minute)
	}
	domainRewriteCache.Unlock()
}

func (d *Downloader) fetchDomainRewriteDocument(ctx context.Context, endpoint string) (map[string]domainOverrideHosts, time.Duration, int64) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, 0, 0
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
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
	domainRewriteCache.sources = nil
	domainRewriteCache.Unlock()
}
