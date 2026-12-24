package core

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// 0.9.4：邻居预热按目标带宽匀速读，并且每读到一块就把当前前缀实时登记进
// 会话 —— 用户提前切到这一集时 nativeServePrefix 能直接用上已下好的部分。
func TestReadPrefetchBodyPublishesPrefixProgressively(t *testing.T) {
	firstChunk := strings.Repeat("a", nativePacedChunkBytes)
	secondChunk := strings.Repeat("b", 1024)
	total := int64(len(firstChunk) + len(secondChunk))
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseHandler := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseHandler()
	wroteFirst := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "video/mp4")
		writer.Header().Set("Content-Length", strconv.FormatInt(total, 10))
		writer.Header().Set("ETag", `"etag-v1"`)
		_, _ = io.WriteString(writer, firstChunk)
		writer.(http.Flusher).Flush()
		close(wroteFirst)
		<-release
		_, _ = io.WriteString(writer, secondChunk)
	}))
	defer upstream.Close()

	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stream, err := newNativeStreamServer(engine.downloader, engine.mediaCache())
	if err != nil {
		t.Fatal(err)
	}
	defer stream.server.Close()

	address, token := stream.nativeOpen(providerMedia{URL: upstream.URL + "/ep.mp4"})
	defer stream.nativeRelease(token)
	session := stream.sessions[token]
	id := strings.TrimPrefix(address, stream.address+"/"+token+"/")
	asset := nativeStreamAsset{address: upstream.URL + "/ep.mp4", contentType: "video/mp4"}

	request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, upstream.URL+"/ep.mp4", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := stream.downloader.doMediaRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	<-wroteFirst

	// 用 1MB/s 让 256KB 一块约 0.25 秒，便于观察"读完一块就已登记"。
	pacer := &nativePrecachePacer{started: time.Now(), rate: 1 << 20}
	type result struct {
		data []byte
		ok   bool
	}
	done := make(chan result, 1)
	started := time.Now()
	go func() {
		body, ok := stream.readPrefetchBody(
			context.Background(), response.Body, id, session, asset,
			"video/mp4", `"etag-v1"`, "", total, total, true, pacer,
		)
		done <- result{data: body, ok: ok}
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		session.mu.Lock()
		partial := session.assets[id]
		session.mu.Unlock()
		if len(partial.data) == len(firstChunk) {
			if partial.total != total || partial.etag != `"etag-v1"` || partial.contentType != "video/mp4" {
				t.Fatalf("partial prefix lost metadata: %+v", partial)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("prefix was not published before the download finished (len=%d)", len(partial.data))
		}
		time.Sleep(10 * time.Millisecond)
	}
	releaseHandler()

	got := <-done
	if !got.ok || int64(len(got.data)) != total {
		t.Fatalf("prefetch body mismatch: ok=%v len=%d total=%d", got.ok, len(got.data), total)
	}
	if elapsed := time.Since(started); elapsed < 200*time.Millisecond {
		t.Fatalf("prefetch was not paced: %v", elapsed)
	}
	session.mu.Lock()
	final := session.assets[id]
	session.mu.Unlock()
	if int64(len(final.data)) != total || final.total != total {
		t.Fatalf("final asset mismatch: len=%d total=%d", len(final.data), final.total)
	}
}

// 0.9.4：整段 MP4 的预热走 206 分支时，要把 Content-Range 的总长记进会话，
// 这样播放器来拉时 nativeServePrefix 才能从断点续读。
func TestNativePrefetchRecordsTotalForWholeMedia(t *testing.T) {
	payload := strings.Repeat("z", 64<<10)
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "video/mp4")
		writer.Header().Set("ETag", `"whole-v1"`)
		writer.Header().Set("Content-Range", "bytes 0-"+strconv.Itoa(len(payload)-1)+"/"+strconv.Itoa(len(payload)))
		writer.WriteHeader(http.StatusPartialContent)
		_, _ = io.WriteString(writer, payload)
	}))
	defer upstream.Close()

	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stream, err := newNativeStreamServer(engine.downloader, engine.mediaCache())
	if err != nil {
		t.Fatal(err)
	}
	defer stream.server.Close()

	address, token := stream.nativeOpen(providerMedia{URL: upstream.URL + "/whole.mp4"})
	defer stream.nativeRelease(token)
	if prefetched := stream.nativePrefetch(context.Background(), token, address, 0); prefetched != int64(len(payload)) {
		t.Fatalf("prefetched = %d, want %d", prefetched, len(payload))
	}
	id := strings.TrimPrefix(address, stream.address+"/"+token+"/")
	session := stream.sessions[token]
	session.mu.Lock()
	asset := session.assets[id]
	session.mu.Unlock()
	if len(asset.data) != len(payload) || asset.total != int64(len(payload)) {
		t.Fatalf("prefetched asset mismatch: len=%d total=%d", len(asset.data), asset.total)
	}
}
