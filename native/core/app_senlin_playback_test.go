package core

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

const senlinSpliceFixture = "#EXTM3U\n" +
	"#EXT-X-TARGETDURATION:3\n" +
	"#EXT-X-PLAYLIST-TYPE:VOD\n" +
	"#EXT-X-KEY:METHOD=AES-128,URI=\"splice.key\"\n" +
	"#EXTINF:3,\nhttps://cdn.test/9622kb/head1.ts\n" +
	"#EXTINF:3,\nhttps://cdn.test/9622kb/head2.ts\n" +
	"#EXT-X-DISCONTINUITY\n" +
	"#EXT-X-KEY:METHOD=AES-128,URI=\"main.key\"\n" +
	"#EXTINF:3,\nmain1.ts\n" +
	"#EXTINF:3,\nmain2.ts\n" +
	"#EXT-X-DISCONTINUITY\n" +
	"#EXT-X-KEY:METHOD=AES-128,URI=\"splice.key\"\n" +
	"#EXTINF:3,\nhttps://cdn.test/9622kb/tail1.ts\n" +
	"#EXT-X-ENDLIST\n"

func TestStripSenlinSpliceSegments(t *testing.T) {
	stripped := stripSenlinSpliceSegments(senlinSpliceFixture)
	if strings.Contains(stripped, senlinSpliceMarker) {
		t.Fatalf("splice segments remain:\n%s", stripped)
	}
	for _, want := range []string{"main1.ts", "main2.ts", "#EXT-X-ENDLIST", "URI=\"main.key\""} {
		if !strings.Contains(stripped, want) {
			t.Fatalf("stripped playlist lost %q:\n%s", want, stripped)
		}
	}
	if got := strings.Count(stripped, "#EXTINF:"); got != 2 {
		t.Fatalf("expected 2 EXTINF after strip, got %d:\n%s", got, stripped)
	}
	// 全部是拼接段时不许改成空列表。
	only := "#EXTM3U\n#EXTINF:3,\nhttps://cdn.test/9622kb/only.ts\n#EXT-X-ENDLIST\n"
	if stripSenlinSpliceSegments(only) != only {
		t.Fatal("all-splice playlist must be returned unchanged")
	}
	plain := "#EXTM3U\n#EXTINF:3,\nmain.ts\n#EXT-X-ENDLIST\n"
	if stripSenlinSpliceSegments(plain) != plain {
		t.Fatal("playlist without splice must be returned unchanged")
	}
}

// 端到端：senlin 会话下发剥过拼接段的列表，请求第一片触发窗口预取
// 落盘，播放过的分片也落盘；非 senlin 会话列表原样、不预取。
func TestSenlinLongPlaybackWindowPrefetchAndStoreOnServe(t *testing.T) {
	var playlist strings.Builder
	playlist.WriteString("#EXTM3U\n#EXT-X-TARGETDURATION:3\n#EXT-X-PLAYLIST-TYPE:VOD\n")
	playlist.WriteString("#EXTINF:3,\nhttps://cdn.test/9622kb/head.ts\n")
	for index := 0; index < 40; index++ {
		fmt.Fprintf(&playlist, "#EXTINF:3,\nseg%d.ts\n", index)
	}
	playlist.WriteString("#EXT-X-ENDLIST\n")

	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "video/mp2t")
		_, _ = io.WriteString(writer, "body"+request.URL.Path)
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

	address, token := stream.nativeOpen(providerMedia{
		URL: upstream.URL + "/index.m3u8", Playlist: playlist.String(),
		Referer: "https://senlinzy.com/", Source: sourceSenlin,
	})
	defer stream.nativeRelease(token)

	response, err := http.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if strings.Contains(string(body), senlinSpliceMarker) {
		t.Fatalf("served playlist still contains splice segment:\n%s", body)
	}
	var segments []string
	for _, line := range strings.Split(string(body), "\n") {
		if strings.HasPrefix(line, "http://") {
			segments = append(segments, strings.TrimSpace(line))
		}
	}
	if len(segments) != 40 {
		t.Fatalf("expected 40 segments after strip, got %d", len(segments))
	}

	// 请求第一片：应触发其后窗口（16 片）并行预取落盘，
	// 且第一片本身播放后落盘。
	segmentResponse, err := http.Get(segments[0])
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := io.ReadAll(segmentResponse.Body)
	segmentResponse.Body.Close()
	if string(payload) != "body/seg0.ts" {
		t.Fatalf("unexpected first segment body %q", payload)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		cached := 0
		for index := 0; index <= senlinWindowSegments; index++ {
			if engine.mediaCache().has(fmt.Sprintf("%s/seg%d.ts", upstream.URL, index)) {
				cached++
			}
		}
		if cached == senlinWindowSegments+1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("window prefetch incomplete: %d/%d cached", cached, senlinWindowSegments+1)
		}
		time.Sleep(50 * time.Millisecond)
	}
	// 窗口之外的分片不应被预取。
	if engine.mediaCache().has(upstream.URL + "/seg39.ts") {
		t.Fatal("segment outside window was prefetched")
	}

	// seek 到远处：请求第 30 片应开新窗口预取其后分片。
	seekResponse, err := http.Get(segments[30])
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(seekResponse.Body)
	seekResponse.Body.Close()
	deadline = time.Now().Add(10 * time.Second)
	for !engine.mediaCache().has(upstream.URL + "/seg39.ts") {
		if time.Now().After(deadline) {
			t.Fatal("seek window prefetch did not reach seg39")
		}
		time.Sleep(50 * time.Millisecond)
	}

	// 非 senlin 会话：列表不剥拼接段，请求分片不触发预取/落盘。
	otherAddress, otherToken := stream.nativeOpen(providerMedia{
		URL: upstream.URL + "/other.m3u8", Playlist: playlist.String(),
		Source: sourceHongguo,
	})
	defer stream.nativeRelease(otherToken)
	otherResponse, err := http.Get(otherAddress)
	if err != nil {
		t.Fatal(err)
	}
	otherBody, _ := io.ReadAll(otherResponse.Body)
	otherResponse.Body.Close()
	otherSegments := 0
	for _, line := range strings.Split(string(otherBody), "\n") {
		if strings.HasPrefix(line, "http://") {
			otherSegments++
		}
	}
	if otherSegments != 41 {
		t.Fatalf("non-senlin playlist must keep all 41 segments, got %d", otherSegments)
	}
}

// 真网样本：真实播放列表剥拼接段后，首片与中段（seek 目标）分片可达。
// 默认跳过，SENLIN_LIVE_TEST=1 时跑（走本机代理网络）。
func TestSenlinLongPlaybackLiveSample(t *testing.T) {
	if os.Getenv("SENLIN_LIVE_TEST") != "1" {
		t.Skip("set SENLIN_LIVE_TEST=1 to test live senlin playback playlist")
	}
	client := &http.Client{Timeout: 30 * time.Second}
	get := func(address string) []byte {
		request, err := http.NewRequest(http.MethodGet, address, nil)
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("User-Agent", userAgent)
		request.Header.Set("Referer", "https://senlinzy.com/")
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
		if err != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("GET %s -> %d %v", address, response.StatusCode, err)
		}
		return body
	}
	var list struct {
		List []struct {
			ID int `json:"vod_id"`
		} `json:"list"`
	}
	if err := json.Unmarshal(get("https://slapibf.com/api.php/provide/vod/?ac=list&t=22&pg=1"), &list); err != nil || len(list.List) == 0 {
		t.Fatalf("live list failed: %v", err)
	}
	var detail struct {
		List []struct {
			PlayURL string `json:"vod_play_url"`
		} `json:"list"`
	}
	detailURL := fmt.Sprintf("https://slapibf.com/api.php/provide/vod/?ac=detail&ids=%d", list.List[0].ID)
	if err := json.Unmarshal(get(detailURL), &detail); err != nil || len(detail.List) == 0 {
		t.Fatalf("live detail failed: %v", err)
	}
	playURL := detail.List[0].PlayURL
	if index := strings.Index(playURL, "$"); index >= 0 {
		playURL = playURL[index+1:]
	}
	playURL = strings.Split(playURL, "#")[0]
	playlist := string(get(playURL))
	if !strings.HasPrefix(strings.TrimSpace(playlist), "#EXTM3U") {
		t.Fatal("live playlist is not m3u8")
	}
	// 主列表可能只有一层变体；跟一层到媒体列表。
	if !strings.Contains(playlist, "#EXTINF:") {
		for _, line := range strings.Split(playlist, "\n") {
			line = strings.TrimSpace(line)
			if line != "" && !strings.HasPrefix(line, "#") {
				base, _ := url.Parse(playURL)
				relative, _ := url.Parse(line)
				playURL = base.ResolveReference(relative).String()
				playlist = string(get(playURL))
				break
			}
		}
	}
	stripped := stripSenlinSpliceSegments(playlist)
	if strings.Contains(stripped, senlinSpliceMarker) {
		t.Fatal("live playlist still contains splice segments after strip")
	}
	var segments []string
	base, _ := url.Parse(playURL)
	for _, line := range strings.Split(stripped, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		relative, err := url.Parse(line)
		if err == nil {
			segments = append(segments, base.ResolveReference(relative).String())
		}
	}
	if len(segments) < 10 {
		t.Fatalf("live playlist has too few segments: %d", len(segments))
	}
	t.Logf("live segments=%d spliceRemoved=%v duration=%s",
		len(segments), stripped != playlist, m3u8Duration(stripped))
	for _, index := range []int{0, len(segments) / 2} {
		body := get(segments[index])
		if len(body) == 0 {
			t.Fatalf("live segment %d empty", index)
		}
		t.Logf("live segment %d bytes=%d", index, len(body))
	}

	// 代理路径真网去重：请求首片触发窗口预取，紧接着请求窗口内
	// 分片应加入在途预取共享下载（dedupHits>=1），而不是重复拉。
	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stream, err := newNativeStreamServer(engine.downloader, engine.mediaCache())
	if err != nil {
		t.Fatal(err)
	}
	defer stream.server.Close()
	address, token := stream.nativeOpen(providerMedia{
		URL: playURL, Playlist: playlist,
		Referer: "https://senlinzy.com/", Source: sourceSenlin,
	})
	defer stream.nativeRelease(token)
	proxyGet := func(target string) []byte {
		response, err := http.Get(target)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != http.StatusOK || len(body) == 0 {
			t.Fatalf("proxy GET %s -> %d %v", target, response.StatusCode, err)
		}
		return body
	}
	var proxySegments []string
	for _, line := range strings.Split(string(proxyGet(address)), "\n") {
		if strings.HasPrefix(line, "http://") {
			proxySegments = append(proxySegments, strings.TrimSpace(line))
		}
	}
	if len(proxySegments) < 10 {
		t.Fatalf("proxy playlist segments=%d", len(proxySegments))
	}
	proxyGet(proxySegments[0])
	joined := proxyGet(proxySegments[2])
	stream.mu.Lock()
	session := stream.sessions[token]
	stream.mu.Unlock()
	session.mu.Lock()
	stats := session.senlinStats
	session.mu.Unlock()
	t.Logf("live dedup stats=%+v joinedBytes=%d", stats, len(joined))
	if stats.dedupHits < 1 {
		t.Fatalf("live serve did not join in-flight prefetch: %+v", stats)
	}
}

// singleflight 去重：播放器请求到正在预取的分片时共享同一份下载，
// 上游只被请求一次，诊断计数记 dedupHits。
func TestSenlinSingleflightServeJoinsPrefetch(t *testing.T) {
	var playlist strings.Builder
	playlist.WriteString("#EXTM3U\n#EXT-X-TARGETDURATION:3\n#EXT-X-PLAYLIST-TYPE:VOD\n")
	for index := 0; index < 40; index++ {
		fmt.Fprintf(&playlist, "#EXTINF:3,\nseg%d.ts\n", index)
	}
	playlist.WriteString("#EXT-X-ENDLIST\n")

	var mu sync.Mutex
	hits := map[string]int{}
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		mu.Lock()
		hits[request.URL.Path]++
		mu.Unlock()
		if request.URL.Path != "/seg0.ts" {
			time.Sleep(400 * time.Millisecond)
		}
		writer.Header().Set("Content-Type", "video/mp2t")
		_, _ = io.WriteString(writer, "body"+request.URL.Path)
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
	address, token := stream.nativeOpen(providerMedia{
		URL: upstream.URL + "/index.m3u8", Playlist: playlist.String(),
		Referer: "https://senlinzy.com/", Source: sourceSenlin,
	})
	defer stream.nativeRelease(token)

	response, err := http.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	var segments []string
	for _, line := range strings.Split(string(body), "\n") {
		if strings.HasPrefix(line, "http://") {
			segments = append(segments, strings.TrimSpace(line))
		}
	}
	if len(segments) != 40 {
		t.Fatalf("expected 40 segments, got %d", len(segments))
	}
	// 请求第一片触发窗口预取（seg1..16 在途，400ms/片）。
	first, err := http.Get(segments[0])
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(first.Body)
	first.Body.Close()
	// 紧接着请求窗口内的 seg3：应加入在途预取共享下载。
	joined, err := http.Get(segments[3])
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := io.ReadAll(joined.Body)
	joined.Body.Close()
	if string(payload) != "body/seg3.ts" {
		t.Fatalf("unexpected joined segment body %q", payload)
	}
	mu.Lock()
	seg3Hits := hits["/seg3.ts"]
	mu.Unlock()
	if seg3Hits != 1 {
		t.Fatalf("seg3 downloaded %d times, want exactly 1 (singleflight)", seg3Hits)
	}
	stream.mu.Lock()
	session := stream.sessions[token]
	stream.mu.Unlock()
	session.mu.Lock()
	stats := session.senlinStats
	session.mu.Unlock()
	if stats.dedupHits < 1 || stats.dedupBytesAvoided == 0 {
		t.Fatalf("dedup stats not recorded: %+v", stats)
	}
}

// seek 取消旧窗口：旧窗口在途预取被取消、不落盘，新窗口正常预取。
func TestSenlinSeekCancelsOldWindowPrefetch(t *testing.T) {
	var playlist strings.Builder
	playlist.WriteString("#EXTM3U\n#EXT-X-TARGETDURATION:3\n#EXT-X-PLAYLIST-TYPE:VOD\n")
	for index := 0; index < 60; index++ {
		fmt.Fprintf(&playlist, "#EXTINF:3,\nseg%d.ts\n", index)
	}
	playlist.WriteString("#EXT-X-ENDLIST\n")

	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/seg0.ts" && request.URL.Path != "/seg40.ts" {
			select {
			case <-time.After(800 * time.Millisecond):
			case <-request.Context().Done():
				return
			}
		}
		writer.Header().Set("Content-Type", "video/mp2t")
		_, _ = io.WriteString(writer, "body"+request.URL.Path)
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
	address, token := stream.nativeOpen(providerMedia{
		URL: upstream.URL + "/index.m3u8", Playlist: playlist.String(),
		Referer: "https://senlinzy.com/", Source: sourceSenlin,
	})
	defer stream.nativeRelease(token)

	response, err := http.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	var segments []string
	for _, line := range strings.Split(string(body), "\n") {
		if strings.HasPrefix(line, "http://") {
			segments = append(segments, strings.TrimSpace(line))
		}
	}
	first, err := http.Get(segments[0])
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(first.Body)
	first.Body.Close()
	// 等旧窗口预取真正开跑，再 seek 到 seg40。
	time.Sleep(200 * time.Millisecond)
	seek, err := http.Get(segments[40])
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(seek.Body)
	seek.Body.Close()

	stream.mu.Lock()
	session := stream.sessions[token]
	stream.mu.Unlock()
	session.mu.Lock()
	canceled := session.senlinStats.prefetchCanceled
	session.mu.Unlock()
	if canceled == 0 {
		t.Fatal("seek did not cancel old window prefetch")
	}
	// 新窗口应预取到 seg56；旧窗口 seg5 不应落盘。
	deadline := time.Now().Add(15 * time.Second)
	for !engine.mediaCache().has(upstream.URL + "/seg56.ts") {
		if time.Now().After(deadline) {
			t.Fatal("new window prefetch did not reach seg56")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if engine.mediaCache().has(upstream.URL + "/seg5.ts") {
		t.Fatal("canceled old-window segment seg5 was stored")
	}
}
