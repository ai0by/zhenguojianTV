package core

import (
	"testing"
	"time"
)

// 0.9.0：搜索结果 / 排行榜条目要能并进本地剧库，并且不能动目录翻页状态。

func TestNativeAbsorbDramasMergesAndKeepsCatalogState(t *testing.T) {
	directory := t.TempDir()
	engine, err := newNativeEngine(directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.downloads.close)

	engine.catalogs[sourceHongguo] = []nativeDrama{
		{ID: "hongguo:1", Title: "旧标题", Heat: "10", Tags: []string{"旧标签"}},
	}
	engine.catalogStates[sourceHongguo] = nativeCatalogState{
		UpdatedAt: time.Now().Add(-time.Hour),
		Page:      3,
		HasMore:   true,
	}

	changed, err := engine.absorbDramas(sourceHongguo, []nativeDrama{
		{ID: "hongguo:1", Heat: "99", Tags: []string{"甜宠"}},
		{ID: "hongguo:2", Title: "新剧", Heat: "5", Tags: []string{"逆袭"}},
	})
	if err != nil || changed != 2 {
		t.Fatalf("absorb should merge one and append one, got changed=%d err=%v", changed, err)
	}
	// 目录翻页状态属于目录流，吸收榜单 / 搜索不能碰它。
	if state := engine.catalogStates[sourceHongguo]; state.Page != 3 || !state.HasMore {
		t.Fatalf("catalog paging state changed by absorb: %+v", state)
	}
	rows := engine.catalogs[sourceHongguo]
	if len(rows) != 2 {
		t.Fatalf("absorb should not duplicate existing id, got %d rows", len(rows))
	}
	// 新数据覆盖热度 / 标签，标题为空时回填旧值（字段级合并）。
	if rows[0].Title != "旧标题" || rows[0].Heat != "99" || len(rows[0].Tags) != 1 || rows[0].Tags[0] != "甜宠" {
		t.Fatalf("merge did not keep old title / refresh heat+tags: %+v", rows[0])
	}
	if rows[1].ID != "hongguo:2" || rows[1].Title != "新剧" {
		t.Fatalf("new item not appended: %+v", rows[1])
	}

	// 同样的内容再吸收一次：没有字段变化，就不该再报 changed（避免无谓落盘）。
	changed, err = engine.absorbDramas(sourceHongguo, []nativeDrama{
		{ID: "hongguo:1", Heat: "99", Tags: []string{"甜宠"}},
		{ID: "hongguo:2", Title: "新剧", Heat: "5", Tags: []string{"逆袭"}},
	})
	if err != nil || changed != 0 {
		t.Fatalf("unchanged items should not count as changed, got %d err=%v", changed, err)
	}

	// 别的站源的 id 混进来直接丢弃，不能串库。
	changed, err = engine.absorbDramas(sourceHongguo, []nativeDrama{{ID: "huangdou:9", Title: "越界"}})
	if err != nil || changed != 0 {
		t.Fatalf("foreign source id should be ignored, got changed=%d err=%v", changed, err)
	}

	// 吸收结果要落盘，重启后还在（本地筛选读的就是这份库）。
	reopened, err := newNativeEngine(directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reopened.downloads.close)
	restored := reopened.catalogs[sourceHongguo]
	if len(restored) != 2 {
		t.Fatalf("absorbed items did not survive restart: %+v", restored)
	}
	if restored[0].Heat != "99" || len(restored[1].Tags) != 1 {
		t.Fatalf("absorbed fields lost after restart: %+v", restored)
	}
}

func TestNativeAbsorbDramasIgnoresEmptyInput(t *testing.T) {
	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.downloads.close)
	if changed, err := engine.absorbDramas("", []nativeDrama{{ID: "hongguo:1"}}); err != nil || changed != 0 {
		t.Fatalf("empty source should be a no-op, got %d %v", changed, err)
	}
	if changed, err := engine.absorbDramas(sourceHongguo, nil); err != nil || changed != 0 {
		t.Fatalf("empty items should be a no-op, got %d %v", changed, err)
	}
}

func TestNativeDramaEqualComparesTagsInOrder(t *testing.T) {
	base := nativeDrama{ID: "hongguo:1", Title: "剧", Heat: "1", Tags: []string{"甜宠", "逆袭"}}
	if !nativeDramaEqual(base, base) {
		t.Fatal("identical dramas should compare equal")
	}
	if !nativeDramaEqual(base, nativeDrama{ID: "hongguo:1", Title: "剧", Heat: "1", Tags: []string{"甜宠", "逆袭"}}) {
		t.Fatal("same fields should compare equal")
	}
	heat := base
	heat.Heat = "2"
	if nativeDramaEqual(base, heat) {
		t.Fatal("heat change must be detected")
	}
	tags := base
	tags.Tags = []string{"甜宠"}
	if nativeDramaEqual(base, tags) {
		t.Fatal("tag count change must be detected")
	}
	swapped := base
	swapped.Tags = []string{"逆袭", "甜宠"}
	if nativeDramaEqual(base, swapped) {
		t.Fatal("tag content change must be detected")
	}
}

func TestNativeCacheHongguoSearchAbsorbsItems(t *testing.T) {
	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.downloads.close)

	// nil / 空结果都不能炸（搜索失败时也会走到这条路径）。
	engine.cacheHongguoSearch(nil)
	engine.cacheHongguoSearch(&nativeCatalogResult{})

	engine.cacheHongguoSearch(&nativeCatalogResult{Items: []nativeDrama{
		{ID: "hongguo:7", Title: "搜出来的剧", Heat: "42"},
	}})
	rows := engine.catalogs[sourceHongguo]
	if len(rows) != 1 || rows[0].ID != "hongguo:7" || rows[0].Heat != "42" {
		t.Fatalf("search result was not absorbed into catalog: %+v", rows)
	}
}

func TestNativeAbsorbRankingsLockedWritesBackHeat(t *testing.T) {
	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engine.downloads.close)

	engine.catalogs[sourceHongguo] = []nativeDrama{
		{ID: "hongguo:1", Title: "老剧", Heat: "10"},
	}
	engine.mu.Lock()
	warning := engine.absorbRankingsLocked(sourceHongguo, []nativeDrama{
		{ID: "hongguo:1", Heat: "88"},
		{ID: "hongguo:2", Title: "榜上新剧", Heat: "66"},
	})
	engine.mu.Unlock()
	if warning != "" {
		t.Fatalf("absorbRankingsLocked returned warning: %s", warning)
	}
	rows := engine.catalogs[sourceHongguo]
	if len(rows) != 2 {
		t.Fatalf("ranking items not merged: %+v", rows)
	}
	if rows[0].Heat != "88" || rows[0].Title != "老剧" {
		t.Fatalf("ranking heat did not sync back: %+v", rows[0])
	}
	if rows[1].ID != "hongguo:2" || rows[1].Heat != "66" {
		t.Fatalf("new ranking item missing: %+v", rows[1])
	}

	// 再吸收同样的榜单：没有变化就不该有 warning，也不应重复追加。
	engine.mu.Lock()
	warning = engine.absorbRankingsLocked(sourceHongguo, []nativeDrama{
		{ID: "hongguo:1", Heat: "88"},
		{ID: "hongguo:2", Title: "榜上新剧", Heat: "66"},
	})
	engine.mu.Unlock()
	if warning != "" {
		t.Fatalf("repeat absorb returned warning: %s", warning)
	}
	if len(engine.catalogs[sourceHongguo]) != 2 {
		t.Fatalf("repeat absorb duplicated rows: %+v", engine.catalogs[sourceHongguo])
	}
}
