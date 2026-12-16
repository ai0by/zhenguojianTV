package core

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func withProviderMirrorCacheForTest(t *testing.T, sources map[string][]string) {
	t.Helper()
	// 先清空再写入：镜像缓存是包级变量，上一个用例残留的域名会混进候选列表，
	// 造成单跑通过、全量失败。用例结束后同样恢复干净状态。
	resetProviderMirrorCaches()
	providerMirrorCache.Lock()
	providerMirrorCache.sources = sources
	providerMirrorCache.expires = time.Now().Add(time.Hour)
	providerMirrorCache.Unlock()
	t.Cleanup(resetProviderMirrorCaches)
}

func TestValidProviderMirrorOriginRejectsUnsafeAddresses(t *testing.T) {
	cases := map[string]string{
		"https://mirror.example/":          "https://mirror.example",
		"http://mirror.example":            "",
		"https://u:p@mirror.example":       "",
		"https://mirror.example/path":      "",
		"https://mirror.example/?q=1":      "",
		"https://mirror.example/#fragment": "",
	}
	for input, want := range cases {
		if got := validProviderMirrorOrigin(input); got != want {
			t.Fatalf("validProviderMirrorOrigin(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestProviderBaseCandidatesPrefersRememberedThenRemoteThenBuiltin(t *testing.T) {
	withProviderMirrorCacheForTest(t, map[string][]string{
		sourceHuangdou: {"https://remote-a.example", "https://remote-b.example"},
	})
	d := &Downloader{providerHosts: map[string]string{
		sourceHuangdou: "https://remembered.example",
	}}
	got := d.providerBaseCandidates(
		context.Background(),
		sourceHuangdou,
		[]string{"https://builtin.example", "https://remote-a.example/"},
	)
	want := []string{
		"https://remembered.example",
		"https://remote-a.example",
		"https://remote-b.example",
		"https://builtin.example",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("candidates = %#v, want %#v", got, want)
	}
}

func TestProviderURLCandidatesDynamicPreservesPathAndQuery(t *testing.T) {
	withProviderMirrorCacheForTest(t, map[string][]string{
		sourceHuangguoAI: {"https://mirror.example"},
	})
	d := &Downloader{providerHosts: map[string]string{}}
	got := d.providerURLCandidatesDynamic(
		context.Background(),
		"https://huangguoai.com/drama/123?episode=2",
	)
	if len(got) == 0 || got[0] != "https://mirror.example/drama/123?episode=2" {
		t.Fatalf("unexpected dynamic candidates: %#v", got)
	}
}

// 0.8.47：黄果两站「首页能看、点播放失败」的根因是竞速无条件 forceDirect，
// 绕过了系统代理/手动代理；国内网络下镜像直连被墙、走代理才通。
// 这里锁住两件事：proxyConfigured 的判定，以及竞速在配了代理时必须让
// 首选请求真的走代理。
func TestProxyRouterProxyConfigured(t *testing.T) {
	var nilRouter *proxyRouter
	if nilRouter.proxyConfigured() {
		t.Fatal("nil router 不应报告已配置代理")
	}
	direct := &proxyRouter{mode: "direct"}
	if direct.proxyConfigured() {
		t.Fatal("直连模式不应报告已配置代理")
	}
	manual := &proxyRouter{mode: "manual", manual: &url.URL{Scheme: "http", Host: "127.0.0.1:7897"}}
	if !manual.proxyConfigured() {
		t.Fatal("手动代理模式应报告已配置代理")
	}
	manualMissing := &proxyRouter{mode: "manual"}
	if manualMissing.proxyConfigured() {
		t.Fatal("手动代理地址为空时不应报告已配置代理")
	}
}

func newProxyRaceTestDownloader(t *testing.T, router *proxyRouter) *Downloader {
	t.Helper()
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = router.proxy
	return &Downloader{
		providerHosts: map[string]string{},
		proxyRouter:   router,
		limiter:       newRequestLimiter(4, 0),
		client:        &http.Client{Transport: transport, Timeout: 8 * time.Second},
	}
}

func TestRaceProviderCandidatesUsesProxyWhenConfigured(t *testing.T) {
	var proxyHits atomic.Int32
	proxyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html><body>ok-from-proxy</body></html>")
	}))
	defer proxyServer.Close()
	proxyURL, err := url.Parse(proxyServer.URL)
	if err != nil {
		t.Fatalf("解析测试代理地址失败: %v", err)
	}
	router := &proxyRouter{mode: "manual", manual: proxyURL}
	d := newProxyRaceTestDownloader(t, router)

	// 候选域名用保留 TLD `.invalid`：直连必然解析失败，只有走代理才能拿到内容。
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	body, err := d.raceProviderCandidates(
		ctx,
		"https://huangguoai.com/video/1/",
		"",
		[]string{"http://provider-race.invalid/video/1/"},
	)
	if err != nil {
		t.Fatalf("配置代理时竞速应走代理成功，却失败: %v", err)
	}
	if !strings.Contains(body, "ok-from-proxy") {
		t.Fatalf("响应内容异常: %q", body)
	}
	if proxyHits.Load() == 0 {
		t.Fatal("代理服务器没有收到任何请求：竞速仍在强制直连")
	}
}

func TestRaceProviderCandidatesStaysDirectWithoutProxy(t *testing.T) {
	var proxyHits atomic.Int32
	proxyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		_, _ = io.WriteString(w, "<html><body>ok-from-proxy</body></html>")
	}))
	defer proxyServer.Close()
	proxyURL, err := url.Parse(proxyServer.URL)
	if err != nil {
		t.Fatalf("解析测试代理地址失败: %v", err)
	}
	// 直连模式：即使 transport 挂了 router.proxy，也不该把请求送去代理。
	router := &proxyRouter{mode: "direct", manual: proxyURL}
	d := newProxyRaceTestDownloader(t, router)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := d.raceProviderCandidates(
		ctx,
		"https://huangguoai.com/video/1/",
		"",
		[]string{"http://provider-race.invalid/video/1/"},
	); err == nil {
		t.Fatal("直连模式下不可达候选不应成功")
	}
	if proxyHits.Load() != 0 {
		t.Fatalf("直连模式下代理收到了 %d 次请求", proxyHits.Load())
	}
}
