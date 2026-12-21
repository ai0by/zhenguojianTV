package core

import (
	"context"
	"errors"
	"io"
	"net/http"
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

func TestSenlinCatalogFiltersExcludedCategories(t *testing.T) {
	downloader := senlinFixture(t, []string{"https://api.senlin.test/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		if request.URL.Path != "/api.php/provide/vod/" {
			t.Fatalf("意外请求 %s", request.URL.Path)
		}
		if request.URL.Query().Get("ac") != "list" {
			t.Errorf("目录参数错误: %s", request.URL.RawQuery)
		}
		return sourceFixtureResponse(request, http.StatusOK, senlinPageFixture), nil
	})
	items, more, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceSenlin, 1, "", "")
	if err != nil {
		t.Fatalf("目录失败: %v", err)
	}
	if len(items) != 1 || !more {
		t.Fatalf("排除分类未过滤: %d more=%v", len(items), more)
	}
	if items[0].ID != "senlin:101" || items[0].Category != "国产色情" {
		t.Errorf("映射错误: %+v", items[0])
	}
	if _, _, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceSenlin, 1, "29", ""); err == nil {
		t.Fatal("排除分类不应可筛选")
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
	if err != nil || len(items) != 1 {
		t.Fatalf("搜索过滤失败: %d %v", len(items), err)
	}
	drama, chapters, err := downloader.fetchMaccmsAPIDetail(context.Background(), sourceSenlin, "101")
	if err != nil || len(chapters) != 1 {
		t.Fatalf("详情失败: %v", err)
	}
	if drama.ID != "senlin:101" || chapters[0].VideoURL != "https://cdn.test/a/index.m3u8" || chapters[0].Source != sourceSenlin {
		t.Errorf("详情映射错误: %+v %+v", drama, chapters[0])
	}
	if _, _, err := downloader.fetchMaccmsAPIDetail(context.Background(), sourceSenlin, "102"); err == nil {
		t.Fatal("排除分类详情应拒绝")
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
	if err != nil || len(items) != 1 {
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
	for _, source := range CatalogSnapshotSources() {
		if source == sourceSenlin {
			t.Fatal("森林资源不应进目录快照")
		}
	}
	profile, found := maccmsAPIProfileFor(sourceSenlin)
	if !found || len(profile.categories) != 35 {
		t.Fatalf("分类注册错误: %d", len(profile.categories))
	}
	for _, excluded := range []int{29, 31, 34, 44, 48, 52, 58} {
		if profile.allowedCategory(excluded) {
			t.Fatalf("分类 %d 应排除", excluded)
		}
	}
	if !validNativeCategory(sourceSenlin, "22") || validNativeCategory(sourceSenlin, "29") {
		t.Fatal("分类校验错误")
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
	// 155：排除分类与违规标题全挡，wd+t 不透传 t。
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
	if err != nil || len(items) != 1 || items[0].ID != "zy155:1" {
		t.Fatalf("155 过滤失败: %v %v", items, err)
	}
	// 厂长：未选分类默认 t=5 且目录走 ac=detail（list 无封面）。
	downloader = senlinFixture(t, []string{"https://api.cz.test/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		query := request.URL.Query()
		if query.Get("t") != "5" || query.Get("ac") != "detail" {
			t.Errorf("厂长默认参数错误: %s", request.URL.RawQuery)
		}
		return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"total":1,"list":[
		 {"vod_id":9,"vod_name":"示例短剧","type_id":5,"type_name":"短剧","vod_pic":"https://img.test/c.jpg"}]}`), nil
	})
	items, _, err = downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceChangzhang, 1, "", "")
	if err != nil || len(items) != 1 {
		t.Fatalf("厂长目录失败: %v %v", items, err)
	}
	// 奶香香：搜索走 suggest + detail 后过滤排除类。
	downloader = senlinFixture(t, []string{"https://api.nxx.test/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		if strings.Contains(request.URL.Path, "suggest") {
			return sourceFixtureResponse(request, http.StatusOK, `{"list":[{"id":7},{"id":8}]}`), nil
		}
		return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"total":2,"list":[
		 {"vod_id":7,"vod_name":"示例甲","type_id":29,"type_name":"中文字幕"},
		 {"vod_id":8,"vod_name":"示例乙","type_id":32,"type_name":"强奸乱伦"}]}`), nil
	})
	items, _, err = downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceNaixx, 1, "", "示例")
	if err != nil || len(items) != 1 || items[0].ID != "naixx:7" {
		t.Fatalf("奶香香 suggest 过滤失败: %v %v", items, err)
	}
	// 快照源：厂长/155/奶香香按森林原则在线不进快照，只有黑桃进。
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
	if !found || len(profile.categories) != 29 {
		t.Fatalf("黑桃分类注册错误: %d", len(profile.categories))
	}
	if profile.allowedCategory(64) || validNativeCategory(sourceHeitao, "64") {
		t.Fatal("校园爱情分类应排除")
	}
	if canonicalProviderSource("zy.heitaodj.com") != sourceHeitao ||
		canonicalProviderSource("heitaodj10.com") != sourceHeitao {
		t.Fatal("黑桃域名别名未注册")
	}
	if len(profile.builtins) != 14 || profile.builtins[0] != "https://zy.heitaodj.com" {
		t.Fatalf("黑桃线路池顺序错误: %v", profile.builtins)
	}
	// 四站地址池：官方公布/发布页域名全登记，采集接口在前、兜底在后。
	for source, want := range map[string]int{
		source155: 22, sourceNaixx: 31, sourceChangzhang: 5,
	} {
		pool, ok := maccmsAPIProfileFor(source)
		if !ok || len(pool.builtins) != want {
			t.Fatalf("%s 线路池数量错误: %d", source, len(pool.builtins))
		}
	}
	downloader := senlinFixture(t, []string{"https://api.heitao.test/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":1,"total":2,"list":[{"vod_id":201,"vod_name":"示例短剧甲","type_id":17,"type_name":"都市其他","vod_pic":"https://img.test/a.jpg"},{"vod_id":202,"vod_name":"示例短剧乙","type_id":64,"type_name":"校园爱情","vod_pic":"https://img.test/b.jpg"}]}`), nil
	})
	items, _, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceHeitao, 1, "", "")
	if err != nil || len(items) != 1 || items[0].ID != "heitao:201" {
		t.Fatalf("黑桃目录过滤错误: %d %v", len(items), err)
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
}

func TestHeitaoCatalogCarriesEpisodes(t *testing.T) {
	// 黑桃目录走 ac=detail 且分集地址随条目存入快照，详情在线失败时兜底。
	downloader := senlinFixture(t, []string{"https://api.heitao.test/api.php/provide/vod/"}, func(request *http.Request) (*http.Response, error) {
		if request.URL.Query().Get("ac") != "detail" {
			t.Errorf("黑桃目录应走 ac=detail: %s", request.URL.RawQuery)
		}
		return sourceFixtureResponse(request, http.StatusOK, `{"code":1,"page":1,"pagecount":75,"limit":20,"total":1483,"list":[
		 {"vod_id":3040,"vod_name":"示例短剧","type_id":13,"type_name":"家庭纠葛","vod_pic":"https://img.test/a.jpg","vod_play_url":"第1集$https://vod.test/ep1/index.m3u8#第2集$https://vod.test/ep2/index.m3u8#第3集$https://vod.test/ep3/index.m3u8"}]}`), nil
	})
	items, _, err := downloader.fetchMaccmsAPICatalogPage(context.Background(), sourceHeitao, 1, "", "")
	if err != nil || len(items) != 1 {
		t.Fatalf("黑桃目录失败: %d %v", len(items), err)
	}
	if items[0].EpisodeCount != 3 {
		t.Fatalf("黑桃集数未带出: %+v", items[0])
	}
	chapters := parseMaccmsAPIPlayURL(items[0].PlayURL)
	if len(chapters) != 3 || chapters[1].VideoURL != "https://vod.test/ep2/index.m3u8" {
		t.Fatalf("黑桃分集地址未随条目保存: %q %+v", items[0].PlayURL, chapters)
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
	if pages != 5 || len(items) != 5 {
		t.Fatalf("稀疏首屏未补页: pages=%d items=%d", pages, len(items))
	}
}
