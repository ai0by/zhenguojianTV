package core

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func senlinFixture(t *testing.T, bases []string, transport sourceFixtureTransport) *Downloader {
	t.Helper()
	previous := maccmsAPICandidateBases
	maccmsAPICandidateBases = func(d *Downloader, ctx context.Context, profile maccmsAPIProfile) []string {
		return bases
	}
	t.Cleanup(func() { maccmsAPICandidateBases = previous })
	return sourceFixtureDownloader(t, transport)
}

const senlinPageFixture = `{"code":1,"msg":"ok","page":1,"pagecount":3,"limit":20,"total":50,"list":[
 {"vod_id":101,"vod_name":"示例视频甲","type_id":22,"type_name":"国产色情","vod_pic":"https://img.test/a.jpg","vod_play_from":"slm3u8"},
 {"vod_id":102,"vod_name":"示例视频乙","type_id":29,"type_name":"强奸乱伦","vod_pic":"https://img.test/b.jpg","vod_play_from":"slm3u8"},
 {"vod_id":103,"vod_name":"示例视频丙","type_id":31,"type_name":"萝莉少女","vod_pic":"https://img.test/c.jpg","vod_play_from":"slm3u8"}
]}`

func TestSenlinCatalogIncludesAllCategories(t *testing.T) {
	downloader := senlinFixture(t, []string{"https://api.senlin.test/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		if request.URL.Path != "/api.php/provide/vod/" {
			t.Fatalf("意外请求 %s", request.URL.Path)
		}
		if request.URL.Query().Get("ac") != "list" ||
			request.URL.Query().Get("pagesize") != "100" {
			t.Errorf("首屏目录参数错误（应 ac=list 轻量+pagesize=100）: %s", request.URL.RawQuery)
		}
		return sourceFixtureResponse(request, http.StatusOK, senlinPageFixture), nil
	})
	items, more, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceSenlin, 1, "", "")
	if err != nil {
		t.Fatalf("目录失败: %v", err)
	}
	if len(items) != 3 || !more {
		t.Fatalf("森林无分类白名单，应全部保留: %d more=%v", len(items), more)
	}
	if items[0].ID != "senlin:101" || items[0].Category != "国产色情" {
		t.Errorf("映射错误: %+v", items[0])
	}
	if _, _, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceSenlin, 1, "29", ""); err != nil {
		t.Fatalf("森林分类 29 不应被拒绝: %v", err)
	}
}

func TestSenlinSearchAndDetail(t *testing.T) {
	downloader := senlinFixture(t, []string{"https://api.senlin.test/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		query := request.URL.Query()
		switch {
		case query.Get("wd") != "":
			if query.Get("wd") != "示例" {
				t.Errorf("搜索词未透传: %s", request.URL.RawQuery)
			}
			return sourceFixtureResponse(request, http.StatusOK, senlinPageFixture), nil
		case query.Get("ids") == "101":
			return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"total":1,"list":[{"vod_id":101,"vod_name":"示例视频甲","type_id":22,"type_name":"国产色情","vod_pic":"https://img.test/a.jpg","vod_play_from":"slm3u8","vod_play_url":"在线播放$https://cdn.test/a/index.m3u8"}]}`), nil
		case query.Get("ids") == "102":
			return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"total":1,"list":[{"vod_id":102,"vod_name":"示例视频乙","type_id":29,"type_name":"强奸乱伦","vod_play_url":"在线播放$https://cdn.test/b/index.m3u8"}]}`), nil
		}
		t.Fatalf("意外请求 %s", request.URL.RawQuery)
		return nil, errors.New("unexpected")
	})
	items, _, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceSenlin, 1, "", "示例")
	if err != nil || len(items) != 3 {
		t.Fatalf("搜索应返回全部结果: %d %v", len(items), err)
	}
	drama, chapters, err := downloader.fetchMaccmsAPIDetail(context.Background(), sourceSenlin, "101")
	if err != nil || len(chapters) != 1 {
		t.Fatalf("详情失败: %v", err)
	}
	if drama.ID != "senlin:101" || chapters[0].VideoURL != "https://cdn.test/a/index.m3u8" || chapters[0].Source != sourceSenlin {
		t.Errorf("详情映射错误: %+v %+v", drama, chapters[0])
	}
	if _, chapters, err := downloader.fetchMaccmsAPIDetail(context.Background(), sourceSenlin, "102"); err != nil || len(chapters) != 1 {
		t.Fatalf("森林分类 29 详情不应被拒绝: %v", err)
	}
}

func TestSenlinLineSwitch(t *testing.T) {
	var hosts []string
	downloader := senlinFixture(t, []string{
		"https://bad.senlin.test/api.php/provide/vod/",
		"https://good.senlin.test/api.php/provide/vod/",
	}, func(request *http.Request) (*http.Response, error) {
		hosts = append(hosts, request.URL.Host)
		if strings.HasPrefix(request.URL.Host, "bad.") {
			return sourceFixtureResponse(request, http.StatusBadGateway, "bad"), nil
		}
		if request.Header.Get("Origin") != "https://good.senlin.test" {
			t.Errorf("Origin 未随线路: %q", request.Header.Get("Origin"))
		}
		return sourceFixtureResponse(request, http.StatusOK, senlinPageFixture), nil
	})
	items, _, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceSenlin, 1, "22", "")
	if err != nil || len(items) != 3 {
		t.Fatalf("线路切换失败: %d %v", len(items), err)
	}
	// 首屏稀疏补页会再请求一页，线路顺序仍是坏线先失败、好线顶上。
	if len(hosts) < 2 || !strings.HasPrefix(hosts[0], "bad.") || !strings.HasPrefix(hosts[1], "good.") {
		t.Fatalf("线路切换顺序错误: %v", hosts)
	}
	downloader.providerMu.Lock()
	remembered := downloader.providerHosts[sourceSenlin]
	downloader.providerMu.Unlock()
	if remembered != "https://good.senlin.test" {
		t.Errorf("成功线路未记住: %q", remembered)
	}
}

func TestSenlinRegistration(t *testing.T) {
	if canonicalProviderSource("senlinzy.com") != sourceSenlin {
		t.Fatal("域名别名未注册")
	}
	if providerSourceForURL("https://slapibf.com/api.php/provide/vod/") != sourceSenlin {
		t.Fatal("接口域名识别未注册")
	}
	previousBuild := buildAllSources
	buildAllSources = "true"
	defer func() { buildAllSources = previousBuild }()
	found := false
	for _, source := range CatalogSnapshotSources() {
		if source == sourceSenlin {
			found = true
		}
	}
	if !found {
		t.Fatal("森林资源应进目录快照")
	}
	profile, found := maccmsAPIProfileFor(sourceSenlin)
	if !found || profile.siteBase != "https://senlinzy.com" {
		t.Fatalf("森林 profile 注册错误: %+v", profile)
	}
	// 森林无分类白名单：任意数字分类编码都有效（魔都双源仍保留白名单）。
	for _, id := range []string{"22", "29", "47", "h:720", "22+h:24"} {
		if !validNativeCategory(sourceSenlin, id) {
			t.Fatalf("分类 %q 应有效", id)
		}
	}
	for _, id := range []string{"abc", "22+23", "h:1"} {
		if validNativeCategory(sourceSenlin, id) {
			t.Fatalf("非法编码 %q 应无效", id)
		}
	}
}

func TestSenlinCoverRefererAndRepair(t *testing.T) {
	downloader := senlinFixture(t, []string{"https://api.senlin.test/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		if request.URL.Query().Get("ids") != "101" {
			t.Fatalf("修复请求参数错误: %s", request.URL.RawQuery)
		}
		return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"total":1,"list":[{"vod_id":101,"vod_name":"示例视频甲","type_id":22,"type_name":"国产色情","vod_pic":"https://img.test/fresh.jpg"}]}`), nil
	})
	if got := nativeCoverReferer(downloader, sourceSenlin, "https://img.test/old.jpg"); got != "https://senlinzy.com/" {
		t.Fatalf("封面 Referer 应为站点域名: %q", got)
	}
	address, err := downloader.nativeCoverAddress(context.Background(), nativeDrama{ID: "senlin:101", Source: sourceSenlin})
	if err != nil || address != "https://img.test/fresh.jpg" {
		t.Fatalf("封面修复重取失败: %q %v", address, err)
	}
}

func TestCoverDownloadRetriesOnce(t *testing.T) {
	attempts := 0
	downloader := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		attempts++
		if request.Header.Get("Referer") != "https://senlinzy.com/" {
			t.Errorf("封面 Referer 错误: %q", request.Header.Get("Referer"))
		}
		if attempts == 1 {
			return sourceFixtureResponse(request, http.StatusBadGateway, "bad gateway"), nil
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("\xff\xd8\xff\xe0synthetic")), ContentLength: 13, Request: request}, nil
	})
	cache := newNativeCoverCache(t.TempDir(), downloader)
	path, err := cache.loadAddress(context.Background(), nativeDrama{ID: "senlin:101", Source: sourceSenlin, Cover: "https://img.test/a.jpg"}, false)
	if err != nil || path == "" || attempts != 2 {
		t.Fatalf("封面重试失败: path=%q attempts=%d err=%v", path, attempts, err)
	}
}

func TestNewMaccmsProfilesFilterAndDefaults(t *testing.T) {
	// 155：无分类/标题内容过滤，搜索不下发 t，按选中分类在本地匹配。
	downloader := senlinFixture(t, []string{"https://api.155.test/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		query := request.URL.Query()
		if query.Get("wd") != "" && query.Get("t") != "" {
			t.Errorf("155 搜索不应带 t: %s", request.URL.RawQuery)
		}
		return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"total":3,"list":[
		 {"vod_id":1,"vod_name":"示例甲","type_id":38,"type_name":"女优明星"},
		 {"vod_id":2,"vod_name":"示例乙","type_id":12,"type_name":"萝莉少女"},
		 {"vod_id":3,"vod_name":"学生示例丙","type_id":38,"type_name":"女优明星"}]}`), nil
	})
	items, _, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), source155, 1, "38", "示例")
	// 搜索不下发 t，按选中分类 type_id 在本地匹配；无标题内容过滤，
	// type_id=38 的两条都保留。
	if err != nil || len(items) != 2 || items[0].ID != "zy155:1" || items[1].ID != "zy155:3" {
		t.Fatalf("155 搜索分类本地匹配失败: %v %v", items, err)
	}
	// 厂长：未选分类不带 t（全部类型）且目录走 ac=detail（list 无封面）。
	downloader = senlinFixture(t, []string{"https://api.cz.test/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		query := request.URL.Query()
		if query.Get("t") != "" || query.Get("ac") != "detail" {
			t.Errorf("厂长默认参数错误: %s", request.URL.RawQuery)
		}
		return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"total":1,"list":[
		 {"vod_id":9,"vod_name":"示例短剧","type_id":5,"type_name":"短剧","vod_pic":"https://img.test/c.jpg"}]}`), nil
	})
	items, _, err = downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceChangzhang, 1, "", "")
	if err != nil || len(items) != 1 {
		t.Fatalf("厂长目录失败: %v %v", items, err)
	}
	// 奶香香：搜索走 suggest + detail，无分类/标题内容过滤，结果全部保留。
	downloader = senlinFixture(t, []string{"https://api.nxx.test/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		if strings.Contains(request.URL.Path, "suggest") {
			return sourceFixtureResponse(request, http.StatusOK, `{"list":[{"id":7},{"id":8}]}`), nil
		}
		return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"total":2,"list":[
		 {"vod_id":7,"vod_name":"示例甲","type_id":29,"type_name":"中文字幕"},
		 {"vod_id":8,"vod_name":"示例乙","type_id":32,"type_name":"强奸乱伦"}]}`), nil
	})
	items, _, err = downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceNaixx, 1, "", "示例")
	if err != nil || len(items) != 2 || items[0].ID != "naixx:7" || items[1].ID != "naixx:8" {
		t.Fatalf("奶香香 suggest 应返回全部结果: %v %v", items, err)
	}
	// 默认构建（ALL_SOURCES=false）：厂长/155/奶香香均不进快照；
	// ALL_SOURCES=true 时 155/奶香香进快照，厂长始终只走在线目录。
	for _, source := range CatalogSnapshotSources() {
		if source == source155 || source == sourceNaixx || source == sourceChangzhang {
			t.Fatalf("%s 不应进快照", source)
		}
	}
}

func TestStripForeignAdSegments(t *testing.T) {
	var builder strings.Builder
	builder.WriteString("#EXTM3U\n#EXT-X-TARGETDURATION:6\n")
	for i := 0; i < 3; i++ {
		builder.WriteString("#EXT-X-DISCONTINUITY\n#EXTINF:5.0,\nhttps://cdn.test/ad/10080kb/a.ts\n")
	}
	for i := 0; i < 20; i++ {
		builder.WriteString("#EXTINF:3.0,\nhttps://cdn.test/main/3000k/b.ts\n")
	}
	builder.WriteString("#EXT-X-ENDLIST\n")
	out := stripSenlinSpliceSegments(builder.String())
	if strings.Contains(out, "10080kb") || strings.Count(out, "b.ts") != 20 {
		t.Fatalf("异目录广告段未剥离: %s", out)
	}
}

func TestHeitaoRegistrationAndExcludedCategory(t *testing.T) {
	profile, found := maccmsAPIProfileFor(sourceHeitao)
	if !found || profile.siteBase != "https://heitaodj.com" {
		t.Fatalf("黑桃 profile 注册错误: %+v", profile)
	}
	if !validNativeCategory(sourceHeitao, "64") {
		t.Fatal("黑桃无分类白名单，分类 64 应有效")
	}
	if canonicalProviderSource("zy.heitaodj.com") != sourceHeitao ||
		canonicalProviderSource("heitaodj10.com") != sourceHeitao ||
		canonicalProviderSource("zy.djqiepian.app") != sourceHeitao ||
		canonicalProviderSource("play.djqiepian.app") != sourceHeitao {
		t.Fatal("黑桃域名别名未注册")
	}
	if providerSourceForURL("https://zy.djqiepian.app/api.php/provide/vod/") != sourceHeitao ||
		providerSourceForURL("https://play.djqiepian.app/vod/1/index.m3u8") != sourceHeitao ||
		providerSourceForURL("https://vod.djqiepian.app/20261220/a/1.jpg") != sourceHeitao {
		t.Fatal("黑桃媒体域名识别未注册")
	}
	if len(profile.builtins) != 5 || profile.builtins[0] != "https://zy.djqiepian.app" ||
		profile.builtins[1] != "https://zy.heitaodj.com" {
		t.Fatalf("黑桃线路池顺序错误: %v", profile.builtins)
	}
	// 黑桃换域（2026-12）：接口与播放/封面不同域，媒体地址统一改写到 play。
	if got := rewriteMaccmsAPIMediaHost(sourceHeitao, "https://vod.djqiepian.app/vod/t-1/ep-1/index.m3u8?x=1"); got != "https://play.djqiepian.app/vod/t-1/ep-1/index.m3u8?x=1" {
		t.Fatalf("黑桃媒体域名改写错误: %q", got)
	}
	if got := rewriteMaccmsAPIMediaHost(sourceHeitao, "https://play.djqiepian.app/vod/t-1/ep-1/index.m3u8"); got != "https://play.djqiepian.app/vod/t-1/ep-1/index.m3u8" {
		t.Fatalf("已可达域名不应被改写: %q", got)
	}
	// 四站内置池只校验结构不变量（非空、条目合法、无重复），并确认保留反代模板
	// 兜底；不锁定具体条数/顺序——远程配置换域名后同步内置池无需改用例。
	for _, source := range []string{sourceSenlin, source155, sourceNaixx, sourceChangzhang} {
		pool, ok := maccmsAPIProfileFor(source)
		if !ok {
			t.Fatalf("%s profile 未注册", source)
		}
		assertBuiltinMirrorPool(t, source, pool.builtins)
	}
	for _, source := range []string{sourceSenlin, source155, sourceNaixx} {
		pool, _ := maccmsAPIProfileFor(source)
		hasProxy := false
		for _, origin := range pool.builtins {
			if isMaccmsAPIProxyTemplate(origin) {
				hasProxy = true
				break
			}
		}
		if !hasProxy {
			t.Fatalf("%s 内置池缺少反代模板兜底: %v", source, pool.builtins)
		}
	}
	downloader := senlinFixture(t, []string{"https://api.heitao.test/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"total":2,"list":[{"vod_id":201,"vod_name":"示例短剧甲","type_id":17,"type_name":"都市其他","vod_pic":"https://img.test/a.jpg"},{"vod_id":202,"vod_name":"示例短剧乙","type_id":64,"type_name":"校园爱情","vod_pic":"https://img.test/b.jpg"}]}`), nil
	})
	items, _, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceHeitao, 1, "", "")
	if err != nil || len(items) != 2 || items[0].ID != "heitao:201" || items[1].ID != "heitao:202" {
		t.Fatalf("黑桃目录应保留全部分类: %d %v", len(items), err)
	}
}

func TestChangzhangStringPageFields(t *testing.T) {
	// 厂长 page/limit 返回字符串，写死 int 时整站解析失败目录恒空。
	downloader := senlinFixture(t, []string{"https://api.cz.test/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"msg":"数据列表","page":"1","pagecount":1693,"limit":"20","total":33848,"list":[
		 {"vod_id":150884,"vod_name":"示例短剧","type_id":503,"type_name":"反转爽文","vod_pic":"https://img.test/c.jpg","vod_play_url":"第1集$https://cdn.test/e1.m3u8#第2集$https://cdn.test/e2.m3u8"}]}`), nil
	})
	items, more, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceChangzhang, 1, "", "")
	if err != nil || len(items) != 1 || !more {
		t.Fatalf("厂长字符串分页解析失败: %d more=%v %v", len(items), more, err)
	}
	// 列表行自带 vod_play_url 时集数直接按分集数下发（不再点进详情才变）。
	if items[0].EpisodeCount != 2 {
		t.Fatalf("厂长列表集数未带出: %+v", items[0])
	}
	// 全部 43 个分类（6 父类 + 37 子类）都要能筛，不能只剩短剧。
	profile, found := maccmsAPIProfileFor(sourceChangzhang)
	if !found || profile.siteBase != "https://www.changzhang.tv" {
		t.Fatalf("厂长 profile 注册错误: %+v", profile)
	}
	if profile.defaultTypeID != "" {
		t.Fatalf("厂长默认不应钉死分类: %q", profile.defaultTypeID)
	}
	for _, id := range []string{"1", "2", "3", "4", "5", "8", "101", "201", "301", "401", "501", "801"} {
		if !validNativeCategory(sourceChangzhang, id) {
			t.Fatalf("厂长分类 %s 应可选", id)
		}
	}
}

func TestHeitaoCatalogCarriesEpisodes(t *testing.T) {
	// 黑桃目录走 ac=detail 且分集地址随条目存入快照，详情在线失败时兜底。
	downloader := senlinFixture(t, []string{"https://api.heitao.test/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		if request.URL.Query().Get("ac") != "detail" {
			t.Errorf("黑桃目录应走 ac=detail: %s", request.URL.RawQuery)
		}
		return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":75,"limit":20,"total":1483,"list":[
		 {"vod_id":3040,"vod_name":"示例短剧","type_id":13,"type_name":"家庭纠葛","vod_pic":"https://vod.djqiepian.app/pic/a.jpg","vod_play_url":"第1集$https://vod.djqiepian.app/vod/ep1/index.m3u8#第2集$https://vod.djqiepian.app/vod/ep2/index.m3u8#第3集$https://vod.djqiepian.app/vod/ep3/index.m3u8"}]}`), nil
	})
	items, _, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceHeitao, 1, "", "")
	if err != nil || len(items) != 1 {
		t.Fatalf("黑桃目录失败: %d %v", len(items), err)
	}
	if items[0].EpisodeCount != 3 {
		t.Fatalf("黑桃集数未带出: %+v", items[0])
	}
	if items[0].Cover != "https://play.djqiepian.app/pic/a.jpg" {
		t.Fatalf("黑桃封面未改写到可达域名: %q", items[0].Cover)
	}
	chapters := parseMaccmsAPIPlayURL(items[0].PlayURL)
	if len(chapters) != 3 || chapters[1].VideoURL != "https://play.djqiepian.app/vod/ep2/index.m3u8" {
		t.Fatalf("黑桃分集地址未随条目保存或未改写: %q %+v", items[0].PlayURL, chapters)
	}
}

func TestMaccmsCatalogFillsSparseFirstPage(t *testing.T) {
	// 155「全部」过滤后首屏只剩个位数时向后翻页补齐一屏。
	pages := 0
	downloader := senlinFixture(t, []string{"https://api.155.test/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		pages++
		page := request.URL.Query().Get("pg")
		return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":`+page+`,"pagecount":100,"limit":20,"total":2000,"list":[
		 {"vod_id":`+page+`01,"vod_name":"示例甲","type_id":38,"type_name":"女优明星"},
		 {"vod_id":`+page+`02,"vod_name":"示例乙","type_id":36,"type_name":"网爆黑料"}]}`), nil
	})
	items, more, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), source155, 1, "", "")
	if err != nil || !more {
		t.Fatalf("155 目录失败: more=%v %v", more, err)
	}
	if pages != 5 || len(items) != 10 {
		t.Fatalf("稀疏首屏未补页: pages=%d items=%d", pages, len(items))
	}
}

func TestChangzhangParentCategoryMatchesChildItems(t *testing.T) {
	// 分类菜单来自接口 class（带 parentId）：按父类筛选时条目 Category 是
	// 子分类名，离线兜底按父子归属匹配。
	changzhangCategories := []nativeCategory{
		{ID: "1", Name: "电影片"},
		{ID: "101", Name: "动作片", ParentID: "1"},
		{ID: "6", Name: "纪录片", ParentID: "1"},
		{ID: "2", Name: "连续剧"},
	}
	if !boundedItemMatchesCategoryWith(sourceChangzhang, "1", nativeDrama{Category: "动作片"}, changzhangCategories) {
		t.Fatal("父分类 1 电影片 应匹配 动作片")
	}
	if !boundedItemMatchesCategoryWith(sourceChangzhang, "1", nativeDrama{Category: "纪录片"}, changzhangCategories) {
		t.Fatal("父分类 1 电影片 应匹配 纪录片(6)")
	}
	if boundedItemMatchesCategoryWith(sourceChangzhang, "2", nativeDrama{Category: "动作片"}, changzhangCategories) {
		t.Fatal("父分类 2 连续剧 不应匹配 动作片")
	}
	if !boundedItemMatchesCategoryWith(sourceChangzhang, "101", nativeDrama{Category: "动作片"}, changzhangCategories) {
		t.Fatal("子分类 101 应匹配 动作片")
	}
	// 奶香香 id=1 不是父分类（11/13/14/15 是独立分类），不能被前缀误匹配。
	naixxCategories := []nativeCategory{
		{ID: "1", Name: "国产自拍"},
		{ID: "11", Name: "熟女人妻"},
	}
	if boundedItemMatchesCategoryWith(sourceNaixx, "1", nativeDrama{Category: "熟女人妻"}, naixxCategories) {
		t.Fatal("非父分类不应按前缀匹配")
	}
}

func TestMaccmsAPIProxyTemplateBuildsEncodedTarget(t *testing.T) {
	profile, _ := maccmsAPIProfileFor(source155)
	bases := []string{
		"https://pz.v88.qzz.io/?url={url}",
		"https://155api.com/api.php/provide/vod/",
	}
	if target := maccmsAPITargetOrigin(profile, bases); target != "https://155api.com" {
		t.Fatalf("反代目标源错误: %q", target)
	}
	address := maccmsAPIRequestAddress(bases[0], "https://155api.com", profile.apiPath, url.Values{
		"ac": {"detail"}, "pg": {"2"},
	})
	want := "https://pz.v88.qzz.io/?url=https%3A%2F%2F155api.com%2Fapi.php%2Fprovide%2Fvod%2F%3Fac%3Ddetail%26pg%3D2"
	if address != want {
		t.Fatalf("反代地址编码错误: %q", address)
	}
	if direct := maccmsAPIRequestAddress(bases[1], "https://155api.com", profile.apiPath, url.Values{"ac": {"list"}}); direct != "https://155api.com/api.php/provide/vod/?ac=list" {
		t.Fatalf("普通线路地址错误: %q", direct)
	}
}

func Test155CoverRewritesToReachablePlayHost(t *testing.T) {
	if got := rewriteMaccmsAPICoverHost(source155,
		"https://155p261111.com/20261220/zdDfuml3/1.jpg",
		"https://2612.v155p.com/20261220/zdDfuml3/index.m3u8"); got != "https://2612.v155p.com/20261220/zdDfuml3/1.jpg" {
		t.Fatalf("155 封面未改写到播放域: %q", got)
	}
	if got := rewriteMaccmsAPICoverHost(source155, "https://155p261111.com/a/1.jpg", ""); got != "https://2612.v155p.com/a/1.jpg" {
		t.Fatalf("无分集时应退回默认节点: %q", got)
	}
	if got := rewriteMaccmsAPICoverHost(source155, "https://2611.v155p.com/a/1.jpg", ""); got != "https://2611.v155p.com/a/1.jpg" {
		t.Fatalf("已可达封面不应改写: %q", got)
	}
	if providerSourceForURL("https://2612.v155p.com/20261220/zdDfuml3/index.m3u8") != source155 ||
		providerSourceForURL("https://155p261111.com/20261220/a/1.jpg") != "" {
		t.Fatal("155 播放域识别错误")
	}
	profile, _ := maccmsAPIProfileFor(source155)
	drama := profile.dramaFromRow(maccmsAPIRow{
		ID: 1, Name: "示例", TypeID: 38, TypeName: "女优明星",
		Pic:     "https://155p261111.com/20261220/a/1.jpg",
		PlayURL: "HD$https://2611.v155p.com/20261220/a/index.m3u8",
	})
	if drama.Cover != "https://2611.v155p.com/20261220/a/1.jpg" {
		t.Fatalf("155 目录封面未按分集主机改写: %q", drama.Cover)
	}
}

func TestMaccmsAPICandidateBasesKeepProxyTemplate(t *testing.T) {
	withProviderMirrorCacheForTest(t, map[string][]string{
		source155: {"https://pz.v88.qzz.io/?url={url}", "https://155api.com"},
	})
	profile, _ := maccmsAPIProfileFor(source155)
	profile.builtins = []string{"https://155api.com"}
	d := &Downloader{providerHosts: map[string]string{}}
	bases := maccmsAPICandidateBases(d, context.Background(), profile)
	if len(bases) != 2 || bases[0] != "https://pz.v88.qzz.io/?url={url}" ||
		bases[1] != "https://155api.com/api.php/provide/vod/" {
		t.Fatalf("反代模板候选顺序错误: %v", bases)
	}
}

func TestModuHTTPDirectLineFullChain(t *testing.T) {
	// 远程配置解析：http origin 条目保留，http 反代模板仍被跳过，
	// 其余条目不受影响（旧版逐条跳过非法条目、整份不拒的同款形态）。
	sources, _, _ := parseProviderMirrorDocument([]byte(encryptProviderMirrorFixture(t, `{"revision":1,"ttlSeconds":3600,"sources":{"modu":["http://www.mdzyapi.com","http://proxy.example/?url={url}","https://www.mdzyapi.com","https://pz.v88.qzz.io/?url={url}"]}}`)))
	wantRemote := []string{
		"http://www.mdzyapi.com",
		"https://www.mdzyapi.com",
		"https://pz.v88.qzz.io/?url={url}",
	}
	if len(sources[sourceModu]) != len(wantRemote) {
		t.Fatalf("远程池解析错误: %v", sources[sourceModu])
	}
	for i := range wantRemote {
		if sources[sourceModu][i] != wantRemote[i] {
			t.Fatalf("远程池第 %d 条错误: %v", i, sources[sourceModu])
		}
	}
	// 候选顺序：远程 http 直连在前，内置池同序补齐不重复。
	withProviderMirrorCacheForTest(t, map[string][]string{sourceModu: sources[sourceModu]})
	profile, _ := maccmsAPIProfileFor(sourceModu)
	d := &Downloader{providerHosts: map[string]string{}}
	bases := maccmsAPICandidateBases(d, context.Background(), profile)
	wantPrefix := []string{
		"http://www.mdzyapi.com/api.php/provide/vod/",
		"https://www.mdzyapi.com/api.php/provide/vod/",
		"https://pz.v88.qzz.io/?url={url}",
	}
	if len(bases) < len(wantPrefix) {
		t.Fatalf("候选线路不足: %v", bases)
	}
	for i := range wantPrefix {
		if bases[i] != wantPrefix[i] {
			t.Fatalf("候选第 %d 条错误: %v", i, bases)
		}
	}
	// 远程条目之后用内置池补齐且不重复：逐条按内置池动态推导，不锁死具体域名。
	seenBase := map[string]bool{}
	for _, base := range bases {
		if seenBase[base] {
			t.Fatalf("候选线路重复: %v", bases)
		}
		seenBase[base] = true
	}
	for _, builtin := range profile.builtins {
		want := builtin
		if !isMaccmsAPIProxyTemplate(builtin) {
			want = strings.TrimRight(builtin, "/") + profile.apiPath
		}
		if !seenBase[want] {
			t.Fatalf("内置线路 %q 未进入候选: %v", want, bases)
		}
	}
	// http 线请求地址拼接与反代目标源（首条非模板 = http 直连）。
	if got := maccmsAPIRequestAddress(bases[0], "", profile.apiPath, url.Values{
		"ac": {"detail"}, "ids": {"90990"},
	}); got != "http://www.mdzyapi.com/api.php/provide/vod/?ac=detail&ids=90990" {
		t.Fatalf("http 线地址拼接错误: %q", got)
	}
	if target := maccmsAPITargetOrigin(profile, bases); target != "http://www.mdzyapi.com" {
		t.Fatalf("反代目标源错误: %q", target)
	}
	// 记住成功线：http origin 可登记并排到候选首位。
	d.rememberProviderHost(sourceModu, "http://caiji.moduapi.cc")
	if got := d.providerBaseCandidates(context.Background(), sourceModu, profile.builtins); len(got) == 0 || got[0] != "http://caiji.moduapi.cc" {
		t.Fatalf("记住 http 成功线错误: %v", got)
	}
}

func TestModuProfilesKeepCategoryWhitelistAndR18Default(t *testing.T) {
	// 仅魔都双源保留分类白名单：动漫只收 1–5 类，里番只收 t=6；
	// 其余站源无分类过滤。
	for _, id := range []string{"1", "2", "5", "2+h:168+y:2025+e:1", "h:24"} {
		if !validNativeCategory(sourceModu, id) {
			t.Fatalf("魔都动漫分类 %s 应有效", id)
		}
	}
	for _, id := range []string{"6", "39", "0"} {
		if validNativeCategory(sourceModu, id) {
			t.Fatalf("魔都动漫分类 %s 应被白名单拒绝", id)
		}
	}
	if !validNativeCategory(sourceModuR18, "6") || !validNativeCategory(sourceModuR18, "6+y:2025") {
		t.Fatal("魔都里番 t=6 应有效")
	}
	for _, id := range []string{"1", "2", "39"} {
		if validNativeCategory(sourceModuR18, id) {
			t.Fatalf("魔都里番分类 %s 应被白名单拒绝", id)
		}
	}
	if !validNativeCategory(sourceNaixx, "29") || !validNativeCategory(sourceSenlin, "39") {
		t.Fatal("其他 MacCMS 源不应做分类过滤")
	}
	if canonicalProviderSource("caiji.moduapi.cc") != sourceModu ||
		canonicalProviderSource("魔都里番") != sourceModuR18 ||
		providerSourceForURL("https://bf.modujx17.com/a/b.ts") != sourceModu {
		t.Fatal("魔都别名/媒体域名未注册")
	}
	// 魔都双源 + Giri 进远端快照采集（2026-12 用户要求）。
	previousBuild := buildAllSources
	buildAllSources = "true"
	defer func() { buildAllSources = previousBuild }()
	snapshotSources := map[string]bool{}
	for _, source := range CatalogSnapshotSources() {
		snapshotSources[source] = true
	}
	for _, source := range []string{sourceModu, sourceModuR18, sourceGiri} {
		if !snapshotSources[source] {
			t.Fatalf("%s 应进快照采集", source)
		}
	}
	moduProfile, _ := maccmsAPIProfileFor(sourceModu)
	r18Profile, _ := maccmsAPIProfileFor(sourceModuR18)
	if !moduProfile.storeEpisodeURLs || !r18Profile.storeEpisodeURLs {
		t.Fatal("魔都双源快照应带全部分集地址")
	}
	if !isLongVideoSource(sourceModu) || !isLongVideoSource(sourceModuR18) || !isBoundedCatalogSource(sourceModu) {
		t.Fatal("魔都应走长视频策略与有界缓存")
	}
	downloader := senlinFixture(t, []string{"https://api.modu.test/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		query := request.URL.Query()
		if query.Get("ac") != "detail" {
			t.Errorf("魔都目录应走 ac=detail: %s", request.URL.RawQuery)
		}
		switch {
		case query.Get("wd") != "":
			return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"total":3,"list":[
			 {"vod_id":"11","vod_name":"示例番剧","type_id":"2","type_name":"日韩动漫","vod_pic":"https://img.test/a.jpg"},
			 {"vod_id":"12","vod_name":"示例里番","type_id":"6","type_name":"里番动漫"},
			 {"vod_id":"13","vod_name":"示例伦理","type_id":"39","type_name":"伦理片"}]}`), nil
		case query.Get("ids") == "12":
			return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"total":1,"list":[
			 {"vod_id":"12","vod_name":"示例里番","type_id":"6","type_name":"里番动漫","vod_play_url":"第1集$https://cdn.test/r.m3u8"}]}`), nil
		case query.Get("ids") == "11":
			return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"total":1,"list":[
			 {"vod_id":"11","vod_name":"示例番剧","type_id":"2","type_name":"日韩动漫","vod_play_url":"第1集$https://cdn.test/a.m3u8#第2集$https://cdn.test/b.m3u8"}]}`), nil
		case query.Get("t") == "1":
			return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"total":2,"list":[
			 {"vod_id":"31","vod_name":"示例国产番","type_id":"1","type_name":"国产动漫","vod_time":"2026-12-28 09:00:00","vod_pic":"https://img.test/c.jpg"},
			 {"vod_id":"11","vod_name":"示例番剧","type_id":"2","type_name":"日韩动漫","vod_time":"2026-12-28 10:00:00","vod_pic":"https://img.test/a.jpg"}]}`), nil
		case query.Get("t") == "2":
			return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"total":2,"list":[
			 {"vod_id":"14","vod_name":"示例番剧二","type_id":"2","type_name":"日韩动漫","vod_time":"2026-12-28 11:00:00","vod_pic":"https://img.test/d.jpg"},
			 {"vod_id":"12","vod_name":"示例里番","type_id":"6","type_name":"里番动漫","vod_time":"2026-12-28 12:00:00"}]}`), nil
		case query.Get("t") == "3" || query.Get("t") == "4" || query.Get("t") == "5":
			return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"total":0,"list":[]}`), nil
		case query.Get("t") == "6":
			return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":2,"total":30,"list":[
			 {"vod_id":"21","vod_name":"示例里番甲","type_id":"6","type_name":"里番动漫","vod_pic":"https://img.test/r.jpg"},
			 {"vod_id":"22","vod_name":"学生示例乙","type_id":"6","type_name":"里番动漫"},
			 {"vod_id":"23","vod_name":"示例番剧丙","type_id":"2","type_name":"日韩动漫"}]}`), nil
		}
		t.Fatalf("意外请求 %s", request.URL.RawQuery)
		return nil, errors.New("unexpected")
	})
	// 魔都动漫「全部」逐类并发查询 1–5 类，只保留白名单分类行，按时间倒序。
	items, _, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceModu, 1, "", "")
	if err != nil || len(items) != 3 {
		t.Fatalf("魔都全部目录应只保留 1–5 类: %v err=%v", items, err)
	}
	if items[0].ID != "modu:14" || items[1].ID != "modu:11" || items[2].ID != "modu:31" {
		t.Fatalf("魔都全部目录排序或过滤错误: %v", items)
	}
	// 搜索全局 wd 混入里番/伦理，魔都动漫只保留普通动漫类。
	items, _, err = downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceModu, 1, "", "示例")
	if err != nil || len(items) != 1 || items[0].ID != "modu:11" {
		t.Fatalf("魔都搜索应按白名单过滤: %v err=%v", items, err)
	}
	// 详情：魔都动漫拒绝里番 id，魔都里番拒绝普通番 id。
	if _, _, err := downloader.fetchMaccmsAPIDetail(context.Background(), sourceModu, "12"); !errors.Is(err, errContentExcluded) {
		t.Fatalf("魔都动漫详情应拒绝里番: %v", err)
	}
	if _, _, err := downloader.fetchMaccmsAPIDetail(context.Background(), sourceModuR18, "11"); !errors.Is(err, errContentExcluded) {
		t.Fatalf("魔都里番详情应拒绝普通番: %v", err)
	}
	if drama, chapters, err := downloader.fetchMaccmsAPIDetail(context.Background(), sourceModuR18, "12"); err != nil || len(chapters) != 1 || drama.ID != "modu-r18:12" {
		t.Fatalf("魔都里番详情错误: %v %v", drama, err)
	}
	// 魔都里番「全部」钉死 t=6，只保留 type_id=6 的行。
	items, _, err = downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceModuR18, 1, "", "")
	if err != nil || len(items) != 2 || items[0].ID != "modu-r18:21" || items[1].ID != "modu-r18:22" {
		t.Fatalf("魔都里番目录失败: %v %v", items, err)
	}
}

func TestModuSplicedAdSegmentsStripped(t *testing.T) {
	// 2026-12 实测形态：正片 bf.modujx17.com，中段+片尾各 6 段 18 秒
	// 广告在 play.modujx17.com，带 DISCONTINUITY。
	var builder strings.Builder
	builder.WriteString("#EXTM3U\n#EXT-X-TARGETDURATION:3\n")
	writeSegs := func(host, dir string, count int) {
		for i := 0; i < count; i++ {
			builder.WriteString("#EXTINF:3.0,\nhttps://" + host + "/" + dir + "/seg.ts\n")
		}
	}
	writeSegs("bf.modujx17.com", "main", 60)
	builder.WriteString("#EXT-X-DISCONTINUITY\n")
	writeSegs("play.modujx17.com", "ad", 6)
	builder.WriteString("#EXT-X-DISCONTINUITY\n")
	writeSegs("bf.modujx17.com", "main", 40)
	builder.WriteString("#EXT-X-DISCONTINUITY\n")
	writeSegs("play.modujx17.com", "ad", 6)
	builder.WriteString("#EXT-X-ENDLIST\n")
	out := stripSenlinSpliceSegments(builder.String())
	if strings.Contains(out, "play.modujx17.com") {
		t.Fatalf("魔都广告段未剥离:\n%s", out)
	}
	if got := strings.Count(out, "bf.modujx17.com"); got != 100 {
		t.Fatalf("正片分片被误删: 剩 %d/100", got)
	}
	if got := strings.Count(out, "#EXTINF:"); got != 100 {
		t.Fatalf("剥离后 EXTINF 应为 100，实际 %d", got)
	}
	// 异域名占多数（正片多 CDN）时不剥，避免误删正片。
	var multi strings.Builder
	multi.WriteString("#EXTM3U\n")
	for i := 0; i < 30; i++ {
		multi.WriteString("#EXTINF:3.0,\nhttps://a.test/main/seg.ts\n#EXTINF:3.0,\nhttps://b.test/main/seg.ts\n")
	}
	multi.WriteString("#EXT-X-ENDLIST\n")
	if stripSenlinSpliceSegments(multi.String()) != multi.String() {
		t.Fatal("正片多域名时不应剥离")
	}
}

func TestSnapshotPlayURLCompactRoundTrip(t *testing.T) {
	// 长番：共同前缀折叠 + 通用集名省略，解析完整还原。
	chapters := make([]Chapter, 0, 60)
	for index := 0; index < 60; index++ {
		title := "第" + itoaForTest(index+1) + "集"
		if index == 5 {
			title = "特别篇"
		}
		chapters = append(chapters, Chapter{
			Title:    title,
			VideoURL: "https://play.example.test/20261225/ep" + itoaForTest(index+1) + "/index.m3u8",
		})
	}
	encoded := encodeMaccmsAPIPlayURL(chapters)
	if !strings.HasPrefix(encoded, "@https://play.example.test/") {
		t.Fatalf("长列表应紧凑编码: %.80s", encoded)
	}
	parsed := parseMaccmsAPIPlayURL(encoded)
	if len(parsed) != 60 {
		t.Fatalf("紧凑编码解析集数错误: %d", len(parsed))
	}
	for index, chapter := range parsed {
		if chapter.VideoURL != chapters[index].VideoURL {
			t.Fatalf("第 %d 集地址还原错误: %s", index+1, chapter.VideoURL)
		}
	}
	if parsed[5].Title != "特别篇" || parsed[0].Title != "第1集" {
		t.Fatalf("集名还原错误: %q %q", parsed[0].Title, parsed[5].Title)
	}
	// 短列表保持旧格式（裸地址段，旧解析器可读），通用集名省略。
	short := encodeMaccmsAPIPlayURL([]Chapter{
		{Title: "第1集", VideoURL: "https://cdn.test/a.m3u8"},
		{Title: "第2集", VideoURL: "https://cdn.test/b.m3u8"},
	})
	if short != "https://cdn.test/a.m3u8#https://cdn.test/b.m3u8" {
		t.Fatalf("短列表编码错误: %s", short)
	}
	if got := parseMaccmsAPIPlayURL(short); len(got) != 2 || got[1].Title != "第2集" {
		t.Fatalf("短列表解析错误: %+v", got)
	}
	// EncodeSnapshotPlayURL 与目录行同一格式（Giri 采集补分集用）。
	if got := EncodeSnapshotPlayURL([]string{"第1集"}, []string{"https://cdn.test/a.m3u8"}); got != "https://cdn.test/a.m3u8" {
		t.Fatalf("EncodeSnapshotPlayURL 错误: %s", got)
	}
}

func itoaForTest(value int) string {
	if value == 0 {
		return "0"
	}
	digits := ""
	for value > 0 {
		digits = string(rune('0'+value%10)) + digits
		value /= 10
	}
	return digits
}

func TestSenlinCoverFallbackChain(t *testing.T) {
	resetProviderMirrorCaches()
	t.Cleanup(resetProviderMirrorCaches)
	// 反代模板从当前生效的池动态取，远程换反代域名后无需改断言。
	template := proxyTemplateForSource(sourceSenlin)
	if template == "" {
		t.Fatal("森林缺少反代模板兜底")
	}
	proxyPrefix := strings.TrimSuffix(template, maccmsAPIProxyPlaceholder)
	for _, dead := range []string{
		"https://1028.slp261028.top/upload/vod/20261225-1/abc.png",
		"https://1111.slp261111.top/upload/vod/20260613-1/abc.jpg",
	} {
		if got := rewriteMaccmsAPICoverHost(sourceSenlin, dead, ""); !strings.HasPrefix(got, "https://2604.senlin2026.com/upload/vod/") {
			t.Fatalf("森林封面死域名未改写到 2604: %q", got)
		}
		addresses := coverDownloadAddresses(sourceSenlin, dead)
		if len(addresses) != 3 ||
			!strings.HasPrefix(addresses[0], "https://2604.senlin2026.com/") ||
			!strings.HasPrefix(addresses[1], "https://2605.senlin2026.com/") ||
			!strings.HasPrefix(addresses[2], proxyPrefix) {
			t.Fatalf("森林封面回退链错误: %v", addresses)
		}
		target, err := url.QueryUnescape(strings.TrimPrefix(addresses[2], proxyPrefix))
		if err != nil || !strings.Contains(target, ".slp26") || !strings.Contains(target, "/upload/vod/") {
			t.Fatalf("反代兜底目标应为原始死域名封面: %q %v", target, err)
		}
		// 旧缓存死地址与改写后地址共用同一缓存 key。
		rewritten := rewriteMaccmsAPICoverHost(sourceSenlin, dead, "")
		if coverCacheKeyAddress(sourceSenlin, dead) != coverCacheKeyAddress(sourceSenlin, rewritten) {
			t.Fatal("森林封面缓存 key 未按原图路径归一")
		}
		// 已改写的 2604 地址加载时同样有完整回退链。
		if got := coverDownloadAddresses(sourceSenlin, rewritten); len(got) != 3 ||
			!strings.HasPrefix(got[1], "https://2605.senlin2026.com/") {
			t.Fatalf("2604 地址回退链错误: %v", got)
		}
	}
	// 非森林/非死域名不受影响。
	if got := coverDownloadAddresses(source155, "https://1028.slp261028.top/a.jpg"); len(got) != 1 {
		t.Fatalf("非森林封面不应套回退链: %v", got)
	}
	if got := coverDownloadAddresses(sourceSenlin, "https://img.test/a.jpg"); len(got) != 1 || got[0] != "https://img.test/a.jpg" {
		t.Fatalf("森林其他封面域名不应改写: %v", got)
	}
}

func TestSenlinCoverDownloadFallsBack(t *testing.T) {
	resetProviderMirrorCaches()
	t.Cleanup(resetProviderMirrorCaches)
	template := proxyTemplateForSource(sourceSenlin)
	parsedTemplate, parseErr := url.Parse(template)
	if template == "" || parseErr != nil || parsedTemplate.Hostname() == "" {
		t.Fatalf("森林缺少反代模板兜底: %q %v", template, parseErr)
	}
	proxyHost := parsedTemplate.Hostname()
	jpeg := "\xff\xd8\xff\xe0synthetic"
	// 2604 偶发 404 → 换 2605 成功。
	var hosts []string
	downloader := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		hosts = append(hosts, request.URL.Host)
		if request.URL.Host == "2604.senlin2026.com" {
			return sourceFixtureResponse(request, http.StatusNotFound, "not found"), nil
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{},
			Body: io.NopCloser(strings.NewReader(jpeg)), ContentLength: int64(len(jpeg)), Request: request}, nil
	})
	cache := newNativeCoverCache(t.TempDir(), downloader)
	path, err := cache.loadAddress(context.Background(), nativeDrama{
		ID: "senlin:101", Source: sourceSenlin,
		Cover: "https://1111.slp261111.top/upload/vod/20260613-1/abc.jpg",
	}, false)
	if err != nil || path == "" || len(hosts) != 2 || hosts[0] != "2604.senlin2026.com" || hosts[1] != "2605.senlin2026.com" {
		t.Fatalf("森林封面 2604→2605 回退失败: path=%q hosts=%v err=%v", path, hosts, err)
	}
	// 2604 404、2605 连接重置 → 套反代模板成功。
	hosts = nil
	downloader = sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		hosts = append(hosts, request.URL.Host)
		switch request.URL.Host {
		case "2604.senlin2026.com":
			return sourceFixtureResponse(request, http.StatusNotFound, "not found"), nil
		case "2605.senlin2026.com":
			return nil, errors.New("connection reset by peer")
		case proxyHost:
			target, _ := url.QueryUnescape(request.URL.Query().Get("url"))
			if !strings.HasPrefix(target, "https://1028.slp261028.top/upload/vod/") {
				t.Errorf("反代封面目标错误: %q", target)
			}
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{},
				Body: io.NopCloser(strings.NewReader(jpeg)), ContentLength: int64(len(jpeg)), Request: request}, nil
		}
		return nil, errors.New("unexpected host " + request.URL.Host)
	})
	cache = newNativeCoverCache(t.TempDir(), downloader)
	path, err = cache.loadAddress(context.Background(), nativeDrama{
		ID: "senlin:102", Source: sourceSenlin,
		Cover: "https://1028.slp261028.top/upload/vod/20261225-1/abc.png",
	}, false)
	if err != nil || path == "" || len(hosts) != 3 || hosts[2] != proxyHost {
		t.Fatalf("森林封面反代兜底失败: path=%q hosts=%v wantProxy=%s err=%v", path, hosts, proxyHost, err)
	}
}

func TestNaixxSuggestUsesProxyTemplateAndFilters(t *testing.T) {
	suggestViaProxy := false
	downloader := senlinFixture(t, []string{
		"https://pz.v88.qzz.io/?url={url}",
		"https://naixxzy20.com/api.php/provide/vod/",
	}, func(request *http.Request) (*http.Response, error) {
		target := request.URL.String()
		if request.URL.Host == "pz.v88.qzz.io" {
			decoded, _ := url.QueryUnescape(request.URL.Query().Get("url"))
			target = decoded
		}
		switch {
		case strings.Contains(target, "/index.php/ajax/suggest"):
			if request.URL.Host != "pz.v88.qzz.io" {
				t.Errorf("suggest 应优先走反代模板，实际直连 %s", request.URL.Host)
			}
			if !strings.Contains(target, "naixxzy20.com/index.php/ajax/suggest") {
				t.Errorf("反代 suggest 目标错误: %q", target)
			}
			suggestViaProxy = true
			return sourceFixtureResponse(request, http.StatusOK, `{"list":[{"id":7},{"id":8},{"id":9}]}`), nil
		case strings.Contains(target, "ac=detail"):
			return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"total":3,"list":[
			 {"vod_id":7,"vod_name":"示例甲","type_id":29,"type_name":"中文字幕"},
			 {"vod_id":8,"vod_name":"示例乙","type_id":32,"type_name":"强奸乱伦"},
			 {"vod_id":9,"vod_name":"学生示例丙","type_id":29,"type_name":"中文字幕"}]}`), nil
		}
		return nil, errors.New("unexpected " + target)
	})
	items, _, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceNaixx, 1, "", "示例")
	if err != nil || len(items) != 3 || items[0].ID != "naixx:7" || items[1].ID != "naixx:8" || items[2].ID != "naixx:9" || !suggestViaProxy {
		t.Fatalf("奶香香反代 suggest 失败: items=%v viaProxy=%v err=%v", items, suggestViaProxy, err)
	}
}

func TestNaixxSuggestFallsToNextLine(t *testing.T) {
	downloader := senlinFixture(t, []string{
		"https://dead.test/api.php/provide/vod/",
		"https://pz.v88.qzz.io/?url={url}",
		"https://naixxzy20.com/api.php/provide/vod/",
	}, func(request *http.Request) (*http.Response, error) {
		if request.URL.Host == "dead.test" {
			return nil, errors.New("connection reset by peer")
		}
		target := request.URL.String()
		if request.URL.Host == "pz.v88.qzz.io" {
			decoded, _ := url.QueryUnescape(request.URL.Query().Get("url"))
			target = decoded
		}
		switch {
		case strings.Contains(target, "/index.php/ajax/suggest"):
			return sourceFixtureResponse(request, http.StatusOK, `{"list":[{"id":7}]}`), nil
		case strings.Contains(target, "ac=detail"):
			return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"total":1,"list":[
			 {"vod_id":7,"vod_name":"示例甲","type_id":29,"type_name":"中文字幕"}]}`), nil
		}
		return nil, errors.New("unexpected " + target)
	})
	items, _, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceNaixx, 1, "", "示例")
	if err != nil || len(items) != 1 || items[0].ID != "naixx:7" {
		t.Fatalf("奶香香 suggest 首线失败应换下一线: items=%v err=%v", items, err)
	}
}

func TestTaohuaProfileCoverAndAds(t *testing.T) {
	// 桃花无分类白名单：任意数字分类编码都有效（含原排除类 8/22/23/24）。
	for _, id := range []string{"6", "27", "7", "25", "26", "9", "10", "28", "29", "8", "22", "23", "24", "h:24"} {
		if !validNativeCategory(sourceTaohua, id) {
			t.Fatalf("桃花分类 %s 应有效", id)
		}
	}
	if canonicalProviderSource("thzy1.me") != sourceTaohua ||
		providerSourceForURL("https://thts4.top/a/b.jpg") != sourceTaohua ||
		providerSourceForURL("https://thjpg24.cyou/a/b.png") != sourceTaohua {
		t.Fatal("桃花别名/媒体域名未注册")
	}
	previousBuild := buildAllSources
	buildAllSources = "true"
	defer func() { buildAllSources = previousBuild }()
	found := false
	for _, source := range CatalogSnapshotSources() {
		if source == sourceTaohua {
			found = true
		}
	}
	profile, _ := maccmsAPIProfileFor(sourceTaohua)
	if !found || !profile.storeEpisodeURLs || !profile.detailCatalog ||
		profile.catalogPageSize != 100 || !isLongVideoSource(sourceTaohua) ||
		!isBoundedCatalogSource(sourceTaohua) || !snapshotBaseBucketExempt(sourceTaohua) {
		t.Fatal("桃花应进快照+基础桶豁免、ac=detail 带分集、pagesize=100、走长视频与有界缓存")
	}
	// 封面回退链：25→26→24→23…（公告在用 25），旧缓存地址同样生效，key 按路径归一。
	addresses := coverDownloadAddresses(sourceTaohua, "https://thjpg24.cyou/upload/vod/x.png")
	if len(addresses) != len(taohuaCoverFallbackHosts)*2 ||
		!strings.HasPrefix(addresses[0], "https://thjpg25.cyou/") ||
		!strings.HasPrefix(addresses[1], "http://thjpg25.cyou/") ||
		!strings.HasPrefix(addresses[2], "https://thjpg26.cyou/") ||
		!strings.HasPrefix(addresses[4], "https://thjpg24.cyou/") {
		t.Fatalf("桃花封面回退链错误: %v", addresses)
	}
	if got := coverDownloadAddresses(sourceChangzhang, "https://p1.czzyplay.com/images/1/poster"); len(got) != 2 ||
		got[1] != "http://p1.czzyplay.com/images/1/poster" {
		t.Fatalf("厂长封面应 https→http 同域名兜底: %v", got)
	}
	if coverCacheKeyAddress(sourceTaohua, "https://thjpg24.cyou/upload/vod/x.png") !=
		coverCacheKeyAddress(sourceTaohua, "https://thjpg25.cyou/upload/vod/x.png") {
		t.Fatal("桃花封面缓存 key 应按路径归一")
	}
	if got := coverDownloadAddresses(sourceSenlin, "https://thjpg24.cyou/x.png"); len(got) != 1 {
		t.Fatal("非桃花源不应走桃花封面链")
	}
	// 广告剥离：正片 thts4.top 多数段，广告 thm3u8.co 少数段。
	var builder strings.Builder
	builder.WriteString("#EXTM3U\n")
	writeSegs := func(host string, count int) {
		for i := 0; i < count; i++ {
			builder.WriteString("#EXTINF:3.0,\nhttps://" + host + "/seg.jpg\n")
		}
	}
	for i := 0; i < 8; i++ {
		builder.WriteString("#EXTINF:3.0,\n/20261225/adhash/seg.jpg\n")
	}
	builder.WriteString("#EXT-X-DISCONTINUITY\n")
	writeSegs("thts4.top", 100)
	builder.WriteString("#EXT-X-ENDLIST\n")
	out := stripSenlinSpliceSegments(builder.String())
	if strings.Contains(out, "adhash") || strings.Count(out, "thts4.top") != 100 {
		t.Fatalf("桃花广告段剥离错误:\n%s", out)
	}
	// 搜索混入的探花/学生标题不再过滤；详情返回探花条目。
	downloader := senlinFixture(t, []string{"https://api.taohua.test/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		query := request.URL.Query()
		switch {
		case query.Get("wd") != "":
			return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"total":3,"list":[
			 {"vod_id":"11","vod_name":"示例国产","type_id":"6","type_name":"国产精品","vod_pic":"https://thjpg24.cyou/a.png"},
			 {"vod_id":"12","vod_name":"示例探花","type_id":"24","type_name":"探花"},
			 {"vod_id":"13","vod_name":"学生示例","type_id":"27","type_name":"主播网红"}]}`), nil
		case query.Get("ids") == "12":
			return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"total":1,"list":[
			 {"vod_id":"12","vod_name":"示例探花","type_id":"24","type_name":"探花","vod_play_url":"第1集$https://cdn.test/a.m3u8"}]}`), nil
		}
		t.Fatalf("意外请求 %s", request.URL.RawQuery)
		return nil, errors.New("unexpected")
	})
	items, _, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceTaohua, 1, "", "示例")
	if err != nil || len(items) != 3 || items[0].ID != "taohua:11" || items[2].ID != "taohua:13" {
		t.Fatalf("桃花搜索应返回全部结果: %v %v", items, err)
	}
	if drama, chapters, err := downloader.fetchMaccmsAPIDetail(context.Background(), sourceTaohua, "12"); err != nil || len(chapters) != 1 || drama.ID != "taohua:12" {
		t.Fatalf("桃花详情不应再被过滤: %v %v", drama, err)
	}
}

func Test91MDAndShayuProfiles(t *testing.T) {
	// 91麻豆：无分类白名单，数字分类编码全部有效；y/e 段仍按 flag 门控。
	for _, id := range []string{"1", "23", "10", "27", "24", "6", "7", "4", "3", "2", "30", "5", "20", "22", "8", "9", "21", "25", "26", "29", "h:24", "1+h:168"} {
		if !validNativeCategory(source91MD, id) {
			t.Fatalf("91麻豆分类 %s 应有效", id)
		}
	}
	for _, id := range []string{"1+y:2025", "1+e:1"} {
		if validNativeCategory(source91MD, id) {
			t.Fatalf("91麻豆未声明维度 %s 应拒绝", id)
		}
	}
	// 鲨鱼：数字分类编码全部有效（含原隐藏类 6/7 与 32/40）；y/e 仍门控。
	for _, id := range []string{"1", "2", "22", "23", "26", "3", "21", "25", "20", "31", "27", "24", "28", "35", "34", "6", "7", "32", "40", "h:720"} {
		if !validNativeCategory(sourceShayu, id) {
			t.Fatalf("鲨鱼分类 %s 应有效", id)
		}
	}
	for _, id := range []string{"1+y:2025", "1+e:1"} {
		if validNativeCategory(sourceShayu, id) {
			t.Fatalf("鲨鱼未声明维度 %s 应拒绝", id)
		}
	}
	if canonicalProviderSource("9191md.me") != source91MD ||
		canonicalProviderSource("shayuzy.com") != sourceShayu ||
		providerSourceForURL("https://t33.cdn2020.com/a/b.m3u8") != source91MD ||
		providerSourceForURL("https://2612.sysl2026.com/a/b.m3u8") != sourceShayu {
		t.Fatal("91麻豆/鲨鱼别名或媒体域名未注册")
	}
	previousBuild := buildAllSources
	buildAllSources = "true"
	defer func() { buildAllSources = previousBuild }()
	snapshot := map[string]bool{}
	for _, source := range CatalogSnapshotSources() {
		snapshot[source] = true
	}
	if !snapshot[source91MD] || !snapshot[sourceShayu] ||
		!snapshotBaseBucketExempt(source91MD) || !snapshotBaseBucketExempt(sourceShayu) ||
		!isLongVideoSource(source91MD) || !isLongVideoSource(sourceShayu) ||
		!isBoundedCatalogSource(source91MD) || !isBoundedCatalogSource(sourceShayu) {
		t.Fatal("91麻豆与鲨鱼均应进快照+基础桶豁免、长视频+有界缓存")
	}
	// 假指标抑制：91麻豆保留 hits 隐藏 score，鲨鱼两者全隐藏。
	mdProfile, _ := maccmsAPIProfileFor(source91MD)
	mdDrama := mdProfile.dramaFromRow(maccmsAPIRow{
		ID: 1, Name: "示例", TypeID: 1, TypeName: "麻豆视频",
		Score: "8.0", Hits: 12345, Remarks: "16:45",
		Pic:     "https://23.225.11.173:8443/video/m3u8/20261225/abc/vod.jpg",
		PlayURL: "第1集$https://t27.cdn2020.com/video/m3u8/20261225/abc/index.m3u8",
	})
	if mdDrama.Views == "" || mdDrama.Score != "" || mdDrama.Remark != "16:45" {
		t.Fatalf("91麻豆字段口径错误: %+v", mdDrama)
	}
	if mdDrama.Cover != "https://t27.cdn2020.com/video/m3u8/20261225/abc/vod.jpg" {
		t.Fatalf("91麻豆封面应改写到播放 host: %s", mdDrama.Cover)
	}
	shayuProfile, _ := maccmsAPIProfileFor(sourceShayu)
	shayuDrama := shayuProfile.dramaFromRow(maccmsAPIRow{
		ID: 2, Name: "示例", TypeID: 1, TypeName: "国产情色",
		Score: "9.0", Hits: 999, Remarks: "HD",
		Pic: "https://sycdn.kd-pic6669.com/upload/vod/x.jpg",
	})
	if shayuDrama.Views != "" || shayuDrama.Score != "" {
		t.Fatalf("鲨鱼假指标不应下发: %+v", shayuDrama)
	}
	if shayuDrama.Cover != "http://un.shayu260522.top/upload/vod/x.jpg" {
		t.Fatalf("鲨鱼封面应改写 http 新域: %s", shayuDrama.Cover)
	}
	// 封面回退链与缓存 key 归一。
	addresses := coverDownloadAddresses(source91MD,
		"https://23.225.11.173:8443/video/m3u8/20261225/abc/vod.jpg")
	if len(addresses) != 3 ||
		!strings.HasPrefix(addresses[0], "https://t33.cdn2020.com/") ||
		!strings.HasPrefix(addresses[1], "https://t27.cdn2020.com/") ||
		!strings.HasPrefix(addresses[2], "https://23.225.11.173:8443/") {
		t.Fatalf("91麻豆封面回退链错误: %v", addresses)
	}
	if got := coverDownloadAddresses(source91MD,
		"https://23.225.11.173:8443/images/2026/x.jpg"); len(got) != 1 {
		t.Fatal("91麻豆 /images 形态无别名不应生成回退链")
	}
	addresses = coverDownloadAddresses(sourceShayu,
		"https://un.shayu260522.top/upload/vod/x.jpg")
	if len(addresses) < 2 || !strings.HasPrefix(addresses[0], "http://un.shayu260522.top/") ||
		!strings.HasPrefix(addresses[len(addresses)-1], "https://un.shayu260522.top/") {
		t.Fatalf("鲨鱼封面应 http 优先、反代兜底、https 最后: %v", addresses)
	}
	if coverCacheKeyAddress(sourceShayu, "http://un.shayu260522.top/a.jpg") !=
		coverCacheKeyAddress(sourceShayu, "https://sycdn.kd-pic6669.com/a.jpg") {
		t.Fatal("鲨鱼封面缓存 key 应按路径归一")
	}
	// 鲨鱼广告剥离：同 host 头9+中9 固定目录 9622kb，正片 AES KEY 保留。
	var builder strings.Builder
	builder.WriteString("#EXTM3U\n#EXT-X-TARGETDURATION:3\n")
	writeAd := func() {
		builder.WriteString("#EXT-X-KEY:METHOD=NONE\n")
		for i := 0; i < 9; i++ {
			builder.WriteString("#EXTINF:3.0,\nhttps://2612.sysl2026.com/20261009/RCP0FQBQ/9622kb/hls/ad.ts\n")
		}
	}
	writeMain := func(count int) {
		builder.WriteString("#EXT-X-KEY:METHOD=AES-128,URI=\"key.key\"\n")
		for i := 0; i < count; i++ {
			builder.WriteString("#EXTINF:3.0,\nhttps://2612.sysl2026.com/20261225/abc12345/1500kb/hls/seg.ts\n")
		}
	}
	writeAd()
	builder.WriteString("#EXT-X-DISCONTINUITY\n")
	writeMain(60)
	builder.WriteString("#EXT-X-DISCONTINUITY\n")
	writeAd()
	builder.WriteString("#EXT-X-DISCONTINUITY\n")
	writeMain(60)
	builder.WriteString("#EXT-X-ENDLIST\n")
	out := stripSenlinSpliceSegments(builder.String())
	if strings.Contains(out, "9622kb") || strings.Count(out, "1500kb") != 120 ||
		!strings.Contains(out, "AES-128") {
		t.Fatalf("鲨鱼广告剥离错误:\n%s", out)
	}
	// 鲨鱼搜索：wd 不下发 t/h，本地按选中分类+时间过滤；无分类白名单与标题内容过滤。
	downloader := senlinFixture(t, []string{"https://api.shayu.test/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		query := request.URL.Query()
		if query.Get("wd") == "" || query.Get("t") != "" || query.Get("h") != "" {
			t.Fatalf("鲨鱼搜索不应下发 t/h: %s", request.URL.RawQuery)
		}
		return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"total":4,"list":[
		 {"vod_id":"21","vod_name":"示例国产","type_id":"1","type_name":"国产情色","vod_time":"2999-01-01 00:00:00"},
		 {"vod_id":"22","vod_name":"示例隐藏","type_id":"6","type_name":"","vod_time":"2999-01-01 00:00:00"},
		 {"vod_id":"23","vod_name":"示例旧片","type_id":"1","type_name":"国产情色","vod_time":"2020-01-01 00:00:00"},
		 {"vod_id":"24","vod_name":"学生示例","type_id":"21","type_name":"网红主播","vod_time":"2999-01-01 00:00:00"}]}`), nil
	})
	items, _, err := downloader.fetchMaccmsAPICatalogPage(
		context.Background(), sourceShayu, 1, "1+h:24", "示例")
	if err != nil || len(items) != 1 || items[0].ID != "shayu:21" {
		t.Fatalf("鲨鱼搜索本地过滤失败: %v %v", items, err)
	}
}

func TestShayuMacrepPlayHostRewrite(t *testing.T) {
	cases := map[string]string{
		"https://2603.sysl2026.com/20261201/x/index.m3u8": "https://2603.shayuv261209.com/20261201/x/index.m3u8",
		"https://cdn2.shayubf3.com/x/index.m3u8":          "https://cdn2.shayuv261209.com/x/index.m3u8",
		"https://2609.sysl2026.com/20261127/x/index.m3u8": "https://2611.sysl2026.com/20261127/x/index.m3u8",
		"https://2609.sysl2026.com/20261030/x/index.m3u8": "https://2610.sysl2026.com/20261030/x/index.m3u8",
		"https://2612.sysl2026.com/20261201/x/index.m3u8": "https://2612.sysl2026.com/20261201/x/index.m3u8",
	}
	for in, want := range cases {
		if got := rewriteMaccmsAPIMediaHost(sourceShayu, in); got != want {
			t.Fatalf("rewrite %s = %s, want %s", in, got, want)
		}
	}
	if canonicalProviderSource("www.shayuzy1.com") != sourceShayu {
		t.Fatal("shayuzy1 alias not recognized")
	}
}

func TestTaohuaPlayHostRewrite(t *testing.T) {
	cases := map[string]string{
		"https://thm3u8.com/20261201/x/index.m3u8": "https://thm3u8.org/20261201/x/index.m3u8",
		"https://thm3u8.vip/20261201/x/index.m3u8": "https://thm3u8.co/20261201/x/index.m3u8",
		"https://thm3u8.org/20261201/x/index.m3u8": "https://thm3u8.org/20261201/x/index.m3u8",
		"https://thm3u8.co/20261201/x/index.m3u8":  "https://thm3u8.co/20261201/x/index.m3u8",
		// 2026-12-29 实测 thts4.top 慢域换快域，统一重写到 thm3u8.co
		// （与 config/domain_rewrites.json revision 202612291500 一致）。
		"https://thts4.top/20261201/x/seg.ts": "https://thm3u8.co/20261201/x/seg.ts",
	}
	for in, want := range cases {
		if got := rewriteMaccmsAPIMediaHost(sourceTaohua, in); got != want {
			t.Fatalf("rewrite %s = %s, want %s", in, got, want)
		}
	}
	if canonicalProviderSource("thm3u8.org") != sourceTaohua ||
		canonicalProviderSource("thm3u8.com") != sourceTaohua {
		t.Fatal("thm3u8 alias not recognized")
	}
}

// 大库三源（森林/桃花/鲨鱼）采集改造：pagesize=100 + ac=detail +
// storeEpisodeURLs，目录行带分集地址与简介（vod_content→Desc）进快照；
// 其余 MacCMS 源目录不带 pagesize、搜索维持原有固定 100。
func TestMaccmsBigSourcesPageSizeDetailAndSnapshot(t *testing.T) {
	for _, source := range []string{sourceSenlin, sourceTaohua, sourceShayu} {
		profile, found := maccmsAPIProfileFor(source)
		if !found || profile.catalogPageSize != 100 ||
			!profile.detailCatalog || !profile.storeEpisodeURLs {
			t.Fatalf("%s 应 pagesize=100+ac=detail+带分集: %+v", source, profile)
		}
	}
	for _, source := range []string{sourceChangzhang,
		sourceHeitao, sourceModu, sourceModuR18} {
		profile, _ := maccmsAPIProfileFor(source)
		if profile.catalogPageSize != 0 {
			t.Fatalf("%s 目录不应带 pagesize: %d", source, profile.catalogPageSize)
		}
	}
	previousBuild := buildAllSources
	buildAllSources = "true"
	defer func() { buildAllSources = previousBuild }()
	snapshot := map[string]bool{}
	for _, source := range CatalogSnapshotSources() {
		snapshot[source] = true
	}
	for _, source := range []string{sourceSenlin, sourceTaohua, sourceShayu, source155, sourceNaixx} {
		if !snapshot[source] {
			t.Fatalf("%s 应注册进 CatalogSnapshotSources", source)
		}
	}

	// 森林采集目录：ac=detail+pagesize=100，单集地址与简介保留在目录行
	//（首屏 ac=list 轻量只对 App，采集恒 detail）。
	t.Setenv("DUANJU_CATALOG_DUMP", "1")
	downloader := senlinFixture(t, []string{"https://api.senlin.test/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		query := request.URL.Query()
		if query.Get("ac") != "detail" || query.Get("pagesize") != "100" {
			t.Errorf("森林目录参数错误: %s", request.URL.RawQuery)
		}
		return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"limit":100,"total":1,"list":[
		 {"vod_id":101,"vod_name":"示例视频甲","type_id":22,"type_name":"国产色情","vod_pic":"https://img.test/a.jpg","vod_content":"示例简介","vod_play_url":"在线播放$https://cdn.test/a/index.m3u8"}]}`), nil
	})
	items, more, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceSenlin, 1, "22", "")
	if err != nil || more || len(items) != 1 {
		t.Fatalf("森林目录失败: %v more=%v err=%v", items, more, err)
	}
	if items[0].Desc != "示例简介" || items[0].PlayURL != "https://cdn.test/a/index.m3u8" {
		t.Fatalf("森林目录行应带简介与分集地址: %+v", items[0])
	}

	// 鲨鱼搜索：pagesize=100 且不下发 t/h；多集行 PlayURL 存全部分集。
	downloader = senlinFixture(t, []string{"https://api.shayu.test/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		query := request.URL.Query()
		if query.Get("ac") != "detail" || query.Get("pagesize") != "100" ||
			query.Get("t") != "" || query.Get("h") != "" {
			t.Errorf("鲨鱼搜索参数错误: %s", request.URL.RawQuery)
		}
		return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"limit":100,"total":1,"list":[
		 {"vod_id":"21","vod_name":"示例国产","type_id":"1","type_name":"国产情色","vod_content":"鲨鱼简介","vod_play_url":"第1集$https://cdn.test/1.m3u8#第2集$https://cdn.test/2.m3u8"}]}`), nil
	})
	items, _, err = downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceShayu, 1, "", "示例")
	if err != nil || len(items) != 1 {
		t.Fatalf("鲨鱼搜索失败: %v %v", items, err)
	}
	if items[0].Desc != "鲨鱼简介" ||
		!strings.Contains(items[0].PlayURL, "https://cdn.test/1.m3u8") ||
		!strings.Contains(items[0].PlayURL, "https://cdn.test/2.m3u8") ||
		items[0].EpisodeCount != 2 {
		t.Fatalf("鲨鱼目录行应带简介与全部分集: %+v", items[0])
	}

	// 桃花「全部」单次请求（不带 t）：同样 ac=detail+pagesize=100。
	downloader = senlinFixture(t, []string{"https://api.taohua.test/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		query := request.URL.Query()
		if query.Get("ac") != "detail" || query.Get("pagesize") != "100" || query.Get("t") != "" {
			t.Errorf("桃花全部参数错误: %s", request.URL.RawQuery)
		}
		return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"limit":100,"total":0,"list":[]}`), nil
	})
	if _, _, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceTaohua, 1, "", ""); err != nil {
		t.Fatalf("桃花全部目录失败: %v", err)
	}

	// 其余源不变：厂长目录不带 pagesize，155 搜索仍固定 100。
	downloader = senlinFixture(t, []string{"https://api.cz.test/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		if request.URL.Query().Get("pagesize") != "" {
			t.Errorf("厂长目录不应带 pagesize: %s", request.URL.RawQuery)
		}
		return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"total":1,"list":[
		 {"vod_id":9,"vod_name":"示例短剧","type_id":5,"type_name":"短剧"}]}`), nil
	})
	if _, _, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceChangzhang, 1, "", ""); err != nil {
		t.Fatalf("厂长目录失败: %v", err)
	}
	downloader = senlinFixture(t, []string{"https://api.155.test/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		if request.URL.Query().Get("pagesize") != "100" {
			t.Errorf("155 搜索应维持 pagesize=100: %s", request.URL.RawQuery)
		}
		return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"total":1,"list":[
		 {"vod_id":1,"vod_name":"示例甲","type_id":38,"type_name":"女优明星"}]}`), nil
	})
	if _, _, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), source155, 1, "", "示例"); err != nil {
		t.Fatalf("155 搜索失败: %v", err)
	}
}

func TestMaccmsAPIHasMorePageSize100(t *testing.T) {
	// 鲨鱼口径：total=296403、limit=100 ⇒ pagecount=2965。
	page := maccmsAPIPage{PageCount: 2965, Limit: 100, Total: 296403}
	if !maccmsAPIHasMore(page, 2964) || maccmsAPIHasMore(page, 2965) {
		t.Fatal("pagecount 判定应适配 100/页")
	}
	// pagecount 缺失时按 total/limit 推算，不能写死 20/页。
	page = maccmsAPIPage{Limit: 100, Total: 296403}
	if !maccmsAPIHasMore(page, 2964) || maccmsAPIHasMore(page, 2965) {
		t.Fatal("total/limit 兜底判定应适配 100/页")
	}
	page = maccmsAPIPage{Limit: 20, Total: 50}
	if !maccmsAPIHasMore(page, 2) || maccmsAPIHasMore(page, 3) {
		t.Fatal("total/limit 兜底判定应适配 20/页")
	}
	if maccmsAPIHasMore(maccmsAPIPage{}, 1) {
		t.Fatal("无分页信息应判定到底")
	}
}
