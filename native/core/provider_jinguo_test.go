package core

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

// 禁果（jinguo）站源单测。
//
// 上游直连可用，但单测不依赖真网：用 fixture 覆盖请求形状、分页、
// token 缓存与 401 重试。真网链路另由 provider_jinguo_live_test.go 覆盖。

func jinguoFixture(t *testing.T, transport sourceFixtureTransport) *Downloader {
	t.Helper()
	previous := jinguoSiteBaseURL
	jinguoSiteBaseURL = "https://jinguo.test"
	t.Cleanup(func() { jinguoSiteBaseURL = previous })
	return sourceFixtureDownloader(t, transport)
}

func jinguoCatalogJSON(count int) string {
	var builder strings.Builder
	builder.WriteByte('[')
	for i := 0; i < count; i++ {
		if i > 0 {
			builder.WriteByte(',')
		}
		fmt.Fprintf(&builder,
			`{"id":%d,"title":"剧%d","subtitle":"简介%d","coverUrl":"/cover/%d.jpg","episodeCount":%d,"heat":%d,"tags":["悬疑","奇幻"]}`,
			1000+i, i, i, i, i+1, i)
	}
	builder.WriteByte(']')
	return builder.String()
}

func TestJinguoCatalogPaginatesAndCaches(t *testing.T) {
	var catalogCalls int32
	downloader := jinguoFixture(t, func(request *http.Request) (*http.Response, error) {
		if request.URL.Path != jinguoAPIPrefix+"/dramas" {
			t.Fatalf("意外请求 %s", request.URL.Path)
		}
		if got := request.URL.Query().Get("displayArea"); got != "HOME_FEED" {
			t.Errorf("目录应带 displayArea=HOME_FEED，实际 %q", got)
		}
		if request.Header.Get("Authorization") != "" {
			t.Error("目录接口不该带 token")
		}
		atomic.AddInt32(&catalogCalls, 1)
		return sourceFixtureResponse(request, http.StatusOK, jinguoCatalogJSON(26)), nil
	})

	first, more, err := downloader.fetchJinguoCatalogPage(context.Background(), 1, "", "")
	if err != nil {
		t.Fatalf("第一页失败: %v", err)
	}
	if len(first) != jinguoPageSize || !more {
		t.Fatalf("第一页应为 %d 条且还有下一页，实际 %d more=%v", jinguoPageSize, len(first), more)
	}
	item := first[0]
	if item.ID != "jinguo:1000" || item.Source != sourceJinguo || item.SourceID != "1000" {
		t.Errorf("ID 映射错误: %+v", item)
	}
	if item.Title != "剧0" || item.Desc != "简介0" {
		t.Errorf("标题 / 简介映射错误: %+v", item)
	}
	if !strings.HasPrefix(nativeText(item.Cover), "https://jinguo.test/") {
		t.Errorf("封面应补全成绝对地址，实际 %v", item.Cover)
	}
	if nativeText(item.EpisodeCount) != "1" || item.Category != "悬疑" || len(item.Tags) != 2 {
		t.Errorf("集数 / 分类 / 标签映射错误: %+v", item)
	}

	second, more, err := downloader.fetchJinguoCatalogPage(context.Background(), 2, "", "")
	if err != nil {
		t.Fatalf("第二页失败: %v", err)
	}
	if len(second) != 2 || more {
		t.Fatalf("第二页应为 2 条且无下一页，实际 %d more=%v", len(second), more)
	}
	if got := atomic.LoadInt32(&catalogCalls); got != 1 {
		t.Fatalf("目录应缓存复用，实际请求 %d 次", got)
	}
}

func TestJinguoSearchUsesQuery(t *testing.T) {
	var seenQuery string
	downloader := jinguoFixture(t, func(request *http.Request) (*http.Response, error) {
		seenQuery = request.URL.RawQuery
		if request.URL.Query().Get("q") != "重生" {
			t.Errorf("搜索关键词未透传: %s", request.URL.RawQuery)
		}
		return sourceFixtureResponse(request, http.StatusOK, jinguoCatalogJSON(1)), nil
	})
	items, more, err := downloader.fetchJinguoCatalogPage(context.Background(), 1, "", "重生")
	if err != nil {
		t.Fatalf("搜索失败: %v", err)
	}
	if len(items) != 1 || more {
		t.Fatalf("搜索结果错误: %d more=%v query=%s", len(items), more, seenQuery)
	}
	if !strings.Contains(seenQuery, "sort=latest") {
		t.Errorf("搜索应带 sort=latest，实际 %s", seenQuery)
	}
}

const jinguoDetailFixture = `{"drama":{"id":1153,"title":"美丽新世界","coverUrl":"/cover/1153.jpg",
 "episodeCount":49,"tags":["悬疑"],"freeEpisodeCount":1,"unlockCoins":20},
 "description":"剧情简介","episodes":[
 {"id":3376,"number":1,"title":"第1集","durationSeconds":118,"locked":false},
 {"id":3424,"number":49,"title":"第49集","durationSeconds":141,"locked":true}
]}`

func TestJinguoDetailAndPlayback(t *testing.T) {
	var authCalls, playCalls int32
	downloader := jinguoFixture(t, func(request *http.Request) (*http.Response, error) {
		switch {
		case request.URL.Path == jinguoAPIPrefix+"/auth/device":
			atomic.AddInt32(&authCalls, 1)
			if request.Method != http.MethodPost {
				t.Errorf("设备注册应为 POST，实际 %s", request.Method)
			}
			return sourceFixtureResponse(request, http.StatusOK, `{"token":"tok-1","user":{"id":1}}`), nil
		case request.URL.Path == jinguoAPIPrefix+"/dramas/1153":
			if request.Header.Get("Authorization") != "" {
				t.Error("详情不该带 token")
			}
			return sourceFixtureResponse(request, http.StatusOK, jinguoDetailFixture), nil
		case request.URL.Path == jinguoAPIPrefix+"/episodes/3424/play":
			atomic.AddInt32(&playCalls, 1)
			if got := request.Header.Get("Authorization"); got != "Bearer tok-1" {
				t.Errorf("取流应带设备 token，实际 %q", got)
			}
			return sourceFixtureResponse(request, http.StatusOK,
				`{"episodeId":3424,"videoUrl":"https://cdn.test/1153/ep49/index.m3u8","allowance":{"allowed":true,"remainingSeconds":2147483647}}`), nil
		default:
			t.Fatalf("意外请求 %s", request.URL.Path)
			return nil, nil
		}
	})

	drama, chapters, err := downloader.fetchJinguoDetail(context.Background(), "1153")
	if err != nil {
		t.Fatalf("详情失败: %v", err)
	}
	if drama.ID != "jinguo:1153" || drama.Desc != "剧情简介" {
		t.Errorf("详情映射错误: %+v", drama)
	}
	if len(chapters) != 2 {
		t.Fatalf("应有 2 集，实际 %d", len(chapters))
	}
	// locked 标记不能过滤掉：实测末集仍可播。
	if chapters[1].ID != "3424" || chapters[1].VideoURL != "jinguo-play://3424" || chapters[1].EpisodeString(0) != "49" {
		t.Errorf("分集映射错误: %+v", chapters[1])
	}

	task := Task{DramaID: "jinguo:1153", Chapter: chapters[1], Index: 1, Total: 2}
	media, err := downloader.resolveJinguoPlayback(context.Background(), task)
	if err != nil {
		t.Fatalf("取流失败: %v", err)
	}
	if media.URL != "https://cdn.test/1153/ep49/index.m3u8" {
		t.Errorf("播放地址错误: %q", media.URL)
	}
	if media.Referer != "https://jinguo.test/" {
		t.Errorf("Referer 错误: %q", media.Referer)
	}
	if got := atomic.LoadInt32(&authCalls); got != 1 {
		t.Fatalf("设备注册应只发一次，实际 %d", got)
	}
	if got := atomic.LoadInt32(&playCalls); got != 1 {
		t.Fatalf("取流应只发一次，实际 %d", got)
	}
}

func TestJinguoPlaybackRetriesOnUnauthorized(t *testing.T) {
	var authCalls, playCalls int32
	downloader := jinguoFixture(t, func(request *http.Request) (*http.Response, error) {
		switch {
		case request.URL.Path == jinguoAPIPrefix+"/auth/device":
			n := atomic.AddInt32(&authCalls, 1)
			return sourceFixtureResponse(request, http.StatusOK, fmt.Sprintf(`{"token":"tok-%d"}`, n)), nil
		case request.URL.Path == jinguoAPIPrefix+"/episodes/1/play":
			n := atomic.AddInt32(&playCalls, 1)
			if n == 1 {
				return sourceFixtureResponse(request, http.StatusUnauthorized, `{"message":"需要登录"}`), nil
			}
			if got := request.Header.Get("Authorization"); got != "Bearer tok-2" {
				t.Errorf("重试应换用新 token，实际 %q", got)
			}
			return sourceFixtureResponse(request, http.StatusOK, `{"videoUrl":"https://cdn.test/1/index.m3u8"}`), nil
		default:
			t.Fatalf("意外请求 %s", request.URL.Path)
			return nil, nil
		}
	})
	task := Task{DramaID: "jinguo:1", Chapter: Chapter{Source: sourceJinguo, VideoURL: "jinguo-play://1"}}
	media, err := downloader.resolveJinguoPlayback(context.Background(), task)
	if err != nil {
		t.Fatalf("401 重试失败: %v", err)
	}
	if media.URL != "https://cdn.test/1/index.m3u8" {
		t.Errorf("播放地址错误: %q", media.URL)
	}
	if atomic.LoadInt32(&authCalls) != 2 || atomic.LoadInt32(&playCalls) != 2 {
		t.Fatalf("应重新注册并重试一次，auth=%d play=%d", authCalls, playCalls)
	}
}

func TestJinguoRejectsInvalidIDsAndMediaMarkers(t *testing.T) {
	downloader := jinguoFixture(t, func(request *http.Request) (*http.Response, error) {
		t.Fatalf("不该发请求: %s", request.URL.Path)
		return nil, nil
	})
	if _, _, err := downloader.fetchJinguoDetail(context.Background(), "not-a-number"); err == nil {
		t.Error("非法剧集 ID 应被拒绝")
	}
	task := Task{Chapter: Chapter{Source: sourceJinguo, VideoURL: "jinguo-play://oops"}}
	if _, err := downloader.resolveJinguoPlayback(context.Background(), task); err == nil {
		t.Error("非法分集 ID 应被拒绝")
	}
	if !jinguoNumericID("1153") || jinguoNumericID("0") || jinguoNumericID("-1") {
		t.Error("数字 ID 校验错误")
	}
}
