package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestNativeCategoryPaginationStaysIndependent(t *testing.T) {
	engine := sourceFixtureEngine(t, func(request *http.Request) (*http.Response, error) {
		if !strings.HasPrefix(request.URL.Path, "/api/videos/category/ai-") {
			return nil, errors.New("only catalog JSON is permitted")
		}
		category := request.URL.Path[strings.LastIndex(request.URL.Path, "/")+1:]
		page := request.URL.Query().Get("page")
		count := 24
		if page != "1" {
			count = 1
		}
		rows := make([]map[string]any, count)
		for index := range rows {
			rows[index] = map[string]any{"id": fmt.Sprintf("%s-%s-%d", category, page, index), "title": "合成分类剧集"}
		}
		body, _ := json.Marshal(map[string]any{"data": rows})
		return sourceFixtureResponse(request, 200, string(body)), nil
	})
	for _, input := range []nativeInput{
		{Source: sourceHuangguoAI, Category: "ai-duanju", Page: 1},
		{Source: sourceHuangguoAI, Category: "ai-duanju", Page: 2},
		{Source: sourceHuangguoAI, Category: "ai-manju", Page: 1},
	} {
		if _, err := engine.nativeCatalog(context.Background(), input); err != nil {
			t.Fatal(err)
		}
	}
	short := engine.nativeCached(nativeCatalogKey(sourceHuangguoAI, "ai-duanju", ""))
	comic := engine.nativeCached(nativeCatalogKey(sourceHuangguoAI, "ai-manju", ""))
	if short.Page != 2 || short.HasMore || len(short.Items) != 25 || comic.Page != 1 || !comic.HasMore || len(comic.Items) != 24 {
		t.Fatal("category cursors or entries leaked", short.Page, short.HasMore, len(short.Items), comic.Page, comic.HasMore, len(comic.Items))
	}
	for _, row := range comic.Items {
		if !strings.Contains(row.ID, "ai-manju") {
			t.Fatal("another category was merged into the selected list")
		}
	}
	if len(engine.nativeCached(sourceHuangguoAI).Items) != 49 {
		t.Fatal("source management lost categorized titles")
	}
	restored := &nativeEngine{directory: engine.directory, catalogs: map[string][]nativeDrama{}, catalogStates: map[string]nativeCatalogState{}}
	restored.loadCatalogCache()
	if restored.nativeCached(nativeCatalogKey(sourceHuangguoAI, "ai-duanju", "")).Page != 2 {
		t.Fatal("category position was not persisted")
	}
}

func TestNativeCategoryDiscoveryUsesSourceLinks(t *testing.T) {
	categories := parseHuangguoVideoCategories(`<a href="/videos">全部</a><a href="/videos?category=2&amp;sort=hot"><span>合成分类甲</span></a><a href="/videos?category=5">合成分类乙</a><a href="/videos?category=2">重复</a><a href="/other?category=8">无关</a><a href="/videos?category=../bad">无效</a>`)
	if len(categories) != 2 || categories[0].ID != "2" || categories[0].Name != "合成分类甲" || categories[1].ID != "5" {
		t.Fatal("category discovery included unrelated navigation", categories)
	}
	for _, source := range []string{sourceHongguo, sourceHuangdou, sourceHuangguoAI, sourceHuangguoVideo, sourceCloudFront, sourceEZDMW} {
		if validNativeCategory(source, "../other|source") {
			t.Fatal("invalid category entered a cache namespace")
		}
		if err := nativeAuthorizeInput(nativeInput{Action: "categories", Source: source}); (err == nil) != nativeSourceAvailable(source) {
			t.Fatal("categories ignored edition permissions", source, err)
		}
	}
}

func TestMaccmsCategoriesFromInterfaceClassAndCache(t *testing.T) {
	previous := maccmsAPICandidateBases
	maccmsAPICandidateBases = func(d *Downloader, ctx context.Context, profile maccmsAPIProfile) []string {
		return []string{"https://api.senlin.test/api.php/provide/vod/"}
	}
	t.Cleanup(func() { maccmsAPICandidateBases = previous })
	requests := 0
	engine := sourceFixtureEngine(t, func(request *http.Request) (*http.Response, error) {
		requests++
		if request.URL.Query().Get("ac") != "list" || request.URL.Query().Get("pg") != "1" {
			t.Errorf("分类菜单应请求 ac=list&pg=1: %s", request.URL.RawQuery)
		}
		return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"class":[
		 {"type_id":1,"type_pid":0,"type_name":"电影片"},
		 {"type_id":101,"type_pid":1,"type_name":"动作片"},
		 {"type_id":0,"type_pid":0,"type_name":"无效"},
		 {"type_id":1,"type_pid":0,"type_name":"重复"},
		 {"type_id":2,"type_pid":0,"type_name":" 连续剧 "}]}`), nil
	})
	categories, err := engine.nativeCategories(context.Background(), sourceSenlin, false)
	if err != nil {
		t.Fatal(err)
	}
	// 全部 + 森林时间筛选 3 项 + 接口 class 去重后 3 项（父类 ParentID 为空、子类记录 type_pid）。
	if len(categories) != 7 || categories[0].Name != "全部" ||
		categories[4].ID != "1" || categories[4].Name != "电影片" || categories[4].ParentID != "" ||
		categories[5].ID != "101" || categories[5].ParentID != "1" ||
		categories[6].ID != "2" || categories[6].Name != "连续剧" || categories[6].ParentID != "" {
		t.Fatalf("接口 class 分类解析错误: %+v", categories)
	}
	if requests != 1 {
		t.Fatalf("分类菜单应只请求一次: %d", requests)
	}
	// 二次进入吃缓存，不再发请求。
	cached, err := engine.nativeCategories(context.Background(), sourceSenlin, false)
	if err != nil || len(cached) != len(categories) || requests != 1 {
		t.Fatalf("分类菜单缓存未命中: %v requests=%d err=%v", cached, requests, err)
	}
	// force=true 重新拉接口。
	if _, err := engine.nativeCategories(context.Background(), sourceSenlin, true); err != nil || requests != 2 {
		t.Fatalf("force 未重新拉分类: requests=%d err=%v", requests, err)
	}
	// 采集枚举（allCategories）不吃缓存也不拼时间分类。
	all, err := engine.nativeCategoriesFull(context.Background(), sourceSenlin, false, true)
	if err != nil || len(all) != 4 || requests != 3 {
		t.Fatalf("全量枚举分类错误: %+v requests=%d err=%v", all, requests, err)
	}
	// 落盘版本为 4 且带动态分类，重开后可离线命中。
	restored := &nativeEngine{directory: engine.directory, catalogs: map[string][]nativeDrama{}, catalogStates: map[string]nativeCatalogState{}}
	restored.loadCatalogCache()
	if len(restored.categoryOptions[sourceSenlin]) != 7 {
		t.Fatalf("动态分类未落盘: %+v", restored.categoryOptions[sourceSenlin])
	}
}

func TestLegacyResource404KeepsHealthyEndpoint(t *testing.T) {
	d := legacyFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/api/app/media/info" {
			return sourceFixtureResponse(request, 404, "removed drama"), nil
		}
		return legacyFixtureResponse(request, map[string]any{"list": []legacyTopic{{TopicID: "active", Name: "合成分类"}}}), nil
	})
	d.cfg.Token = "fixture-session"
	d.cfg.InterfaceKey, d.cfg.ParamKey, d.cfg.ParamIV = fixtureLegacyProtocol.InterfaceKey, fixtureLegacyProtocol.ParamKey, fixtureLegacyProtocol.ParamIV
	d.apiBase = d.cfg.APIBase
	var media legacyMedia
	if err := d.fetchAPI(context.Background(), "/api/app/media/info", map[string]string{"id": "removed"}, &media); err == nil {
		t.Fatal("a missing drama was treated as available")
	}
	if d.apiBase != d.cfg.APIBase || len(d.apiFailures) != 0 {
		t.Fatal("one removed drama disabled a healthy API host")
	}
	var topics legacyTopicPage
	if err := d.fetchAPI(context.Background(), "/api/app/media/drama/topics", nil, &topics); err != nil || len(topics.List) != 1 {
		t.Fatal("catalog did not remain usable", err)
	}
}

func TestMaccmsCategoriesFallbackWhenFetchFails(t *testing.T) {
	previous := maccmsAPICandidateBases
	maccmsAPICandidateBases = func(d *Downloader, ctx context.Context, profile maccmsAPIProfile) []string {
		return []string{"https://api.naixx.test/api.php/provide/vod/"}
	}
	t.Cleanup(func() { maccmsAPICandidateBases = previous })
	engine := sourceFixtureEngine(t, func(request *http.Request) (*http.Response, error) {
		return nil, errors.New("线路不通")
	})
	// 本地剧库有分类：菜单拉失败退回 local: 兜底，不报错。
	engine.catalogs[sourceNaixx] = []nativeDrama{
		{ID: "naixx:1", Source: sourceNaixx, Title: "示例甲", Category: "中文字幕"},
		{ID: "naixx:2", Source: sourceNaixx, Title: "示例乙", Category: "中文字幕"},
		{ID: "naixx:3", Source: sourceNaixx, Title: "示例丙", Category: "国产自拍"},
	}
	categories, err := engine.nativeCategories(context.Background(), sourceNaixx, false)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, category := range categories {
		found[category.ID] = true
	}
	if !found["local:中文字幕"] || !found["local:国产自拍"] {
		t.Fatalf("本地分类兜底缺失: %+v", categories)
	}
	// 有缓存菜单时优先退回缓存菜单。
	engine.categoryOptions = map[string][]nativeCategory{
		sourceNaixx: {{Name: "全部"}, {ID: "29", Name: "中文字幕"}},
	}
	categories, err = engine.nativeCategories(context.Background(), sourceNaixx, true)
	if err != nil || len(categories) != 2 || categories[1].ID != "29" {
		t.Fatalf("缓存菜单兜底错误: %+v err=%v", categories, err)
	}
	// 采集枚举拉失败仍报错，不拿兜底冒充全量。
	if _, err := engine.nativeCategoriesFull(context.Background(), sourceNaixx, false, true); err == nil {
		t.Fatal("采集枚举拉失败应报错")
	}
}

func TestModuR18CategoriesSingleTypeNoNetwork(t *testing.T) {
	requests := 0
	engine := sourceFixtureEngine(t, func(request *http.Request) (*http.Response, error) {
		requests++
		return nil, errors.New("不应联网")
	})
	categories, err := engine.nativeCategories(context.Background(), sourceModuR18, false)
	if err != nil || requests != 0 {
		t.Fatalf("里番菜单不应联网: requests=%d err=%v", requests, err)
	}
	real := 0
	for _, category := range categories {
		if category.ID != "" && !strings.HasPrefix(category.ID, "h:") {
			real++
			if category.ID != "6" {
				t.Fatalf("里番菜单应只有 t=6: %+v", categories)
			}
		}
	}
	if real != 1 {
		t.Fatalf("里番菜单应为单类: %+v", categories)
	}
}
