package core

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestHuangjuRankingBoardsUseDifferentSort(t *testing.T) {
	queries := []string{}
	downloader := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		if strings.Contains(request.URL.RawQuery, "sort=") {
			queries = append(queries, request.URL.RawQuery)
		}
		return sourceFixtureResponse(request, http.StatusOK, huangjuCatalogFixture(1, 20)), nil
	})
	downloader.cfg.HuangjuAPIURL = "https://huangju-api.test"
	client := downloader.huangjuClient()
	client.mu.Lock()
	client.token = "test-token"
	client.mu.Unlock()
	for _, id := range []string{"huangju-hot", "huangju-new"} {
		board, found := findRankingBoard(id)
		if !found {
			t.Fatalf("榜单 %s 未注册", id)
		}
		page, err := downloader.fetchRankingPage(context.Background(), board, 1)
		if err != nil {
			t.Fatal(err)
		}
		if page.TotalPages != 0 {
			t.Fatalf("黄剧榜不应编造总页数: %+v", page)
		}
		if !page.HasMore {
			t.Fatal("total=2400 时第1页应有下一页")
		}
	}
	if len(queries) != 2 || !strings.Contains(queries[0], "sort=hot") || !strings.Contains(queries[1], "sort=new") {
		t.Fatalf("两榜请求 sort 应不同: %v", queries)
	}
}

func TestRankingRankRenumberAfterDedupe(t *testing.T) {
	items := []Drama{{ID: "huangju:1", Title: "甲"}, {ID: "huangju:1", Title: "甲"}, {ID: "huangju:2", Title: "乙"}}
	page, err := buildHuangjuRanking(items, rankingBoard{Name: "热播榜"}, 2, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || page.Items[0].Rank != 21 || page.Items[1].Rank != 22 {
		t.Fatalf("去重后名次不应跳号: %+v", page.Items)
	}
	page51, err := buildDuanju51Ranking(items, rankingBoard{Name: "热播榜"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if page51.HasMore || page51.TotalPages != 1 || page51.Items[1].Rank != 2 {
		t.Fatalf("51 单页榜口径不对: %+v", page51)
	}
}

func TestGiriComputedRankingSortsByWindowHits(t *testing.T) {
	previous := giriAPIBases
	giriAPIBases = func(d *Downloader, ctx context.Context) []string { return []string{"https://giri.test"} }
	t.Cleanup(func() { giriAPIBases = previous })
	body := `{"code":1,"info":{"total":3,"rows":[` +
		`{"vod_id":1,"vod_name":"甲","vod_hits":100,"vod_hits_day":9,"vod_hits_week":1,"vod_hits_month":1,"vod_time":1700000000},` +
		`{"vod_id":2,"vod_name":"乙","vod_hits":50,"vod_hits_day":1,"vod_hits_week":8,"vod_hits_month":1,"vod_time":1700000000},` +
		`{"vod_id":3,"vod_name":"丙","vod_hits":10,"vod_hits_day":1,"vod_hits_week":1,"vod_hits_month":7,"vod_time":1700000000}]}}`
	downloader := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		if !strings.Contains(request.URL.RawQuery, "limit=500") {
			t.Errorf("Giri 榜应全量拉取 limit=500: %s", request.URL.RawQuery)
		}
		return sourceFixtureResponse(request, http.StatusOK, body), nil
	})
	want := map[string]string{"giri-day": "甲", "giri-week": "乙", "giri-month": "丙"}
	for id, title := range want {
		board, _ := findRankingBoard(id)
		page, err := downloader.fetchRankingPage(context.Background(), board, 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Items) != 3 || page.Items[0].Drama.Title != title || page.Items[0].Rank != 1 {
			t.Fatalf("%s 排序不对: %+v", id, page.Items)
		}
		if !strings.Contains(page.UpdatedText, "全库 3 条") {
			t.Fatalf("%s 口径未明示: %q", id, page.UpdatedText)
		}
	}
}

func TestModuLibraryRankingIsolationAndSort(t *testing.T) {
	downloader := &Downloader{}
	rows := map[string][]nativeDrama{}
	for i := 0; i < 120; i++ {
		rows[sourceModu] = append(rows[sourceModu], nativeDrama{
			ID: fmt.Sprintf("modu:%d", i), Source: sourceModu, SourceID: fmt.Sprint(i),
			Title: fmt.Sprintf("番剧%d", i), Category: "日韩动漫",
			Views: fmt.Sprint(i * 10), OnlineDate: time.Now().Format("2006-01-02"),
		})
		rows[sourceModuR18] = append(rows[sourceModuR18], nativeDrama{
			ID: fmt.Sprintf("modu-r18:%d", i), Source: sourceModuR18, SourceID: fmt.Sprint(i),
			Title: fmt.Sprintf("里番%d", i), Category: "里番动漫",
			Views: fmt.Sprint(i * 10), OnlineDate: time.Now().Format("2006-01-02"),
		})
	}
	// 串源污染行：Source 不属于当前榜单源，必须被挡（与分类白名单无关）。
	rows[sourceModu] = append(rows[sourceModu], nativeDrama{
		ID: "modu:9999", Source: sourceModuR18, Title: "污染", Category: "里番动漫", Views: "999999",
	})
	rows[sourceModuR18] = append(rows[sourceModuR18], nativeDrama{
		ID: "modu-r18:9999", Source: sourceModu, Title: "污染", Category: "日韩动漫", Views: "999999",
	})
	downloader.rankingLibrary = func(source string) []nativeDrama { return rows[source] }
	for _, id := range []string{"modu-views", "modu-r18-views", "modu-recent"} {
		board, found := findRankingBoard(id)
		if !found {
			t.Fatalf("榜单 %s 未注册", id)
		}
		page, err := downloader.fetchRankingPage(context.Background(), board, 1)
		if err != nil {
			t.Fatal(err)
		}
		if page.Items[0].Drama.Title == "污染" {
			t.Fatalf("%s 串源污染未挡: %+v", id, page.Items[0])
		}
		if !strings.Contains(page.Items[0].Metric, "总播放量") {
			t.Fatalf("%s metric 不对: %q", id, page.Items[0].Metric)
		}
		if !page.HasMore || page.TotalPages != 5 {
			t.Fatalf("%s 分页口径不对: hasMore=%v totalPages=%d", id, page.HasMore, page.TotalPages)
		}
	}
	r18, _ := findRankingBoard("modu-r18-views")
	if r18.Source != sourceModuR18 {
		t.Fatal("里番榜必须挂黑洞源 modu-r18，靠可见集隔离")
	}
}
