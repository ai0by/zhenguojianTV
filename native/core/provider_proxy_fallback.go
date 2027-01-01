package core

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

// 黑洞站源代理兜底：开关默认关；开启后仍先走普通地址轮询/竞速，
// 全部失败才逐个套代理池模板重试原接口地址。普通站源永远不走代理；
// 除播放外都可以走代理（接口 JSON、封面等），播放/m3u8 分片永不走。
// 封面尝试链的代理穿插在 app_covers.go（前两个直连域名失败后交替）。
//
// 代理池不写死在代码里：模板存放在远程加密配置
// config/source_mirrors.json 的 _proxy_pool 组，随镜像池一起热更新。

const proxyPoolGroupKey = "_proxy_pool"

var errProxyFallbackUnavailable = errors.New("代理兜底不可用")

// blackholeSourceIDs 与 lib/models.dart 的 SourceSite.blackholeIds 保持一致。
var blackholeSourceIDs = map[string]bool{
	"huangdou": true, "huangju": true, "51duanju": true, "yeguo": true,
	"jinguo": true, "2048ai": true, "91dj": true, "relang": true,
	"senlin": true, "zy155": true, "naixx": true, "heitao": true,
	"modu-r18": true, "taohua": true, "91md": true, "shayu": true,
	"huangguo-video": true, "huangguoai": true, "cloudfront": true, "xigua": true,
}

func isBlackholeSource(source string) bool {
	return blackholeSourceIDs[canonicalProviderSource(source)]
}

var blackholeProxyFallbackEnabled atomic.Bool

func setBlackholeProxyFallbackEnabled(enabled bool) {
	blackholeProxyFallbackEnabled.Store(enabled)
}

// proxyFallbackAllowed 是代理兜底的唯一判定：开关开 + 黑洞源。
func proxyFallbackAllowed(source string) bool {
	return blackholeProxyFallbackEnabled.Load() && isBlackholeSource(source)
}

// validProxyTemplate 校验任意前缀 + {url} 模板：
// https://proxy.example/?url={url}、.../v1/proxy?quest={url}、
// .../?{url}、.../out?href={url} 都收；占位符必须恰好一个且在末尾。
func validProxyTemplate(raw string) string {
	raw = strings.TrimSpace(raw)
	if !strings.HasSuffix(raw, "{url}") || strings.Count(raw, "{url}") != 1 {
		return ""
	}
	prefix := strings.TrimSuffix(raw, "{url}")
	parsed, err := url.Parse(prefix)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" ||
		parsed.User != nil || parsed.Fragment != "" || len(parsed.Host) > 253 {
		return ""
	}
	// 前缀里不能再带别的占位或空白，避免拼出不可控地址。
	if strings.ContainsAny(prefix, " \t\r\n{}") {
		return ""
	}
	return raw
}

func expandProxyTemplate(template, target string) string {
	return strings.ReplaceAll(template, "{url}", url.QueryEscape(target))
}

func cachedProxyPool() []string {
	providerMirrorCache.Lock()
	defer providerMirrorCache.Unlock()
	if !time.Now().Before(providerMirrorCache.expires) {
		return nil
	}
	return append([]string(nil), providerMirrorCache.proxies...)
}

// proxyPool 取代理池模板；缓存未命中时触发一次远程镜像拉取。
func (d *Downloader) proxyPool(ctx context.Context) []string {
	if pool := cachedProxyPool(); len(pool) > 0 {
		return pool
	}
	d.remoteProviderMirrors(ctx)
	return cachedProxyPool()
}

// isProxyPoolHost 按 host:port 精确比对，避免同 IP 不同端口误判。
func isProxyPoolHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	for _, template := range cachedProxyPool() {
		if parsed, err := url.Parse(template); err == nil &&
			(strings.EqualFold(parsed.Host, host) ||
				parsed.Port() == "" && strings.EqualFold(parsed.Hostname(), host)) {
			return true
		}
	}
	return false
}

// suppressProxyFallbackKey 标记"本轮是多线路轮询中的一条直连尝试"：
// 中央兜底不能在第一条线路失败时就抢先走代理，必须等轮询全失败后
// 由轮询方显式进入代理阶段。
type suppressProxyFallbackKey struct{}

func withoutProxyFallback(ctx context.Context) context.Context {
	return context.WithValue(ctx, suppressProxyFallbackKey{}, true)
}

func proxyFallbackSuppressed(ctx context.Context) bool {
	return ctx.Value(suppressProxyFallbackKey{}) != nil
}

// proxyFallbackResponse 逐个套代理池重试原请求，返回第一条 2xx 响应。
// 全部失败返回 nil，调用方保留直连的原始错误/响应。
func (d *Downloader) proxyFallbackResponse(original *http.Request, timeout time.Duration) *http.Response {
	if original == nil || original.URL == nil || d.client == nil {
		return nil
	}
	if original.Body != nil && original.GetBody == nil {
		return nil
	}
	source := providerSourceForURL(original.URL.String())
	if !proxyFallbackAllowed(source) || isProxyPoolHost(original.URL.Host) {
		return nil
	}
	return d.proxyFallbackResponseForSource(original, source, timeout)
}

// proxyFallbackResponseForSource 同上，但站源由调用方显式给出
// （魔都里番与魔都共用域名、按 URL 识别会落到普通源，必须显式传）。
func (d *Downloader) proxyFallbackResponseForSource(original *http.Request, source string, timeout time.Duration) *http.Response {
	if original == nil || original.URL == nil || d.client == nil ||
		!proxyFallbackAllowed(source) {
		return nil
	}
	if original.Body != nil && original.GetBody == nil {
		return nil
	}
	target := original.URL.String()
	for _, template := range d.proxyPool(original.Context()) {
		if original.Context().Err() != nil {
			return nil
		}
		address := expandProxyTemplate(template, target)
		parsed, err := url.Parse(address)
		if err != nil || parsed.Host == "" {
			continue
		}
		ctx := original.Context()
		cancel := func() {}
		if timeout > 0 {
			ctx, cancel = context.WithTimeout(ctx, timeout)
		}
		clone := original.Clone(ctx)
		clone.URL = parsed
		clone.Host = ""
		clone.RequestURI = ""
		if original.GetBody != nil {
			body, bodyErr := original.GetBody()
			if bodyErr != nil {
				cancel()
				continue
			}
			clone.Body = body
		}
		response, err := d.client.Do(clone)
		if err != nil {
			cancel()
			continue
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
			response.Body.Close()
			cancel()
			continue
		}
		response.Body = &limitedResponseBody{
			ReadCloser: response.Body,
			release:    cancel,
		}
		return response
	}
	return nil
}
