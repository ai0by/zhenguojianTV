package core

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func syntheticNativeCover(t *testing.T) ([]byte, []byte) {
	t.Helper()
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, image.NewNRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	plain := buffer.Bytes()
	block, err := aes.NewCipher([]byte("f5d965df75336270"))
	if err != nil {
		t.Fatal(err)
	}
	padded := pkcs7Pad(append([]byte(nil), plain...), block.BlockSize())
	encrypted := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, []byte("97b60394abc2fbe1")).CryptBlocks(encrypted, padded)
	return plain, encrypted
}

func TestNativeCoverDecryptsAndPersistsAcrossRestart(t *testing.T) {
	// 远程镜像缓存是包级全局的：别的用例拉过 GitHub 上的旧配置（首条还是上一代
	// 域名）会污染这里的 providerBaseURL，导致 Referer 断言单跑过、全量挂。
	resetProviderMirrorCaches()
	t.Cleanup(resetProviderMirrorCaches)
	plain, encrypted := syntheticNativeCover(t)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		// 海报 Referer 跟着黄果AI 当前基址走；基址兜底已是线路池第一条（官方域名
		// 在国内被污染）。实测封面 CDN 不校验 Referer，换基址不影响取图。
		if r.URL.RawQuery != "signature=%2F%2b%3D&auth_key=fixture" || r.Header.Get("Referer") != huangguoAIBaseMirrors[0]+"/" || r.Header.Get("User-Agent") == "" {
			t.Error("cover request changed its signed URL or lost source headers")
		}
		w.Write(encrypted)
	}))
	defer upstream.Close()
	directory := t.TempDir()
	engine, err := newNativeEngine(directory)
	if err != nil {
		t.Fatal(err)
	}
	drama := nativeDrama{ID: "huangguoai:1", Source: sourceHuangguoAI, Cover: upstream.URL + "/poster.jpg?signature=%2F%2b%3D&auth_key=fixture"}
	var workers sync.WaitGroup
	for range 12 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			path, err := engine.covers.load(context.Background(), drama, false, false)
			if err != nil {
				t.Error(err)
				return
			}
			data, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(data, plain) {
				t.Error("cover was not decrypted to a local image", err)
			}
		}()
	}
	workers.Wait()
	if calls.Load() != 1 {
		t.Fatal("concurrent cover requests were not coalesced", calls.Load())
	}
	restarted, err := newNativeEngine(directory)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.covers.load(context.Background(), drama, false, false); err != nil || calls.Load() != 1 {
		t.Fatal("restart did not reuse the disk image", err, calls.Load())
	}
	if _, err := restarted.covers.load(context.Background(), drama, true, false); err != nil || calls.Load() != 2 {
		t.Fatal("explicit cover retry did not refetch", err, calls.Load())
	}
}

func TestNativeCoverFormatsFailuresAndOfflineFallback(t *testing.T) {
	plain, encrypted := syntheticNativeCover(t)
	xor := append([]byte(nil), plain...)
	key := []byte("2019ysapp7527")
	for index := 0; index < min(100, len(xor)); index++ {
		xor[index] ^= key[index%len(key)]
	}
	for name, data := range map[string][]byte{"plain": plain, "aes": encrypted, "header": xor} {
		t.Run(name, func(t *testing.T) {
			if !bytes.Equal(nativeDecodeCover(data), plain) {
				t.Fatal("image was decoded incorrectly")
			}
		})
	}
	if nativeIsCoverImage(nativeDecodeCover([]byte("<html>verification required</html>"))) {
		t.Fatal("HTML was accepted as a cover")
	}
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			w.Write([]byte("<html>verification required</html>"))
		case 2:
			w.Write(plain)
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer upstream.Close()
	directory := t.TempDir()
	engine, err := newNativeEngine(directory)
	if err != nil {
		t.Fatal(err)
	}
	drama := nativeDrama{ID: "huangguoai:2", Source: sourceHuangguoAI, Cover: upstream.URL + "/cover"}
	if _, err := engine.covers.load(context.Background(), drama, false, false); err == nil || len(engine.covers.entries) != 0 {
		t.Fatal("invalid cover was cached")
	}
	// 失败负缓存期内非 force 快速失败，手动重试 force 绕过。
	path, err := engine.covers.load(context.Background(), drama, true, false)
	if err != nil {
		t.Fatal("cover failure could not be retried", err)
	}
	old := time.Now().Add(-nativeCoverTTL - time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	restarted, err := newNativeEngine(directory)
	if err != nil {
		t.Fatal(err)
	}
	// 过期后应至少发起一次刷新请求（前 2 次是建缓存阶段），失败（503）时回退旧图。
	// 单地址 http 夹具的第二条 https 候选连不上服务器、不进 handler，故只计 3 次。
	if cached, err := restarted.covers.load(context.Background(), drama, false, false); err != nil || cached != path || calls.Load() < 3 {
		t.Fatal("expired image was not retained during a network failure", err, cached, calls.Load())
	}
	if _, err := restarted.covers.load(context.Background(), drama, true, false); err == nil {
		t.Fatal("forced retry hid an upstream failure behind stale data")
	}
}

func TestNativeCoverRedirectAndBoundedDiskCache(t *testing.T) {
	resetProviderMirrorCaches()
	t.Cleanup(resetProviderMirrorCaches)
	plain, _ := syntheticNativeCover(t)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		// Referer 跟着黄果AI 当前基址走（见 nativeCoverReferer）；基址兜底已是
		// 线路池第一条。这里只守住「重定向后 Referer 不丢」这个语义。
		if r.Header.Get("Referer") != huangguoAIBaseMirrors[0]+"/" {
			t.Error("redirect lost the source referer")
		}
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/cover?signature=%2F%2b%3D", http.StatusFound)
			return
		}
		if r.URL.Path == "/cover" && r.URL.RawQuery != "signature=%2F%2b%3D" {
			t.Error("redirect changed the signed query")
		}
		w.Write(plain)
	}))
	defer upstream.Close()
	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	engine.covers.limit = int64(len(plain) * 2)
	for _, path := range []string{"/redirect", "/second", "/third"} {
		_, err := engine.covers.load(context.Background(), nativeDrama{Source: sourceHuangguoAI, Cover: upstream.URL + path}, false, false)
		if err != nil {
			t.Fatal(err)
		}
	}
	files, err := os.ReadDir(engine.covers.sourceDirectory(sourceHuangguoAI))
	if err != nil || len(files) != 2 || engine.covers.sizes[sourceHuangguoAI] > engine.covers.limit || calls.Load() != 4 {
		t.Fatal("disk cache did not enforce its limit", err, len(files), engine.covers.size, calls.Load())
	}
}

func TestNativeCoverCachePerSourceLRUAndClear(t *testing.T) {
	plain, _ := syntheticNativeCover(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(plain) }))
	defer upstream.Close()
	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	engine.covers.limit = int64(len(plain) * 2)
	paths := map[string]string{}
	for _, item := range []struct{ source, path string }{
		{sourceChangzhang, "/cz1"}, {sourceChangzhang, "/cz2"}, {sourceHongguo, "/hg1"},
		{sourceChangzhang, "/cz3"},
	} {
		path, err := engine.covers.load(context.Background(), nativeDrama{Source: item.source, Cover: upstream.URL + item.path}, false, false)
		if err != nil {
			t.Fatal(err)
		}
		paths[item.path] = path
	}
	if _, err := os.Stat(paths["/hg1"]); err != nil {
		t.Fatal("changzhang eviction touched hongguo cover", err)
	}
	if engine.covers.counts[sourceChangzhang] != 2 || engine.covers.counts[sourceHongguo] != 1 {
		t.Fatalf("per-source counts = %v", engine.covers.counts)
	}
	summary := engine.clearSourceLocalData(sourceChangzhang)
	if summary.CoverFiles != 2 || summary.CoverBytes != int64(len(plain)*2) {
		t.Fatalf("cover clear summary = %+v", summary)
	}
	if _, err := os.Stat(engine.covers.sourceDirectory(sourceChangzhang)); !os.IsNotExist(err) {
		t.Fatal("changzhang cover directory survived clear", err)
	}
	if _, err := os.Stat(paths["/hg1"]); err != nil {
		t.Fatal("clear touched hongguo cover", err)
	}
}

func TestNativeCatalogCacheFreshnessPagingAndRefresh(t *testing.T) {
	var calls atomic.Int32
	// 首页（category 为空）会并发抓 nativeAICategories 里的每一个分类，
	// 所以 fixture 必须放行全部四个路径；只放行 ai-duanju 会让另外三个 404
	// 把整页拖成失败。各分类返回同一批 id，顺带覆盖跨分类去重。
	allowed := map[string]bool{}
	for _, entry := range nativeAICategories {
		allowed["/api/videos/category/"+entry.ID] = true
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if !allowed[r.URL.Path] {
			t.Error("test must only request synthetic catalog metadata", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		count := 24
		if page > 1 {
			count = 1
		}
		var rows []map[string]any
		for index := range count {
			rows = append(rows, map[string]any{"id": strconv.Itoa(page*100 + index), "title": fmt.Sprintf("合成剧集%d", page*100+index), "cover": "https://example.test/synthetic-cover"})
		}
		json.NewEncoder(w).Encode(map[string]any{"data": rows})
	}))
	defer upstream.Close()
	directory := t.TempDir()
	open := func() *nativeEngine {
		engine, err := newNativeEngine(directory)
		if err != nil {
			t.Fatal(err)
		}
		engine.downloader.cfg.HuangguoAIURL = upstream.URL
		engine.downloader.limiter = newRequestLimiter(3, 0)
		return engine
	}
	engine := open()
	// 一次"首页拉取"= 每个分类各一次上游请求。
	perFetch := int32(len(nativeAICategories))
	first, err := engine.nativeCatalog(context.Background(), nativeInput{Source: sourceHuangguoAI, Page: 1})
	if err != nil || len(first.Items) != 24 || !first.Fresh || !first.HasMore {
		t.Fatal("first catalog request failed", err, first)
	}
	if _, err := engine.nativeCatalog(context.Background(), nativeInput{Source: sourceHuangguoAI, Page: 1}); err != nil || calls.Load() != perFetch {
		t.Fatal("fresh catalog caused another request", err, calls.Load())
	}
	if _, err := engine.nativeCatalog(context.Background(), nativeInput{Source: sourceHuangguoAI, Page: 2}); err != nil {
		t.Fatal(err)
	}
	engine = open()
	cached := engine.nativeCached(sourceHuangguoAI)
	if len(cached.Items) != 25 || cached.Page != 2 || cached.HasMore || !cached.Fresh {
		t.Fatal("cached pagination state did not survive a restart", cached)
	}
	if _, err := engine.nativeCatalog(context.Background(), nativeInput{Source: sourceHuangguoAI, Page: 1}); err != nil || calls.Load() != perFetch*2 {
		t.Fatal("restart bypassed fresh disk cache", err, calls.Load())
	}
	if _, err := engine.nativeCatalog(context.Background(), nativeInput{Source: sourceHuangguoAI, Page: 1, Force: true}); err != nil || calls.Load() != perFetch*3 {
		t.Fatal("manual refresh reused old data", err, calls.Load())
	}
	state := engine.catalogStates[sourceHuangguoAI]
	state.UpdatedAt = time.Now().Add(-nativeCatalogTTL - time.Second)
	engine.catalogStates[sourceHuangguoAI] = state
	if engine.nativeCached(sourceHuangguoAI).Fresh {
		t.Fatal("expired catalog is marked fresh")
	}
	// 缓存先行后台刷：过期缓存立即返回，后台刷新随后更新。
	expired, err := engine.nativeCatalog(context.Background(), nativeInput{Source: sourceHuangguoAI, Page: 1})
	if err != nil || len(expired.Items) == 0 || expired.Fresh {
		t.Fatal("expired catalog should return cache first", err, expired)
	}
	deadline := time.Now().Add(10 * time.Second)
	for calls.Load() != perFetch*4 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if calls.Load() != perFetch*4 {
		t.Fatal("expired catalog was not background-refreshed", calls.Load())
	}
}

func TestNativeCatalogCacheMigratesAndKeepsHongguoCursorItems(t *testing.T) {
	directory := t.TempDir()
	old := nativeDrama{ID: "hongguo:101", Title: "原有合成记录"}
	legacy, _ := json.Marshal(map[string][]nativeDrama{sourceHongguo: {old}})
	if err := os.WriteFile(filepath.Join(directory, "catalogs.json"), legacy, 0600); err != nil {
		t.Fatal(err)
	}
	engine, err := newNativeEngine(directory)
	if err != nil {
		t.Fatal(err)
	}
	if cached := engine.nativeCached(sourceHongguo); len(cached.Items) != 1 || cached.Fresh {
		t.Fatal("legacy data was lost or marked as freshly fetched", cached)
	}
	engine.catalogStates[sourceHongguo] = nativeCatalogState{Page: 4, HasMore: true}
	result := nativeCatalogResult{Items: []nativeDrama{{ID: "hongguo:102", Title: "新的合成记录"}}, Page: 1, HasMore: true}
	engine.saveCatalogCache(sourceHongguo, &result)
	if result.Page != 4 || len(result.Items) != 1 || result.Total != 2 || result.Items[0].ID != "hongguo:102" || len(engine.nativeCached(sourceHongguo).Items) != 2 {
		t.Fatal("refresh lost catalog items preceding the saved feed cursor", result)
	}
	restarted, err := newNativeEngine(directory)
	if err != nil || !restarted.nativeCached(sourceHongguo).Fresh {
		t.Fatal("upgraded cache could not be reopened", err)
	}
}

func TestNativeCoverRepairOnlyForAddressFailures(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{errNativeCoverInvalid, true},
		{errNativeCoverAddressInvalid, true},
		{nativeCoverHTTPError{status: http.StatusForbidden}, true},
		{nativeCoverHTTPError{status: http.StatusNotFound}, true},
		{nativeCoverHTTPError{status: http.StatusGone}, true},
		{nativeCoverHTTPError{status: http.StatusTooManyRequests}, false},
		{nativeCoverHTTPError{status: http.StatusServiceUnavailable}, false},
		{context.DeadlineExceeded, false},
		{errors.New("connection reset"), false},
	} {
		if got := nativeCoverNeedsRepair(tc.err); got != tc.want {
			t.Fatalf("nativeCoverNeedsRepair(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
	for _, tc := range []struct {
		status  int
		repairs int
	}{
		{http.StatusServiceUnavailable, 0},
		{http.StatusNotFound, 1},
	} {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
		}))
		engine, err := newNativeEngine(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		drama := nativeDrama{ID: "invalid", Source: sourceHuangguoAI, Cover: upstream.URL + "/cover"}
		if _, err := engine.covers.load(context.Background(), drama, false, false); err == nil {
			t.Fatal("cover load unexpectedly succeeded")
		}
		if len(engine.covers.repairs) != tc.repairs {
			t.Fatalf("status %d created %d repairs, want %d", tc.status, len(engine.covers.repairs), tc.repairs)
		}
		upstream.Close()
	}
}

func TestNativeCoverCancelReleasesFetch(t *testing.T) {
	entered := make(chan struct{}, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		<-r.Context().Done()
	}))
	defer upstream.Close()
	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := engine.covers.load(ctx, nativeDrama{ID: "huangguoai:cancel", Source: sourceHuangguoAI, Cover: upstream.URL + "/cover"}, false, false)
		done <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("cover download did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("cancelled cover load returned", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled cover load did not return")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		engine.covers.mu.Lock()
		pending := len(engine.covers.pending)
		engine.covers.mu.Unlock()
		if pending == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("cancelled cover fetch stayed pending")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(engine.covers.slots) != 0 {
		t.Fatal("cancelled cover fetch kept its slot")
	}
}
