package core

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// 详情响应里 related_list 挂着别的剧（同样带 episodes），剧级对象必须锚定在
// 请求的那一部上，否则分集标题会串到别的剧。
func TestYeguoDramaObjectAnchorsOnRequestedDrama(t *testing.T) {
	root := map[string]any{
		"video_id": "3704",
		"title":    "目标剧",
		"episodes": []any{
			map[string]any{"id": "188395", "sort": float64(1), "title": "第1集"},
		},
		"related_list": []any{
			map[string]any{
				"video_id": "3429",
				"title":    "别的剧",
				"episodes": []any{
					map[string]any{"id": "186807", "sort": float64(1), "title": "如何成为鸭王"},
				},
			},
		},
	}
	meta := yeguoDramaObject(root, "3704")
	if meta == nil {
		t.Fatal("yeguoDramaObject returned nil")
	}
	if got := yeguoText(meta, "title"); got != "目标剧" {
		t.Fatalf("anchored on %q, want 目标剧", got)
	}
	rows := yeguoEpisodeRows(meta)
	if len(rows) != 1 || rows[0].id != "188395" {
		t.Fatalf("episodes = %#v, want only the requested drama's episode", rows)
	}
}

// 分集真实字段是 id（不是 episode_id），序号是 sort；缺 sort 时按数组顺序补。
func TestYeguoEpisodeRowsUseIDAndSort(t *testing.T) {
	drama := map[string]any{
		"episodes": []any{
			map[string]any{"id": "ep-2", "sort": float64(2), "title": "第二集"},
			map[string]any{"id": "ep-1", "sort": float64(1), "title": "第一集"},
			map[string]any{"id": "ep-3", "title": "第三集"},
			map[string]any{"id": "ep-2", "sort": float64(2), "title": "重复"},
			map[string]any{"id": "ep-ad", "is_adv": true, "title": "广告"},
		},
	}
	rows := yeguoEpisodeRows(drama)
	if len(rows) != 3 {
		t.Fatalf("got %d episodes, want 3 (dedup + skip ads): %#v", len(rows), rows)
	}
	wantIDs := []string{"ep-1", "ep-2", "ep-3"}
	for index, want := range wantIDs {
		if rows[index].id != want {
			t.Fatalf("episode %d = %q, want %q (rows=%#v)", index, rows[index].id, want, rows)
		}
	}
	if rows[2].index != 3 {
		t.Fatalf("episode without sort got index %d, want 3 (array position)", rows[2].index)
	}
}

// 站点把 content_access_type 分 free/coin/vip，但播放接口并不拦付费，
// 所以列表与详情都不该把剧标成 VIP（否则详情页会弹"这是一集 VIP 内容"）。
// 0.8.24：翻页翻到空是**正常收尾**，不是错误。
//
// 目录只有 52 页，第 53 页起服务端回空列表。以前这里也抛"野果暂未返回剧集"，
// catalogdump 于是把整站（1033 条）判成失败 → 快照只能沿用上一轮，永远停在
// 旧数据。搜索场景仍然要报错，否则 UI 会把站点故障显示成"没有这部剧"。
func TestYeguoCatalogEmptyPageIsNotAnError(t *testing.T) {
	downloader := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		if request.URL.String() == providerMirrorConfigURL {
			return sourceFixtureResponse(request, http.StatusOK, `{"version":1,"ttl_seconds":3600,"sources":{}}`), nil
		}
		// 任何路径都回空列表，模拟"翻到最后一页之后"。
		return sourceFixtureResponse(request, http.StatusOK, `{"items":[]}`), nil
	})
	items, more, err := downloader.fetchYeguoCatalogPage(context.Background(), 53, "")
	if err != nil {
		t.Fatalf("翻到空页不该报错：%v", err)
	}
	if len(items) != 0 {
		t.Fatalf("空页不该有数据，实际 %d 条", len(items))
	}
	if more {
		t.Fatal("空页之后不该还有更多")
	}
}

func TestYeguoHomePageIsOrderedByCoverDate(t *testing.T) {
	downloader := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		if request.URL.String() == providerMirrorConfigURL {
			return sourceFixtureResponse(request, http.StatusOK, `{"version":1,"ttl_seconds":3600,"sources":{}}`), nil
		}
		body := `[
			{"list":1},
			[2,3],
			{"video_id":"1","title":"旧剧","cover":"https://pic.test/upload/20261101/old.png"},
			{"video_id":"2","title":"新剧","cover":"https://pic.test/upload/20261126/new.png"}
		]`
		return sourceFixtureResponse(request, http.StatusOK, body), nil
	})
	items, _, err := downloader.fetchYeguoCatalogPage(context.Background(), 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].ID != "yeguo:2" {
		t.Fatalf("首页应按日期从新到旧: %+v", items)
	}
	if items[0].OnlineDate != "2026-11-26" || items[1].OnlineDate != "2026-11-01" {
		t.Fatalf("封面日期未解析: %s / %s", items[0].OnlineDate, items[1].OnlineDate)
	}
}

func TestYeguoDefaultCatalogAsksForNewest(t *testing.T) {
	var form string
	downloader := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		if request.URL.String() == providerMirrorConfigURL {
			return sourceFixtureResponse(request, http.StatusOK, `{"version":1,"ttl_seconds":3600,"sources":{}}`), nil
		}
		if !strings.HasSuffix(request.URL.Path, "/api/theater/exploreList") {
			return sourceFixtureResponse(request, http.StatusOK, `{}`), nil
		}
		body, _ := io.ReadAll(request.Body)
		form = string(body)
		return sourceFixtureResponse(request, http.StatusOK, `{"data":{"list":[{"video_id":"1","title":"新剧"}]}}`), nil
	})
	items, _, err := downloader.fetchYeguoCatalogPage(context.Background(), 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("items = %d", len(items))
	}
	if !strings.Contains(form, "recommend=1") {
		t.Fatalf("默认目录应按时间排序，form = %q", form)
	}
}

func TestYeguoCatalogDoesNotMarkPaidDramasAsVip(t *testing.T) {
	root := map[string]any{
		"items": []any{
			map[string]any{"video_id": "3704", "title": "免费剧", "content_access_type": "free"},
			map[string]any{"video_id": "3429", "title": "金币剧", "content_access_type": "coin"},
			map[string]any{"video_id": "3516", "title": "会员剧", "content_access_type": "vip"},
		},
	}
	items := yeguoDramas(root)
	if len(items) != 3 {
		t.Fatalf("got %d dramas, want 3", len(items))
	}
	for _, item := range items {
		if item.VIP == nil || *item.VIP {
			t.Fatalf("%q marked VIP, want playable: %#v", item.Title, item.VIP)
		}
	}
}

// 0.8.10：密钥发现必须跳过「源级并发门」。
//
// 真机现象：野果点播永远失败，报「站点当前不可用」，而单独跑发现只要 2 秒。
// 根因是 `yeguoAPICall` 读完响应、还没关 body 时就去解密，解密要触发密钥发现，
// 发现又要发请求 —— 但源级并发门还被这次请求占着，于是发现一直在等自己，
// 直到超时。这里把门手动占住，验证发现仍能完成。
func TestYeguoCryptoDiscoveryIgnoresSourceGate(t *testing.T) {
	resetProviderMirrorCaches()
	downloader := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		if request.URL.String() == providerMirrorConfigURL {
			return sourceFixtureResponse(request, http.StatusOK, `{"version":1,"ttl_seconds":3600,"sources":{}}`), nil
		}
		switch {
		case request.URL.Path == "/":
			return sourceFixtureResponse(request, http.StatusOK,
				`<html><head><script type="module" src="/_nuxt/config.js"></script></head><body></body></html>`), nil
		case request.URL.Path == "/_nuxt/config.js":
			return sourceFixtureResponse(request, http.StatusOK,
				"var n={mode:'CBC',key:t('2acf7e91e9864673'),iv:t('1c29882d3ddfcfd6'),sign_key:t('5589d41f92a597d016b037ac37db243d')};"), nil
		default:
			return nil, fmt.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
		}
	})
	// 把野果源的门占住，并且把请求间隔调到很大：只要发现请求走了门，就一定超时。
	downloader.limiter.interval = time.Minute
	downloader.limiter.mu.Lock()
	downloader.limiter.gates[sourceYeguo] = &requestGate{busy: true}
	downloader.limiter.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	config, err := downloader.discoverYeguoCrypto(ctx)
	if err != nil {
		t.Fatalf("discovery must bypass the source gate, got %v", err)
	}
	if config.Key != "2acf7e91e9864673" || config.IV != "1c29882d3ddfcfd6" {
		t.Fatalf("unexpected crypto config: %#v", config)
	}
}

// 2026-12-29/30：野果换到 zkhypxsi.cc / bqjduioa.cc / ygdj41.com 族（国内直连
// 200），页面镜像与 API 各自独立。内置池必须排在最前，远程配置同步；旧域名族
// 保留在池尾兜底。
func TestYeguoMirrorsPreferDirectZkhypxsi(t *testing.T) {
	wantMirrors := []string{
		"https://22e8d4.zkhypxsi.cc",
		"https://api.zkhypxsi.cc",
		"https://as.zkhypxsi.cc",
		"https://blue.zkhypxsi.cc",
		"https://www.zkhypxsi.cc",
		"https://ygdj41.com",
		"https://api.bqjduioa.cc",
		"https://22e8d4.bqjduioa.cc",
		"https://as.bqjduioa.cc",
		"https://blue.bqjduioa.cc",
		"https://www.bqjduioa.cc",
		"https://ygdj40.com",
		"https://www.ygdj40.com",
		"https://22e8d4.nmaebrfd.cc",
		"https://as.nmaebrfd.cc",
		"https://blue.nmaebrfd.cc",
		"https://www.nmaebrfd.cc",
	}
	if len(yeguoBaseMirrors) != len(wantMirrors) {
		t.Fatalf("yeguoBaseMirrors = %v, want %v", yeguoBaseMirrors, wantMirrors)
	}
	for index, want := range wantMirrors {
		if yeguoBaseMirrors[index] != want {
			t.Fatalf("yeguoBaseMirrors[%d] = %q, want %q", index, yeguoBaseMirrors[index], want)
		}
	}
	if yeguoBaseURL != wantMirrors[0] {
		t.Fatalf("yeguoBaseURL = %q, want %q", yeguoBaseURL, wantMirrors[0])
	}
	if len(yeguoAPIBaseMirrors) < 3 || yeguoAPIBaseMirrors[0] != "https://api.zkhypxsi.cc" ||
		yeguoAPIBaseMirrors[1] != "https://api.bqjduioa.cc" {
		t.Fatalf("yeguoAPIBaseMirrors = %v, want api.zkhypxsi.cc + api.bqjduioa.cc first", yeguoAPIBaseMirrors)
	}
	for _, host := range []string{"22e8d4.zkhypxsi.cc", "api.zkhypxsi.cc", "as.zkhypxsi.cc", "ygdj41.com",
		"22e8d4.bqjduioa.cc", "api.bqjduioa.cc", "blue.bqjduioa.cc",
		"22e8d4.nmaebrfd.cc", "as.nmaebrfd.cc", "api.nmaebrfd.cc", "ygdj40.com",
		"22e8d4.hcyhkokt.cc", "as.hcyhkokt.cc", "api.hcyhkokt.cc",
		"22e8d4.jihhwozu.cc", "api.jihhwozu.cc"} {
		if got := providerSourceForURL("https://" + host + "/x"); got != sourceYeguo {
			t.Fatalf("providerSourceForURL(%s) = %q, want %q", host, got, sourceYeguo)
		}
	}

	// 远程配置同步检查（与黄豆失效镜像单测同款）。
	remote := readProviderMirrorConfigSources(t)["yeguo"]
	if len(remote) != len(yeguoBaseMirrors) {
		t.Fatalf("config yeguo mirrors = %v, want %v", remote, yeguoBaseMirrors)
	}
	for index := range yeguoBaseMirrors {
		if remote[index] != yeguoBaseMirrors[index] {
			t.Fatalf("config yeguo mirrors = %v, want %v", remote, yeguoBaseMirrors)
		}
	}
}

// API 域名候选：第一个域名失败（连接错误或非 2xx）必须自动落到下一个。
func TestYeguoAPICallFallsBackToNextBase(t *testing.T) {
	resetProviderMirrorCaches()
	var hosts []string
	downloader := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		if request.URL.String() == providerMirrorConfigURL {
			return sourceFixtureResponse(request, http.StatusOK, `{"version":1,"ttl_seconds":3600,"sources":{}}`), nil
		}
		hosts = append(hosts, request.URL.Hostname())
		if request.URL.Hostname() == "api.zkhypxsi.cc" {
			return sourceFixtureResponse(request, http.StatusBadGateway, `bad gateway`), nil
		}
		return sourceFixtureResponse(request, http.StatusOK, `{"errcode":0,"data":{"list":[{"video_id":"1","title":"新剧"}]}}`), nil
	})
	decoded, err := downloader.yeguoAPICall(context.Background(), "/api/theater/exploreList", map[string]string{"page": "1"})
	if err != nil {
		t.Fatalf("API 域名兜底失败: %v", err)
	}
	if len(hosts) < 2 || hosts[0] != "api.zkhypxsi.cc" || hosts[1] != "api.bqjduioa.cc" {
		t.Fatalf("请求域名顺序 = %v, want [api.zkhypxsi.cc api.bqjduioa.cc]", hosts)
	}
	if items := yeguoDramas(decoded); len(items) != 1 || items[0].Title != "新剧" {
		t.Fatalf("兜底响应解析异常: %#v", items)
	}
}

// 0.9.2：野果列表里的 tags 是字符串数组，要原样带进 Drama.Tags 供标签筛选使用，
// 同时第一枚标签仍可作为分类名兜底。
func TestYeguoDramasKeepTags(t *testing.T) {
	root := map[string]any{
		"data": map[string]any{
			"list": []any{
				map[string]any{
					"video_id": "4875",
					"title":    "妈，束手就擒吧",
					"tags":     []any{"都市", "家庭", "悬疑"},
				},
			},
		},
	}
	items := yeguoDramas(root)
	if len(items) != 1 {
		t.Fatalf("items = %#v, want 1", items)
	}
	if got := strings.Join(items[0].Tags, ","); got != "都市,家庭,悬疑" {
		t.Fatalf("tags = %q, want 都市,家庭,悬疑", got)
	}
	if items[0].CategoryName != "都市" {
		t.Fatalf("category = %q, want 都市 (first tag fallback)", items[0].CategoryName)
	}
}
