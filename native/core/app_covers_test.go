package core

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCoverStickyHostAndNegativeCache(t *testing.T) {
	resetProviderMirrorCaches()
	t.Cleanup(resetProviderMirrorCaches)
	jpeg := "\xff\xd8\xff\xe0synthetic"
	var hosts []string
	downloader := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		hosts = append(hosts, request.URL.Host)
		if request.URL.Host == "2604.senlin2026.com" {
			return sourceFixtureResponse(request, http.StatusNotFound, "not found"), nil
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{},
			Body: io.NopCloser(strings.NewReader(jpeg)), ContentLength: int64(len(jpeg)), Request: request}, nil
	})
	cache := newNativeCoverCache(t.TempDir(), downloader)
	for _, id := range []string{"senlin:201", "senlin:202"} {
		if _, err := cache.loadAddress(context.Background(), nativeDrama{
			ID: id, Source: sourceSenlin,
			Cover: "https://1028.slp261028.top/upload/vod/" + id + ".jpg",
		}, false, false); err != nil {
			t.Fatalf("封面加载失败: %v", err)
		}
	}
	if len(hosts) != 3 || hosts[2] != "2605.senlin2026.com" {
		t.Fatalf("粘性域名未直达成功域名: %v", hosts)
	}

	var calls atomic.Int32
	downloader = sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		calls.Add(1)
		return sourceFixtureResponse(request, http.StatusNotFound, "not found"), nil
	})
	cache = newNativeCoverCache(t.TempDir(), downloader)
	drama := nativeDrama{ID: "hongguo:301", Source: sourceHongguo, Cover: "https://img.test/a.jpg"}
	if _, err := cache.loadAddress(context.Background(), drama, false, false); err == nil {
		t.Fatal("首次封面应失败")
	}
	if _, err := cache.loadAddress(context.Background(), drama, false, false); err == nil {
		t.Fatal("负缓存期内封面应快速失败")
	}
	if calls.Load() != 1 {
		t.Fatalf("负缓存未生效，请求次数=%d", calls.Load())
	}
	if _, err := cache.loadAddress(context.Background(), drama, true, false); err == nil || calls.Load() != 2 {
		t.Fatalf("force 应绕过负缓存: calls=%d err=%v", calls.Load(), err)
	}
}

func TestCoverDomainRewriteUsesRemoteTableWithBuiltinFallback(t *testing.T) {
	resetProviderMirrorCaches()
	t.Cleanup(resetProviderMirrorCaches)
	var hosts []string
	downloader := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		hosts = append(hosts, request.URL.Hostname())
		return sourceFixtureResponse(request, http.StatusNotFound, "not found"), nil
	})
	cache := newNativeCoverCache(t.TempDir(), downloader)
	_, _ = cache.loadAddress(context.Background(), nativeDrama{
		ID: "huangguoai:123", Source: sourceHuangguoAI,
		Cover: "https://pic.tuafjz.cn/upload_01/x.jpg?auth_key=1",
	}, false, false)
	if len(hosts) == 0 || hosts[0] != "pic.efzstic.cn" {
		t.Fatalf("旧封面域未按内置兜底规则改写: %v", hosts)
	}
}

func TestCoverChainBudgetAndCancelExcept(t *testing.T) {
	oldBudget, oldAttempt := nativeCoverChainBudget, nativeCoverChainAttempt
	nativeCoverChainBudget, nativeCoverChainAttempt = 300*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() { nativeCoverChainBudget, nativeCoverChainAttempt = oldBudget, oldAttempt })
	downloader := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		<-request.Context().Done()
		return nil, request.Context().Err()
	})
	cache := newNativeCoverCache(t.TempDir(), downloader)
	started := time.Now()
	_, err := cache.loadAddress(context.Background(), nativeDrama{
		ID: "taohua:401", Source: sourceTaohua,
		Cover: "https://thjpg24.cyou/upload/vod/x.png",
	}, false, false)
	if err == nil || time.Since(started) > 2*time.Second {
		t.Fatalf("回退链未受总预算约束: elapsed=%v err=%v", time.Since(started), err)
	}

	started = time.Now()
	done := make(chan error, 1)
	go func() {
		_, err := cache.loadAddress(context.Background(), nativeDrama{
			ID: "taohua:402", Source: sourceTaohua,
			Cover: "https://thjpg24.cyou/upload/vod/y.png",
		}, false, false)
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cache.cancelExcept([]string{sourceSenlin})
	select {
	case err := <-done:
		if err == nil || time.Since(started) > 2*time.Second {
			t.Fatalf("cancelExcept 未取消旧源在途封面: elapsed=%v err=%v", time.Since(started), err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelExcept 后封面请求未结束")
	}
	if errors.Is(err, context.Canceled) {
		t.Fatal("预算测试不应以取消结束")
	}
}

func TestCoverPreferredOriginPersistCircuitAndCap(t *testing.T) {
	dir := t.TempDir()
	downloader := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		return sourceFixtureResponse(request, http.StatusNotFound, "x"), nil
	})
	cache := newNativeCoverCache(dir, downloader)
	cache.noteCoverOrigin(sourceTaohua, "http://thjpg25.cyou/a.jpg", true)
	ordered := cache.orderedCoverAddresses(sourceTaohua, "https://thjpg24.cyou/upload/vod/x.png")
	if len(ordered) != len(taohuaCoverFallbackHosts)*2 ||
		ordered[0] != "http://thjpg25.cyou/upload/vod/x.png" {
		t.Fatalf("preferred origin 未排首或候选链被截断: %v", ordered)
	}
	reloaded := newNativeCoverCache(dir, downloader)
	if got := reloaded.preferred[sourceTaohua].Origin; got != "http://thjpg25.cyou" {
		t.Fatalf("preferred 未持久化: %q", got)
	}
	for i := 0; i < 3; i++ {
		reloaded.noteCoverOrigin(sourceTaohua, "http://thjpg25.cyou/a.jpg", false)
	}
	ordered = reloaded.orderedCoverAddresses(sourceTaohua, "https://thjpg24.cyou/upload/vod/x.png")
	if len(ordered) != len(taohuaCoverFallbackHosts)*2 ||
		ordered[1] != "http://thjpg25.cyou/upload/vod/x.png" {
		t.Fatalf("熔断后 preferred 应只降一位且保留完整候选链: %v", ordered)
	}
	// 404/410/无效图片是单张封面的问题，不能熔断整个 origin；超时/5xx 才计入。
	if nativeCoverOriginFailure(nativeCoverHTTPError{status: http.StatusNotFound}) ||
		nativeCoverOriginFailure(errNativeCoverInvalid) ||
		!nativeCoverOriginFailure(nativeCoverHTTPError{status: http.StatusServiceUnavailable}) ||
		!nativeCoverOriginFailure(context.DeadlineExceeded) {
		t.Fatal("origin 熔断失败判定错误")
	}
}

func TestCoverSingleCandidateAltSchemeAnd403Referer(t *testing.T) {
	jpeg := "\xff\xd8\xff\xe0synthetic"
	var seen []string
	downloader := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		seen = append(seen, request.URL.Scheme+" "+request.Header.Get("Referer"))
		if request.URL.Scheme == "https" {
			return sourceFixtureResponse(request, http.StatusForbidden, "x"), nil
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{},
			Body: io.NopCloser(strings.NewReader(jpeg)), ContentLength: int64(len(jpeg)), Request: request}, nil
	})
	cache := newNativeCoverCache(t.TempDir(), downloader)
	if _, err := cache.loadAddress(context.Background(), nativeDrama{
		ID: "hongguo:999", Source: sourceHongguo, Cover: "https://img.test/a.jpg",
	}, false, false); err != nil {
		t.Fatalf("单候选双协议/Referer 兜底失败: %v seen=%v", err, seen)
	}
	if len(seen) < 2 {
		t.Fatalf("未重试: %v", seen)
	}
}

func TestCoverCacheKeyDomainIndependentAllSources(t *testing.T) {
	// 全源域名无关：换封面域名/协议同路径同键，源不同键不同。
	a := coverCacheKeyAddress(sourceHuangguoAI, "https://pic.tuafjz.cn/upload_01/x.jpg?auth_key=1")
	b := coverCacheKeyAddress(sourceHuangguoAI, "http://pic.efzstic.cn/upload_01/x.jpg?auth_key=1")
	if a != b {
		t.Fatalf("换域名应同键: %q vs %q", a, b)
	}
	if a == coverCacheKeyAddress(sourceSenlin, "https://2604.senlin2026.com/upload_01/x.jpg?auth_key=1") {
		t.Fatal("不同源不应同键")
	}
	// 相对路径/无效 URL 原样回退。
	if got := coverCacheKeyAddress(sourceSenlin, "/upload/vod/x.jpg"); got != "/upload/vod/x.jpg" {
		t.Fatalf("相对路径应原样入键: %q", got)
	}
	if got := coverCacheKeyAddress(sourceSenlin, "://bad url"); got != "://bad url" {
		t.Fatalf("无效 URL 应原样入键: %q", got)
	}
}

func TestCoverProxyInterleaveOrder(t *testing.T) {
	templates := []string{"https://p1.example/?url={url}", "https://p2.example/?url={url}", "https://p3.example/?url={url}"}
	addresses := []string{"https://a.example/x.jpg", "https://b.example/x.jpg", "https://c.example/x.jpg", "https://d.example/x.jpg"}
	attempts := nativeCoverAttempts(addresses, "https://ref.example/", templates, addresses[0])
	var labels []string
	for _, attempt := range attempts {
		labels = append(labels, nativeCoverAttemptLabel(attempt))
		if attempt.referer != "https://ref.example/" {
			t.Fatalf("代理尝试 referer 应为原 referer: %+v", attempt)
		}
	}
	want := []string{"a.example", "b.example", "代理 p1.example", "c.example", "代理 p2.example", "d.example", "代理 p3.example"}
	if strings.Join(labels, ",") != strings.Join(want, ",") {
		t.Fatalf("穿插顺序错误: %v want %v", labels, want)
	}
	// 单域名源：直连,代理1,代理2,…,alt-scheme 链尾。
	attempts = nativeCoverAttempts(addresses[:1], "", templates, addresses[0])
	labels = labels[:0]
	for _, attempt := range attempts {
		labels = append(labels, nativeCoverAttemptLabel(attempt))
	}
	want = []string{"a.example", "代理 p1.example", "代理 p2.example", "代理 p3.example", "a.example"}
	if strings.Join(labels, ",") != strings.Join(want, ",") {
		t.Fatalf("单域名穿插顺序错误: %v want %v", labels, want)
	}
	// 无代理模板保持旧链：直连 + alt-scheme。
	attempts = nativeCoverAttempts(addresses[:1], "", nil, addresses[0])
	if len(attempts) != 2 || attempts[1].address != "http://a.example/x.jpg" {
		t.Fatalf("无代理单候选链错误: %+v", attempts)
	}
}

func TestCoverProxyFallbackInterleavedAndFailureDetails(t *testing.T) {
	jpeg := "\xff\xd8\xff\xe0synthetic"
	withProxyPoolForTest(t, []string{
		"https://p1.example/?url={url}",
		"https://p2.example/?url={url}",
	}, true)
	var hosts []string
	downloader := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		hosts = append(hosts, request.URL.Host)
		if request.URL.Host == "p1.example" {
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{},
				Body: io.NopCloser(strings.NewReader(jpeg)), ContentLength: int64(len(jpeg)), Request: request}, nil
		}
		return sourceFixtureResponse(request, http.StatusNotFound, "not found"), nil
	})
	cache := newNativeCoverCache(t.TempDir(), downloader)
	// 森林两直连域名全 404 后穿插代理1 成功。
	if _, err := cache.loadAddress(context.Background(), nativeDrama{
		ID: "senlin:601", Source: sourceSenlin,
		Cover: "https://1028.slp261028.top/upload/vod/a.jpg",
	}, false, false); err != nil {
		t.Fatalf("代理穿插应救回封面: %v hosts=%v", err, hosts)
	}
	want := []string{"2604.senlin2026.com", "2605.senlin2026.com", "p1.example"}
	if strings.Join(hosts, ",") != strings.Join(want, ",") {
		t.Fatalf("尝试顺序错误: %v want %v", hosts, want)
	}

	// 全部失败：错误含每次尝试 host+简述，且类型判断不被破坏（404 仍触发 repair）。
	hosts = nil
	downloader = sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		hosts = append(hosts, request.URL.Host)
		return sourceFixtureResponse(request, http.StatusNotFound, "not found"), nil
	})
	cache = newNativeCoverCache(t.TempDir(), downloader)
	_, err := cache.loadAddress(context.Background(), nativeDrama{
		ID: "senlin:602", Source: sourceSenlin,
		Cover: "https://1028.slp261028.top/upload/vod/b.jpg",
	}, true, false)
	if err == nil {
		t.Fatal("全失败应报错")
	}
	for _, part := range []string{"2604.senlin2026.com: HTTP 404", "代理 p1.example: HTTP 404", "代理 p2.example: HTTP 404"} {
		if !strings.Contains(err.Error(), part) {
			t.Fatalf("失败原因缺 %q: %v", part, err)
		}
	}
	if !nativeCoverNeedsRepair(err) {
		t.Fatalf("链错误应保留 repair 判定: %v", err)
	}

	// 普通源不穿插代理。
	hosts = nil
	cache = newNativeCoverCache(t.TempDir(), downloader)
	_, _ = cache.loadAddress(context.Background(), nativeDrama{
		ID: "hongguo:603", Source: sourceHongguo, Cover: "https://img.test/a.jpg",
	}, false, false)
	for _, host := range hosts {
		if strings.HasPrefix(host, "p1.") || strings.HasPrefix(host, "p2.") {
			t.Fatalf("普通源不应走代理: %v", hosts)
		}
	}
}

func TestNativeCoverBudgetManualVsAuto(t *testing.T) {
	multi := []string{"https://a.example/x.jpg", "https://b.example/x.jpg"}
	single := []string{"https://a.example/x.jpg"}
	proxies := []string{"https://p1.example/?url={url}"}
	if got := nativeCoverBudget(multi, nil, false); got != 30*time.Second {
		t.Fatalf("自动多候选预算应为 30s: %v", got)
	}
	if got := nativeCoverBudget(multi, proxies, false); got != 30*time.Second {
		t.Fatalf("自动代理穿插预算应为 30s: %v", got)
	}
	if got := nativeCoverBudget(single, nil, false); got != 20*time.Second {
		t.Fatalf("自动单候选无代理预算应为 20s: %v", got)
	}
	if got := nativeCoverBudget(multi, proxies, true); got != 60*time.Second {
		t.Fatalf("手动预算应为 60s: %v", got)
	}
	if got := nativeCoverBudget(single, nil, true); got != 60*time.Second {
		t.Fatalf("手动单候选预算应为 60s: %v", got)
	}
}
