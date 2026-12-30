package core

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func withProxyPoolForTest(t *testing.T, pool []string, enabled bool) {
	t.Helper()
	resetProviderMirrorCaches()
	providerMirrorCache.Lock()
	providerMirrorCache.proxies = pool
	providerMirrorCache.sources = map[string][]string{}
	providerMirrorCache.expires = time.Now().Add(time.Hour)
	providerMirrorCache.Unlock()
	setBlackholeProxyFallbackEnabled(enabled)
	t.Cleanup(func() {
		setBlackholeProxyFallbackEnabled(false)
		resetProviderMirrorCaches()
	})
}

func TestValidProxyTemplateArbitraryPrefix(t *testing.T) {
	valid := []string{
		"https://proxy.example/?url={url}",
		"https://proxy.example/v1/proxy?quest={url}",
		"https://proxy.example/?link={url}",
		"https://proxy.example/?{url}",
		"https://proxy.example/out?href={url}",
		"https://proxy.example/raw?url={url}",
	}
	for _, raw := range valid {
		if got := validProxyTemplate(raw); got != raw {
			t.Fatalf("validProxyTemplate(%q) = %q", raw, got)
		}
		if got := validProviderMirrorOrigin(raw); got != raw {
			t.Fatalf("validProviderMirrorOrigin(%q) = %q", raw, got)
		}
	}
	invalid := []string{
		"http://proxy.example/?url={url}",
		"https://proxy.example/?url={url}&x=1",
		"https://proxy.example/{url}/{url}",
		"https://u:p@proxy.example/?url={url}",
		"https://proxy.example/?url=",
	}
	for _, raw := range invalid {
		if got := validProxyTemplate(raw); got != "" {
			t.Fatalf("validProxyTemplate(%q) = %q, want empty", raw, got)
		}
	}
}

func TestParseMirrorDocumentExtractsProxyPool(t *testing.T) {
	plain := `{"revision":7,"ttlSeconds":3600,"sources":{` +
		`"senlin":["https://direct.example"],` +
		`"_proxy_pool":["https://proxy.example/?quest={url}","https://bad.example/?x=1"]}}`
	sources, proxies, _, revision := parseProviderMirrorDocumentFull(
		[]byte(encryptProviderMirrorFixture(t, plain)))
	if revision != 7 || len(sources) != 1 || len(sources["senlin"]) != 1 {
		t.Fatalf("sources=%v revision=%d", sources, revision)
	}
	if _, ok := sources[proxyPoolGroupKey]; ok {
		t.Fatal("proxy pool leaked into sources")
	}
	if len(proxies) != 1 || proxies[0] != "https://proxy.example/?quest={url}" {
		t.Fatalf("proxies=%v", proxies)
	}
}

func TestProxyFallbackGateBlackholeOnlyAndSwitch(t *testing.T) {
	withProxyPoolForTest(t, []string{"https://proxy.example/?url={url}"}, false)
	if proxyFallbackAllowed(sourceSenlin) {
		t.Fatal("switch off must disable proxy fallback")
	}
	setBlackholeProxyFallbackEnabled(true)
	if !proxyFallbackAllowed(sourceSenlin) || !proxyFallbackAllowed(sourceModuR18) {
		t.Fatal("blackhole sources must allow proxy fallback when enabled")
	}
	if proxyFallbackAllowed(sourceModu) || proxyFallbackAllowed(sourceHongguo) {
		t.Fatal("normal sources must never use proxy fallback")
	}
}

func TestCentralProxyFallbackAfterDirectFailure(t *testing.T) {
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer direct.Close()
	var proxiedTarget string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxiedTarget = r.URL.Query().Get("quest")
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"ok":true}`)
	}))
	defer proxy.Close()

	// 代理模板校验只收 https，测试里直接注入缓存池绕过校验。
	withProxyPoolForTest(t, []string{proxy.URL + "/v1/proxy?quest={url}"}, true)
	rememberProviderOriginHost("127.0.0.1", sourceSenlin)

	d := &Downloader{
		client:        &http.Client{},
		limiter:       newRequestLimiter(3, 0),
		providerHosts: map[string]string{},
	}
	req, _ := http.NewRequestWithContext(context.Background(),
		http.MethodGet, direct.URL+"/api.php/provide/vod/?ac=list", nil)
	resp, err := d.doCatalogRequestWithTimeout(req, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), `"ok":true`) {
		t.Fatalf("body=%s", body)
	}
	if !strings.HasPrefix(proxiedTarget, direct.URL+"/api.php") {
		t.Fatalf("proxied target=%q", proxiedTarget)
	}

	// 开关关：直连 403 原样返回，不走代理。
	setBlackholeProxyFallbackEnabled(false)
	proxiedTarget = ""
	req, _ = http.NewRequestWithContext(context.Background(),
		http.MethodGet, direct.URL+"/api.php/provide/vod/?ac=list", nil)
	resp, err = d.doCatalogRequestWithTimeout(req, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || proxiedTarget != "" {
		t.Fatalf("status=%d proxied=%q", resp.StatusCode, proxiedTarget)
	}
}

func TestProviderBaseCandidatesExcludeProxyTemplates(t *testing.T) {
	withProxyPoolForTest(t, []string{"https://proxy.example/?url={url}"}, true)
	d := &Downloader{providerHosts: map[string]string{}}
	got := d.providerBaseCandidates(context.Background(), sourceSenlin,
		[]string{"https://direct.example", "https://pz.example/?url={url}"})
	if len(got) != 1 || got[0] != "https://direct.example" {
		t.Fatalf("candidates=%v", got)
	}
}
