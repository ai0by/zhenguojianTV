package core

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 筛选 P0+P1（2026-12）：MacCMS/Giri 复合编码、远程排序映射、
// 黄剧叠加与边界过滤、缓存桶 key 兼容。合成 fixture，中性标题。

func TestMaccmsCompositeCategoryParseAndGating(t *testing.T) {
	filter, ok := parseSenlinCategory("2+h:168+y:2025+e:1")
	if !ok || filter.typeID != "2" || filter.hours != "168" || filter.year != "2025" || filter.isend != "1" {
		t.Fatalf("复合编码解析错误: %+v ok=%v", filter, ok)
	}
	for _, category := range []string{"", "2", "h:24", "y:2025", "e:0", "2+y:2025", "h:720+e:1", "2+e:0"} {
		if _, ok := parseSenlinCategory(category); !ok {
			t.Errorf("编码 %q 应有效", category)
		}
	}
	for _, category := range []string{
		"y:2025+2", "e:1+y:2025", "2+2", "h:24+h:168", "y:2025+y:2024",
		"e:1+e:0", "y:25", "y:abcd", "e:2", "h:12", "2+", "+2", "2++y:2025",
	} {
		if _, ok := parseSenlinCategory(category); ok {
			t.Errorf("编码 %q 应无效", category)
		}
	}
	// profile flag 门控：黑桃只开 h，y/e 拒绝；奶香香/155/森林不开 e。
	if validNativeCategory(sourceHeitao, "11+y:2025") || validNativeCategory(sourceHeitao, "e:1") {
		t.Error("黑桃 y/e 段应被门控拒绝")
	}
	if !validNativeCategory(sourceHeitao, "11+h:24") {
		t.Error("黑桃 h 段应放行")
	}
	if validNativeCategory(sourceNaixx, "29+e:1") || validNativeCategory(source155, "6+e:1") ||
		validNativeCategory(sourceSenlin, "22+e:1") {
		t.Error("未开 isendFilter 的站 e 段应拒绝")
	}
	if !validNativeCategory(sourceModu, "2+h:168+y:2025+e:1") ||
		!validNativeCategory(sourceChangzhang, "2+h:24+y:2024+e:0") ||
		!validNativeCategory(sourceTaohua, "6+y:2025+e:1") ||
		!validNativeCategory(sourceSenlin, "22+y:2025") {
		t.Error("已开 flag 的站复合编码应放行")
	}
	// 分类白名单只在魔都双源保留：魔都动漫只收普通动漫 1–5 类，
	// 里番/伦理编码拒绝；魔都里番只收 t=6；其他 MacCMS 源不限制。
	if validNativeCategory(sourceModu, "6+y:2025") || validNativeCategory(sourceModu, "39") {
		t.Error("魔都动漫里番/伦理分类应被白名单拒绝")
	}
	if !validNativeCategory(sourceModuR18, "6+y:2025") || validNativeCategory(sourceModuR18, "2") {
		t.Error("魔都里番分类白名单错误")
	}
	if !validNativeCategory(sourceHeitao, "6+h:24") || !validNativeCategory(sourceNaixx, "29") {
		t.Error("其他站源不应做分类过滤")
	}
}

func TestMaccmsCompositeParamsDispatched(t *testing.T) {
	var queries []string
	downloader := senlinFixture(t, []string{"https://api.modu.test/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		queries = append(queries, request.URL.RawQuery)
		return sourceFixtureResponse(request, http.StatusOK,
			`{"code":1,"page":1,"pagecount":1,"total":1,"list":[{"vod_id":101,"vod_name":"示例番剧","type_id":2,"type_name":"日韩动漫","vod_year":"2025"}]}`), nil
	})
	if _, _, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceModu, 1, "2+h:168+y:2025+e:1", ""); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(queries, "&")
	for _, want := range []string{"t=2", "h=168", "year=2025", "isend=1"} {
		if !strings.Contains(joined, want) {
			t.Errorf("魔都复合参数缺 %s: %s", want, joined)
		}
	}
	// 「全部」单次请求路径同样带 year/isend。
	queries = nil
	if _, _, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceModu, 1, "y:2025+e:1", ""); err != nil {
		t.Fatal(err)
	}
	joined = strings.Join(queries, "&")
	if !strings.Contains(joined, "year=2025") || !strings.Contains(joined, "isend=1") {
		t.Errorf("魔都全部路径参数缺 year/isend: %s", joined)
	}
	// 黑桃 y 段在 fetch 层也拒绝，不发请求。
	queries = nil
	if _, _, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceHeitao, 1, "11+y:2025", ""); err == nil {
		t.Fatal("黑桃 y 段 fetch 应报错")
	}
	if len(queries) != 0 {
		t.Errorf("黑桃 y 段不应发请求: %v", queries)
	}
}

func TestNaixxSuggestYearPostFilter(t *testing.T) {
	downloader := senlinFixture(t, []string{"https://naixxzy20.com/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		target := request.URL.String()
		switch {
		case strings.Contains(target, "/index.php/ajax/suggest"):
			return sourceFixtureResponse(request, http.StatusOK, `{"list":[{"id":7},{"id":8}]}`), nil
		case strings.Contains(target, "ac=detail"):
			return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"total":2,"list":[
			 {"vod_id":7,"vod_name":"示例甲","type_id":29,"type_name":"中文字幕","vod_year":"2025"},
			 {"vod_id":8,"vod_name":"示例乙","type_id":29,"type_name":"中文字幕","vod_year":"2024"}]}`), nil
		}
		return nil, errors.New("unexpected " + target)
	})
	items, _, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceNaixx, 1, "y:2025", "示例")
	if err != nil || len(items) != 1 || items[0].ID != "naixx:7" {
		t.Fatalf("奶香香 suggest 年份后过滤错误: items=%v err=%v", items, err)
	}
}

func TestGiriCompositeCategoryAndOrderBy(t *testing.T) {
	if !validNativeCategory(sourceGiri, "s:十月+y:2026") || !validNativeCategory(sourceGiri, "y:2019") ||
		validNativeCategory(sourceGiri, "y:2026+s:十月") || validNativeCategory(sourceGiri, "s:十月+s:一月") ||
		validNativeCategory(sourceGiri, "s:十三月") || validNativeCategory(sourceGiri, "y:26") {
		t.Fatal("Giri 复合编码白名单错误")
	}
	var queries []string
	downloader := giriFixture(t, func(request *http.Request) (*http.Response, error) {
		queries = append(queries, request.URL.RawQuery)
		return sourceFixtureResponse(request, http.StatusOK,
			`{"code":1,"msg":"ok","info":{"total":1,"rows":[{"vod_id":101,"vod_name":"示例番剧","vod_area":"十月","vod_year":"2026"}]}}`), nil
	})
	if _, _, err := downloader.fetchGiriCatalogPageSort(context.Background(), 1, "s:十月+y:2026", "", "views"); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(queries, "&")
	for _, want := range []string{"vod_area=", "vod_year=2026", "orderby=hits"} {
		if !strings.Contains(joined, want) {
			t.Errorf("Giri 参数缺 %s: %s", want, joined)
		}
	}
	for sort, want := range map[string]string{"views": "hits", "score": "score", "heat": "hits_day", "date": "pubdate", "name": "", "": "", "bogus": ""} {
		if got := giriOrderBy(sort); got != want {
			t.Errorf("giriOrderBy(%q) = %q, want %q", sort, got, want)
		}
	}
	// 兜底复合匹配：季度+年份都要对上，排序不影响集合。
	item := nativeDrama{Category: "2026年十月"}
	if !boundedItemMatchesCategory(sourceGiri, "s:十月+y:2026", item) ||
		boundedItemMatchesCategory(sourceGiri, "s:十月+y:2025", item) ||
		boundedItemMatchesCategory(sourceGiri, "s:一月+y:2026", item) {
		t.Fatal("Giri 兜底复合匹配错误")
	}
}

func TestMaccmsYearIsendFallbackNotScanned(t *testing.T) {
	engine := &nativeEngine{
		catalogs: map[string][]nativeDrama{
			sourceModu: {{ID: "modu:1", Source: sourceModu, Title: "示例番剧", Category: "日韩动漫"}},
		},
		catalogStates: map[string]nativeCatalogState{},
		categoryOptions: map[string][]nativeCategory{
			sourceModu: {{ID: "2", Name: "日韩动漫"}},
		},
	}
	if _, found := engine.localCachedFallback(sourceModu, "2+y:2025", "", "", 1); found {
		t.Fatal("带 y 的复合编码不应扫桶兜底")
	}
	if _, found := engine.localCachedFallback(sourceModu, "2+e:1", "", "", 1); found {
		t.Fatal("带 e 的复合编码不应扫桶兜底")
	}
	if _, found := engine.localCachedFallback(sourceModu, "2", "", "", 1); !found {
		t.Fatal("普通分类兜底应可用")
	}
	// 精确桶（在线按参数存的）可用。
	engine.catalogs[nativeCatalogKey(sourceModu, "2+y:2025", "")] =
		[]nativeDrama{{ID: "modu:2", Source: sourceModu, Title: "示例番剧二", Category: "日韩动漫"}}
	cached, found := engine.localCachedFallback(sourceModu, "2+y:2025", "", "", 1)
	if !found || len(cached.Items) != 1 || cached.Items[0].ID != "modu:2" {
		t.Fatalf("精确桶兜底错误: %+v found=%v", cached.Items, found)
	}
}

func TestCatalogSortNormalizeEffectiveAndCacheKey(t *testing.T) {
	for input, want := range map[string]string{
		"": "", "source": "", "bogus": "", "heat": "heat", " views ": "views", "name": "name",
	} {
		if got := normalizeCatalogSort(input); got != want {
			t.Errorf("normalizeCatalogSort(%q) = %q, want %q", input, got, want)
		}
	}
	// 不支持回落默认：MacCMS 无远程排序、本地排序不分桶。
	if effectiveCatalogSort(sourceModu, "views") != "" || effectiveCatalogSort(sourceHongguo, "name") != "" ||
		effectiveCatalogSort(sourceHuangguoAI, "heat") != "" || effectiveCatalogSort(sourceAI2048, "heat") != "" {
		t.Fatal("不支持的 sort 应回落默认")
	}
	if effectiveCatalogSort(sourceHongguo, "heat") != "heat" || effectiveCatalogSort(sourceGiri, "score") != "score" {
		t.Fatal("支持的 sort 应保留")
	}
	// 缓存 key 兼容：空 sort 与旧 key 逐字一致。
	if nativeCatalogKey(sourceModu, "2", "") != "modu|2" || nativeCatalogKey(sourceModu, "", "") != "modu" ||
		nativeCatalogKey(sourceHongguo, "short_play", "bogus") != "hongguo|short_play" {
		t.Fatal("空/非法 sort 的缓存 key 应与旧 key 一致")
	}
	if nativeCatalogKey(sourceHongguo, "short_play", "heat") != "hongguo|short_play|sort:heat" ||
		nativeCatalogKey(sourceGiri, "", "views") != "giri|sort:views" {
		t.Fatal("显式 sort 应独立分桶")
	}
	// 黄豆显式 sort 优先于 order: category，采集编码兼容。
	if huangdouOrderFor("order:new", "heat") != "hot" || huangdouOrderFor("order:hot", "") != "hot" ||
		huangdouOrderFor("", "date") != "new" || huangdouOrderFor("", "") != "" ||
		huangdouOrderFor("order:new", "bogus") != "new" {
		t.Fatal("黄豆 order 解析错误")
	}
	// 红果 feed key 与恢复白名单。
	if hongguoFeedKey("", "short_play", "") != "short_play" ||
		hongguoFeedKey("short_play", "short_play", "") != "category:short_play" ||
		hongguoFeedKey("short_play", "short_play", "heat") != "category:short_play|sort:heat" {
		t.Fatal("红果 feed key 错误")
	}
	if !hongguoFeedKeyKnown("category:comic_series|sort:views") || hongguoFeedKeyKnown("category:comic_series|sort:name") ||
		hongguoFeedKeyKnown("bogus") {
		t.Fatal("红果 feed 恢复白名单错误")
	}
	for sort, want := range map[string]string{"heat": "hot", "views": "play_count", "date": "online_time", "score": "", "": ""} {
		if got := hongguoSortValue(sort); got != want {
			t.Errorf("hongguoSortValue(%q) = %q, want %q", sort, got, want)
		}
	}
}

func TestHuangjuStackedParams(t *testing.T) {
	var queries []string
	body := `{"data":{"items":[
	 {"id":"1","slug":"demo1","title":"示例甲","categories":[{"name":"都市"}]},
	 {"id":"2","slug":"demo2","title":"示例乙","categories":[{"name":"学生"}]},
	 {"id":"3","slug":"demo3","title":"示例丙","category":"偷拍"}
	],"page":1,"pageSize":20,"total":3}}`
	downloader := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		queries = append(queries, request.URL.RawQuery)
		return sourceFixtureResponse(request, http.StatusOK, body), nil
	})
	downloader.cfg.HuangjuAPIURL = "https://huangju-api.test"
	client := downloader.huangjuClient()
	client.mu.Lock()
	client.token = "test-token"
	client.mu.Unlock()

	// category + q + 显式 sort 三者叠加，分类/标题均不再过滤。
	items, _, err := downloader.fetchHuangjuCatalogPageSortBy(context.Background(), 1, "dushi", "示例", "heat")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 || items[0].ID != "huangju:demo1-1" || items[2].ID != "huangju:demo3-3" {
		t.Fatalf("黄剧目录应保留全部条目: %+v", items)
	}
	joined := strings.Join(queries, "&")
	for _, want := range []string{"category=dushi", "q=", "sort=hot"} {
		if !strings.Contains(joined, want) {
			t.Errorf("黄剧叠加参数缺 %s: %s", want, joined)
		}
	}
	// @new/空默认 new；分类内无显式 sort 不带 sort。
	queries = nil
	if _, _, err := downloader.fetchHuangjuCatalogPageSortBy(context.Background(), 1, huangjuNewestCategory, "", ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(queries, "&"), "sort=new") {
		t.Errorf("@new 应默认 sort=new: %v", queries)
	}
	queries = nil
	if _, _, err := downloader.fetchHuangjuCatalogPageSortBy(context.Background(), 1, "dushi", "", "bogus"); err != nil {
		t.Fatal(err)
	}
	joined = strings.Join(queries, "&")
	if strings.Contains(joined, "sort=") || !strings.Contains(joined, "category=dushi") {
		t.Errorf("分类内非法 sort 应回落不带 sort: %s", joined)
	}
	// 分类编码不再做边界过滤：普通 slug 与旧边界 slug 都有效。
	for _, slug := range []string{"dushi", "student-zone", "tanhua", "xue-sheng"} {
		if !validNativeCategory(sourceHuangju, slug) {
			t.Fatalf("黄剧分类 %q 应有效", slug)
		}
	}
}

func TestHuangjuCategoriesAndCachedOptions(t *testing.T) {
	body := `{"data":[
	 {"slug":"dushi","name":"都市"},
	 {"slug":"xuesheng","name":"学生"},
	 {"slug":"student","name":"校园生活"},
	 {"slug":"guzhuang","name":"古装"}
	]}`
	downloader := huangjuTestDownloader(t, body)
	categories, err := downloader.fetchHuangjuCategories(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, entry := range categories {
		seen[entry.ID] = true
	}
	if !seen["xuesheng"] || !seen["student"] || !seen["dushi"] || !seen["guzhuang"] {
		t.Fatalf("黄剧分类表应返回全部分类: %+v", categories)
	}
	// 存量 categoryOptions 缓存原样返回，不再过滤。
	engine := &nativeEngine{
		downloader: downloader,
		categoryOptions: map[string][]nativeCategory{
			sourceHuangju: {
				{Name: "全部"},
				{ID: huangjuNewestCategory, Name: "最新"},
				{ID: "dushi", Name: "都市"},
				{ID: "old", Name: "偷拍"},
			},
		},
	}
	cached, err := engine.nativeCategories(context.Background(), sourceHuangju, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(cached) != 4 {
		t.Fatalf("存量缓存分类应全部保留: %+v", cached)
	}
}

func TestAI2048ViewsAndSearchHeatParams(t *testing.T) {
	var queries []string
	downloader := ai2048Fixture(t, func(request *http.Request) (*http.Response, error) {
		queries = append(queries, request.URL.Path+"?"+request.URL.RawQuery)
		return sourceFixtureResponse(request, http.StatusOK, ai2048CatalogFixture), nil
	})
	if _, _, err := downloader.fetchAI2048CatalogPageSort(context.Background(), 1, "drama:latest", "", "views"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := downloader.fetchAI2048CatalogPageSort(context.Background(), 1, "v:1", "", "views"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := downloader.fetchAI2048CatalogPageSort(context.Background(), 1, "", "示例", "heat"); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(queries, "&")
	if strings.Count(joined, "sortBy=views") != 2 || !strings.Contains(joined, "sortBy=heat") {
		t.Errorf("2048 sort 参数错误: %s", joined)
	}
	// 无显式保持现兼容：drama 热门、搜索 relevance。
	queries = nil
	if _, _, err := downloader.fetchAI2048CatalogPageSort(context.Background(), 1, "drama", "", "bogus"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := downloader.fetchAI2048CatalogPageSort(context.Background(), 1, "", "示例", ""); err != nil {
		t.Fatal(err)
	}
	joined = strings.Join(queries, "&")
	if !strings.Contains(joined, "sortBy=heat") || !strings.Contains(joined, "sortBy=relevance") {
		t.Errorf("2048 默认 sort 兼容错误: %s", joined)
	}
}

func TestYeguoRecommendSortBypassesHome(t *testing.T) {
	var paths []string
	var forms []string
	downloader := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		if request.URL.String() == providerMirrorConfigURL {
			return sourceFixtureResponse(request, http.StatusOK, `{"version":1,"ttl_seconds":3600,"sources":{}}`), nil
		}
		paths = append(paths, request.URL.Path)
		if strings.HasSuffix(request.URL.Path, "/api/theater/exploreList") {
			body, _ := io.ReadAll(request.Body)
			forms = append(forms, string(body))
			return sourceFixtureResponse(request, http.StatusOK, `{"data":{"list":[{"video_id":"1","title":"示例剧"}]}}`), nil
		}
		return sourceFixtureResponse(request, http.StatusOK, `{}`), nil
	})
	items, _, err := downloader.fetchYeguoCatalogPageSort(context.Background(), 1, "", "heat")
	if err != nil || len(items) != 1 {
		t.Fatalf("野果 heat 目录失败: items=%v err=%v", items, err)
	}
	for _, path := range paths {
		if path == "/" {
			t.Fatalf("显式排序不应走首页捷径: %v", paths)
		}
	}
	if !strings.Contains(strings.Join(forms, "&"), "recommend=2") {
		t.Errorf("野果 heat 应 recommend=2: %v", forms)
	}
	forms = nil
	if _, _, err := downloader.fetchYeguoCatalogPageSort(context.Background(), 2, "", "date"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(forms, "&"), "recommend=1") {
		t.Errorf("野果 date 应 recommend=1: %v", forms)
	}
}

func TestPlayletRecommendSortParam(t *testing.T) {
	var forms []string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		forms = append(forms, r.URL.Path+"?"+r.Form.Encode())
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(playletEnvelopeForTest(t,
			`{"data":{"total":1,"page":1,"limit":24,"list":[{"video_id":101,"title":"示例剧甲","cover":"https://example.com/a.jpg","tags":[],"play_count":10}]},"status":1,"msg":""}`)))
	}))
	defer server.Close()
	original := playletCandidateBases
	playletCandidateBases = func(d *Downloader, ctx context.Context, source string) []string {
		return []string{server.URL + "/api.php"}
	}
	defer func() { playletCandidateBases = original }()
	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d := engine.downloader
	d.proxyRouter = &proxyRouter{}
	d.client = server.Client()
	ctx := context.Background()
	if _, _, err := d.fetchPlayletCatalogPageSort(ctx, source91DJ, 1, "", "", "heat"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.fetchPlayletCatalogPageSort(ctx, sourceRelang, 1, "", "", "date"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.fetchPlayletCatalogPageSort(ctx, source91DJ, 1, "", "", ""); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(forms, "&")
	if !strings.Contains(joined, "recommend=2") || !strings.Contains(joined, "recommend=1") {
		t.Errorf("91/热浪 recommend 参数错误: %s", joined)
	}
	if strings.Count(joined, "recommend=") != 2 {
		t.Errorf("空 sort 不应带 recommend: %s", joined)
	}
}

func TestHuangguoAISortParam(t *testing.T) {
	var queries []string
	downloader := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		queries = append(queries, request.URL.RawQuery)
		return sourceFixtureResponse(request, http.StatusOK, `{"data":{"items":[]}}`), nil
	})
	if _, _, err := downloader.fetchHuangguoAICatalogPageSort(context.Background(), 1, "ai-duanju", "date"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := downloader.fetchHuangguoAICatalogPageSort(context.Background(), 1, "ai-duanju", ""); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(queries, "&")
	if !strings.Contains(joined, "sort=new") || !strings.Contains(joined, "sort=hot") {
		t.Errorf("黄果AI sort 参数错误: %s", joined)
	}
}

func TestNaixxSuggestTypeFilterAndWinningBaseReuse(t *testing.T) {
	var detailHosts []string
	downloader := senlinFixture(t, []string{
		"https://dead.naixx.test/api.php/provide/vod/",
		"https://live.naixx.test/api.php/provide/vod/",
	}, func(request *http.Request) (*http.Response, error) {
		target := request.URL.String()
		switch {
		case strings.Contains(target, "/index.php/ajax/suggest"):
			if request.URL.Host == "dead.naixx.test" {
				return nil, errors.New("死线")
			}
			return sourceFixtureResponse(request, http.StatusOK, `{"list":[{"id":7},{"id":8}]}`), nil
		case strings.Contains(target, "ac=detail"):
			detailHosts = append(detailHosts, request.URL.Host)
			return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"total":2,"list":[
			 {"vod_id":7,"vod_name":"示例甲","type_id":29,"type_name":"中文字幕"},
			 {"vod_id":8,"vod_name":"示例乙","type_id":30,"type_name":"国产自拍"}]}`), nil
		}
		return nil, errors.New("unexpected " + target)
	})
	items, _, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceNaixx, 1, "29", "示例")
	if err != nil || len(items) != 1 || items[0].ID != "naixx:7" {
		t.Fatalf("奶香香 suggest 分类过滤错误: items=%v err=%v", items, err)
	}
	if len(detailHosts) != 1 || detailHosts[0] != "live.naixx.test" {
		t.Fatalf("详情应复用 suggest 胜出线路: %v", detailHosts)
	}
}
