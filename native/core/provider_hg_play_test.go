package core

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestHgPlayAPIURLBuildsQuery(t *testing.T) {
	got := hgPlayAPIURL("https://blue.xdrgcewe.cc/", "14194", 3)
	want := "https://blue.xdrgcewe.cc/api/videos/14194/play?ep=3&playback_shell=1&page_texts=0"
	if got != want {
		t.Fatalf("接口地址不对\n got=%s\nwant=%s", got, want)
	}
	if hgPlayAPIURL("", "14194", 1) != "" || hgPlayAPIURL("https://x.cc", "", 1) != "" || hgPlayAPIURL("https://x.cc", "14194", 0) != "" {
		t.Errorf("参数不合法时应返回空串")
	}
}

// 51 短剧真实响应形态（2026-12-07 抓包）。
func TestParseHgPlayURLReadsVideoURL(t *testing.T) {
	body := `{"status":1,"msg":"","req_time":1796608266,"data":{"duration":253,"ep_num":1,"id":14872,` +
		`"title":"第1集","video_api":"","video_iv":"","video_key":"",` +
		`"video_cdn_header":{"m3u8Enabled":false},"video_url":"https://hls.ohjzmm.cn/videos5/abc/abc.m3u8?auth_key=1796608266-0-0-ffa&v=3&via=hgdj"}}`
	got := parseHgPlayURL(body, "https://blue.xdrgcewe.cc/api/videos/14872/play?ep=1")
	if !strings.HasPrefix(got, "https://hls.ohjzmm.cn/videos5/abc/abc.m3u8") {
		t.Fatalf("应取到 m3u8 地址，实际 %q", got)
	}
}

// 黄果AI 响应里多一个 video_url_hevc，主地址为空时要能用它。
func TestParseHgPlayURLFallsBackToHEVC(t *testing.T) {
	body := `{"status":1,"data":{"ep_num":2,"id":11734,"video_url":"","video_url_hevc":"https://cdn.example/hevc.m3u8"}}`
	if got := parseHgPlayURL(body, "https://huangguoai.com/api/videos/11734/play?ep=2"); got != "https://cdn.example/hevc.m3u8" {
		t.Fatalf("应退回 HEVC 地址，实际 %q", got)
	}
}

// 两个字段都空 = 上游确实没给源，不能编出地址。
func TestParseHgPlayURLEmptyMeansNoSource(t *testing.T) {
	body := `{"status":1,"data":{"ep_num":1,"id":11734,"video_url":"","video_url_hevc":"","video_api":"","video_key":"","video_iv":""}}`
	if got := parseHgPlayURL(body, "https://huangguoai.com/api/videos/11734/play?ep=1"); got != "" {
		t.Fatalf("上游没给地址时应返回空串，实际 %q", got)
	}
	for _, bad := range []string{"", "  ", "<html>502</html>", `{"status":0,"msg":"分类不存在"}`} {
		if got := parseHgPlayURL(bad, "https://x.cc/api/videos/1/play?ep=1"); got != "" {
			t.Errorf("异常响应应返回空串，输入 %q 得到 %q", bad, got)
		}
	}
}

// 黄果AI 播放页 SSR 里 epPlaySrcs/videoSrc 已经恒为空，必须走按集取流接口。
func TestHuangguoAIResolvePlaybackUsesPlayAPI(t *testing.T) {
	const want = "https://cdn.example/hga-ep1.m3u8?auth_key=1-2-3-abc"
	withProviderMirrorCacheForTest(t, nil)
	d := sourceFixtureDownloader(t, sourceFixtureTransport(func(request *http.Request) (*http.Response, error) {
		switch {
		case strings.Contains(request.URL.Path, "/api/videos/11734/play"):
			if request.URL.Query().Get("ep") != "1" || request.URL.Query().Get("playback_shell") != "1" {
				t.Errorf("取流接口参数不对: %v", request.URL.RawQuery)
			}
			return sourceFixtureResponse(request, http.StatusOK,
				`{"status":1,"msg":"","data":{"ep_num":1,"id":11734,"video_url":"`+want+`"}}`), nil
		case strings.Contains(request.URL.Path, ".m3u8"):
			return sourceFixtureResponse(request, http.StatusOK, "#EXTM3U\n#EXTINF:4,\nsegment.ts\n#EXT-X-ENDLIST\n"), nil
		default:
			return sourceFixtureResponse(request, http.StatusNotFound, "missing"), nil
		}
	}))
	media, err := d.resolveProviderMedia(context.Background(), Task{
		DramaID: "huangguoai:11734",
		Chapter: Chapter{
			ID:             providerChapterID(sourceHuangguoAI, "11734", "1"),
			Source:         sourceHuangguoAI,
			Title:          "第1集",
			PageURL:        "https://huangguoai.com/video/11734/",
			CurrentEpisode: rawEpisode(1),
		},
		Index: 1, Total: 6,
	})
	if err != nil {
		t.Fatalf("播放解析失败: %v", err)
	}
	if media.URL != want {
		t.Fatalf("应使用按集取流接口的地址，实际 %q", media.URL)
	}
	if !strings.HasPrefix(media.Playlist, "#EXTM3U") {
		t.Errorf("播放列表无效: %q", media.Playlist)
	}
}

func TestHgPlaybackAPIURLBuildsPath(t *testing.T) {
	got := hgPlaybackAPIURL("https://huangguoai.com/", "11734", 2)
	want := "https://huangguoai.com/api/videos/11734/episodes/2/playback"
	if got != want {
		t.Fatalf("第二代接口地址不对\n got=%s\nwant=%s", got, want)
	}
	if hgPlaybackAPIURL("", "11734", 1) != "" || hgPlaybackAPIURL("https://x.cc", "11734", 0) != "" {
		t.Errorf("参数不合法时应返回空串")
	}
}

// 黄果AI 的第二代接口：POST 空 JSON，读 data.streams.main（hevc 兜底）。
func TestParseHgPlaybackStreams(t *testing.T) {
	const endpoint = "https://huangguoai.com/api/videos/11734/episodes/1/playback"
	main := `{"status":1,"msg":"","data":{"streams":{"main":"https://cdn.example/main.m3u8","hevc":"https://cdn.example/hevc.m3u8"}}}`
	if got := parseHgPlaybackStreams(main, endpoint); got != "https://cdn.example/main.m3u8" {
		t.Fatalf("应取 streams.main，实际 %q", got)
	}
	onlyHEVC := `{"status":1,"data":{"streams":{"main":"","hevc":"https://cdn.example/hevc.m3u8"}}}`
	if got := parseHgPlaybackStreams(onlyHEVC, endpoint); got != "https://cdn.example/hevc.m3u8" {
		t.Fatalf("main 为空应退回 hevc，实际 %q", got)
	}
	for _, bad := range []string{"", "<html>404</html>", `{"status":0,"msg":"未找到"}`, `{"status":1,"data":{"streams":{}}}`} {
		if got := parseHgPlaybackStreams(bad, endpoint); got != "" {
			t.Errorf("异常响应应返回空串，输入 %q 得到 %q", bad, got)
		}
	}
}

// 黄果AI 现役是第二代 POST：第一代 GET 只回一个 video_url 为空的壳，
// 地址在 POST 的 data.streams.main 里。
func TestHuangguoAIResolvePlaybackFallsBackToPlaybackPOST(t *testing.T) {
	const want = "https://cdn.example/hga-post.m3u8?auth_key=9-9-9-zzz"
	withProviderMirrorCacheForTest(t, nil)
	var posted bool
	d := sourceFixtureDownloader(t, sourceFixtureTransport(func(request *http.Request) (*http.Response, error) {
		switch {
		case strings.Contains(request.URL.Path, "/episodes/1/playback"):
			if request.Method != http.MethodPost {
				t.Errorf("第二代接口应为 POST，实际 %s", request.Method)
			}
			posted = true
			return sourceFixtureResponse(request, http.StatusOK,
				`{"status":1,"data":{"streams":{"main":"`+want+`"}}}`), nil
		case strings.Contains(request.URL.Path, "/api/videos/11734/play"):
			return sourceFixtureResponse(request, http.StatusOK,
				`{"status":1,"data":{"ep_num":1,"id":11734,"video_url":"","video_url_hevc":""}}`), nil
		case strings.Contains(request.URL.Path, ".m3u8"):
			return sourceFixtureResponse(request, http.StatusOK, "#EXTM3U\n#EXTINF:4,\nsegment.ts\n#EXT-X-ENDLIST\n"), nil
		default:
			return sourceFixtureResponse(request, http.StatusNotFound, "missing"), nil
		}
	}))
	media, err := d.resolveProviderMedia(context.Background(), Task{
		DramaID: "huangguoai:11734",
		Chapter: Chapter{
			ID:             providerChapterID(sourceHuangguoAI, "11734", "1"),
			Source:         sourceHuangguoAI,
			Title:          "第1集",
			PageURL:        "https://huangguoai.com/video/11734/",
			CurrentEpisode: rawEpisode(1),
		},
		Index: 1, Total: 6,
	})
	if err != nil {
		t.Fatalf("播放解析失败: %v", err)
	}
	if !posted {
		t.Fatal("第一代接口没给地址时应改打第二代 POST")
	}
	if media.URL != want {
		t.Fatalf("应使用 POST 返回的 streams.main，实际 %q", media.URL)
	}
}
