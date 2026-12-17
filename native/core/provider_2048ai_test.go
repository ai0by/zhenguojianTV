package core

import (
	"context"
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
	items, more, err := downloader.fetchAI2048CatalogPage(context.Background(), 1, "", "")
	if err != nil {
		t.Fatalf("目录失败: %v", err)
	}
	if len(items) != 2 || !more {
		t.Fatalf("目录结果错误: %d more=%v", len(items), more)
	}
	item := items[0]
	if item.ID != "2048ai:101" || item.Source != sourceAI2048 || item.SourceID != "101" {
		t.Errorf("ID 映射错误: %+v", item)
	}
	if item.Title != "示例剧一" || item.Category != "AI短剧" || item.ChannelName != "2048AI" {
		t.Errorf("标题 / 分类映射错误: %+v", item)
	}
	if nativeText(item.EpisodeCount) != "3" || item.Heat != "12345" {
		t.Errorf("集数 / 热度映射错误: %+v", item)
	}
}

func TestAI2048SearchFiltersNonDrama(t *testing.T) {
	downloader := ai2048Fixture(t, func(request *http.Request) (*http.Response, error) {
		if request.URL.Path != "/api/v1/search" {
			t.Fatalf("意外请求 %s", request.URL.Path)
		}
		query := request.URL.Query()
		if query.Get("q") != "示例" || query.Get("contentType") != "drama" {
			t.Errorf("搜索参数错误: %s", request.URL.RawQuery)
		}
		body := `{"code":200,"message":"ok","data":{"items":[
		 {"id":201,"contentType":"drama","title":"示例短剧","coverUrl":"https://img.test/c.jpg","episodeCount":5,"viewCount":777},
		 {"id":202,"contentType":"video","title":"示例单视频","coverUrl":"https://img.test/d.jpg","episodeCount":0,"viewCount":1}
		],"total":2,"page":1,"size":24,"totalPages":1}}`
		return sourceFixtureResponse(request, http.StatusOK, body), nil
	})
	items, more, err := downloader.fetchAI2048CatalogPage(context.Background(), 1, "", "示例")
	if err != nil {
		t.Fatalf("搜索失败: %v", err)
	}
	if len(items) != 1 || more || items[0].ID != "2048ai:201" || items[0].Heat != "777" {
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
