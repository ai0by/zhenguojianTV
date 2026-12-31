package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPinyinInitialKeyAndMatch(t *testing.T) {
	key := pinyinInitialKey("重生之黄金大逆转")
	if matchPinyinKey(key, "cs") == 0 {
		t.Fatalf("cs 应命中重生，key=%s", key)
	}
	if matchPinyinKey(key, "zs") == 0 {
		t.Fatalf("zs 逐字兜底应命中，key=%s", key)
	}
	if matchPinyinKey(key, "hjdnz") == 0 || matchPinyinKey(key, "hdz") == 0 {
		t.Fatalf("首字母/模糊缩写应命中，key=%s", key)
	}
	if matchPinyinKey(key, "chongsheng") != 0 {
		t.Fatalf("只首字母方案全拼不应命中，key=%s", key)
	}
	if matchPinyinKey(key, "xyz") != 0 {
		t.Fatalf("不存在词不应命中，key=%s", key)
	}
	if got := string(pinyinInitialKey("ABC 123")); got != "abc123" {
		t.Fatalf("ASCII 保留小写: %s", got)
	}
}

func TestShardPinyinSearchTVResidentAndPhoneNot(t *testing.T) {
	engine := &nativeEngine{
		directory:     t.TempDir(),
		catalogs:      map[string][]nativeDrama{},
		catalogStates: map[string]nativeCatalogState{},
	}
	payload := catalogSnapshotPayload{Source: sourceSenlin, Part: "p001", Items: []nativeDrama{
		{ID: "senlin:1", Source: sourceSenlin, Title: "重生之黄金大逆转", Category: "国产"},
		{ID: "senlin:2", Source: sourceSenlin, Title: "都市秘事", Category: "国产"},
	}}
	if err := engine.applyCatalogSnapshotPart(sourceSenlin, payload); err != nil {
		t.Fatal(err)
	}
	if _, ok := engine.localShardCatalog(sourceSenlin, "", "", "", 1); !ok {
		t.Fatal("浏览应驻留索引")
	}
	// 手机模式：拼音可命中（逐条现算），但不驻留 blob。
	local, ok := engine.localShardCatalogTV(sourceSenlin, "", "cs", "", 1, false)
	if !ok || local.Total != 1 || local.Items[0].ID != "senlin:1" {
		t.Fatalf("手机本地拼音搜索应命中: %+v ok=%v", local, ok)
	}
	cache := engine.residentShardIndex(sourceSenlin)
	if cache == nil {
		t.Fatal("索引应已驻留")
	}
	if cache.pinyinBlob != nil {
		t.Fatal("手机模式不应驻留拼音 blob")
	}
	// TV 模式：构建 blob 并落盘缓存。
	local, ok = engine.localShardCatalogTV(sourceSenlin, "", "cs", "", 1, true)
	if !ok || local.Total != 1 {
		t.Fatalf("TV 拼音搜索应命中: %+v ok=%v", local, ok)
	}
	if cache.pinyinBlob == nil || len(cache.pinyinOffsets) != 3 {
		t.Fatal("TV 模式应驻留打包拼音 blob")
	}
	if _, err := os.Stat(filepath.Join(engine.shardStoreDir(sourceSenlin), "pinyin-keys.gz")); err != nil {
		t.Fatalf("拼音键应落盘缓存: %v", err)
	}
	// 中文词行为不变，全拼不命中。
	local, _ = engine.localShardCatalogTV(sourceSenlin, "", "重生", "", 1, true)
	if local.Total != 1 {
		t.Fatalf("中文词应命中: %+v", local)
	}
	local, _ = engine.localShardCatalogTV(sourceSenlin, "", "chongsheng", "", 1, true)
	if local.Total != 0 {
		t.Fatalf("全拼不应命中: %+v", local)
	}
	// 旧索引迁移：删落盘键、新引擎同目录，首次 TV 搜索本地重建。
	_ = os.Remove(filepath.Join(engine.shardStoreDir(sourceSenlin), "pinyin-keys.gz"))
	fresh := &nativeEngine{
		directory:     engine.directory,
		catalogs:      map[string][]nativeDrama{},
		catalogStates: map[string]nativeCatalogState{},
	}
	if _, ok := fresh.localShardCatalog(sourceSenlin, "", "", "", 1); !ok {
		t.Fatal("新引擎浏览应驻留索引")
	}
	local, ok = fresh.localShardCatalogTV(sourceSenlin, "", "hjdnz", "", 1, true)
	if !ok || local.Total != 1 {
		t.Fatalf("迁移重建后应命中: %+v ok=%v", local, ok)
	}
	if _, err := os.Stat(filepath.Join(engine.shardStoreDir(sourceSenlin), "pinyin-keys.gz")); err != nil {
		t.Fatalf("迁移应重写落盘键: %v", err)
	}
}
