package core

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

const senlinPageFixture = `{"code":1,"msg":"ok","page":1,"pagecount":3,"limit":20,"total":50,"list":[
 {"vod_id":101,"vod_name":"示例视频甲","type_id":22,"type_name":"剧情","vod_pic":"https://img.test/a.jpg","vod_play_from":"slm3u8"},
 {"vod_id":102,"vod_name":"示例视频乙","type_id":29,"type_name":"都市","vod_pic":"https://img.test/b.jpg","vod_play_from":"slm3u8"},
 {"vod_id":103,"vod_name":"示例视频丙","type_id":31,"type_name":"悬疑","vod_pic":"https://img.test/c.jpg","vod_play_from":"slm3u8"}
]}`

func TestSenlinOnlineFilterParams(t *testing.T) {
	var queries []string
	downloader := senlinFixture(t, []string{"https://api.senlin.test/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		queries = append(queries, request.URL.RawQuery)
		return sourceFixtureResponse(request, http.StatusOK, senlinPageFixture), nil
	})
	// 森林 wd+t 返回空（searchNoType）：搜索不带 t，靠本地按分类
	// 后过滤；h/wd 仍下发。目录带 t+h 在线筛选。
	searchItems, _, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceSenlin, 1, "22+h:168", "示例")
	if err != nil {
		t.Fatal(err)
	}
	if len(searchItems) != 1 || searchItems[0].ID != "senlin:101" {
		t.Fatalf("森林分类内搜索后过滤错误: %+v", searchItems)
	}
	searchQueries := strings.Join(queries, "&")
	if strings.Contains(searchQueries, "t=22") {
		t.Errorf("森林搜索不应带 t: %s", searchQueries)
	}
	queries = nil
	if _, _, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceSenlin, 1, "22+h:168", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceSenlin, 1, "h:24", ""); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(queries, "&")
	for _, want := range []string{"ac=list", "pagesize=100", "t=22", "h=168", "h=24"} {
		if !strings.Contains(joined, want) {
			t.Errorf("在线筛选参数缺 %s: %s", want, joined)
		}
	}
	if !strings.Contains(searchQueries, "h=168") || !strings.Contains(searchQueries, "wd=") {
		t.Errorf("森林搜索参数缺 h/wd: %s", searchQueries)
	}
	for _, bad := range []string{"h:1", "22+23", "abc"} {
		if validNativeCategory(sourceSenlin, bad) {
			t.Errorf("分类 %q 应无效", bad)
		}
	}
	for _, good := range []string{"29", "29+h:24", "h:720", "22+h:24"} {
		if !validNativeCategory(sourceSenlin, good) {
			t.Errorf("分类 %q 应有效（森林无分类白名单）", good)
		}
	}
}

func TestAI2048LocalCatalogCachePruneAndFallback(t *testing.T) {
	engine := &nativeEngine{
		catalogs:      map[string][]nativeDrama{},
		catalogStates: map[string]nativeCatalogState{},
	}
	long := strings.Repeat("述", 500)
	for bucket := 0; bucket < 20; bucket++ {
		key := fmt.Sprintf("2048ai|v:%d", bucket)
		items := make([]nativeDrama, 0, 500)
		for index := 0; index < 500; index++ {
			items = append(items, nativeDrama{
				ID: fmt.Sprintf("2048ai:v%d", bucket*1000+index), Source: sourceAI2048,
				Title: "示例", Category: ai2048Categories[3].Name, Description: long,
			})
		}
		engine.catalogs[key] = items
		engine.catalogStates[key] = nativeCatalogState{UpdatedAt: time.Now().Add(time.Duration(bucket) * time.Minute)}
	}
	engine.pruneLocalCatalogCacheLocked()
	total := 0
	for key, items := range engine.catalogs {
		if len(items) > localCatalogBucketCap {
			t.Fatalf("桶 %s 超上限 %d", key, len(items))
		}
		total += len(items)
		if len([]rune(items[0].Description)) > localCatalogDescMaxRunes {
			t.Fatal("简介未截断")
		}
	}
	if total > localCatalogSourceCap {
		t.Fatalf("总量超上限 %d", total)
	}
	if _, found := engine.catalogs["2048ai|v:0"]; found {
		t.Fatal("最旧桶应先淘汰")
	}
	cached, found := engine.localCachedFallback(sourceAI2048, ai2048Categories[3].ID, "", "", 1)
	if !found || len(cached.Items) == 0 || cached.Warning == "" {
		t.Fatalf("离线目录兜底失败 %+v", cached)
	}
	search, found := engine.localCachedFallback(sourceAI2048, ai2048Categories[3].ID, "", "示例", 1)
	if found || len(search.Items) != 0 {
		t.Fatal("搜索不再回退本地缓存")
	}
	if catalogFreshTTL(sourceAI2048) != 6*time.Hour || catalogFreshTTL(sourceSenlin) != 6*time.Hour || catalogFreshTTL(sourceHongguo) != nativeCatalogTTL {
		t.Fatal("TTL 策略错误")
	}
}

func TestAI2048SearchWithinCategoryOnline(t *testing.T) {
	var rawQuery string
	downloader := ai2048Fixture(t, func(request *http.Request) (*http.Response, error) {
		rawQuery = request.URL.RawQuery
		body := `{"code":200,"data":{"items":[{"id":202,"contentType":"video","title":"示例单视频","categoryId":27,"categoryName":"每日更新"}],"total":1,"page":1,"size":24,"totalPages":1}}`
		return sourceFixtureResponse(request, http.StatusOK, body), nil
	})
	items, _, err := downloader.fetchAI2048CatalogPage(context.Background(), 1, "v:27", "示例")
	if err != nil || len(items) != 1 {
		t.Fatalf("分类内搜索失败 %v", err)
	}
	if !strings.Contains(rawQuery, "contentType=video") || !strings.Contains(rawQuery, "categoryId=27") {
		t.Errorf("分类参数未透传接口: %s", rawQuery)
	}
	if items[0].Category != "原创精选·每日更新" {
		t.Errorf("分类名未对齐菜单: %q", items[0].Category)
	}
	if !validNativeCategory(sourceAI2048, "drama:latest") {
		t.Error("短剧最新分类应有效")
	}
}

func TestSenlinBoundedLocalCatalogCacheLRUAndFallback(t *testing.T) {
	engine := &nativeEngine{
		directory:     t.TempDir(),
		catalogs:      map[string][]nativeDrama{},
		catalogStates: map[string]nativeCatalogState{},
		categoryOptions: map[string][]nativeCategory{
			sourceSenlin: {{ID: "22", Name: "国产色情"}},
		},
	}
	long := strings.Repeat("述", 500)
	base := time.Now().Add(-time.Hour)
	for bucket := 0; bucket < 20; bucket++ {
		key := fmt.Sprintf("senlin|%d", bucket)
		items := make([]nativeDrama, 0, 500)
		for index := 0; index < 500; index++ {
			items = append(items, nativeDrama{
				ID: fmt.Sprintf("senlin:%d", bucket*1000+index), Source: sourceSenlin,
				Title: "示例", Category: "国产色情", Description: long,
			})
		}
		engine.catalogs[key] = items
		// 更新时间与访问时间反序：LRU 应按访问时间淘汰，桶 19 最久未访问。
		engine.catalogStates[key] = nativeCatalogState{
			UpdatedAt:  base.Add(time.Duration(bucket) * time.Minute),
			AccessedAt: base.Add(time.Duration(19-bucket) * time.Minute),
		}
	}
	engine.pruneLocalCatalogCacheLocked()
	total := 0
	for key, items := range engine.catalogs {
		if len(items) > localCatalogBucketCap {
			t.Fatalf("桶 %s 超上限 %d", key, len(items))
		}
		total += len(items)
		if len([]rune(items[0].Description)) > localCatalogDescMaxRunes {
			t.Fatal("简介未截断")
		}
	}
	if total > localCatalogSourceCap {
		t.Fatalf("森林总量超上限 %d", total)
	}
	if _, found := engine.catalogs["senlin|19"]; found {
		t.Fatal("LRU 应先淘汰最久未访问的桶")
	}
	if _, found := engine.catalogs["senlin|0"]; !found {
		t.Fatal("最近访问的桶不应被淘汰")
	}
	// 读缓存刷新访问时间（LRU），且新鲜期内可直接命中。
	before := engine.catalogStates["senlin|0"].AccessedAt
	if cached := engine.nativeCached("senlin|0"); len(cached.Items) == 0 {
		t.Fatal("森林应能读有界本地目录缓存")
	}
	if !engine.catalogStates["senlin|0"].AccessedAt.After(before) {
		t.Fatal("读缓存应刷新 LRU 访问时间")
	}
	// 在线失败离线回退：只有目录页给缓存并带提示；搜索不再离线兜底。
	cached, found := engine.localCachedFallback(sourceSenlin, "22", "", "", 1)
	if !found || len(cached.Items) == 0 || cached.Warning == "" {
		t.Fatalf("森林离线目录兜底失败 %+v", cached)
	}
	search, found := engine.localCachedFallback(sourceSenlin, "22", "", "示例", 1)
	if found || len(search.Items) != 0 {
		t.Fatal("森林搜索不再回退本地缓存")
	}
	// 在线目录页落盘进有界缓存（合并旧页后仍封顶）。
	result := nativeCatalogResult{
		Items: []nativeDrama{{ID: "senlin:999999", Source: sourceSenlin, Title: "在线条目", Category: "国产色情"}},
		Page:  1,
	}
	if err := engine.saveCatalogCache("senlin|22", &result); err != nil {
		t.Fatal(err)
	}
	if len(engine.catalogs["senlin|22"]) == 0 || len(engine.catalogs["senlin|22"]) > localCatalogBucketCap {
		t.Fatal("森林目录页应落盘且不超桶上限")
	}
	if !isBoundedCatalogSource("senlin|22") || !isBoundedCatalogSource("2048ai|v:13") ||
		isBoundedCatalogSource(sourceHongguo) {
		t.Fatal("有界缓存站源判定错误")
	}
	// 森林条目仍不吸入本地剧库，避免本地筛选混入在线结果。
	if changed, err := engine.absorbDramas(sourceSenlin, result.Items); err != nil || changed != 0 {
		t.Fatalf("森林条目不应吸入本地剧库 changed=%d err=%v", changed, err)
	}
}

func TestSnapshotBaseBucketExemptFromBoundedPrune(t *testing.T) {
	engine := &nativeEngine{
		catalogs:      map[string][]nativeDrama{},
		catalogStates: map[string]nativeCatalogState{},
	}
	base := make([]nativeDrama, 0, 1500)
	for index := 0; index < 1500; index++ {
		base = append(base, nativeDrama{
			ID: "modu:" + itoaForTest(index+1), Source: sourceModu, Title: "示例番剧",
		})
	}
	engine.catalogs[sourceModu] = base
	category := make([]nativeDrama, 0, 500)
	for index := 0; index < 500; index++ {
		category = append(category, nativeDrama{
			ID: "modu:" + itoaForTest(index+1), Source: sourceModu, Title: "示例番剧",
		})
	}
	engine.catalogs["modu|2"] = category
	engine.pruneLocalCatalogCacheLocked()
	if len(engine.catalogs[sourceModu]) != 1500 {
		t.Fatalf("快照基础桶不应被 400 上限截断: %d", len(engine.catalogs[sourceModu]))
	}
	if len(engine.catalogs["modu|2"]) > localCatalogBucketCap {
		t.Fatalf("分类桶仍应封顶: %d", len(engine.catalogs["modu|2"]))
	}
}
