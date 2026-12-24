package core

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNativePlaybackCancellationRejectsDelayedCalls(t *testing.T) {
	engine := &nativeEngine{}
	first, finishFirst, err := engine.nativeBeginPlayback(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	second, finishSecond, err := engine.nativeBeginPlayback(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	defer finishSecond()
	if !errors.Is(first.Err(), context.Canceled) {
		t.Fatal("old request was not canceled")
	}
	finishFirst()
	if second.Err() != nil {
		t.Fatal("old cleanup canceled the current request")
	}
	engine.nativeCancelPlayback(3)
	if !errors.Is(second.Err(), context.Canceled) {
		t.Fatal("active request was not canceled")
	}
	if _, _, err := engine.nativeBeginPlayback(context.Background(), 2); !errors.Is(err, context.Canceled) {
		t.Fatal("late request started after cancellation")
	}
	current, finishCurrent, err := engine.nativeBeginPlayback(context.Background(), 4)
	if err != nil {
		t.Fatal(err)
	}
	defer finishCurrent()
	engine.nativeCancelPlayback(3)
	if current.Err() != nil {
		t.Fatal("stale cancellation stopped new playback")
	}
}

func TestNativeStreamLateResolutionPreservesCurrentSession(t *testing.T) {
	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stream, err := newNativeStreamServer(engine.downloader)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.server.Close()
	media := providerMedia{URL: "https://example.test/master.m3u8", Playlist: "#EXTM3U\n#EXT-X-ENDLIST\n"}
	current, currentToken := stream.nativeOpen(media)
	defer stream.nativeRelease(currentToken)
	_, lateToken := stream.nativeOpen(media)
	stream.nativeRelease(lateToken)
	response, err := http.Get(current)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("late resolution broke current playback: %d", response.StatusCode)
	}
}

func TestNativeHLSExtensionlessPlaylistsAndRedirectBase(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/root":
			http.Redirect(w, r, "/folder/master", http.StatusFound)
		case "/folder/master":
			w.Header().Set("Content-Type", "application/octet-stream")
			io.WriteString(w, "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=200000\nvariant?signature=test\n")
		case "/folder/variant":
			if r.URL.Query().Get("signature") != "test" {
				t.Error("signature lost")
			}
			io.WriteString(w, "#EXTM3U\n#EXT-X-TARGETDURATION:2\n#EXT-X-MAP:URI=\"init\"\n#EXTINF:2,\nsegment\n#EXT-X-ENDLIST\n")
		case "/folder/segment":
			io.WriteString(w, "synthetic media")
		default:
			t.Errorf("wrong redirect base: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stream, err := newNativeStreamServer(engine.downloader)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.server.Close()
	address, token := stream.nativeOpen(providerMedia{URL: upstream.URL + "/root"})
	defer stream.nativeRelease(token)
	read := func(address string) string {
		t.Helper()
		response, err := http.Get(address)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("read failed: %v, %d", err, response.StatusCode)
		}
		return string(body)
	}
	mediaLine := func(body string) string {
		t.Helper()
		for _, line := range strings.Split(body, "\n") {
			if strings.HasPrefix(line, "http://") {
				return line
			}
		}
		t.Fatal("missing media URL")
		return ""
	}
	child := mediaLine(read(address))
	if !strings.HasSuffix(child, ".m3u8") {
		t.Fatalf("playlist extension missing: %s", child)
	}
	playlist := read(child)
	if !strings.Contains(playlist, ".mp4\"") {
		t.Fatal("init extension missing")
	}
	segment := mediaLine(playlist)
	if !strings.HasSuffix(segment, ".ts") {
		t.Fatalf("segment extension missing: %s", segment)
	}
	if read(segment) != "synthetic media" {
		t.Fatal("segment body changed")
	}
}

// 0.9.4：正在传输中的长请求（整集 MP4 一次 Range 可能几分钟）必须算"热"，
// 不能因为 lastUsed 超过 2 分钟就被后台预缓存顶掉、当场 cancel 掐断播放。
func TestNativeStreamInflightServeKeepsSessionHot(t *testing.T) {
	upstreamStarted := make(chan struct{})
	releaseUpstream := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(upstreamStarted)
		<-releaseUpstream
		w.Header().Set("Content-Type", "video/mp4")
		io.WriteString(w, "media-body")
	}))
	defer upstream.Close()
	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stream, err := newNativeStreamServer(engine.downloader)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.server.Close()
	address, token := stream.nativeOpen(providerMedia{URL: upstream.URL + "/video.mp4"})
	defer stream.nativeRelease(token)
	type result struct {
		status int
		body   string
		err    error
	}
	done := make(chan result, 1)
	go func() {
		response, err := http.Get(address)
		if err != nil {
			done <- result{err: err}
			return
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		done <- result{status: response.StatusCode, body: string(body), err: err}
	}()
	<-upstreamStarted
	// 模拟一条已经播了两分钟以上的长请求：按旧口径它不再"热"。
	stream.mu.Lock()
	session := stream.sessions[token]
	session.serves = 1
	session.lastUsed = time.Now().Add(-3 * time.Minute)
	stream.mu.Unlock()
	if !stream.nativeHot(token, 2*time.Minute) {
		t.Fatal("in-flight serve session must stay hot")
	}
	// 把会话池顶满并继续开新会话触发淘汰，正在传输的会话不能被选中。
	media := providerMedia{URL: "https://example.test/master.m3u8", Playlist: "#EXTM3U\n#EXT-X-ENDLIST\n"}
	for i := 0; i < 16; i++ {
		stream.nativeOpen(media)
	}
	stream.mu.Lock()
	_, alive := stream.sessions[token]
	stream.mu.Unlock()
	if !alive {
		t.Fatal("in-flight serve session was evicted")
	}
	close(releaseUpstream)
	got := <-done
	if got.err != nil || got.status != http.StatusOK || got.body != "media-body" {
		t.Fatalf("in-flight stream broke: %+v", got)
	}
}

func TestNativePreloadPinSurvivesSessionEviction(t *testing.T) {
	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stream, err := newNativeStreamServer(engine.downloader)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.server.Close()
	media := providerMedia{URL: "https://example.test/master.m3u8", Playlist: "#EXTM3U\n#EXT-X-ENDLIST\n"}
	// 预载的下一集：播放器还没来拉过，钉住后不能被后台会话挤掉。
	pinnedAddress, pinnedToken := stream.nativeOpen(media)
	stream.nativePin(pinnedToken)
	if !stream.nativeHot(pinnedToken, 2*time.Minute) {
		t.Fatal("pinned preload session should be hot")
	}
	// 把会话池顶满并继续开新会话触发淘汰。
	for i := 0; i < 16; i++ {
		stream.nativeOpen(media)
	}
	response, err := http.Get(pinnedAddress)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("pinned preload session was evicted: %d", response.StatusCode)
	}
	// 钉住过期后恢复普通淘汰资格。
	stream.mu.Lock()
	stream.sessions[pinnedToken].pinnedAt = time.Now().Add(-nativePreloadPinWindow - time.Second)
	stream.mu.Unlock()
	if stream.nativeHot(pinnedToken, 2*time.Minute) {
		// serves 已因上面的 GET 变为 >0 且 lastUsed 新，仍热属正常；
		// 把 lastUsed 也拨旧后应不再热。
		stream.mu.Lock()
		stream.sessions[pinnedToken].lastUsed = time.Now().Add(-3 * time.Minute)
		stream.mu.Unlock()
		if stream.nativeHot(pinnedToken, 2*time.Minute) {
			t.Fatal("expired pin should not keep session hot")
		}
	}
}
