package core

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"testing"
)

func deltaTestPayload(t *testing.T, payload catalogSnapshotPayload) []byte {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	var compressed bytes.Buffer
	writer, _ := gzip.NewWriterLevel(&compressed, gzip.BestCompression)
	if _, err := writer.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return compressed.Bytes()
}

func TestShardDeltaOverlayOverridesAndTombstones(t *testing.T) {
	engine := &nativeEngine{
		directory:     t.TempDir(),
		catalogs:      map[string][]nativeDrama{},
		catalogStates: map[string]nativeCatalogState{},
	}
	base := catalogSnapshotPayload{Source: sourceSenlin, Part: "p001", Items: []nativeDrama{
		{ID: "senlin:1", Source: sourceSenlin, Title: "旧名", Category: "国产"},
		{ID: "senlin:2", Source: sourceSenlin, Title: "将下架", Category: "国产"},
		{ID: "senlin:3", Source: sourceSenlin, Title: "保留", Category: "欧美"},
	}}
	if err := engine.applyCatalogSnapshotPartStream(sourceSenlin, "p001", deltaTestPayload(t, base)); err != nil {
		t.Fatal(err)
	}
	delta1 := catalogSnapshotPayload{
		Source: sourceSenlin, Part: "dabc-001", Label: "增量",
		Items: []nativeDrama{
			{ID: "senlin:4", Source: sourceSenlin, Title: "新剧", Category: "国产"},
			{ID: "senlin:1", Source: sourceSenlin, Title: "新名", Category: "国产",
				Description: "增量简介"},
		},
		Deleted: []string{"senlin:2"},
	}
	if err := engine.applyCatalogSnapshotPartStream(
		sourceSenlin, "delta-dabc-001", deltaTestPayload(t, delta1)); err != nil {
		t.Fatal(err)
	}
	delta2 := catalogSnapshotPayload{
		Source: sourceSenlin, Part: "dabc-002", Label: "增量",
		Items: []nativeDrama{
			{ID: "senlin:5", Source: sourceSenlin, Title: "更新剧", Category: "国产"},
			{ID: "senlin:4", Source: sourceSenlin, Title: "新剧改名", Category: "国产"},
		},
	}
	if err := engine.applyCatalogSnapshotPartStream(
		sourceSenlin, "delta-dabc-002", deltaTestPayload(t, delta2)); err != nil {
		t.Fatal(err)
	}

	entries := engine.loadShardIndex(sourceSenlin)
	got := make([]string, 0, len(entries))
	titles := map[string]string{}
	for _, entry := range entries {
		got = append(got, entry.ID)
		titles[entry.ID] = entry.Title
	}
	want := []string{"senlin:5", "senlin:4", "senlin:1", "senlin:3"}
	if len(got) != len(want) {
		t.Fatalf("叠加后条目不对: %v", got)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("叠加顺序不对（新 delta 在前）: %v", got)
		}
	}
	if titles["senlin:1"] != "新名" || titles["senlin:4"] != "新剧改名" {
		t.Fatalf("delta 覆盖不对: %v", titles)
	}
	if _, found := engine.shardLookupDrama("senlin:2"); found {
		t.Fatal("墓碑条目不应能定位详情")
	}
	stored, found := engine.shardLookupDrama("senlin:1")
	if !found || stored.Description != "增量简介" {
		t.Fatalf("详情应先查 delta: %+v found=%v", stored, found)
	}
	engine.setShardStoreTotal(sourceSenlin, 4)
	if engine.shardStoreCount(sourceSenlin) != 4 {
		t.Fatalf("去重总数不对: %d", engine.shardStoreCount(sourceSenlin))
	}

	// compaction 清 delta：只剩基础片，墓碑与覆盖随之消失。
	engine.clearShardDeltas(sourceSenlin)
	entries = engine.loadShardIndex(sourceSenlin)
	if len(entries) != 3 {
		t.Fatalf("清 delta 后应剩基础 3 条: %v", entries)
	}
}

func TestCatalogDeltaPlanChainDecisions(t *testing.T) {
	asset := catalogSnapshotAsset{
		BaseGeneratedAt: "2027-01-02T00:00:00Z",
		Deltas: []catalogSnapshotDelta{
			{ID: "dabc-001", BaseGeneratedAt: "2027-01-02T00:00:00Z"},
		},
	}
	if got := catalogDeltaPlan(asset, "2027-01-02T00:00:00Z",
		map[string]string{"senlin/dabc-001": "x"}, sourceSenlin); got != catalogDeltaApply {
		t.Fatalf("正常链应 Apply: %v", got)
	}
	if got := catalogDeltaPlan(asset, "2027-01-01T00:00:00Z",
		map[string]string{"senlin/dold-001": "x"}, sourceSenlin); got != catalogDeltaClearLocal {
		t.Fatalf("基础换版应 ClearLocal: %v", got)
	}
	if got := catalogDeltaPlan(asset, "2027-01-02T00:00:00Z",
		map[string]string{"senlin/dabc-009": "x"}, sourceSenlin); got != catalogDeltaFullResync {
		t.Fatalf("本地 delta 不在远程链应 FullResync: %v", got)
	}
	broken := asset
	broken.Deltas = []catalogSnapshotDelta{
		{ID: "dabc-001", BaseGeneratedAt: "2027-01-03T00:00:00Z"},
	}
	if got := catalogDeltaPlan(broken, "2027-01-02T00:00:00Z", nil, sourceSenlin); got != catalogDeltaFullResync {
		t.Fatalf("delta base 与 index 基础不一致应 FullResync: %v", got)
	}
}

func TestDropShardPartsNotInCleansStale(t *testing.T) {
	engine := &nativeEngine{
		directory:     t.TempDir(),
		catalogs:      map[string][]nativeDrama{},
		catalogStates: map[string]nativeCatalogState{},
	}
	for _, part := range []string{"p001", "p002", "delta-dabc-001"} {
		payload := catalogSnapshotPayload{Source: sourceSenlin, Part: part, Items: []nativeDrama{
			{ID: "senlin:" + part, Source: sourceSenlin, Title: part},
		}}
		if err := engine.applyCatalogSnapshotPartStream(
			sourceSenlin, part, deltaTestPayload(t, payload)); err != nil {
			t.Fatal(err)
		}
	}
	engine.dropShardPartsNotIn(sourceSenlin, map[string]bool{"p001": true})
	entries := engine.loadShardIndex(sourceSenlin)
	if len(entries) != 1 || entries[0].Part != "p001" {
		t.Fatalf("残留片未清干净: %+v", entries)
	}
}
