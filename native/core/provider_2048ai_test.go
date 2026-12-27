package core

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// 2048AI 站源单测：fixture 覆盖目录 / 搜索请求形状、详情选集排序、
// 播放地址改写规则与封面 XOR 还原。真网链路另行抽样验证。

func ai2048Fixture(t *testing.T, transport sourceFixtureTransport) *Downloader {
	t.Helper()
	previousAPI := ai2048APIBaseURL
	previousSite := ai2048SiteBaseURL
	ai2048APIBaseURL = "https://api.2048ai.test/api/v1"
	ai2048SiteBaseURL = "https://2048ai.test"
	t.Cleanup(func() {
		ai2048APIBaseURL = previousAPI
		ai2048SiteBaseURL = previousSite
	})
	return sourceFixtureDownloader(t, transport)
}

const ai2048CatalogFixture = `{"code":200,"message":"ok","data":{"items":[
 {"id":101,"title":"示例剧一","coverUrl":"https://img.test/hr-ai/images/madou/a.jpg","rating":9.1,"completed":false,"episodeCount":3,"tags":["AI短剧"],"heatCount":12345},
 {"id":102,"title":"示例剧二","coverUrl":"https://img.test/b.jpg","rating":8.0,"completed":true,"episodeCount":8,"tags":[],"heatCount":99}
],"total":50,"page":1,"size":24,"totalPages":3}}`

func TestAI2048Catalog(t *testing.T) {
	downloader := ai2048Fixture(t, func(request *http.Request) (*http.Response, error) {
		if request.URL.Path != "/api/v1/short-dramas" {
			t.Fatalf("意外请求 %s", request.URL.Path)
		}
		query := request.URL.Query()
		if query.Get("productId") != "1" || query.Get("sortBy") != "heat" || query.Get("page") != "1" {
			t.Errorf("目录参数错误: %s", request.URL.RawQuery)
		}
		if request.Header.Get("Authorization") != "" {
			t.Error("目录接口不该带 token")
		}
		return sourceFixtureResponse(request, http.StatusOK, ai2048CatalogFixture), nil
	})
	items, more, err := downloader.fetchAI2048CatalogPage(context.Background(), 1, "drama", "")
	if err != nil {
		t.Fatalf("目录失败: %v", err)
	}
	if len(items) != 2 || !more {
		t.Fatalf("目录结果错误: %d more=%v", len(items), more)
	}
	item := items[0]
	if item.ID != "2048ai:d101" || item.Source != sourceAI2048 || item.SourceID != "d101" {
		t.Errorf("ID 映射错误: %+v", item)
	}
	if item.Title != "示例剧一" || item.Category != "AI短剧" || item.ChannelName != "2048AI" {
		t.Errorf("标题 / 分类映射错误: %+v", item)
	}
	if nativeText(item.EpisodeCount) != "3" || item.Heat != "12345" {
		t.Errorf("集数 / 热度映射错误: %+v", item)
	}
}

func TestAI2048SearchKeepsDramaAndVideo(t *testing.T) {
	downloader := ai2048Fixture(t, func(request *http.Request) (*http.Response, error) {
		// 真实 /search 行不带 categoryId，视频行靠详情补分类再过滤。
		switch request.URL.Path {
		case "/api/v1/videos/202":
			return sourceFixtureResponse(request, http.StatusOK, `{"code":200,"message":"ok","data":{"id":202,"title":"示例单视频","categoryId":1,"categoryName":"国产自拍"}}`), nil
		case "/api/v1/videos/203":
			return sourceFixtureResponse(request, http.StatusOK, `{"code":200,"message":"ok","data":{"id":203,"title":"示例分集视频","categoryId":29,"categoryName":"成人短剧"}}`), nil
		case "/api/v1/search":
		default:
			t.Fatalf("意外请求 %s", request.URL.Path)
		}
		query := request.URL.Query()
		if query.Get("q") != "示例" || query.Get("contentType") != "all" {
			t.Errorf("搜索参数错误: %s", request.URL.RawQuery)
		}
		body := `{"code":200,"message":"ok","data":{"items":[
		 {"id":201,"contentType":"drama","title":"示例短剧","coverUrl":"https://img.test/c.jpg","episodeCount":5,"viewCount":777},
		 {"id":202,"contentType":"video","title":"示例单视频","coverUrl":"https://img.test/d.jpg","episodeCount":0,"viewCount":1},
		 {"id":203,"contentType":"video","title":"示例分集视频","coverUrl":"https://img.test/e.jpg"},
		 {"id":204,"contentType":"post","title":"示例帖子","coverUrl":"https://img.test/f.jpg"}
		],"total":4,"page":1,"size":24,"totalPages":1}}`
		return sourceFixtureResponse(request, http.StatusOK, body), nil
	})
	items, more, err := downloader.fetchAI2048CatalogPage(context.Background(), 1, "", "示例")
	if err != nil {
		t.Fatalf("搜索失败: %v", err)
	}
	if len(items) != 2 || more || items[0].ID != "2048ai:d201" || items[0].Heat != "777" || items[1].ID != "2048ai:v202" {
		t.Errorf("搜索结果错误: %+v more=%v", items, more)
	}
}

const ai2048DetailFixture = `{"code":200,"message":"ok","data":{
 "id":101,"title":"示例剧一","description":"示例简介","coverUrl":"https://img.test/hr-ai/images/madou/a.jpg",
 "rating":9.1,"completed":false,"episodeCount":3,"heatCount":12345,
 "episodes":[
  {"videoId":9002,"episodeNo":2,"title":"示例剧一：第2集","videoUrl":"https://cdn.test/jpg/20260101/aa/bb/index.m3u8","durationSec":300},
  {"videoId":9001,"episodeNo":1,"title":"示例剧一：第1集","videoUrl":"https://cdn.test/jpg/20260101/aa/bb/ep1.m3u8","durationSec":280},
  {"videoId":9003,"episodeNo":3,"title":"","videoUrl":"https://cdn.test/jpd/20260101/cc/dd/ep3.m3u8","durationSec":310}
 ]}}`

func TestAI2048DetailAndPlayback(t *testing.T) {
	downloader := ai2048Fixture(t, func(request *http.Request) (*http.Response, error) {
		if request.URL.Path != "/api/v1/short-dramas/101" {
			t.Fatalf("意外请求 %s", request.URL.Path)
		}
		return sourceFixtureResponse(request, http.StatusOK, ai2048DetailFixture), nil
	})
	drama, chapters, err := downloader.fetchAI2048Detail(context.Background(), "101")
	if err != nil {
		t.Fatalf("详情失败: %v", err)
	}
	if drama.ID != "2048ai:101" || drama.Desc != "示例简介" {
		t.Errorf("详情映射错误: %+v", drama)
	}
	if len(chapters) != 3 {
		t.Fatalf("应有 3 集，实际 %d", len(chapters))
	}
	// 上游 episodes 乱序，选集必须按集号排好。
	if chapters[0].ID != "1" || chapters[1].ID != "2" || chapters[2].ID != "3" {
		t.Errorf("选集未按集号排序: %+v", chapters)
	}
	if chapters[0].VideoURL != "2048ai-play://1" || chapters[2].Title != "第3集" {
		t.Errorf("分集映射错误: %+v", chapters)
	}

	task := Task{DramaID: "2048ai:101", Chapter: chapters[1], Index: 1, Total: 3}
	media, err := downloader.resolveAI2048Playback(context.Background(), task)
	if err != nil {
		t.Fatalf("取流失败: %v", err)
	}
	want := ai2048M3U8DecodeBase + "?path=" + "jpg%2F20260101%2Faa%2Fbb%2Findex.m3u8"
	if media.URL != want {
		t.Errorf("播放地址应经解码代理改写，实际 %q 期望 %q", media.URL, want)
	}
}

func TestAI2048PlaybackURLRules(t *testing.T) {
	cases := map[string]string{
		// /jpg/、/jpd/ 无查询串 → 解码代理
		"https://cdn.test/jpg/a/b/index.m3u8": ai2048M3U8DecodeBase + "?path=jpg%2Fa%2Fb%2Findex.m3u8",
		"https://cdn.test/jpd/a/b/index.m3u8": ai2048M3U8DecodeBase + "?path=jpd%2Fa%2Fb%2Findex.m3u8",
		// 带查询串的绝对地址直连
		"https://cdn.test/jpg/a/b/index.m3u8?auth=1": "https://cdn.test/jpg/a/b/index.m3u8?auth=1",
		// 非 jpg/jpd 路径直连
		"https://cdn.test/hls/a/index.m3u8": "https://cdn.test/hls/a/index.m3u8",
		// mp4 直连
		"https://cdn.test/jpg/a/b/movie.mp4": "https://cdn.test/jpg/a/b/movie.mp4",
		// 预览走接口域名代理
		"https://cdn.test/short-drama-preview/a/index.m3u8": "https://mdaiapi.2346dv1m.work/api/v1/m3u8/proxy?path=short-drama-preview%2Fa%2Findex.m3u8",
		// 已经是解码代理地址不重复改写
		ai2048M3U8DecodeBase + "?path=jpg%2Fa.m3u8": ai2048M3U8DecodeBase + "?path=jpg%2Fa.m3u8",
	}
	for input, want := range cases {
		if got := ai2048PlaybackURL(input); got != want {
			t.Errorf("ai2048PlaybackURL(%q) = %q, 期望 %q", input, got, want)
		}
	}
}

func TestAI2048CoverXORDecode(t *testing.T) {
	plain := append([]byte{0xff, 0xd8, 0xff, 0xe0}, make([]byte, 200)...)
	key := []byte("2020-zq3-888")
	scrambled := append([]byte(nil), plain...)
	for index := 0; index < min(100, len(scrambled)); index++ {
		scrambled[index] ^= key[index%len(key)]
	}
	if got := nativeDecodeCover(scrambled); string(got) != string(plain) {
		t.Error("2048AI 封面 XOR 混淆未被还原")
	}
	if !strings.HasPrefix(sourceAI2048, "2048") {
		t.Error("站源 id 应为 2048ai")
	}
}

func TestAI2048CatalogMergeAndCategories(t *testing.T) {
	downloader := ai2048Fixture(t, func(request *http.Request) (*http.Response, error) {
		switch request.URL.Path {
		case "/api/v1/videos":
			if categoryID := request.URL.Query().Get("categoryId"); categoryID != "" && categoryID != "1" {
				t.Errorf("视频分类参数错误: %s", request.URL.RawQuery)
			}
			body := `{"code":200,"message":"ok","data":{"items":[
			 {"id":501,"title":"示例视频一","coverUrl":"https://img.test/v1.jpg","categoryId":1,"categoryName":"示例分类","publishedAt":"2026-12-19T10:00:00","viewCount":10},
			 {"id":502,"title":"示例分集视频","coverUrl":"https://img.test/v2.jpg","categoryId":29,"publishedAt":"2026-12-19T11:00:00"}
			],"total":100,"page":1,"size":24,"totalPages":5}}`
			return sourceFixtureResponse(request, http.StatusOK, body), nil
		case "/api/v1/short-dramas":
			if request.URL.Query().Get("sortBy") != "latest" {
				t.Errorf("全部视图短剧应按最新排序: %s", request.URL.RawQuery)
			}
			body := `{"code":200,"message":"ok","data":{"items":[
			 {"id":101,"title":"示例剧一","coverUrl":"https://img.test/a.jpg","episodeCount":3,"publishedAt":"2026-12-19T12:00:00","heatCount":5}
			],"total":50,"page":1,"size":24,"totalPages":3}}`
			return sourceFixtureResponse(request, http.StatusOK, body), nil
		}
		t.Fatalf("意外请求 %s", request.URL.Path)
		return nil, nil
	})
	items, more, err := downloader.fetchAI2048CatalogPage(context.Background(), 1, "", "")
	if err != nil || !more {
		t.Fatalf("全部目录失败: more=%v err=%v", more, err)
	}
	if len(items) != 2 || items[0].ID != "2048ai:d101" || items[1].ID != "2048ai:v501" {
		t.Errorf("两路合并或发布时间混排错误: %+v", items)
	}
	videoItems, _, err := downloader.fetchAI2048CatalogPage(context.Background(), 1, "v:1", "")
	if err != nil || len(videoItems) != 1 || videoItems[0].ID != "2048ai:v501" {
		t.Errorf("视频分类目录错误: %+v err=%v", videoItems, err)
	}
	if !validNativeCategory(sourceAI2048, "drama") || !validNativeCategory(sourceAI2048, "v:1") ||
		validNativeCategory(sourceAI2048, "v:29") || validNativeCategory(sourceAI2048, "v:999") {
		t.Error("2048AI 分类校验错误")
	}
}

func TestAI2048VideoDetailAndPlayback(t *testing.T) {
	downloader := ai2048Fixture(t, func(request *http.Request) (*http.Response, error) {
		if request.URL.Path != "/api/v1/videos/501" {
			t.Fatalf("意外请求 %s", request.URL.Path)
		}
		body := `{"code":200,"message":"ok","data":{"id":501,"title":"示例视频一","description":"示例简介","coverUrl":"https://img.test/v1.jpg","categoryId":1,"categoryName":"示例分类","durationSec":600,"viewCount":10,"videoUrl":"jpg/20260101/aa/bb/index.m3u8"}}`
		return sourceFixtureResponse(request, http.StatusOK, body), nil
	})
	drama, chapters, err := downloader.fetchAI2048Detail(context.Background(), "v501")
	if err != nil {
		t.Fatalf("视频详情失败: %v", err)
	}
	if drama.ID != "2048ai:v501" || drama.Category != "示例分类" || len(chapters) != 1 ||
		chapters[0].VideoURL != "2048ai-vplay://501" {
		t.Errorf("视频详情映射错误: %+v %+v", drama, chapters)
	}
	media, err := downloader.resolveAI2048Playback(context.Background(), Task{
		DramaID: drama.ID, Chapter: chapters[0], Index: 0, Total: 1,
	})
	if err != nil {
		t.Fatalf("视频取流失败: %v", err)
	}
	want := ai2048M3U8DecodeBase + "?path=" + "jpg%2F20260101%2Faa%2Fbb%2Findex.m3u8"
	if media.URL != want {
		t.Errorf("视频播放地址错误: %q 期望 %q", media.URL, want)
	}
}

func TestAI2048LegacyAndPrefixedDramaID(t *testing.T) {
	downloader := ai2048Fixture(t, func(request *http.Request) (*http.Response, error) {
		if request.URL.Path != "/api/v1/short-dramas/101" {
			t.Fatalf("意外请求 %s", request.URL.Path)
		}
		return sourceFixtureResponse(request, http.StatusOK, ai2048DetailFixture), nil
	})
	legacy, _, err := downloader.fetchAI2048Detail(context.Background(), "101")
	if err != nil || legacy.ID != "2048ai:101" || legacy.SourceID != "101" {
		t.Errorf("存量裸 id 应回落短剧并保持原样: %+v err=%v", legacy, err)
	}
	prefixed, chapters, err := downloader.fetchAI2048Detail(context.Background(), "d101")
	if err != nil || prefixed.ID != "2048ai:d101" {
		t.Errorf("前缀 id 详情错误: %+v err=%v", prefixed, err)
	}
	media, err := downloader.resolveAI2048Playback(context.Background(), Task{
		DramaID: prefixed.ID, Chapter: chapters[0], Index: 0, Total: len(chapters),
	})
	if err != nil || media.URL == "" {
		t.Errorf("前缀 id 取流失败: %+v err=%v", media, err)
	}
}

// 0.9.4：老缓存里已下架的 ID 请求详情回 404，必须按标题搜索重定位到新 ID
// 并拿到分集，而不是让用户看到「没有这个资源」。
func TestAI2048RelocatesGoneDetailByTitle(t *testing.T) {
	var paths []string
	downloader := ai2048Fixture(t, func(request *http.Request) (*http.Response, error) {
		paths = append(paths, request.URL.Path)
		switch {
		case request.URL.Path == "/api/v1/short-dramas/999":
			return sourceFixtureResponse(request, http.StatusNotFound, `{"code":404,"message":"短剧不存在"}`), nil
		case request.URL.Path == "/api/v1/search":
			if request.URL.Query().Get("q") != "示例剧一" {
				t.Errorf("重定位搜索词错误: %s", request.URL.RawQuery)
			}
			return sourceFixtureResponse(request, http.StatusOK, `{"code":200,"message":"ok","data":{"items":[
			 {"id":101,"title":"示例剧一","contentType":"drama","coverUrl":"https://img.test/a.jpg","episodeCount":3}
			],"total":1,"page":1,"size":24,"totalPages":1}}`), nil
		case request.URL.Path == "/api/v1/short-dramas/101":
			return sourceFixtureResponse(request, http.StatusOK, ai2048DetailFixture), nil
		default:
			t.Fatalf("意外请求 %s", request.URL.Path)
			return nil, nil
		}
	})
	_, _, err := downloader.fetchAI2048Detail(context.Background(), "999")
	if !errors.Is(err, errAI2048Gone) {
		t.Fatalf("无标题时该报资源已下架: %v", err)
	}
	paths = nil
	drama, chapters, err := downloader.fetchAI2048DetailWithTitle(context.Background(), "999", "示例剧一")
	if err != nil {
		t.Fatalf("按标题重定位失败: %v", err)
	}
	if drama.ID != "2048ai:d101" || len(chapters) != 3 {
		t.Fatalf("重定位结果异常: drama=%+v chapters=%d", drama, len(chapters))
	}
	if len(paths) != 3 || paths[0] != "/api/v1/short-dramas/999" ||
		paths[1] != "/api/v1/search" || paths[2] != "/api/v1/short-dramas/101" {
		t.Fatalf("请求顺序异常: %v", paths)
	}
}
