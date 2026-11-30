package core

import (
	"testing"
)

func TestClearSourceLocalDataOnlyTouchesRequestedSource(t *testing.T) {
	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	engine.catalogs = map[string][]nativeDrama{
		sourceHongguo:          {{ID: "hongguo:1", Source: sourceHongguo}},
		"hongguo|都市":           {{ID: "hongguo:2", Source: sourceHongguo}},
		sourceHuangju:          {{ID: "huangju:1", Source: sourceHuangju}},
		"huangguoai|ai-duanju": {{ID: "huangguoai:1", Source: sourceHuangguoAI}},
	}
	engine.catalogStates = map[string]nativeCatalogState{
		sourceHongguo: {Page: 3},
		sourceHuangju: {Page: 5},
	}
	engine.categoryOptions = map[string][]nativeCategory{
		sourceHongguo: {{ID: "1", Name: "都市"}},
		sourceHuangju: {{ID: "1", Name: "热播"}},
	}
	engine.sourceRecords = map[string]nativeSourceRecord{
		sourceHongguo: {Operation: "update"},
		sourceHuangju: {Operation: "update"},
	}
	engine.saveCatalogSnapshotState(catalogSnapshotState{
		GeneratedAt: "2026-11-28",
		Sources:     []string{sourceHongguo, sourceHuangju},
	})

	cache := engine.mediaCache()
	for _, item := range []struct {
		address string
		source  string
	}{
		{"https://cdn.example/hongguo/1.ts", sourceHongguo},
		{"https://cdn.example/huangju/1.ts", sourceHuangju},
	} {
		if !cache.store(nativeStreamAsset{
			address: item.address, data: []byte("segment"), contentType: "video/mp2t",
			total: 7, source: item.source,
		}) {
			t.Fatalf("cache store failed for %s", item.address)
		}
	}

	summary := engine.clearSourceLocalData(sourceHongguo)
	if summary.Source != sourceHongguo {
		t.Fatalf("source = %q", summary.Source)
	}
	if summary.CatalogKeys != 3 || summary.CategoryKeys != 1 || summary.SourceJobs != 1 || !summary.Snapshot {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	if summary.MediaFiles != 1 || summary.MediaBytes != 7 {
		t.Fatalf("unexpected media cleanup: %+v", summary)
	}
	if _, found := engine.catalogs[sourceHongguo]; found {
		t.Fatal("hongguo catalog survived")
	}
	if _, found := engine.catalogs["hongguo|都市"]; found {
		t.Fatal("hongguo category catalog survived")
	}
	if len(engine.catalogs[sourceHuangju]) != 1 || len(engine.catalogs["huangguoai|ai-duanju"]) != 1 {
		t.Fatal("other sources were touched")
	}
	if _, found := engine.sourceRecords[sourceHongguo]; found {
		t.Fatal("hongguo source record survived")
	}
	if _, found := engine.sourceRecords[sourceHuangju]; !found {
		t.Fatal("huangju source record was removed")
	}
	state := engine.loadCatalogSnapshotState()
	if len(state.Sources) != 1 || state.Sources[0] != sourceHuangju {
		t.Fatalf("snapshot state = %+v", state)
	}
	if _, hit := cache.load("https://cdn.example/hongguo/1.ts"); hit {
		t.Fatal("hongguo media segment survived")
	}
	if _, hit := cache.load("https://cdn.example/huangju/1.ts"); !hit {
		t.Fatal("huangju media segment was removed")
	}
}
