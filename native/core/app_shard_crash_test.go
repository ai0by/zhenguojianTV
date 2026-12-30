package core

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// 分片稳定性 / 防崩溃用例（2026-12-30，0.9.5 分片索引优化加固）。
//
// 之前整库常驻内存导致 OOM 闪退，分片方案把重字段落盘、内存只留轻量索引；
// 这组用例专门盯住几类会在真机上直接崩溃/卡死的边界：
//   - 索引/全量文件损坏、截断、空文件、meta 损坏；
//   - 轻量索引不能夹带简介/播放地址（否则内存又爆回去）；
//   - 超大页码乘法溢出导致切片越界；
//   - 换片/清片时读侧仍持有旧索引指针；
//   - 浏览/筛选/搜索/详情并发读写与换片（配合 -race 跑）；
//   - Ordinal 与全量文件不一致时的安全失败；
//   - 中等规模（6000 条）分页/筛选/搜索/详情全链路。

func gzipTestBytes(t *testing.T, text string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := gzip.NewWriter(&buffer)
	if _, err := writer.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func gunzipTestBytes(t *testing.T, data []byte) string {
	t.Helper()
	reader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	body, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestShardIndexSurvivesCorruptFilesAndBadMeta(t *testing.T) {
	engine := newShardTestEngine(t)
	dir := engine.shardStoreDir(sourceTaohua)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name string, data []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("meta.json", []byte("{not json"))
	// 1) 根本不是 gzip
	write("p001.idx.json.gz", []byte("not gzip at all"))
	// 2) 合法 gzip 但被截断
	valid := gzipTestBytes(t, `[{"i":"taohua:1","t":"甲"},{"i":"taohua:2","t":"乙"}]`)
	write("p002.idx.json.gz", valid[:len(valid)/2])
	// 3) 空文件
	write("p003.idx.json.gz", nil)
	// 4) gzip 合法但不是数组
	write("p004.idx.json.gz", gzipTestBytes(t, `{"oops":1}`))
	// 5) 索引合法但全量文件损坏
	write("p005.idx.json.gz", gzipTestBytes(t, `[{"i":"taohua:9","t":"孤儿条目","o":1}]`))
	write("p005.full.json.gz", []byte("broken full file"))
	// 6) 索引指向不存在的全量分片
	write("p006.idx.json.gz", gzipTestBytes(t, `[{"i":"taohua:77","t":"缺全量","o":1}]`))

	// meta 损坏只按 0 计，不 panic。
	if count := engine.shardStoreCount(sourceTaohua); count != 0 {
		t.Fatalf("损坏 meta 应返回 0 条: %d", count)
	}
	// 坏文件被跳过，只有 p005/p006 两条有效索引。
	local, ok := engine.localShardCatalog(sourceTaohua, "", "", "", 1)
	if !ok || local.Total != 2 || len(local.Items) != 2 {
		t.Fatalf("损坏索引应被跳过且保留有效条目: %+v ok=%v", local, ok)
	}
	// 流式搜索同样不能 panic。
	found, ok := engine.localShardCatalog(sourceTaohua, "", "孤儿", "", 1)
	if !ok || found.Total != 1 || len(found.Items) != 1 || found.Items[0].ID != "taohua:9" {
		t.Fatalf("损坏索引下搜索应命中唯一有效条目: %+v ok=%v", found, ok)
	}
	// 全量文件损坏 / 缺失都安全失败，不 panic、不返回半条数据。
	for _, id := range []string{"taohua:9", "taohua:77", "taohua:1", "", "bad-id", "senlin:1"} {
		if _, found := engine.shardLookupDrama(id); found {
			t.Fatalf("损坏/缺失全量分片不应命中 %q", id)
		}
	}
	// 分类筛选无结果返回 ok=false，不 panic。
	if _, ok := engine.localShardCatalog(sourceTaohua, "不存在的分类", "", "", 1); ok {
		t.Fatal("分类筛选无结果应返回 ok=false")
	}
	// 超大页码不溢出、不越界；0 / 负数按第 1 页处理。
	for _, page := range []int{0, -1} {
		result, _ := engine.localShardCatalog(sourceTaohua, "", "", "", page)
		if len(result.Items) == 0 || result.Page != 1 {
			t.Fatalf("页码 %d 应归一为第 1 页: %+v", page, result)
		}
	}
	for _, page := range []int{999999, math.MaxInt/30 + 1, math.MaxInt} {
		result, _ := engine.localShardCatalog(sourceTaohua, "", "", "", page)
		if len(result.Items) != 0 {
			t.Fatalf("超大页码 %d 不应返回条目: %+v", page, result)
		}
	}
}

func TestShardLightIndexDropsHeavyFields(t *testing.T) {
	engine := newShardTestEngine(t)
	bigDesc := strings.Repeat("很长的简介内容", 800)
	play := "第1集$https://example.com/" + strings.Repeat("a", 600) + ".m3u8"
	items := make([]nativeDrama, 0, 40)
	for index := 1; index <= 40; index++ {
		items = append(items, nativeDrama{
			ID:          fmt.Sprintf("taohua:%d", index),
			Source:      sourceTaohua,
			Title:       fmt.Sprintf("重字段剧%d", index),
			Category:    "国产",
			Tags:        []string{"国产", "悬疑"},
			Description: bigDesc,
			PlayURL:     play,
			Episodes:    12,
			OnlineDate:  "2026-01-02",
		})
	}
	if err := engine.applyCatalogSnapshotPart(sourceTaohua, catalogSnapshotPayload{
		Source: sourceTaohua, Part: "p001", Items: items,
	}); err != nil {
		t.Fatal(err)
	}
	fullPath, idxPath := engine.shardPartPaths(sourceTaohua, "p001")
	fullInfo, err := os.Stat(fullPath)
	if err != nil {
		t.Fatal(err)
	}
	idxInfo, err := os.Stat(idxPath)
	if err != nil {
		t.Fatal(err)
	}
	// 索引必须远小于全量文件：简介/播放地址不能进轻量索引。
	if idxInfo.Size()*10 >= fullInfo.Size() {
		t.Fatalf("轻量索引过大（疑似夹带重字段）: idx=%d full=%d",
			idxInfo.Size(), fullInfo.Size())
	}
	idxBody, err := os.ReadFile(idxPath)
	if err != nil {
		t.Fatal(err)
	}
	plain := gunzipTestBytes(t, idxBody)
	for _, heavy := range []string{"很长的简介内容", "example.com", "m3u8"} {
		if strings.Contains(plain, heavy) {
			t.Fatalf("轻量索引不应包含重字段 %q", heavy)
		}
	}
	// 目录列表只返回轻量条目（无简介/播放地址），详情按 id 才补齐。
	local, ok := engine.localShardCatalog(sourceTaohua, "", "", "", 1)
	if !ok || len(local.Items) != 40 {
		t.Fatalf("目录条数不对: %+v ok=%v", local, ok)
	}
	for _, item := range local.Items {
		if item.Description != "" || item.PlayURL != "" {
			t.Fatalf("目录条目不应带重字段: %+v", item)
		}
	}
	stored, found := engine.shardLookupDrama("taohua:40")
	if !found || stored.Description != bigDesc || stored.PlayURL != play {
		t.Fatalf("详情按 id 应补齐完整简介与播放地址: found=%v len=%d", found, len(stored.Description))
	}
}

func TestShardOrdinalMismatchAndCorruptFullFileSafe(t *testing.T) {
	engine := newShardTestEngine(t)
	payload := catalogSnapshotPayload{Source: sourceTaohua, Part: "p001", Items: []nativeDrama{
		{ID: "taohua:1", Source: sourceTaohua, Title: "甲"},
		{ID: "taohua:2", Source: sourceTaohua, Title: "乙"},
		{ID: "taohua:3", Source: sourceTaohua, Title: "丙"},
	}}
	if err := engine.applyCatalogSnapshotPart(sourceTaohua, payload); err != nil {
		t.Fatal(err)
	}
	_, idxPath := engine.shardPartPaths(sourceTaohua, "p001")
	// 手工改写索引：taohua:3 的 Ordinal=2（实际在第 3 位）→ 越位前未命中应安全失败；
	// taohua:2 的 Ordinal=-1（非法负值）→ 按旧索引语义回落全扫仍能命中。
	custom := `[{"i":"taohua:1","t":"甲","o":0},{"i":"taohua:2","t":"乙","o":-1},{"i":"taohua:3","t":"丙","o":2}]`
	if err := os.WriteFile(idxPath, gzipTestBytes(t, custom), 0600); err != nil {
		t.Fatal(err)
	}
	engine.shardMu.Lock()
	engine.shardCache = nil
	engine.shardMu.Unlock()
	if drama, found := engine.shardLookupDrama("taohua:1"); !found || drama.Title != "甲" {
		t.Fatalf("Ordinal=0 应命中: %+v found=%v", drama, found)
	}
	if drama, found := engine.shardLookupDrama("taohua:2"); !found || drama.Title != "乙" {
		t.Fatalf("负 Ordinal 应回落全扫命中: %+v found=%v", drama, found)
	}
	if _, found := engine.shardLookupDrama("taohua:3"); found {
		t.Fatal("Ordinal 与全量位置不一致时应安全失败，不能返回错误条目")
	}
	// 索引缓存已驻留后，全量文件被写坏也不应 panic。
	fullPath, _ := engine.shardPartPaths(sourceTaohua, "p001")
	if err := os.WriteFile(fullPath, []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, found := engine.shardLookupDrama("taohua:1"); found {
		t.Fatal("全量文件损坏时不应命中")
	}
}

func TestShardReplacePartKeepsOldIndexSnapshotSafe(t *testing.T) {
	engine := newShardTestEngine(t)
	apply := func(part string, ids ...int) {
		t.Helper()
		items := make([]nativeDrama, 0, len(ids))
		for _, id := range ids {
			items = append(items, nativeDrama{
				ID: fmt.Sprintf("taohua:%d", id), Source: sourceTaohua,
				Title: fmt.Sprintf("剧%d", id), Category: "国产",
			})
		}
		if err := engine.applyCatalogSnapshotPart(sourceTaohua, catalogSnapshotPayload{
			Source: sourceTaohua, Part: part, Items: items,
		}); err != nil {
			t.Fatal(err)
		}
	}
	apply("p001", 1, 2)
	oldCache := engine.shardIndexFor(sourceTaohua)
	if oldCache == nil || len(oldCache.entries) != 2 {
		t.Fatalf("初始索引不对: %+v", oldCache)
	}
	oldEntries := oldCache.entries
	oldOrder := oldCache.sortedOrder("date")
	// 同源换片：整对象替换，旧对象仍可安全读取（读侧可能还持有旧指针）。
	apply("p001", 3, 4)
	current := engine.shardIndexFor(sourceTaohua)
	if current == oldCache {
		t.Fatal("换片应整对象替换索引，而不是原地改旧对象")
	}
	if len(oldEntries) != 2 || oldEntries[0].ID != "taohua:1" || len(oldOrder) != 2 {
		t.Fatalf("旧索引快照被修改: %+v order=%v", oldEntries, oldOrder)
	}
	local, ok := engine.localShardCatalog(sourceTaohua, "", "", "", 1)
	if !ok || local.Total != 2 {
		t.Fatalf("换片后目录应只剩新片: %+v ok=%v", local, ok)
	}
	ids := map[string]bool{}
	for _, item := range local.Items {
		ids[item.ID] = true
	}
	if !ids["taohua:3"] || !ids["taohua:4"] || ids["taohua:1"] || ids["taohua:2"] {
		t.Fatalf("换片后条目不对: %+v", ids)
	}
	// 再加一片后整源替换只保留 p001：旧指针仍可读，新目录不含 p002。
	apply("p002", 5, 6)
	engine.dropShardPartsExcept(sourceTaohua, "p001")
	local, ok = engine.localShardCatalog(sourceTaohua, "", "", "", 1)
	if !ok || local.Total != 2 {
		t.Fatalf("drop 后应只剩 p001: %+v ok=%v", local, ok)
	}
	if len(oldEntries) != 2 || len(oldOrder) != 2 {
		t.Fatal("drop 后旧索引快照仍应保持可读")
	}
}

func TestShardOrderCacheStaysBoundedAndStable(t *testing.T) {
	entries := make([]shardLight, 0, 120)
	for index := 0; index < 120; index++ {
		entries = append(entries, shardLight{
			ID:         fmt.Sprintf("taohua:%d", index+1),
			Title:      fmt.Sprintf("剧%03d", index%17),
			Category:   fmt.Sprintf("分类%d", index%6),
			OnlineDate: "2026-01-02",
			Views:      strconv.Itoa(index % 5),
			Tags:       "悬疑\x1f" + fmt.Sprintf("分类%d", index%6),
		})
	}
	cache := newShardIndexCache(sourceTaohua, entries)
	if order := cache.categoryOrder("views", "不存在的分类"); order != nil {
		t.Fatalf("不存在分类应返回 nil: %v", order)
	}
	for _, sortName := range []string{"date", "views", "score", "name"} {
		for category := 0; category < 6; category++ {
			name := fmt.Sprintf("分类%d", category)
			order := cache.categoryOrder(sortName, name)
			if len(order) == 0 {
				t.Fatalf("分类 %s 排序 %s 不应为空", name, sortName)
			}
			key := shardSortKey(sortName)
			for position := 1; position < len(order); position++ {
				prev := entries[order[position-1]]
				next := entries[order[position]]
				if shardSortLess(next, prev, key) {
					t.Fatalf("分类 %s 排序 %s 顺序错误", name, sortName)
				}
			}
		}
		if len(cache.sortedOrder(sortName)) != len(entries) {
			t.Fatalf("全量排序 %s 长度不对", sortName)
		}
	}
	// 12 个 key 上限：超过后整体丢弃重建，不允许无限增长。
	if len(cache.orders) > 12 {
		t.Fatalf("排序缓存应封顶 12 项，实际 %d", len(cache.orders))
	}
}

func TestShardLargePartBrowseFilterSearchAndLookup(t *testing.T) {
	engine := newShardTestEngine(t)
	const total = 6000
	items := make([]nativeDrama, 0, total)
	for index := 1; index <= total; index++ {
		category := []string{"国产", "欧美", "日韩"}[index%3]
		tags := []string{category}
		if index%5 == 0 {
			tags = append(tags, "悬疑")
		}
		title := fmt.Sprintf("剧集%05d", index)
		if index == 4321 {
			title = "特制关键字之剧"
		}
		items = append(items, nativeDrama{
			ID: fmt.Sprintf("taohua:%d", index), Source: sourceTaohua,
			Title: title, Category: category, Tags: tags,
			Description: strings.Repeat(fmt.Sprintf("简介%d-", index), 100),
			OnlineDate:  fmt.Sprintf("2026-01-%02d", index%28+1),
			Views:       strconv.Itoa(index),
		})
	}
	if err := engine.applyCatalogSnapshotPart(sourceTaohua, catalogSnapshotPayload{
		Source: sourceTaohua, Part: "p001", Items: items,
	}); err != nil {
		t.Fatal(err)
	}
	// 落盘后内存基础桶必须为空（重字段不在内存里）。
	if len(engine.catalogs[sourceTaohua]) != 0 {
		t.Fatalf("分片条目不应驻留内存基础桶: %d", len(engine.catalogs[sourceTaohua]))
	}
	fullPath, idxPath := engine.shardPartPaths(sourceTaohua, "p001")
	fullInfo, _ := os.Stat(fullPath)
	idxInfo, _ := os.Stat(idxPath)
	if fullInfo == nil || idxInfo == nil || idxInfo.Size()*2 >= fullInfo.Size() {
		t.Fatalf("6000 条分片索引应明显小于全量文件: full=%v idx=%v", fullInfo, idxInfo)
	}
	// 无筛选浏览分页边界。
	first, ok := engine.localShardCatalog(sourceTaohua, "", "", "views", 1)
	if !ok || first.Total != total || len(first.Items) != 60 || !first.HasMore {
		t.Fatalf("首页不对: total=%d len=%d hasMore=%v ok=%v",
			first.Total, len(first.Items), first.HasMore, ok)
	}
	last, ok := engine.localShardCatalog(sourceTaohua, "", "", "views", 100)
	if !ok || last.Total != total || len(last.Items) != 60 || last.HasMore {
		t.Fatalf("末页不对: total=%d len=%d hasMore=%v ok=%v",
			last.Total, len(last.Items), last.HasMore, ok)
	}
	beyond, ok := engine.localShardCatalog(sourceTaohua, "", "", "views", 101)
	if !ok || len(beyond.Items) != 0 || beyond.HasMore {
		t.Fatalf("越界页应为空: %+v ok=%v", beyond, ok)
	}
	// 分类 + 标签归属筛选。
	for _, tc := range []struct {
		category string
		want     int
	}{
		{"国产", 2000}, {"欧美", 2000}, {"日韩", 2000}, {"悬疑", 1200},
		{"国产+y:2026", 2000},
	} {
		result, ok := engine.localShardCatalog(sourceTaohua, tc.category, "", "", 1)
		if !ok || result.Total != tc.want {
			t.Fatalf("分类 %q 总数不对: got=%d want=%d ok=%v", tc.category, result.Total, tc.want, ok)
		}
	}
	// 搜索（含越界页）。
	hit, ok := engine.localShardCatalog(sourceTaohua, "", "特制关键字", "", 1)
	if !ok || hit.Total != 1 || len(hit.Items) != 1 || hit.Items[0].ID != "taohua:4321" {
		t.Fatalf("搜索命中不对: %+v ok=%v", hit, ok)
	}
	missPage, ok := engine.localShardCatalog(sourceTaohua, "", "特制关键字", "", 999999)
	if !ok || len(missPage.Items) != 0 {
		t.Fatalf("搜索越界页应为空: %+v ok=%v", missPage, ok)
	}
	// 超大页码在所有路径（浏览/筛选/搜索）都不能溢出 panic。
	for _, page := range []int{math.MaxInt, math.MaxInt/60 + 1} {
		if result, _ := engine.localShardCatalog(sourceTaohua, "", "", "", page); len(result.Items) != 0 {
			t.Fatalf("浏览超大页码 %d 应返回空", page)
		}
		if result, _ := engine.localShardCatalog(sourceTaohua, "国产", "", "", page); len(result.Items) != 0 {
			t.Fatalf("筛选超大页码 %d 应返回空", page)
		}
		if result, _ := engine.localShardCatalog(sourceTaohua, "", "特制关键字", "", page); len(result.Items) != 0 {
			t.Fatalf("搜索超大页码 %d 应返回空", page)
		}
	}
	// 详情按 id 从全量分片取回完整简介。
	stored, found := engine.shardLookupDrama("taohua:6000")
	if !found || stored.Description != strings.Repeat("简介6000-", 100) {
		t.Fatalf("末条详情应补齐完整简介: found=%v len=%d", found, len(stored.Description))
	}
}

func TestShardConcurrentBrowseSearchLookupAndReplaceNoPanic(t *testing.T) {
	engine := newShardTestEngine(t)
	makeItems := func(prefix string, offset int) []nativeDrama {
		items := make([]nativeDrama, 0, 40)
		for index := 0; index < 40; index++ {
			id := offset + index + 1
			items = append(items, nativeDrama{
				ID: fmt.Sprintf("taohua:%d", id), Source: sourceTaohua,
				Title: fmt.Sprintf("%s剧%d", prefix, id), Category: "国产",
				Tags: []string{"国产", "悬疑"}, OnlineDate: "2026-01-02",
				Views: strconv.Itoa(id),
			})
		}
		return items
	}
	for part, offset := range map[string]int{"p001": 0, "p002": 100} {
		if err := engine.applyCatalogSnapshotPart(sourceTaohua, catalogSnapshotPayload{
			Source: sourceTaohua, Part: part, Items: makeItems("初始", offset),
		}); err != nil {
			t.Fatal(err)
		}
	}
	// 先让索引驻留，后续并发读会持续用到它。
	if entries := engine.loadShardIndex(sourceTaohua); len(entries) != 80 {
		t.Fatalf("初始索引条数不对: %d", len(entries))
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	panics := make(chan any, 16)
	guard := func(fn func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if recovered := recover(); recovered != nil {
					panics <- recovered
				}
			}()
			<-start
			fn()
		}()
	}
	for reader := 0; reader < 6; reader++ {
		guard(func() {
			for step := 0; step < 150; step++ {
				switch step % 5 {
				case 0:
					engine.localShardCatalog(sourceTaohua, "", "", "views", step%5+1)
				case 1:
					engine.localShardCatalog(sourceTaohua, "国产", "剧", "name", 1)
				case 2:
					engine.localShardCatalog(sourceTaohua, "", "初始", "", 1)
				case 3:
					engine.shardLookupDrama(fmt.Sprintf("taohua:%d", step%140+1))
				case 4:
					engine.loadShardIndex(sourceTaohua)
				}
			}
		})
	}
	// 写侧：同源反复换片 + 中途整源替换清片，与读侧完全并发。
	guard(func() {
		for round := 0; round < 8; round++ {
			part := fmt.Sprintf("p%03d", round%2+1)
			offset := 200 + round*100
			if err := engine.applyCatalogSnapshotPart(sourceTaohua, catalogSnapshotPayload{
				Source: sourceTaohua, Part: part, Items: makeItems("换片", offset),
			}); err != nil {
				panics <- err
				return
			}
			if round == 4 {
				engine.dropShardPartsExcept(sourceTaohua, "p001")
			}
		}
	})
	close(start)
	wg.Wait()
	close(panics)
	for failure := range panics {
		t.Fatalf("并发读写分片出现异常: %v", failure)
	}
	// 写侧结束后仍应能正常读取最新索引。
	result, ok := engine.localShardCatalog(sourceTaohua, "", "", "views", 1)
	if !ok || len(result.Items) == 0 {
		t.Fatalf("并发结束后目录不可读: %+v ok=%v", result, ok)
	}
}
