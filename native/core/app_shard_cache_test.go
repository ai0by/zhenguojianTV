package core

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func TestGunzipCatalogSnapshotRoundTrip(t *testing.T) {
	plain := []byte(`{"source":"shayu","part":"p001","items":[]}`)
	var buffer bytes.Buffer
	writer, _ := gzip.NewWriterLevel(&buffer, gzip.BestCompression)
	writer.Write(plain)
	writer.Close()
	got, err := gunzipCatalogSnapshot(buffer.Bytes())
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("gzip 往返失败: %v %s", err, got)
	}
	legacy, err := gunzipCatalogSnapshot(plain)
	if err != nil || !bytes.Equal(legacy, plain) {
		t.Fatalf("旧明文应原样返回: %v", err)
	}
}

func TestCatalogSnapshotIndexPartsParse(t *testing.T) {
	body := []byte(`{"version":2,"generatedAt":"2026-12-26T00:00:00Z","algorithm":"aes-256-gcm","sources":{"shayu":{"count":3,"size":100,"encoding":"gzip","sha256":"x","parts":[{"id":"p001","label":"国产","file":"sources/shayu/p001.json.enc","shard":"catalog-s5","sha256":"a","count":2,"size":60,"encoding":"gzip"}]},"hongguo":{"file":"sources/hongguo.json.enc","sha256":"b","count":1}}}`)
	var index catalogSnapshotIndex
	if err := json.Unmarshal(body, &index); err != nil {
		t.Fatal(err)
	}
	asset := index.Sources["shayu"]
	if asset.File != "" || len(asset.Parts) != 1 || asset.Parts[0].Label != "国产" {
		t.Fatalf("分片清单解析错误: %+v", asset)
	}
}

func TestApplyCatalogSnapshotPartMergesWithoutClearing(t *testing.T) {
	engine := &nativeEngine{
		directory: t.TempDir(),
		catalogs: map[string][]nativeDrama{
			sourceShayu: {{ID: "shayu:1", Source: sourceShayu, Title: "旧", Category: "国产情色"}},
		},
		catalogStates: map[string]nativeCatalogState{},
	}
	payload := catalogSnapshotPayload{Source: sourceShayu, Part: "p001", Items: []nativeDrama{
		{ID: "shayu:2", Source: sourceShayu, Title: "新", Category: "网红主播", Description: "简介", PlayURL: "https://example.com/a.m3u8"},
	}}
	if err := engine.applyCatalogSnapshotPart(sourceShayu, payload); err != nil {
		t.Fatal(err)
	}
	if len(engine.catalogs[sourceShayu]) != 1 || engine.shardStoreCount(sourceShayu) != 1 {
		t.Fatalf("分片应落盘、overlay 保留旧条目，overlay=%d store=%d",
			len(engine.catalogs[sourceShayu]), engine.shardStoreCount(sourceShayu))
	}
	local, ok := engine.localShardCatalog(sourceShayu, "", "新", "", 1)
	if !ok || len(local.Items) != 1 || local.Items[0].ID != "shayu:2" {
		t.Fatalf("本地搜索应命中缓存条目: %+v ok=%v", local, ok)
	}
	if _, ok := engine.localShardCatalog(sourceShayu, "不存在分类", "", "", 1); ok {
		t.Fatal("本地无该分类应回落在线")
	}
}

func TestShardLocalFirstRequiresDownloadedPartsAndSkipsDump(t *testing.T) {
	engine := &nativeEngine{directory: t.TempDir()}
	if engine.shardLocalFirstEnabled(sourceTaohua) {
		t.Fatal("未下载分片时本地优先必须关，否则在线分页被残留缓存截断")
	}
	engine.saveCatalogSnapshotState(catalogSnapshotState{
		Parts: map[string]string{"taohua/p001": "abc"},
	})
	if !engine.shardLocalFirstEnabled(sourceTaohua) {
		t.Fatal("下载过分片后本地优先应开启")
	}
	if engine.shardLocalFirstEnabled(sourceSenlin) {
		t.Fatal("没下载过分片的站源不能借用别源的下载记录")
	}
	// 远端采集逐页在线：本地优先会让每类只采到第 1 页
	// （桃花全量只剩 851 条的根因），dump 模式必须关。
	t.Setenv("DUANJU_CATALOG_DUMP", "1")
	if engine.shardLocalFirstEnabled(sourceTaohua) {
		t.Fatal("catalogdump 模式本地优先必须关")
	}
}

func TestSenlinShardKeepsAllCategories(t *testing.T) {
	engine := &nativeEngine{
		directory:     t.TempDir(),
		catalogs:      map[string][]nativeDrama{},
		catalogStates: map[string]nativeCatalogState{},
	}
	payload := catalogSnapshotPayload{Source: sourceSenlin, Part: "p001", Items: []nativeDrama{
		{ID: "senlin:1", Source: sourceSenlin, Title: "示例甲", Category: "91探花", PlayURL: "https://example.com/a.m3u8"},
		{ID: "senlin:2", Source: sourceSenlin, Title: "示例乙", Category: "国产色情", PlayURL: "https://example.com/b.m3u8"},
	}}
	if err := engine.applyCatalogSnapshotPart(sourceSenlin, payload); err != nil {
		t.Fatal(err)
	}
	if engine.shardStoreCount(sourceSenlin) != 2 || len(engine.catalogs[sourceSenlin]) != 0 {
		t.Fatalf("分类白名单已删，分片落盘应保留全部分类且不进内存桶: store=%d overlay=%d",
			engine.shardStoreCount(sourceSenlin), len(engine.catalogs[sourceSenlin]))
	}
	local, ok := engine.localShardCatalog(sourceSenlin, "", "示例", "", 1)
	if !ok || len(local.Items) != 2 {
		t.Fatalf("本地目录/搜索应保留全部分类: %+v ok=%v", local, ok)
	}
}

func TestNativeDetail91MDLocalFromSnapshotBucket(t *testing.T) {
	engine := &nativeEngine{catalogs: map[string][]nativeDrama{
		source91MD: {{ID: "91md:44168", Source: source91MD, Title: "示例", Category: "麻豆视频",
			Description: "简介", PlayURL: "https://cdn.example.com/a/index.m3u8"}},
	}}
	result, err := engine.nativeDetail(context.Background(), nativeDrama{
		ID: "91md:44168", Source: source91MD, Title: "示例", Category: "麻豆视频",
	})
	if err != nil {
		t.Fatal(err)
	}
	detail := result.(map[string]any)
	chapters := detail["chapters"].([]Chapter)
	if len(chapters) != 1 || chapters[0].VideoURL != "https://cdn.example.com/a/index.m3u8" {
		t.Fatalf("应本地起播: %+v", chapters)
	}
	if detail["drama"].(nativeDrama).Description != "简介" {
		t.Fatalf("应回填本地简介: %+v", detail["drama"])
	}
}

func TestNativeDetailForceBypassesLocalFastPath(t *testing.T) {
	engine := &nativeEngine{
		downloader: &Downloader{client: &http.Client{}, providerHosts: map[string]string{},
			limiter: newRequestLimiter(3, 0)},
		catalogs: map[string][]nativeDrama{
			sourceHeitao: {{ID: "heitao:1", Source: sourceHeitao, Title: "示例",
				PlayURL: "第1集$https://cdn.example.com/a/index.m3u8"}},
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result, err := engine.nativeDetail(ctx, nativeDrama{
		ID: "heitao:1", Source: sourceHeitao, Title: "示例",
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	detail := result.(map[string]any)
	if detail["warning"] == "" {
		t.Fatalf("force 应绕过本地快路真问在线，失败回本地并带 warning: %+v", detail)
	}
	if chapters := detail["chapters"].([]Chapter); len(chapters) != 1 {
		t.Fatalf("force 失败应保留本地分集: %+v", chapters)
	}
}

func TestSourceStatusCountsShardStore(t *testing.T) {
	engine := &nativeEngine{
		directory:     t.TempDir(),
		catalogs:      map[string][]nativeDrama{},
		catalogStates: map[string]nativeCatalogState{},
	}
	payload := catalogSnapshotPayload{Source: source91MD, Part: "p001", Items: []nativeDrama{
		{ID: "91md:1", Source: source91MD, Title: "示例甲", Category: "麻豆视频"},
		{ID: "91md:2", Source: source91MD, Title: "示例乙", Category: "麻豆视频"},
	}}
	if err := engine.applyCatalogSnapshotPart(source91MD, payload); err != nil {
		t.Fatal(err)
	}
	if len(engine.catalogs[source91MD]) != 0 {
		t.Fatalf("分片源不应写内存桶: %d", len(engine.catalogs[source91MD]))
	}
	if status := engine.sourceStatus(source91MD); status.Count != 2 {
		t.Fatalf("分片源本机数据应按落盘分片计数，实际 %d", status.Count)
	}
}
