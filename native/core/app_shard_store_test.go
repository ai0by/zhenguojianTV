package core

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestShardPartStreamApplyAndDetailLookup(t *testing.T) {
	engine := &nativeEngine{
		directory:     t.TempDir(),
		catalogs:      map[string][]nativeDrama{},
		catalogStates: map[string]nativeCatalogState{},
	}
	payload := catalogSnapshotPayload{Source: sourceTaohua, Part: "p001", Items: []nativeDrama{
		{ID: "taohua:1", Source: sourceTaohua, Title: "甲剧", Category: "国产精品",
			Description: "完整简介", Cover: "https://example.com/1.jpg", Episodes: 2,
			PlayURL: "第1集$https://example.com/1.m3u8#第2集$https://example.com/2.m3u8"},
		{ID: "taohua:2", Source: sourceTaohua, Title: "乙剧", Category: "欧美",
			Description: "另一简介", PlayURL: "https://example.com/3.m3u8"},
		{ID: "senlin:9", Source: sourceSenlin, Title: "串源"},
	}}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	var compressed bytes.Buffer
	writer, _ := gzip.NewWriterLevel(&compressed, gzip.BestCompression)
	writer.Write(body)
	writer.Close()
	if err := engine.applyCatalogSnapshotPartStream(sourceTaohua, "p001", compressed.Bytes()); err != nil {
		t.Fatal(err)
	}
	if engine.shardStoreCount(sourceTaohua) != 2 {
		t.Fatalf("落盘条数不对: %d", engine.shardStoreCount(sourceTaohua))
	}
	if len(engine.catalogs[sourceTaohua]) != 0 {
		t.Fatal("分片条目不应进内存基础桶")
	}
	local, ok := engine.localShardCatalog(sourceTaohua, "", "甲", "", 1)
	if !ok || len(local.Items) != 1 || local.Items[0].Description != "" ||
		local.Items[0].PlayURL != "" {
		t.Fatalf("轻量索引目录不对: %+v ok=%v", local, ok)
	}
	stored, found := engine.shardLookupDrama("taohua:1")
	if !found || stored.Description != "完整简介" || stored.PlayURL == "" {
		t.Fatalf("按 id 读分片单条失败: %+v found=%v", stored, found)
	}
	// 详情本地快路：轻量条目靠分片补分集，不联网。
	result, err := engine.nativeDetail(context.Background(), local.Items[0])
	if err != nil {
		t.Fatal(err)
	}
	detail := result.(map[string]any)
	if chapters := detail["chapters"].([]Chapter); len(chapters) != 2 {
		t.Fatalf("详情分集不对: %+v", chapters)
	}
	if drama := detail["drama"].(nativeDrama); drama.Description != "完整简介" {
		t.Fatalf("详情简介未补齐: %+v", drama)
	}
	stage := engine.nativeStage(sourceTaohua)
	if stage.Total != 2 || stage.Counts["国产精品"] != 1 || len(stage.Billboard) != 2 {
		t.Fatalf("舞台聚合不对: %+v", stage)
	}
}

func TestShardIndexKeepsOnlyOneSourceResident(t *testing.T) {
	engine := &nativeEngine{
		directory:     t.TempDir(),
		catalogs:      map[string][]nativeDrama{},
		catalogStates: map[string]nativeCatalogState{},
	}
	for _, source := range []string{sourceSenlin, sourceTaohua} {
		payload := catalogSnapshotPayload{Source: source, Part: "p001", Items: []nativeDrama{
			{ID: source + ":1", Source: source, Title: "示例"},
		}}
		if err := engine.applyCatalogSnapshotPart(source, payload); err != nil {
			t.Fatal(err)
		}
	}
	if entries := engine.loadShardIndex(sourceSenlin); len(entries) != 1 {
		t.Fatal("森林索引未载入")
	}
	if entries := engine.loadShardIndex(sourceTaohua); len(entries) != 1 {
		t.Fatal("桃花索引未载入")
	}
	if engine.shardCache == nil || engine.shardCache.source != sourceTaohua {
		t.Fatal("切源后旧源索引应淘汰，只驻留当前源")
	}
	engine.clearShardStore(sourceTaohua)
	if engine.shardStoreCount(sourceTaohua) != 0 || engine.shardCache != nil {
		t.Fatal("清分片存储后索引与计数应归零")
	}
}

func TestLoadCatalogCacheMigratesLegacyShardBucket(t *testing.T) {
	directory := t.TempDir()
	items := make([]nativeDrama, 0, shardOverlayCap+500)
	for index := 0; index < shardOverlayCap+500; index++ {
		items = append(items, nativeDrama{
			ID: fmt.Sprintf("senlin:%d", index+1), Source: sourceSenlin,
			Title: fmt.Sprintf("剧%d", index+1), Category: "国产色情",
			Description: "简介", PlayURL: "https://example.com/a.m3u8",
		})
	}
	body, err := json.Marshal(nativeCatalogDisk{
		Version:  4,
		Catalogs: map[string][]nativeDrama{sourceSenlin: items},
		States:   map[string]nativeCatalogState{},
	})
	if err != nil {
		t.Fatal(err)
	}
	var compressed bytes.Buffer
	writer, _ := gzip.NewWriterLevel(&compressed, gzip.BestSpeed)
	writer.Write(body)
	writer.Close()
	if err := os.WriteFile(filepath.Join(directory, "catalogs.json"), compressed.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	engine := &nativeEngine{directory: directory}
	engine.loadCatalogCache()
	if len(engine.catalogs[sourceSenlin]) > 400 {
		t.Fatalf("旧整桶应迁移落盘，内存只留 overlay，实际 %d", len(engine.catalogs[sourceSenlin]))
	}
	if engine.shardStoreCount(sourceSenlin) != shardOverlayCap+500 {
		t.Fatalf("迁移落盘条数不对: %d", engine.shardStoreCount(sourceSenlin))
	}
	if !engine.shardLocalFirstEnabled(sourceSenlin) {
		t.Fatal("迁移后本地优先应开启")
	}
	local, ok := engine.localShardCatalog(sourceSenlin, "", "", "", 1)
	if !ok || local.Total != shardOverlayCap+500 {
		t.Fatalf("迁移后目录总数不对: %+v ok=%v", local, ok)
	}
}
