package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	huangjuBaseURL    = "https://huangju.net"
	huangjuAPIBaseURL = "https://api.huangju.net"
	huangjuUserAgent  = "Mozilla/5.0 (Linux; Android 11; Pixel 5) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/90.0.4430.91 Mobile Safari/537.36"

	// 0.9.1：黄剧接口与视频都在 CloudFront 后面。无代理时 api.huangju.net /
	// video.huangju.net 的 TLS 握手会被按 SNI 直接重置，但对应的 CloudFront
	// 分发域名（CNAME 目标）可以直连；连接分发域名、把真实域名放进 Host 头
	// 就能在无代理环境下正常访问（2026-12-18 实测 categories/guest/dramas/
	// play/m3u8/分片全部 200）。
	huangjuAPICloudFrontHost   = "d29xyfpap7lij5.cloudfront.net"
	huangjuMediaCloudFrontHost = "dommdqn0ugttz.cloudfront.net"
)

// huangjuHostForCloudFront 把 CloudFront 分发域名还原成黄剧真实域名（Host 头用）。
func huangjuHostForCloudFront(host string) string {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case huangjuAPICloudFrontHost:
		return "api.huangju.net"
	case huangjuMediaCloudFrontHost:
		return "video.huangju.net"
	}
	return ""
}

// applyHuangjuHostOverride 给发往 CloudFront 分发域的请求补上黄剧真实 Host 头。
// SNI 仍用分发域名，所以 TLS 不会被重置，路由与签名校验看到的又是真实域名。
func applyHuangjuHostOverride(request *http.Request) {
	if request == nil || request.URL == nil {
		return
	}
	if host := huangjuHostForCloudFront(request.URL.Hostname()); host != "" {
		request.Host = host
	}
}

var errHuangjuGuestExpired = errors.New("黄剧访客授权已失效，请重试")

type huangjuGuestCall struct {
	done  chan struct{}
	token string
	err   error
}

type huangjuAPIClient struct {
	downloader *Downloader
	base       string
	site       string
	mu         sync.Mutex
	deviceID   string
	token      string
	pending    *huangjuGuestCall
}

type huangjuAPIResponse struct {
	value   any
	headers http.Header
}

func (d *Downloader) huangjuClient() *huangjuAPIClient {
	d.huangjuOnce.Do(func() {
		d.huangju = &huangjuAPIClient{
			downloader: d,
			base:       strings.TrimRight(firstNonEmpty(d.cfg.HuangjuAPIURL, huangjuAPIBaseURL), "/"),
			site:       d.providerBaseURL(sourceHuangju),
		}
	})
	return d.huangju
}

func (client *huangjuAPIClient) guestToken(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	client.mu.Lock()
	if client.token != "" {
		token := client.token
		client.mu.Unlock()
		return token, nil
	}
	if pending := client.pending; pending != nil {
		client.mu.Unlock()
		select {
		case <-pending.done:
			return pending.token, pending.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if client.deviceID == "" {
		var identifier [16]byte
		if _, err := rand.Read(identifier[:]); err != nil {
			client.mu.Unlock()
			return "", errors.New("无法初始化黄剧访客会话")
		}
		identifier[6] = identifier[6]&0x0f | 0x40
		identifier[8] = identifier[8]&0x3f | 0x80
		client.deviceID = fmt.Sprintf("%x-%x-%x-%x-%x", identifier[:4], identifier[4:6], identifier[6:8], identifier[8:10], identifier[10:])
	}
	deviceID := client.deviceID
	pending := &huangjuGuestCall{done: make(chan struct{})}
	client.pending = pending
	client.mu.Unlock()

	body, _ := json.Marshal(map[string]string{"deviceId": deviceID})
	response, err := client.request(ctx, http.MethodPost, "/auth/guest", nil, body, "", false, 64<<10)
	token := ""
	if err == nil {
		row, _ := response.value.(map[string]any)
		token, _ = row["token"].(string)
		if token == "" {
			data, _ := row["data"].(map[string]any)
			token, _ = data["token"].(string)
		}
		if token == "" || len(token) > 8192 || strings.IndexFunc(token, func(r rune) bool { return r <= 32 || r >= 127 }) >= 0 {
			token = ""
			err = errors.New("黄剧未返回有效的访客授权")
		}
	}
	client.mu.Lock()
	if err == nil {
		client.token = token
	}
	pending.token, pending.err = token, err
	client.pending = nil
	close(pending.done)
	client.mu.Unlock()
	return token, err
}

func (client *huangjuAPIClient) get(ctx context.Context, route string, query url.Values, limit int64) (huangjuAPIResponse, error) {
	for attempt := 0; attempt < 2; attempt++ {
		token, err := client.guestToken(ctx)
		if err != nil {
			return huangjuAPIResponse{}, err
		}
		response, err := client.request(ctx, http.MethodGet, route, query, nil, token, attempt == 0, limit)
		if attempt == 0 && errors.Is(err, errHuangjuGuestExpired) {
			client.mu.Lock()
			if client.token == token {
				client.token = ""
			}
			client.mu.Unlock()
			continue
		}
		return response, err
	}
	return huangjuAPIResponse{}, errHuangjuGuestExpired
}

func (client *huangjuAPIClient) request(ctx context.Context, method, route string, query url.Values, body []byte, token string, retryAuth bool, limit int64) (huangjuAPIResponse, error) {
	builtins := []string{client.base, huangjuAPIBaseURL}
	// 默认接口域名 api.huangju.net 无代理直连会被 RST，把 CloudFront 分发域
	// 排在前面（Host 头仍写 api.huangju.net）；显式配置的接口地址保持优先。
	if strings.Contains(strings.ToLower(client.base), "huangju.net") {
		builtins = append([]string{"https://" + huangjuAPICloudFrontHost}, builtins...)
	} else {
		builtins = append(builtins, "https://"+huangjuAPICloudFrontHost)
	}
	bases := client.downloader.providerBaseCandidates(ctx, "huangju-api", builtins)
	if len(bases) == 0 {
		bases = []string{client.base}
	}
	var lastErr error
	for _, base := range bases {
		response, err := client.requestBase(ctx, base, method, route, query, body, token, retryAuth, limit)
		if err == nil {
			client.base = base
			client.downloader.rememberProviderHost("huangju-api", base)
			return response, nil
		}
		if errors.Is(err, errHuangjuGuestExpired) {
			return huangjuAPIResponse{}, err
		}
		lastErr = err
	}
	// 直连轮询全失败：黑洞源且开关开启时逐个套代理池重试原接口地址。
	if proxyFallbackAllowed(sourceHuangju) && ctx.Err() == nil {
		for _, template := range client.downloader.orderedProxyPool(ctx) {
			for _, base := range bases {
				address := strings.TrimRight(base, "/") + route
				if len(query) > 0 {
					address += "?" + query.Encode()
				}
				response, err := client.requestAddress(ctx,
					expandProxyTemplate(template, address),
					method, body, token, retryAuth, limit, false)
				if err == nil {
					client.downloader.rememberPreferredProxyTemplate(template)
					return response, nil
				}
				if errors.Is(err, errHuangjuGuestExpired) {
					return huangjuAPIResponse{}, err
				}
				lastErr = err
			}
			if ctx.Err() != nil {
				break
			}
		}
	}
	return huangjuAPIResponse{}, lastErr
}

func (client *huangjuAPIClient) requestBase(ctx context.Context, baseAddress, method, route string, query url.Values, body []byte, token string, retryAuth bool, limit int64) (huangjuAPIResponse, error) {
	base, err := url.Parse(baseAddress)
	if err != nil || !isProviderHTTPMediaURL(baseAddress) || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return huangjuAPIResponse{}, errors.New("黄剧接口地址无效")
	}
	address := strings.TrimRight(baseAddress, "/") + route
	if len(query) > 0 {
		address += "?" + query.Encode()
	}
	return client.requestAddress(ctx, address, method, body, token, retryAuth, limit, true)
}

// requestAddress 对完整地址发一次请求；hostOverride 只给直连线路
// （CloudFront 分发域要写 api.huangju.net 的 Host），代理阶段不写。
func (client *huangjuAPIClient) requestAddress(ctx context.Context, address, method string, body []byte, token string, retryAuth bool, limit int64, hostOverride bool) (huangjuAPIResponse, error) {
	timeout := 15 * time.Second
	if background, _ := ctx.Value(backgroundCatalogKey{}).(bool); background {
		timeout = 8 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(body))
	if err != nil {
		return huangjuAPIResponse{}, errors.New("无法创建黄剧请求")
	}
	request.Header.Set("User-Agent", huangjuUserAgent)
	request.Header.Set("Accept", "application/json, text/plain, */*")
	request.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	request.Header.Set("Referer", client.site+"/")
	request.Header.Set("Origin", client.site)
	if len(body) > 0 {
		request.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	if hostOverride {
		applyHuangjuHostOverride(request)
	}
	d := client.downloader
	if d.limiter != nil {
		release, err := d.limiter.acquire(ctx, request)
		if err != nil {
			return huangjuAPIResponse{}, err
		}
		defer release()
	}
	transport := *d.client
	transport.Jar = nil
	previousRedirect := transport.CheckRedirect
	transport.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= 5 || hostOverride && providerMediaOrigin(next.URL) != providerMediaOrigin(request.URL) {
			return errors.New("黄剧接口重定向地址异常")
		}
		if hostOverride {
			applyHuangjuHostOverride(next)
		}
		if previousRedirect != nil {
			return previousRedirect(next, via)
		}
		return nil
	}
	response, err := transport.Do(request)
	if err != nil && ctx.Err() == nil {
		// 与目录请求一致：代理连不上时强制直连重试一次（用户开 VPN 也要能用）。
		if d.proxyRouter != nil {
			if proxy, proxyErr := d.proxyRouter.proxy(request); proxyErr == nil && proxy != nil {
				response, err = transport.Do(request.Clone(context.WithValue(ctx, forceDirectKey{}, true)))
			}
		}
	}
	if err != nil {
		return huangjuAPIResponse{}, fmt.Errorf("黄剧连接失败：%w", publicError(err))
	}
	defer response.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(response.Body, limit+1))
	blocked := catalogResponseBlockReason(response, data) != ""
	authFailed := response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden
	if retryAuth && token != "" && authFailed && readErr == nil && int64(len(data)) <= limit && !blocked && json.Valid(data) {
		return huangjuAPIResponse{}, errHuangjuGuestExpired
	}
	if d.limiter != nil {
		d.limiter.observe(request, response)
	}
	observeSourceResponse(ctx, response)
	if response.StatusCode < 200 || response.StatusCode >= 300 || blocked {
		return huangjuAPIResponse{}, d.catalogResponseError(request, response, data)
	}
	if readErr != nil || int64(len(data)) > limit {
		return huangjuAPIResponse{}, errors.New("黄剧返回的数据过大或读取失败")
	}
	var decoded any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if decoder.Decode(&decoded) != nil {
		return huangjuAPIResponse{}, errors.New("黄剧返回的数据格式无效")
	}
	if decoder.Decode(new(any)) != io.EOF {
		return huangjuAPIResponse{}, errors.New("黄剧返回的数据格式无效")
	}
	return huangjuAPIResponse{value: decoded, headers: response.Header.Clone()}, nil
}

func huangjuPayload(value any) any {
	if row, ok := value.(map[string]any); ok && row["data"] != nil && row["id"] == nil && row["items"] == nil && row["url"] == nil {
		return row["data"]
	}
	return value
}
