package core

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"
)

type cdnRoute struct {
	address string
	expires time.Time
}

type cdnTransport struct {
	base       *http.Transport
	resolver   *dnsResolver
	mu         sync.Mutex
	transports map[string]*http.Transport
	preferred  map[string]cdnRoute
}

func newCDNTransport(base *http.Transport, resolver *dnsResolver) *cdnTransport {
	return &cdnTransport{base: base, resolver: resolver, transports: map[string]*http.Transport{}, preferred: map[string]cdnRoute{}}
}

func (transport *cdnTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.URL.Scheme != "https" || (request.Method != http.MethodGet && request.Method != http.MethodHead) {
		return transport.base.RoundTrip(request)
	}
	host := request.URL.Hostname()
	if racingCDNHost(host) {
		return transport.roundTripRacing(request)
	}
	if !protectedCDNHost(host) && request.Context().Value(nativeCoverNetworkKey{}) != true {
		return transport.base.RoundTrip(request)
	}
	var proxyURL *url.URL
	var err error
	if transport.base.Proxy != nil {
		proxyURL, err = transport.base.Proxy(request)
		if err != nil {
			return nil, err
		}
	}
	routeKey := request.URL.Host
	if proxyURL != nil {
		routeKey += "|" + proxyURL.String()
	}
	transport.mu.Lock()
	preferred := transport.preferred[routeKey]
	transport.mu.Unlock()
	tried := map[string]bool{}
	var response *http.Response
	if preferred.address != "" && time.Now().Before(preferred.expires) {
		tried[preferred.address] = true
		response, err = transport.roundTripAddress(request, proxyURL, routeKey, preferred.address)
		if err == nil {
			return response, nil
		}
	} else {
		response, err = transport.base.RoundTrip(request)
		if err == nil {
			return response, nil
		}
	}
	if request.Context().Err() != nil {
		return nil, request.Context().Err()
	}
	lastErr := err
	subnets := []string{dnsAlternateSubnet, ""}
	for _, subnet := range subnets {
		entry, lookupErr := transport.resolver.lookupEntry(request.Context(), request.URL.Hostname(), subnet)
		if lookupErr != nil {
			if request.Context().Err() != nil {
				return nil, request.Context().Err()
			}
			continue
		}
		for _, address := range entry.addresses {
			if tried[address] || len(tried) >= 4 {
				continue
			}
			tried[address] = true
			response, err = transport.roundTripAddress(request, proxyURL, routeKey, address)
			if err == nil {
				transport.mu.Lock()
				transport.preferred[routeKey] = cdnRoute{address: address, expires: entry.expires}
				transport.mu.Unlock()
				return response, nil
			}
			if request.Context().Err() != nil {
				return nil, request.Context().Err()
			}
			lastErr = err
		}
	}
	return nil, fmt.Errorf("资源 %s 连接失败（已尝试备用 DNS 地址）: %w", request.URL.Hostname(), publicError(lastErr))
}

func (transport *cdnTransport) roundTripAddress(request *http.Request, proxyURL *url.URL, routeKey, address string) (*http.Response, error) {
	return transport.roundTripAddressWithHandshake(request, proxyURL, routeKey, address, 0)
}

func (transport *cdnTransport) roundTripAddressWithHandshake(request *http.Request, proxyURL *url.URL, routeKey, address string, handshake time.Duration) (*http.Response, error) {
	pinned := transport.pinnedTransportWithHandshake(request.URL.Hostname(), proxyURL, routeKey, address, handshake)
	upstream := request.Clone(request.Context())
	upstream.Host = request.Host
	if upstream.Host == "" {
		upstream.Host = request.URL.Host
	}
	upstream.URL.Host = address
	if port := request.URL.Port(); port != "" {
		upstream.URL.Host = net.JoinHostPort(address, port)
	}
	response, err := pinned.RoundTrip(upstream)
	if response != nil {
		response.Request = request
	}
	return response, err
}

func (transport *cdnTransport) pinnedTransport(host string, proxyURL *url.URL, routeKey, address string) *http.Transport {
	return transport.pinnedTransportWithHandshake(host, proxyURL, routeKey, address, 0)
}

func (transport *cdnTransport) pinnedTransportWithHandshake(host string, proxyURL *url.URL, routeKey, address string, handshake time.Duration) *http.Transport {
	transport.mu.Lock()
	defer transport.mu.Unlock()
	key := routeKey + "|" + address
	if existing := transport.transports[key]; existing != nil {
		return existing
	}
	pinned := transport.base.Clone()
	if pinned.TLSClientConfig == nil {
		pinned.TLSClientConfig = &tls.Config{}
	}
	pinned.TLSClientConfig.ServerName = host
	if handshake > 0 && (pinned.TLSHandshakeTimeout <= 0 || handshake < pinned.TLSHandshakeTimeout) {
		pinned.TLSHandshakeTimeout = handshake
	}
	pinned.Proxy = http.ProxyURL(proxyURL)
	if proxyURL != nil && proxyURL.Scheme == "https" {
		plainProxy := *proxyURL
		plainProxy.Scheme = "http"
		if plainProxy.Port() == "" {
			plainProxy.Host = net.JoinHostPort(proxyURL.Hostname(), "443")
		}
		pinned.Proxy = http.ProxyURL(&plainProxy)
		pinned.DialContext = transport.tlsProxyDialer(proxyURL.Hostname())
	}
	if len(transport.transports) >= 32 {
		for expiredKey, expiredTransport := range transport.transports {
			expiredTransport.CloseIdleConnections()
			delete(transport.transports, expiredKey)
			break
		}
	}
	transport.transports[key] = pinned
	return pinned
}

func (transport *cdnTransport) tlsProxyDialer(host string) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		dial := transport.base.DialContext
		if dial == nil {
			dialer := &net.Dialer{Timeout: 10 * time.Second}
			dial = dialer.DialContext
		}
		connection, err := dial(ctx, network, address)
		if err != nil {
			return nil, err
		}
		config := &tls.Config{}
		if transport.base.TLSClientConfig != nil {
			config = transport.base.TLSClientConfig.Clone()
		}
		config.ServerName = host
		config.NextProtos = []string{"http/1.1"}
		secured := tls.Client(connection, config)
		if transport.base.TLSHandshakeTimeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, transport.base.TLSHandshakeTimeout)
			defer cancel()
		}
		if err := secured.HandshakeContext(ctx); err != nil {
			connection.Close()
			return nil, err
		}
		return secured, nil
	}
}

const (
	// racingCDNRouteTTL：探测成功的地址记住 10 分钟，期间所有请求直接打它
	// （Giri 的 DNS TTL 只有 1 秒，不能按 DNS TTL 过期，否则每次都要重探测）。
	racingCDNRouteTTL = 10 * time.Minute
	// racingCDNMaxAddresses：一次并发探测最多用几个地址。
	racingCDNMaxAddresses = 6
	// racingCDNHandshakeLimit：单地址 TLS 握手预算。坏 IP 会一直挂到超时，
	// 并发探测下好地址约 1 秒就返回，坏地址被取消或在这里超时。
	racingCDNHandshakeLimit = 5 * time.Second
)

type racingResult struct {
	address  string
	response *http.Response
	err      error
}

// roundTripRacing 处理 [cdnRacingDomains]：并发探测 DoH 返回的多个地址，
// 取最先成功的那个并记住；不走默认拨号（它会被坏 IP 拖到 TLS 握手超时）。
func (transport *cdnTransport) roundTripRacing(request *http.Request) (*http.Response, error) {
	var proxyURL *url.URL
	var err error
	if transport.base.Proxy != nil {
		proxyURL, err = transport.base.Proxy(request)
		if err != nil {
			return nil, err
		}
	}
	routeKey := request.URL.Host
	if proxyURL != nil {
		routeKey += "|" + proxyURL.String()
	}
	transport.mu.Lock()
	preferred := transport.preferred[routeKey]
	transport.mu.Unlock()
	if preferred.address != "" && time.Now().Before(preferred.expires) {
		response, tryErr := transport.roundTripAddress(request, proxyURL, routeKey, preferred.address)
		if tryErr == nil {
			return response, nil
		}
		transport.mu.Lock()
		if transport.preferred[routeKey].address == preferred.address {
			delete(transport.preferred, routeKey)
		}
		transport.mu.Unlock()
		if request.Context().Err() != nil {
			return nil, request.Context().Err()
		}
	}
	entry, lookupErr := transport.resolver.lookupEntry(request.Context(), request.URL.Hostname(), "")
	if lookupErr != nil || len(entry.addresses) == 0 {
		if request.Context().Err() != nil {
			return nil, request.Context().Err()
		}
		// DoH 不可用：退回默认拨号（与改造前行为一致）。
		return transport.base.RoundTrip(request)
	}
	addresses := entry.addresses
	if len(addresses) > racingCDNMaxAddresses {
		addresses = addresses[:racingCDNMaxAddresses]
	}
	results := make(chan racingResult, len(addresses))
	cancels := make(map[string]context.CancelFunc, len(addresses))
	for _, address := range addresses {
		address := address
		attemptCtx, cancel := context.WithCancel(request.Context())
		cancels[address] = cancel
		go func() {
			cloned := request.Clone(attemptCtx)
			response, attemptErr := transport.roundTripAddressWithHandshake(cloned, proxyURL, routeKey, address, racingCDNHandshakeLimit)
			if attemptErr != nil && response != nil && response.Body != nil {
				response.Body.Close()
				response = nil
			}
			if attemptErr != nil {
				cancel()
			}
			results <- racingResult{address: address, response: response, err: attemptErr}
		}()
	}
	var lastErr error
	for pending := len(addresses); pending > 0; pending-- {
		select {
		case <-request.Context().Done():
			for _, cancel := range cancels {
				cancel()
			}
			go drainRacingResults(results, pending)
			return nil, request.Context().Err()
		case result := <-results:
			if result.err != nil || result.response == nil {
				if result.err != nil {
					lastErr = result.err
				}
				cancels[result.address]()
				continue
			}
			for address, cancel := range cancels {
				if address != result.address {
					cancel()
				}
			}
			go drainRacingResults(results, pending-1)
			transport.mu.Lock()
			transport.preferred[routeKey] = cdnRoute{address: result.address, expires: time.Now().Add(racingCDNRouteTTL)}
			transport.mu.Unlock()
			if result.response.Body != nil {
				result.response.Body = &cancelOnCloseBody{ReadCloser: result.response.Body, cancel: cancels[result.address]}
			} else {
				cancels[result.address]()
			}
			result.response.Request = request
			return result.response, nil
		}
	}
	if lastErr == nil {
		lastErr = errors.New("没有可用地址")
	}
	return nil, fmt.Errorf("资源 %s 连接失败（已尝试备用 DNS 地址）: %w", request.URL.Hostname(), publicError(lastErr))
}

func drainRacingResults(results <-chan racingResult, pending int) {
	for index := 0; index < pending; index++ {
		result := <-results
		if result.response != nil && result.response.Body != nil {
			result.response.Body.Close()
		}
	}
}

// cancelOnCloseBody 在响应体关闭时释放探测时派生的请求上下文。
type cancelOnCloseBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (body *cancelOnCloseBody) Close() error {
	err := body.ReadCloser.Close()
	if body.cancel != nil {
		body.cancel()
		body.cancel = nil
	}
	return err
}

func (transport *cdnTransport) CloseIdleConnections() {
	transport.base.CloseIdleConnections()
	transport.resolver.client.CloseIdleConnections()
	transport.mu.Lock()
	defer transport.mu.Unlock()
	for key, pinned := range transport.transports {
		pinned.CloseIdleConnections()
		delete(transport.transports, key)
	}
	transport.preferred = map[string]cdnRoute{}
}
