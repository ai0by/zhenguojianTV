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
		}, false); err != nil {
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
	if _, err := cache.loadAddress(context.Background(), drama, false); err == nil {
		t.Fatal("首次封面应失败")
	}
	if _, err := cache.loadAddress(context.Background(), drama, false); err == nil {
		t.Fatal("负缓存期内封面应快速失败")
	}
	if calls.Load() != 1 {
		t.Fatalf("负缓存未生效，请求次数=%d", calls.Load())
	}
	if _, err := cache.loadAddress(context.Background(), drama, true); err == nil || calls.Load() != 2 {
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
	}, false)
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
	}, false)
	if err == nil || time.Since(started) > 2*time.Second {
		t.Fatalf("回退链未受总预算约束: elapsed=%v err=%v", time.Since(started), err)
	}

	started = time.Now()
	done := make(chan error, 1)
	go func() {
		_, err := cache.loadAddress(context.Background(), nativeDrama{
			ID: "taohua:402", Source: sourceTaohua,
			Cover: "https://thjpg24.cyou/upload/vod/y.png",
		}, false)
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
	}, false); err != nil {
		t.Fatalf("单候选双协议/Referer 兜底失败: %v seen=%v", err, seen)
	}
	if len(seen) < 2 {
		t.Fatalf("未重试: %v", seen)
	}
}
