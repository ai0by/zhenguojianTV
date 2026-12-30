package core

import (
	"context"
	"errors"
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
		"https://mirror.example/":                "https://mirror.example",
		"http://mirror.example":                  "http://mirror.example",
		"http://mirror.example/":                 "http://mirror.example",
		"http://u:p@mirror.example":              "",
		"http://mirror.example/path":             "",
		"http://mirror.example/?q=1":             "",
		"http://mirror.example/#fragment":        "",
		"http://proxy.example/?url={url}":        "",
		"https://u:p@mirror.example":             "",
		"https://mirror.example/path":            "",
		"https://mirror.example/?q=1":            "",
		"https://mirror.example/#fragment":       "",
		"https://proxy.example/?url={url}":       "https://proxy.example/?url={url}",
		"https://proxy.example/x?url={url}":      "https://proxy.example/x?url={url}",
		"https://proxy.example/?url=https://a.b": "",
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

func TestProviderRacePolicyDuanju51LongerTimeout(t *testing.T) {
	timeout, waves := providerRacePolicy(sourceDuanju51)
	if timeout != 15*time.Second || waves != 2 {
		t.Fatalf("51 竞速策略 = %v/%d 波，want 15s/2", timeout, waves)
	}
	timeout, waves = providerRacePolicy(sourceHuangguoAI)
	if timeout != 5*time.Second || waves != 3 {
		t.Fatalf("其他站源竞速策略被改动: %v/%d 波，want 5s/3", timeout, waves)
	}
}

func TestRaceProviderCandidatesAllNotFoundFastFail(t *testing.T) {
	d := newProxyRaceTestDownloader(t, &proxyRouter{mode: "direct"})
	var hits atomic.Int32
	// 用 fixture transport 模拟两条线路一致 404。
	d.client = &http.Client{Transport: sourceFixtureTransport(func(request *http.Request) (*http.Response, error) {
		hits.Add(1)
		return sourceFixtureResponse(request, http.StatusNotFound, ""), nil
	})}
	start := time.Now()
	_, err := d.raceProviderCandidates(context.Background(),
		"https://dq8n1stgzdrm7.cloudfront.net/video/2000/", "",
		[]string{"https://a.example/video/2000/", "https://b.example/video/2000/"})
	if !errors.Is(err, errProviderAllNotFound) {
		t.Fatalf("全线路 404 应返回 errProviderAllNotFound，实际 %v", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("全线路 404 应快速失败，实际耗时 %v", elapsed)
	}
}

func TestRaceProviderCandidatesSingleNotFoundFallsThrough(t *testing.T) {
	d := newProxyRaceTestDownloader(t, &proxyRouter{mode: "direct"})
	d.client = &http.Client{Transport: sourceFixtureTransport(func(request *http.Request) (*http.Response, error) {
		if request.URL.Host == "a.example" {
			return sourceFixtureResponse(request, http.StatusNotFound, ""), nil
		}
		return sourceFixtureResponse(request, http.StatusOK, "<html>ok</html>"), nil
	})}
	body, err := d.raceProviderCandidates(context.Background(),
		"https://dq8n1stgzdrm7.cloudfront.net/video/14194/", "",
		[]string{"https://a.example/video/14194/", "https://b.example/video/14194/"})
	if err != nil || !strings.Contains(body, "ok") {
		t.Fatalf("单线路 404 应换线路成功，body=%q err=%v", body, err)
	}
}

func TestProviderBaseCandidatesKeepsLiveAndProxyAheadOfStaleRemote(t *testing.T) {
	withProviderMirrorCacheForTest(t, map[string][]string{
		source91MD:  {"http://www.9191md.me", "http://91md.me", "http://www.bt4.cc"},
		sourceShayu: {"http://shayuapi.com", "http://www.shayuzy.com"},
	})
	d := &Downloader{providerHosts: map[string]string{}}
	for _, source := range []string{source91MD, sourceShayu} {
		profile, _ := maccmsAPIProfileFor(source)
		// 内置池前两条（实测活线 + 反代兜底）必须排在过期远程线路之前；
		// 具体域名从内置池动态取，远程换域名同步内置池时无需改用例。
		got := d.providerBaseCandidates(context.Background(), source, profile.builtins)
		want := profile.builtins[:min(2, len(profile.builtins))]
		if len(got) < len(want) || len(want) < 2 {
			t.Fatalf("%s 候选不足: %#v builtins=%#v", source, got, profile.builtins)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%s 候选第 %d 条 = %#v, want %#v", source, i, got, want)
			}
		}
	}
}

func TestParseProviderMirrorDocumentRevision(t *testing.T) {
	_, _, revision := parseProviderMirrorDocument([]byte(encryptProviderMirrorFixture(t, `{"revision":202612261738,"ttlSeconds":3600,"sources":{"91md":["http://www.9191md.me"]}}`)))
	if revision != 202612261738 {
		t.Fatalf("revision = %d", revision)
	}
}
