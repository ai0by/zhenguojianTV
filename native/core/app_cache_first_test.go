package core

import (
	"context"
	"net/http"
	"reflect"
	"testing"
	"time"
)

func TestSelectMaccmsFirstScreenBases(t *testing.T) {
	bases := []string{
		"https://a.example/api.php/provide/vod/",
		"https://b.example/api.php/provide/vod/",
		"https://proxy.example/?url={url}",
		"https://c.example/api.php/provide/vod/",
		"https://d.example/api.php/provide/vod/",
	}
	got := selectMaccmsFirstScreenBases(bases, "https://c.example", "/api.php/provide/vod/")
	want := []string{
		"https://c.example/api.php/provide/vod/",
		"https://proxy.example/?url={url}",
		"https://a.example/api.php/provide/vod/",
		"https://b.example/api.php/provide/vod/",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("瘦身应为记住线+反代+2直连: %v", got)
	}
	got = selectMaccmsFirstScreenBases(bases, "https://proxy.example/?url={url}", "/api.php/provide/vod/")
	want = []string{
		"https://proxy.example/?url={url}",
		"https://a.example/api.php/provide/vod/",
		"https://b.example/api.php/provide/vod/",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("记住反代胜出应排首且不重复: %v", got)
	}
}

func TestCatalogCacheFirstStaleReturnsWithoutNetwork(t *testing.T) {
	engine := &nativeEngine{
		directory: t.TempDir(),
		downloader: &Downloader{client: &http.Client{}, providerHosts: map[string]string{},
			limiter: newRequestLimiter(3, 0)},
		catalogs: map[string][]nativeDrama{
			sourceNaixx: {{ID: "naixx:1", Source: sourceNaixx, Title: "缓存条目", Category: "国产"}},
		},
		catalogStates: map[string]nativeCatalogState{
			sourceNaixx: {UpdatedAt: time.Now().Add(-24 * time.Hour), Page: 1, HasMore: true},
		},
	}
	// 预占后台刷节流，避免测试真的发网络请求。
	shardRefreshMu.Lock()
	shardRefreshAt[nativeCatalogKey(sourceNaixx, "", "")] = time.Now()
	shardRefreshMu.Unlock()
	result, err := engine.nativeCatalogOnce(context.Background(), nativeInput{
		Action: "catalog", Source: sourceNaixx, Page: 1,
	})
	if err != nil || len(result.Items) != 1 || result.Items[0].Title != "缓存条目" {
		t.Fatalf("stale 缓存应先行返回不阻塞网络: %+v err=%v", result, err)
	}
	if result.Fresh {
		t.Fatal("过期缓存不应标 fresh")
	}
}

func TestMergeNativeDramaLightRowKeepsEpisodes(t *testing.T) {
	previous := nativeDrama{ID: "modu:1", Episodes: 75, Cover: "https://img.example/a.jpg", Description: "简介"}
	fresh := nativeDrama{ID: "modu:1", Episodes: 1, Title: "新标题"}
	merged := mergeNativeDrama(previous, fresh)
	if merged.Episodes != 75 || merged.Cover == "" || merged.Description == "" {
		t.Fatalf("轻量行不应冲掉集数/封面/简介: %+v", merged)
	}
}
