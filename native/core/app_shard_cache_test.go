package core

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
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
	if len(engine.catalogs[sourceShayu]) != 2 {
		t.Fatalf("分片合并应保留旧条目，实际 %d", len(engine.catalogs[sourceShayu]))
	}
	local, ok := engine.localShardCatalog(sourceShayu, "", "简介", "", 1)
	if !ok || len(local.Items) != 1 || local.Items[0].ID != "shayu:2" {
		t.Fatalf("本地搜索应命中缓存条目: %+v ok=%v", local, ok)
	}
	if _, ok := engine.localShardCatalog(sourceShayu, "不存在分类", "", "", 1); ok {
		t.Fatal("本地无该分类应回落在线")
	}
}
