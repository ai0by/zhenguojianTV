package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const legacyFrontendURL = "https://d2pypzndaqisk.cloudfront.net"

// 2026-12-31 实测：黄果旧版整站换成新站「黄果短剧2」，新前端 main-*.js
// 公布的 API 线路数组换成下面三条（三条 /api/app/ping/check 均回 code 200）。
// 旧线路 hgghts.rlkfus.cn / 4a6xf.com / d18ka9rqpfd3lo.cloudfront.net 的
// ping 还通（旧协议），但新站接口在它们上面 404，不再放进候选浪费探测。
var apiFallbackHosts = []string{
	"https://d31pgsjbfnn8fq.cloudfront.net",
	"https://d3g495gr5mf1dy.cloudfront.net",
	"https://adjasdhk.rlkfus.cn",
}

func (d *Downloader) apiEndpoint(ctx context.Context) (string, error) {
	d.apiMu.Lock()
	defer d.apiMu.Unlock()
	if d.apiBase != "" {
		return d.apiBase, nil
	}
	configured := strings.TrimRight(firstNonEmpty(d.cfg.APIBase, defaultAPIBase), "/")
	parsed, err := url.Parse(configured)
	if err != nil || !isProviderHTTPMediaURL(configured) {
		return "", errors.New("API 地址无效")
	}
	if !strings.HasSuffix(strings.ToLower(parsed.Hostname()), ".cloudfront.net") {
		d.apiBase = configured
		return configured, nil
	}
	candidates := d.providerBaseCandidates(ctx, sourceCloudFront, append(append([]string{}, apiFallbackHosts...), configured))
	seen := map[string]bool{}
	var lastErr error
	for pass := 0; pass < 2; pass++ {
		if pass == 1 {
			candidates, err = d.discoverAPIHosts(ctx)
			if err != nil {
				lastErr = err
				break
			}
		}
		for _, candidate := range candidates {
			if seen[candidate] || time.Now().Before(d.apiFailures[candidate]) {
				continue
			}
			seen[candidate] = true
			if err := ctx.Err(); err != nil {
				return "", err
			}
			if err := d.probeAPIHost(ctx, candidate); err != nil {
				lastErr = err
				continue
			}
			d.apiBase = candidate
			return candidate, nil
		}
	}
	return "", fmt.Errorf("黄果原 API 的候选域名均不可用: %w", publicError(lastErr))
}

func (d *Downloader) resetAPIEndpoint(failed string) {
	d.apiMu.Lock()
	if d.apiFailures == nil {
		d.apiFailures = map[string]time.Time{}
	}
	d.apiFailures[failed] = time.Now().Add(time.Minute)
	if d.apiBase == failed {
		d.apiBase = ""
	}
	d.apiMu.Unlock()
}

func (d *Downloader) probeAPIHost(ctx context.Context, host string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, host+"/api/app/ping/check", nil)
	if err != nil {
		return err
	}
	request.Header.Set("User-Agent", userAgent)
	response, err := d.doCatalogRequestWithTimeout(request, 4*time.Second)
	if err != nil {
		return publicError(err)
	}
	defer response.Body.Close()
	var envelope struct {
		Code int `json:"code"`
	}
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 64*1024)).Decode(&envelope) != nil || envelope.Code != 200 {
		return fmt.Errorf("%s API 健康检查失败 (HTTP %d)", request.URL.Hostname(), response.StatusCode)
	}
	return nil
}

func (d *Downloader) discoverAPIHosts(ctx context.Context) ([]string, error) {
	body, err := d.fetchLegacyFrontendScript(ctx)
	if err != nil {
		return nil, err
	}
	if hosts := parseAPIHosts(body); len(hosts) > 0 {
		return hosts, nil
	}
	return nil, errors.New("官网前端未提供可识别的 API 地址，请稍后重试或更新应用")
}

func (d *Downloader) fetchLegacyFrontendScript(ctx context.Context) (string, error) {
	page, err := d.fetchProviderText(ctx, legacyFrontendURL+"/", legacyFrontendURL+"/")
	if err != nil {
		return "", err
	}
	scripts := regexp.MustCompile(`(?i)<script\b[^>]*\bsrc=["']([^"']+)["']`).FindAllStringSubmatch(page, -1)
	for _, script := range scripts {
		if !strings.Contains(script[1], "/main-") || !strings.HasSuffix(script[1], ".js") {
			continue
		}
		assetURL := resolveProviderURL(legacyFrontendURL+"/", script[1])
		asset, err := url.Parse(assetURL)
		if err != nil || asset.Hostname() != "d2pypzndaqisk.cloudfront.net" {
			continue
		}
		body, err := d.fetchProviderText(ctx, assetURL, legacyFrontendURL+"/")
		if err != nil {
			return "", err
		}
		return body, nil
	}
	return "", errors.New("黄果官网未提供可识别的接口脚本")
}

func parseAPIHosts(script string) []string {
	// 官网脚本里 API 线路以 JSON 数组字面量公布（含非 CloudFront 域名），
	// 顺序即官方优先级；找不到数组时再补抓散落的 CloudFront 域名兜底。
	var matches []string
	for _, group := range regexp.MustCompile(`\[\\?"https://[^"\\]+\\?"(?:,\\?"https://[^"\\]+\\?")+\]`).FindAllString(script, -1) {
		matches = append(matches, regexp.MustCompile(`https://[a-z0-9.-]+\.[a-z]{2,}`).FindAllString(group, -1)...)
	}
	if len(matches) == 0 {
		matches = regexp.MustCompile(`https://[a-z0-9]+\.cloudfront\.net`).FindAllString(script, -1)
	}
	seen := map[string]bool{}
	var hosts []string
	for _, host := range matches {
		if host != legacyFrontendURL && !seen[host] {
			seen[host] = true
			hosts = append(hosts, host)
			if len(hosts) == 8 {
				break
			}
		}
	}
	return hosts
}
