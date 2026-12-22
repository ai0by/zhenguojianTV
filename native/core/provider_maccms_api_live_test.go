package core

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"
)

// SENLIN_LIVE_TEST=1 时真网验证森林资源目录 / 分类 / 搜索 /
// 详情 / 播放列表与主备接口。只取播放列表文本，不下载分片。
func TestSenlinLive(t *testing.T) {
	if os.Getenv("SENLIN_LIVE_TEST") != "1" {
		t.Skip("未设置 SENLIN_LIVE_TEST")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatalf("初始化原生引擎失败: %v", err)
	}
	downloader := engine.downloader
	downloader.proxyRouter = &proxyRouter{}
	downloader.client = &http.Client{Transport: http.DefaultTransport, Timeout: 30 * time.Second}
	items, more, err := downloader.fetchMaccmsAPICatalogPage(ctx, sourceSenlin, 1, "", "")
	if err != nil || len(items) == 0 || !more {
		t.Fatalf("目录失败: %d more=%v %v", len(items), more, err)
	}
	categorized, _, err := downloader.fetchMaccmsAPICatalogPage(ctx, sourceSenlin, 1, "22", "")
	if err != nil || len(categorized) == 0 {
		t.Fatalf("分类目录失败: %d %v", len(categorized), err)
	}
	searched, _, err := downloader.fetchMaccmsAPICatalogPage(ctx, sourceSenlin, 1, "", "国产")
	if err != nil || len(searched) == 0 {
		t.Fatalf("搜索失败: %d %v", len(searched), err)
	}
	_, chapters, err := downloader.fetchMaccmsAPIDetail(ctx, sourceSenlin, items[0].SourceID)
	if err != nil || len(chapters) == 0 {
		t.Fatalf("详情失败: %v", err)
	}
	playlist, _, err := downloader.fetchMediaPlaylist(ctx, chapters[0].VideoURL, chapters[0].Referer)
	if err != nil || len(playlist) == 0 {
		t.Fatalf("播放列表失败: %v", err)
	}
	profile, _ := maccmsAPIProfileFor(sourceSenlin)
	for _, origin := range profile.builtins {
		page, err := downloader.maccmsAPIRequestOnce(ctx, profile, origin+profile.apiPath, origin, map[string][]string{"ac": {"list"}})
		if err != nil || page.Total == 0 {
			t.Fatalf("接口 %s 失败: %v", origin, err)
		}
	}
}

// MACMS_LIVE_TEST=1 时真网验证厂长 / 155 / 黑桃目录、详情与播放列表。
func TestMaccmsNewSourcesLive(t *testing.T) {
	if os.Getenv("MACMS_LIVE_TEST") != "1" {
		t.Skip("未设置 MACMS_LIVE_TEST")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatalf("初始化原生引擎失败: %v", err)
	}
	downloader := engine.downloader
	downloader.proxyRouter = &proxyRouter{}
	downloader.client = &http.Client{Transport: http.DefaultTransport, Timeout: 30 * time.Second}
	for _, source := range []string{sourceChangzhang, source155, sourceHeitao} {
		items, more, err := downloader.fetchMaccmsAPICatalogPage(ctx, source, 1, "", "")
		if err != nil || len(items) == 0 || !more {
			t.Fatalf("%s 目录失败: %d more=%v %v", source, len(items), more, err)
		}
		t.Logf("%s 目录 %d 条 首条 %s 集数 %d playURL长度 %d", source, len(items), items[0].ID, items[0].EpisodeCount, len(items[0].PlayURL))
		_, chapters, err := downloader.fetchMaccmsAPIDetail(ctx, source, items[0].SourceID)
		if err != nil || len(chapters) == 0 {
			t.Fatalf("%s 详情失败: %v", source, err)
		}
		playlist, _, err := downloader.fetchMediaPlaylist(ctx, chapters[0].VideoURL, chapters[0].Referer)
		if err != nil || len(playlist) == 0 {
			t.Fatalf("%s 播放列表失败: %v", source, err)
		}
		t.Logf("%s 详情 %d 集 播放列表 %d 字节", source, len(chapters), len(playlist))
	}
}
