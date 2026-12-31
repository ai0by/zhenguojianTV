package core

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func decodeLegacyFixtureParams(t *testing.T, request *http.Request) map[string]any {
	t.Helper()
	encryptedText := ""
	if request.Method == http.MethodGet {
		encryptedText = request.URL.Query().Get("data")
	} else {
		var body struct {
			Data string `json:"data"`
		}
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Error("invalid encrypted request body", err)
			return nil
		}
		encryptedText = body.Data
	}
	raw, err := base64.StdEncoding.DecodeString(encryptedText)
	if err != nil || len(raw) == 0 || len(raw)%16 != 0 {
		t.Error("invalid encrypted request payload", err)
		return nil
	}
	block, _ := aes.NewCipher([]byte(fixtureLegacyProtocol.ParamKey))
	cipher.NewCBCDecrypter(block, []byte(fixtureLegacyProtocol.ParamIV)).CryptBlocks(raw, raw)
	plain, err := pkcs7Unpad(raw, 16)
	if err != nil {
		t.Error("invalid encrypted request padding", err)
		return nil
	}
	var params map[string]any
	if err := json.Unmarshal(plain, &params); err != nil {
		t.Error("invalid encrypted request json", err)
		return nil
	}
	return params
}

// 2026-12-31 黄果旧版换新站：分类走专题、详情走 media/info + media_content/list，
// 付费集标 VIP 且可试看，播放走 /video/play 取 PREVIEW 策略或 previewVideoUrl。
func TestLegacyNewSiteCatalogDetailPreviewAndPlayback(t *testing.T) {
	var playCalls atomic.Int32
	transport := sourceFixtureTransport(func(request *http.Request) (*http.Response, error) {
		switch request.URL.Path {
		case "/api/app/media/drama/topics":
			return legacyFixtureResponse(request, map[string]any{"list": []legacyTopic{
				{TopicID: "hot_recommend", Name: "热门推荐"},
				{TopicID: "latest", Name: "最新上架"},
				{TopicID: "everyone_likes", Name: "大家爱看"},
			}}), nil
		case "/api/app/media/drama/topic/works":
			params := decodeLegacyFixtureParams(t, request)
			if params["topicId"] != "latest" || params["pageNumber"] != "1" {
				t.Error("topic works lost its category or page", params)
			}
			return legacyFixtureResponse(request, map[string]any{
				"hasNext": true,
				"list": []legacyMedia{{
					ID: "media-1", Title: "合成新剧", Summary: "新站简介", TotalEpisode: 3,
					VerticalCover: "cf230705/image/cover.jpg", UpdateStatus: 2,
					TagDetails: []legacyTag{{Name: "逆袭"}, {Name: "甜宠"}},
				}},
			}), nil
		case "/api/app/media/info":
			params := decodeLegacyFixtureParams(t, request)
			if params["id"] != "media-1" {
				t.Error("detail lost its media id", params)
			}
			return legacyFixtureResponse(request, legacyMedia{
				ID: "media-1", Title: "合成新剧", Summary: "新站简介", TotalEpisode: 3,
				VerticalCover: "cf230705/image/cover.jpg", UpdateStatus: 2,
			}), nil
		case "/api/app/media_content/list":
			params := decodeLegacyFixtureParams(t, request)
			if params["mediaId"] != "media-1" {
				t.Error("content list lost its media id", params)
			}
			return legacyFixtureResponse(request, map[string]any{
				"hasNext": false,
				"list": []legacyContent{
					{ID: "ep-1", EpisodeNumber: 1, Name: "第1集", CanPlay: true, IsFree: true, VideoURL: "free/path.m3u8"},
					{ID: "ep-2", EpisodeNumber: 2, Name: "第2集", CanPlay: false, AccessType: "coin", PreviewEnabled: true, PreviewSeconds: 29, PreviewVideoURL: "preview/path.m3u8"},
					{ID: "ep-3", EpisodeNumber: 3, Name: "第3集", CanPlay: false, AccessType: "coin"},
				},
			}), nil
		case "/api/app/media/search":
			params := decodeLegacyFixtureParams(t, request)
			if params["keyword"] != "合成" || params["kind"] != "4" {
				t.Error("search lost its keyword or kind", params)
			}
			return legacyFixtureResponse(request, map[string]any{
				"list": []legacyMedia{{ID: "media-2", Title: "合成搜索结果"}},
			}), nil
		case "/api/app/video/play":
			playCalls.Add(1)
			params := decodeLegacyFixtureParams(t, request)
			if params["videoId"] != "media-1" || params["videoType"] != "drama" {
				t.Error("preview request used wrong media or type", params)
			}
			if params["subId"] == "ep-2" {
				return legacyFixtureResponse(request, map[string]any{"policy": legacyPlayPolicy{
					Result: "PREVIEW", Source: "policy/preview.m3u8", PreviewTime: 29,
				}}), nil
			}
			return sourceFixtureResponse(request, 200, `{"code":-1010,"msg":"数据为空","hash":false,"data":"该内容未开启试看"}`), nil
		case "/api/app/vid/h5/m3u8/policy/preview.m3u8", "/api/app/vid/h5/m3u8/free/path.m3u8":
			return sourceFixtureResponse(request, 200, "#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"/api/app/vid/sec\"\n#EXTINF:4,\nsegment.ts\n#EXT-X-ENDLIST\n"), nil
		case "/api/app/vid/sec":
			return sourceFixtureResponse(request, 200, "0123456789abcdef"), nil
		default:
			t.Errorf("unexpected request blocked: %s", request.URL.Path)
			return nil, errors.New("unexpected endpoint")
		}
	})
	d := legacyFixtureDownloader(t, transport)
	d.cfg.Token = "fixture-session"
	d.cfg.InterfaceKey, d.cfg.ParamKey, d.cfg.ParamIV = fixtureLegacyProtocol.InterfaceKey, fixtureLegacyProtocol.ParamKey, fixtureLegacyProtocol.ParamIV
	ctx := context.Background()

	topics, err := d.fetchLegacyTopics(ctx)
	if err != nil || len(topics) != 3 || topics[1].ID != "latest" || topics[1].Name != "最新上架" {
		t.Fatalf("topics = %+v err=%v", topics, err)
	}
	items, hasMore, err := d.fetchLegacyCatalogCategoryPage(ctx, 1, "latest")
	if err != nil || len(items) != 1 || !hasMore || items[0].Cover != legacyImageBaseURL+"/cf230705/image/cover.jpg" ||
		items[0].ReleaseStatus != "已完结" || items[0].ChannelName != "最新上架" || len(items[0].Tags) != 2 {
		t.Fatalf("catalog items=%+v hasMore=%v err=%v", items, hasMore, err)
	}
	found, _, err := d.searchLegacyDramas(ctx, 1, "合成")
	if err != nil || len(found) != 1 || found[0].Title != "合成搜索结果" {
		t.Fatalf("search found=%+v err=%v", found, err)
	}
	drama, chapters, err := d.fetchLegacyDetail(ctx, "media-1")
	if err != nil || len(chapters) != 3 || drama.Desc != "新站简介" {
		t.Fatalf("detail chapters=%d err=%v", len(chapters), err)
	}
	if chapters[0].VIP || chapters[0].VideoURL != "free/path.m3u8" || chapters[0].ID != "cloudfront:media-1:ep-1" {
		t.Fatalf("free chapter wrong: %+v", chapters[0])
	}
	if !chapters[1].VIP || chapters[1].VideoURL != "preview/path.m3u8" {
		t.Fatalf("preview chapter wrong: %+v", chapters[1])
	}
	if !chapters[2].VIP || chapters[2].VideoURL != "" {
		t.Fatalf("locked chapter wrong: %+v", chapters[2])
	}

	media, err := d.resolveLegacyMedia(ctx, Task{DramaID: "cloudfront:media-1", Chapter: chapters[0], Index: 1})
	if err != nil || media.Duration.Seconds() != 4 || playCalls.Load() != 0 {
		t.Fatalf("free playback failed or called preview: err=%v calls=%d", err, playCalls.Load())
	}
	media, err = d.resolveLegacyMedia(ctx, Task{DramaID: "cloudfront:media-1", Chapter: chapters[1], Index: 2})
	if err != nil || media.Duration.Seconds() != 4 || playCalls.Load() != 1 ||
		!strings.Contains(media.URL, "/api/app/vid/h5/m3u8/policy/preview.m3u8") {
		t.Fatalf("preview playback failed: err=%v calls=%d url=%s", err, playCalls.Load(), media.URL)
	}
	if _, err := d.resolveLegacyMedia(ctx, Task{DramaID: "cloudfront:media-1", Chapter: chapters[2], Index: 3}); err == nil ||
		!strings.Contains(err.Error(), "付费解锁") {
		t.Fatalf("locked episode should explain paywall, got %v", err)
	}
}
