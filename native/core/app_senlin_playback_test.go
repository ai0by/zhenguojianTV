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
}
