package core

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func giriFixture(t *testing.T, transport sourceFixtureTransport) *Downloader {
	t.Helper()
	previous := giriAPIBases
	giriAPIBases = func(d *Downloader, ctx context.Context) []string {
		return []string{"https://api.giri.test"}
	}
	t.Cleanup(func() { giriAPIBases = previous })
	return sourceFixtureDownloader(t, transport)
}

func TestGiriCatalogSearchCategoryAndDetail(t *testing.T) {
	if !validNativeCategory(sourceGiri, "s:十月") || !validNativeCategory(sourceGiri, "y:2026") ||
		validNativeCategory(sourceGiri, "2") || validNativeCategory(sourceGiri, "s:十三月") {
		t.Fatal("Giri 分类白名单错误")
	}
	if canonicalProviderSource("m3u8.girigirilove.com") != sourceGiri ||
		providerSourceForURL("https://akua.girigirilove.com/a/playlist.m3u8") != sourceGiri {
		t.Fatal("Giri 别名/媒体域名未注册")
	}
	if !isLongVideoSource(sourceGiri) || !isBoundedCatalogSource(sourceGiri) {
		t.Fatal("Giri 应走长视频策略与有界缓存")
	}
	downloader := giriFixture(t, func(request *http.Request) (*http.Response, error) {
		query := request.URL.Query()
		switch request.URL.Path {
		case "/api.php/Vod/get_list":
			if query.Get("offset") != "24" || query.Get("limit") != "24" {
				t.Errorf("Giri 分页参数错误: %s", request.URL.RawQuery)
			}
			if query.Get("vod_area") != "十月" || query.Get("vod_name") != "示例" {
				t.Errorf("Giri 分类/搜索参数未透传: %s", request.URL.RawQuery)
			}
			return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"msg":"ok","info":{"offset":24,"limit":24,"total":60,"rows":[
			 {"vod_id":101,"vod_name":"示例番剧","vod_pic":"https://img.test/a.webp","vod_remarks":"更新至13集","vod_blurb":"简介","vod_score":"8.5","vod_area":"十月","vod_year":"2026","vod_time":1798138061}]}}`), nil
		case "/api.php/Vod/get_detail":
			if query.Get("vod_id") != "101" {
				t.Errorf("Giri 详情参数错误: %s", request.URL.RawQuery)
			}
			return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"msg":"ok","info":{"vod_id":101,"vod_name":"示例番剧","vod_pic":"https://img.test/a.webp","vod_remarks":"完结","vod_content":"详情简介","vod_area":"十月","vod_year":"2026","vod_time":"1798138061","vod_play_from":"cht","vod_play_url":"01$https://cdn.test/01/playlist.m3u8#02$https://cdn.test/02/playlist.m3u8"}}`), nil
		}
		t.Fatalf("意外请求 %s", request.URL.Path)
		return nil, errors.New("unexpected")
	})
	items, more, err := downloader.fetchGiriCatalogPage(context.Background(), 2, "s:十月", "示例")
	if err != nil || len(items) != 1 || !more {
		t.Fatalf("Giri 目录失败: %d more=%v %v", len(items), more, err)
	}
	item := items[0]
	if item.ID != "giri:101" || item.Category != "2026年十月" || item.EpisodeCount != 13 || item.OnlineDate == "" {
		t.Fatalf("Giri 目录映射错误: %+v", item)
	}
	if _, _, err := downloader.fetchGiriCatalogPage(context.Background(), 1, "bogus", ""); err == nil {
		t.Fatal("Giri 无效分类应报错")
	}
	drama, chapters, err := downloader.fetchGiriDetail(context.Background(), "101")
	if err != nil || len(chapters) != 2 {
		t.Fatalf("Giri 详情失败: %v", err)
	}
	if drama.ID != "giri:101" || drama.EpisodeCount != 2 ||
		chapters[0].VideoURL != "https://cdn.test/01/playlist.m3u8" ||
		chapters[0].Source != sourceGiri || !strings.Contains(chapters[0].Referer, "girigirilove.com") {
		t.Fatalf("Giri 详情映射错误: %+v %+v", drama, chapters[0])
	}
	if _, _, err := downloader.fetchGiriDetail(context.Background(), "abc"); err == nil {
		t.Fatal("Giri 无效 ID 应报错")
	}
	// 本地缓存兜底分类匹配：季度/年份编码对得上条目 Category。
	native := nativeNormalize(item)
	if !boundedItemMatchesCategory(sourceGiri, "s:十月", native) ||
		!boundedItemMatchesCategory(sourceGiri, "y:2026", native) ||
		boundedItemMatchesCategory(sourceGiri, "s:一月", native) {
		t.Fatal("Giri 缓存分类匹配错误")
	}
}

func TestGiriCoverAddressUsesJpgHost(t *testing.T) {
	// 详情接口返回相对路径：必须落到 jpg 封面主机，不能按 ani 站点基准解析
	// （ani 的上传目录返回 HTML 页面，封面会全坏）。
	if got := giriCoverAddress("upload/vod/20260929-1/a.webp"); got != "https://jpg.girigirilove.com/upload/vod/20260929-1/a.webp" {
		t.Fatalf("相对封面地址解析错误: %q", got)
	}
	// 绝对地址：jpg 保持不变，ani/m3u8 改写到 jpg 主机。
	for _, pic := range []string{
		"https://jpg.girigirilove.com/upload/vod/a.webp",
		"https://ani.girigirilove.com/upload/vod/a.webp",
		"https://m3u8.girigirilove.com/upload/vod/a.webp",
		"https://girigirilove.com/upload/vod/a.webp",
	} {
		if got := giriCoverAddress(pic); got != "https://jpg.girigirilove.com/upload/vod/a.webp" {
			t.Fatalf("封面主机改写错误: %q -> %q", pic, got)
		}
	}
	if got := giriCoverAddress("https://cdn.example.test/poster.webp"); got != "https://cdn.example.test/poster.webp" {
		t.Fatalf("其它封面主机不应被改写: %q", got)
	}
	if got := giriCoverAddress("   "); got != "" {
		t.Fatalf("空封面应返回空串: %q", got)
	}
	row := giriRow{ID: 101, Name: "示例番剧", Pic: "upload/vod/20260929-1/a.webp", Area: "十月", Year: "2026"}
	if drama := giriDramaFromRow(row); drama.Cover != "https://jpg.girigirilove.com/upload/vod/20260929-1/a.webp" || drama.CoverURL != drama.Cover {
		t.Fatalf("详情行封面未改写: %+v", drama)
	}
}
