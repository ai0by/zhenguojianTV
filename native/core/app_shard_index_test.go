package core

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"
)

func newShardTestEngine(t *testing.T) *nativeEngine {
	t.Helper()
	return &nativeEngine{
		directory:     t.TempDir(),
		catalogs:      map[string][]nativeDrama{},
		catalogStates: map[string]nativeCatalogState{},
	}
}

func TestShardIndexOrderedBrowseMatchesNaiveFilterSort(t *testing.T) {
	engine := newShardTestEngine(t)
	payload := catalogSnapshotPayload{Source: sourceTaohua, Part: "p001", Items: []nativeDrama{
		{ID: "taohua:1", Source: sourceTaohua, Title: "乙", Category: "国产",
			Tags: []string{"国产", "都市"}, OnlineDate: "2026-01-02",
			Views: "9", Score: "7", ReleaseStatus: "finished"},
		{ID: "taohua:2", Source: sourceTaohua, Title: "甲", Category: "欧美",
			Tags: []string{"欧美", "都市"}, OnlineDate: "2026-01-03",
			Views: "10", Score: "8"},
	}}
	if err := engine.applyCatalogSnapshotPart(sourceTaohua, payload); err != nil {
		t.Fatal(err)
	}
	second := catalogSnapshotPayload{Source: sourceTaohua, Part: "p002", Items: []nativeDrama{
		{ID: "taohua:3", Source: sourceTaohua, Title: "丙", Category: "国产",
			Tags: []string{"国产"}, OnlineDate: "2026-01-03",
			Views: "9", Score: "8", ReleaseStatus: "finished"},
	}}
	if err := engine.applyCatalogSnapshotPart(sourceTaohua, second); err != nil {
		t.Fatal(err)
	}
	// overlay：新条目 taohua:4 + 与索引同 id 的 taohua:2（应覆盖索引条目）。
	engine.catalogs[sourceTaohua] = []nativeDrama{
		{ID: "taohua:4", Source: sourceTaohua, Title: "丁", Category: "国产",
			Tags: []string{"国产"}, OnlineDate: "2026-01-04", Views: "1"},
		{ID: "taohua:2", Source: sourceTaohua, Title: "甲-新", Category: "欧美",
			Tags: []string{"欧美"}, OnlineDate: "2026-01-05", Views: "100"},
	}

	reference := func(categoryName, sortName string, page int) ([]string, int) {
		engine.mu.Lock()
		overlayItems := append([]nativeDrama{}, engine.catalogs[sourceTaohua]...)
		engine.mu.Unlock()
		cache := engine.shardIndexFor(sourceTaohua)
		overlay := []shardLight{}
		overlayIDs := map[string]bool{}
		for _, item := range overlayItems {
			if item.ID == "" || overlayIDs[item.ID] {
				continue
			}
			overlayIDs[item.ID] = true
			overlay = append(overlay, shardLightFromDrama(item, ""))
		}
		rows := []shardLight{}
		for index := range overlay {
			if shardLightInCategory(&overlay[index], categoryName) {
				rows = append(rows, overlay[index])
			}
		}
		for index := range cache.entries {
			light := cache.entries[index]
			if overlayIDs[light.ID] || !shardLightInCategory(&light, categoryName) {
				continue
			}
			rows = append(rows, light)
		}
		key := shardSortKey(sortName)
		sort.SliceStable(rows, func(i, j int) bool {
			return shardSortLess(rows[i], rows[j], key)
		})
		start := (page - 1) * 60
		if start >= len(rows) {
			return []string{}, len(rows)
		}
		end := min(start+60, len(rows))
		ids := make([]string, 0, end-start)
		for _, row := range rows[start:end] {
			ids = append(ids, row.ID)
		}
		return ids, len(rows)
	}

	for _, category := range []string{"", "国产", "都市", "欧美", "不存在"} {
		for _, sortName := range []string{"", "date", "views", "heat", "score", "name"} {
			for page := 1; page <= 2; page++ {
				local, ok := engine.localShardCatalog(sourceTaohua, category, "", sortName, page)
				wantIDs, wantTotal := reference(category, sortName, page)
				if wantTotal == 0 {
					if ok {
						t.Fatalf("分类 %q 应无本地数据返回 ok=false", category)
					}
					continue
				}
				if !ok {
					t.Fatalf("分类 %q 排序 %q 应有本地数据", category, sortName)
				}
				if local.Total != wantTotal {
					t.Fatalf("分类 %q 排序 %q 总数不对: got=%d want=%d", category, sortName, local.Total, wantTotal)
				}
				gotIDs := make([]string, 0, len(local.Items))
				for _, item := range local.Items {
					gotIDs = append(gotIDs, item.ID)
				}
				if len(gotIDs) != len(wantIDs) {
					t.Fatalf("分类 %q 排序 %q 第 %d 页条数不对: got=%v want=%v", category, sortName, page, gotIDs, wantIDs)
				}
				for index := range wantIDs {
					if gotIDs[index] != wantIDs[index] {
						t.Fatalf("分类 %q 排序 %q 第 %d 页顺序不对: got=%v want=%v", category, sortName, page, gotIDs, wantIDs)
					}
				}
			}
		}
	}
	// 标签归属：都市分类命中索引里 taohua:1 的标签归属（taohua:2 的 overlay
	// 覆盖条目只带「欧美」，不再属于都市），证明分类筛选不只看主分类。
	local, ok := engine.localShardCatalog(sourceTaohua, "都市", "", "", 1)
	if !ok || local.Total != 1 || len(local.Items) != 1 || local.Items[0].ID != "taohua:1" {
		t.Fatalf("tags 多分类归属应命中 taohua:1: %+v ok=%v", local, ok)
	}
}

func TestShardSearchStreamsWithoutEvictingResidentIndex(t *testing.T) {
	engine := newShardTestEngine(t)
	for _, source := range []string{sourceSenlin, sourceTaohua} {
		payload := catalogSnapshotPayload{Source: source, Part: "p001", Items: []nativeDrama{
			{ID: source + ":1", Source: source, Title: "森林秘事", Category: "国产",
				Tags: []string{"国产", "悬疑"}, OnlineDate: "2026-01-02"},
			{ID: source + ":2", Source: source, Title: "无关剧名", Category: "欧美",
				OnlineDate: "2026-01-03"},
		}}
		if err := engine.applyCatalogSnapshotPart(source, payload); err != nil {
			t.Fatal(err)
		}
	}
	// 先让森林索引驻留。
	if entries := engine.loadShardIndex(sourceSenlin); len(entries) != 2 {
		t.Fatalf("森林索引未载入: %d", len(entries))
	}
	resident := engine.shardCache
	// 搜索桃花：流式扫磁盘，不安装/不顶掉森林索引。
	local, ok := engine.localShardCatalog(sourceTaohua, "", "秘事", "", 1)
	if !ok || local.Total != 1 || len(local.Items) != 1 || local.Items[0].ID != "taohua:1" {
		t.Fatalf("流式搜索应命中 1 条: %+v ok=%v", local, ok)
	}
	if !local.LocalSearch {
		t.Fatal("搜索结果应标记 LocalSearch")
	}
	if engine.shardCache != resident || engine.shardCache.source != sourceSenlin {
		t.Fatal("搜索不应安装/顶掉驻留索引")
	}
	// 本地有分片数据时，搜不到也返回 ok=true 空结果（不回落在线）。
	empty, ok := engine.localShardCatalog(sourceTaohua, "", "根本不存在的关键词", "", 1)
	if !ok || len(empty.Items) != 0 || empty.Total != 0 {
		t.Fatalf("本地搜索无命中应返回空结果且 ok=true: %+v ok=%v", empty, ok)
	}
	if engine.shardCache != resident {
		t.Fatal("无命中搜索同样不应碰驻留索引")
	}
	// 标签归属分类 + 搜索组合也能命中。
	byTag, ok := engine.localShardCatalog(sourceTaohua, "悬疑", "悬", "", 1)
	if !ok || byTag.Total != 1 {
		t.Fatalf("分类+搜索组合应命中 1 条: %+v ok=%v", byTag, ok)
	}
}

func TestShardLookupDramaOrdinalAndLegacyFallback(t *testing.T) {
	engine := newShardTestEngine(t)
	items := make([]nativeDrama, 0, 3)
	for index := 1; index <= 3; index++ {
		items = append(items, nativeDrama{
			ID: "taohua:" + string(rune('0'+index)), Source: sourceTaohua,
			Title: "剧" + string(rune('0'+index)), Category: "国产",
			Description: "简介" + string(rune('0'+index)),
		})
	}
	if err := engine.applyCatalogSnapshotPart(sourceTaohua, catalogSnapshotPayload{
		Source: sourceTaohua, Part: "p001", Items: items,
	}); err != nil {
		t.Fatal(err)
	}
	cache := engine.shardIndexFor(sourceTaohua)
	if cache == nil {
		t.Fatal("索引未载入")
	}
	for index := range cache.entries {
		if cache.entries[index].Ordinal != int32(index+1) {
			t.Fatalf("第 %d 条 Ordinal 不对: %d", index, cache.entries[index].Ordinal)
		}
	}
	if drama, found := engine.shardLookupDrama("taohua:3"); !found || drama.Description != "简介3" {
		t.Fatalf("按 id 读分片单条失败: %+v found=%v", drama, found)
	}
	// 旧索引没有 Ordinal（全为 0）：安全回落全扫仍能命中。
	legacy := make([]shardLight, len(cache.entries))
	copy(legacy, cache.entries)
	for index := range legacy {
		legacy[index].Ordinal = 0
	}
	engine.shardMu.Lock()
	engine.shardCache = newShardIndexCache(sourceTaohua, legacy)
	engine.shardMu.Unlock()
	if drama, found := engine.shardLookupDrama("taohua:3"); !found || drama.Description != "简介3" {
		t.Fatalf("旧索引无 Ordinal 应回落全扫命中: %+v found=%v", drama, found)
	}
}

func TestFilterMenuCategoriesDropsEmptyOnlyWhenIndexHasData(t *testing.T) {
	engine := newShardTestEngine(t)
	menu := []nativeCategory{
		{Name: "全部"},
		{ID: "h:24", Name: "最近更新"},
		{ID: "1", Name: "国产"},
		{ID: "2", Name: "空分类"},
	}
	// 没有本地索引：原样返回，不能清空在线菜单。
	if got := engine.filterMenuCategoriesWithLocalData(sourceTaohua, menu); len(got) != len(menu) {
		t.Fatalf("无本地索引不应过滤菜单: %+v", got)
	}
	payload := catalogSnapshotPayload{Source: sourceTaohua, Part: "p001", Items: []nativeDrama{
		{ID: "taohua:1", Source: sourceTaohua, Title: "甲", Category: "国产"},
	}}
	if err := engine.applyCatalogSnapshotPart(sourceTaohua, payload); err != nil {
		t.Fatal(err)
	}
	engine.categoryOptions = map[string][]nativeCategory{sourceTaohua: menu}
	got, err := engine.nativeCategoriesFull(context.Background(), sourceTaohua, false, false)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, category := range got {
		names[category.Name] = true
	}
	if !names["全部"] || !names["最近更新"] || !names["国产"] {
		t.Fatalf("有效分类/辅助项应保留: %+v", got)
	}
	if names["空分类"] {
		t.Fatalf("空分类不应出现在缓存菜单里: %+v", got)
	}
}

func TestSearchModeLocalNeverHitsRemoteAndEmptyWarns(t *testing.T) {
	engine := newShardTestEngine(t)
	payload := catalogSnapshotPayload{Source: sourceTaohua, Part: "p001", Items: []nativeDrama{
		{ID: "taohua:1", Source: sourceTaohua, Title: "森林秘事", Category: "国产",
			Tags: []string{"国产", "悬疑"}},
		{ID: "taohua:2", Source: sourceTaohua, Title: "无关剧名", Category: "欧美"},
	}}
	if err := engine.applyCatalogSnapshotPart(sourceTaohua, payload); err != nil {
		t.Fatal(err)
	}
	// 分片大站源 + 本地缓存搜索：直接命中本地分片索引，不触碰 downloader。
	hit, err := engine.nativeCatalogOnce(context.Background(), nativeInput{
		Source: sourceTaohua, Query: "秘事", SearchMode: searchModeLocal,
	})
	if err != nil || !hit.LocalSearch || len(hit.Items) != 1 || hit.Items[0].ID != "taohua:1" {
		t.Fatalf("本地缓存搜索应命中分片索引: %+v err=%v", hit, err)
	}
	if hit.Warning != "" {
		t.Fatalf("有命中不应带空结果提示: %q", hit.Warning)
	}
	miss, err := engine.nativeCatalogOnce(context.Background(), nativeInput{
		Source: sourceTaohua, Query: "根本不存在的关键词", SearchMode: searchModeLocal,
	})
	if err != nil || len(miss.Items) != 0 || !miss.LocalSearch {
		t.Fatalf("本地缓存搜索无命中应返回空结果: %+v err=%v", miss, err)
	}
	if miss.Warning != localSearchEmptyWarning {
		t.Fatalf("本地缓存搜索无命中应提示可切远程: %q", miss.Warning)
	}
	// 非分片源 + 本地缓存搜索：只过滤本地剧库，同样不联网。
	engine.catalogs[sourceWangguo] = []nativeDrama{
		{ID: "wangguo:1", Source: sourceWangguo, Title: "总裁的秘密"},
		{ID: "wangguo:2", Source: sourceWangguo, Title: "别的剧"},
	}
	local, err := engine.nativeCatalogOnce(context.Background(), nativeInput{
		Source: sourceWangguo, Query: "总裁", SearchMode: searchModeLocal,
	})
	if err != nil || !local.LocalSearch || len(local.Items) != 1 || local.Items[0].ID != "wangguo:1" {
		t.Fatalf("非分片源本地缓存搜索应过滤本地剧库: %+v err=%v", local, err)
	}
}

func TestRemoteSearchFailureFallsBackToShardIndex(t *testing.T) {
	engine := newShardTestEngine(t)
	payload := catalogSnapshotPayload{Source: sourceTaohua, Part: "p001", Items: []nativeDrama{
		{ID: "taohua:1", Source: sourceTaohua, Title: "森林秘事", Category: "国产"},
	}}
	if err := engine.applyCatalogSnapshotPart(sourceTaohua, payload); err != nil {
		t.Fatal(err)
	}
	if !engine.shardLocalFirstEnabled(sourceTaohua) {
		t.Fatal("已下载分片的站源应启用本地分片索引")
	}
	boom := errors.New("remote down")
	fallback, err := engine.remoteSearchFallback(nativeInput{
		Source: sourceTaohua, Query: "秘事", SearchMode: searchModeRemote,
	}, nativeCatalogResult{}, boom)
	if err != nil || !fallback.LocalSearch || len(fallback.Items) != 1 {
		t.Fatalf("远程搜索失败应降级本地分片索引: %+v err=%v", fallback, err)
	}
	if !strings.Contains(fallback.Warning, "本地缓存") {
		t.Fatalf("降级结果应提示已使用本地缓存: %q", fallback.Warning)
	}
	// 本地模式不会走远程失败兜底（它根本不发远程请求）。
	if _, err := engine.remoteSearchFallback(nativeInput{
		Source: sourceTaohua, Query: "秘事", SearchMode: searchModeLocal,
	}, nativeCatalogResult{}, boom); err != boom {
		t.Fatalf("本地模式不应进入远程失败兜底: %v", err)
	}
	// 非分片源维持原样报错，不拿有界本地缓存冒充搜索结果。
	if _, err := engine.remoteSearchFallback(nativeInput{
		Source: sourceHongguo, Query: "秘事", SearchMode: searchModeRemote,
	}, nativeCatalogResult{}, boom); err != boom {
		t.Fatalf("非分片源远程失败应直接报错: %v", err)
	}
}
