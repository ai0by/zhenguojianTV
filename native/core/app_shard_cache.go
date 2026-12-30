package core

import (
	"context"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 全站分片缓存本地优先（2026-12-26 用户定版）：森林/桃花/鲨鱼/155/奶香香/
// 91麻豆/2048AI 大站
// 快照分片下载进本地剧库后，目录/搜索/筛选先吃缓存，点列表同时后台
// 刷新远程第 1 页合并进缓存（不阻塞 UI）；未下载分片的分类本地无数据
// 时回落在线。Force（下拉刷新）始终在线。

func isShardCacheSource(source string) bool {
	switch canonicalProviderSource(source) {
	case sourceSenlin, sourceTaohua, sourceShayu, source155, sourceNaixx, source91MD, sourceAI2048:
		return true
	}
	return false
}

// shardLocalFirstEnabled 本地优先只对真正下载过分片的站源生效。
//
// 两个必须挡住的场景（2026-12-26 桃花快照只有 851 条的根因）：
//   - catalogdump 远端采集：翻页第 2 页起不带 Force，若吃本地优先，
//     拿到的只是第 1 页在线结果存进基础桶后的本地切片，hasMore 随
//     本地条数耗尽而变 false，采集在每类一页处收尾——桃花逐类合并
//     「全部」第 1 页 851 条进基础桶后，分类枚举每类第 2 页都被
//     本地切片截断，全量只剩 851。采集必须逐页在线。
//   - App 未同步分片：基础桶里只有浏览过的在线残留，本地优先会把
//     目录分页截断在残留条数内，翻不到在线后面的内容。
func (engine *nativeEngine) shardLocalFirstEnabled(source string) bool {
	if catalogDumpNoDiskWrite() {
		return false
	}
	prefix := canonicalProviderSource(source) + "/"
	for key, sha := range engine.loadCatalogSnapshotState().Parts {
		if strings.HasPrefix(key, prefix) && sha != "" {
			return true
		}
	}
	// 落盘分片在、状态文件丢了（或旧版整桶迁移出的 legacy 片）也算
	// 下载过：本地优先吃索引，不必等重新同步。
	return engine.shardStoreHasParts(source)
}

var shardRefreshMu sync.Mutex
var shardRefreshAt = map[string]time.Time{}

// maybeBackgroundRefreshCatalog 后台刷新远程目录第 1 页合并进缓存，
// 每桶（源+分类+排序）30 分钟至多一轮，失败 5 分钟后可重试；
// 失败静默，缓存照旧可用。统一全源：分片源与普通缓存源共用。
func (engine *nativeEngine) maybeBackgroundRefreshCatalog(input nativeInput) {
	key := nativeCatalogKey(canonicalProviderSource(input.Source), input.Category, normalizeCatalogSort(input.Sort))
	shardRefreshMu.Lock()
	if time.Since(shardRefreshAt[key]) < 30*time.Minute {
		shardRefreshMu.Unlock()
		return
	}
	shardRefreshAt[key] = time.Now()
	shardRefreshMu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		refresh := input
		refresh.Action = "catalog"
		refresh.Page = 1
		refresh.Query = ""
		refresh.Force = true
		if _, err := engine.nativeCatalog(ctx, refresh); err != nil {
			shardRefreshMu.Lock()
			shardRefreshAt[key] = time.Now().Add(-25 * time.Minute)
			shardRefreshMu.Unlock()
		}
	}()
}

// shardView 轻量索引 + 在线 overlay 的合并视图：overlay 在前（新数据
// 覆盖同 id 索引条目），过滤/排序只动 int32 下标，不拷贝整桶结构体。
type shardView struct {
	source  string
	overlay []shardLight
	entries []shardLight
}

func (view *shardView) len() int { return len(view.overlay) + len(view.entries) }

func (view *shardView) at(index int32) *shardLight {
	if int(index) < len(view.overlay) {
		return &view.overlay[index]
	}
	return &view.entries[int(index)-len(view.overlay)]
}

func (engine *nativeEngine) shardViewFor(source string) *shardView {
	source = canonicalProviderSource(source)
	engine.mu.Lock()
	overlayItems := append([]nativeDrama{}, engine.catalogs[source]...)
	engine.mu.Unlock()
	var entries []shardLight
	if cache := engine.shardIndexFor(source); cache != nil {
		entries = cache.entries
	}
	if len(entries) == 0 && len(overlayItems) == 0 {
		return nil
	}
	view := &shardView{source: source, entries: entries}
	seen := make(map[string]bool, len(overlayItems))
	for _, item := range overlayItems {
		if item.ID == "" || seen[item.ID] {
			continue
		}
		seen[item.ID] = true
		view.overlay = append(view.overlay, shardLightFromDrama(item, ""))
	}
	return view
}

// shardParseCategoryFilter 把目录分类编码（分类 ID / local:名 / h:y:e: 复合
// 筛选）解析成分类名与筛选值，口径与原实现一致。
func shardParseCategoryFilter(category string, categories []nativeCategory) (categoryName string, hours, year, isend int) {
	isend = -1
	for _, segment := range strings.Split(category, "+") {
		switch {
		case strings.HasPrefix(segment, "h:"):
			hours, _ = strconv.Atoi(segment[2:])
		case strings.HasPrefix(segment, "y:"):
			year, _ = strconv.Atoi(segment[2:])
		case strings.HasPrefix(segment, "e:"):
			isend, _ = strconv.Atoi(segment[2:])
		case segment != "":
			for _, entry := range categories {
				if entry.ID == segment {
					categoryName = entry.Name
				}
			}
			if categoryName == "" {
				categoryName = segment
			}
		}
	}
	// local: 前缀是本地兜底菜单的分类名编码。
	categoryName = strings.TrimSpace(strings.TrimPrefix(categoryName, "local:"))
	return
}

// shardPageStart 计算分页起点。畸形超大页码会让 (page-1)*pageSize 溢出成
// 负数，进而在切片时越界 panic；这里做饱和处理，溢出时返回一个远大于任何
// 实际条目数的起点（后续比较直接视为越界空页）。
func shardPageStart(page, pageSize int) int64 {
	if page <= 1 {
		return 0
	}
	if int64(page-1) > math.MaxInt64/int64(pageSize) {
		return math.MaxInt64 / 2
	}
	return int64(page-1) * int64(pageSize)
}

func shardPageResult(view *shardView, indices []int32, page int, localSearch bool) nativeCatalogResult {
	const pageSize = 60
	page = max(1, page)
	start := shardPageStart(page, pageSize)
	result := nativeCatalogResult{
		Items: []nativeDrama{}, Total: len(indices), Page: page,
		LocalSearch: localSearch, Fresh: true,
	}
	if start >= int64(len(indices)) {
		return result
	}
	end := min(int(start)+pageSize, len(indices))
	result.Items = make([]nativeDrama, 0, end-int(start))
	for _, index := range indices[int(start):end] {
		result.Items = append(result.Items, view.at(index).drama(view.source))
	}
	result.HasMore = end < len(indices)
	return result
}

// localShardCatalog 从轻量索引按分类/时间/年份/完结/搜索过滤分页。
// 返回 ok=false 表示本地无可用数据，调用方回落在线。
//
// 2026-12-30 索引优化：
//   - 分类/年份/时间/完结筛选走内存二级下标（分类名 + tags 多分类归属），
//     不再每次全量扫描 20~30 万条；
//   - 无筛选的浏览按懒构建的排序下标直接合并输出，分页不再重复整表排序；
//   - 搜索走独立流式扫描（未驻留时只读 .idx.json.gz，不顶掉浏览缓存），
//     本地有分片数据时以本地为准，搜不到就返回空、不回落在线拖慢多源搜索。
func (engine *nativeEngine) localShardCatalog(source, category, query, sortName string, page int) (nativeCatalogResult, bool) {
	source = canonicalProviderSource(source)
	engine.mu.Lock()
	categories := append([]nativeCategory{}, engine.categoryOptions[source]...)
	overlayItems := append([]nativeDrama{}, engine.catalogs[source]...)
	engine.mu.Unlock()
	categoryName, hours, year, isend := shardParseCategoryFilter(category, categories)
	cutoff := ""
	if hours > 0 {
		cutoff = time.Now().Add(-time.Duration(hours) * time.Hour).
			Format("2006-01-02 15:04:05")
	}
	words := strings.Fields(strings.ToLower(query))
	if len(words) > 0 {
		return engine.localShardSearch(source, categoryName, year, cutoff, isend, words, sortName, page, overlayItems)
	}
	cache := engine.shardIndexFor(source)
	var entries []shardLight
	if cache != nil {
		entries = cache.entries
	}
	if cache == nil && len(overlayItems) == 0 {
		return nativeCatalogResult{}, false
	}
	overlay := make([]shardLight, 0, len(overlayItems))
	overlayIDs := make(map[string]bool, len(overlayItems))
	for _, item := range overlayItems {
		if item.ID == "" || overlayIDs[item.ID] {
			continue
		}
		overlayIDs[item.ID] = true
		overlay = append(overlay, shardLightFromDrama(item, ""))
	}
	view := &shardView{source: source, overlay: overlay, entries: entries}
	if year == 0 && cutoff == "" && isend < 0 {
		return engine.shardCatalogOrdered(view, cache, categoryName, overlayIDs, sortName, page)
	}
	candidates := make([]int32, 0, 1024)
	for index := range overlay {
		if shardLightInCategory(&overlay[index], categoryName) {
			candidates = append(candidates, int32(index))
		}
	}
	if cache != nil {
		if categoryName == "" {
			for index := range entries {
				candidates = append(candidates, int32(len(overlay)+index))
			}
		} else {
			for _, index := range cache.byCategory[categoryName] {
				candidates = append(candidates, int32(len(overlay))+index)
			}
		}
	}
	filtered := candidates[:0]
	for _, index := range candidates {
		item := view.at(index)
		if int(index) >= len(overlay) && overlayIDs[item.ID] {
			continue
		}
		if year > 0 && !strings.HasPrefix(item.OnlineDate, strconv.Itoa(year)) {
			continue
		}
		if cutoff != "" && (item.OnlineDate == "" || item.OnlineDate < cutoff) {
			continue
		}
		if isend == 1 && item.ReleaseStatus != "finished" {
			continue
		}
		if isend == 0 && item.ReleaseStatus == "finished" {
			continue
		}
		filtered = append(filtered, index)
	}
	if len(filtered) == 0 {
		return nativeCatalogResult{}, false
	}
	key := shardSortKey(sortName)
	sort.SliceStable(filtered, func(i, j int) bool {
		return shardSortLess(*view.at(filtered[i]), *view.at(filtered[j]), key)
	})
	return shardPageResult(view, filtered, page, false), true
}

// shardCatalogOrdered 无筛选浏览：overlay（≤2000，现排）与 entries 的懒
// 排序下标做稳定归并，同键 overlay 在前、entries 按下标升序，与旧实现
// 对合并列表做一次 sort.SliceStable 的结果逐条一致；分页只扫到页尾。
func (engine *nativeEngine) shardCatalogOrdered(view *shardView, cache *shardIndexCache, categoryName string, overlayIDs map[string]bool, sortName string, page int) (nativeCatalogResult, bool) {
	key := shardSortKey(sortName)
	overlayIdx := make([]int32, 0, len(view.overlay))
	for index := range view.overlay {
		if shardLightInCategory(&view.overlay[index], categoryName) {
			overlayIdx = append(overlayIdx, int32(index))
		}
	}
	sort.SliceStable(overlayIdx, func(i, j int) bool {
		return shardSortLess(view.overlay[overlayIdx[i]], view.overlay[overlayIdx[j]], key)
	})
	var entryOrder []int32
	if cache != nil {
		if categoryName == "" {
			entryOrder = cache.sortedOrder(key)
		} else {
			entryOrder = cache.categoryOrder(key, categoryName)
		}
	}
	const pageSize = 60
	page = max(1, page)
	start := shardPageStart(page, pageSize)
	total := 0
	items := make([]nativeDrama, 0, pageSize)
	take := func(light *shardLight) {
		if int64(total) >= start && len(items) < pageSize {
			items = append(items, light.drama(view.source))
		}
		total++
	}
	overlayCursor, entryCursor := 0, 0
	for overlayCursor < len(overlayIdx) || entryCursor < len(entryOrder) {
		if overlayCursor >= len(overlayIdx) {
			entry := &view.entries[entryOrder[entryCursor]]
			entryCursor++
			if overlayIDs[entry.ID] {
				continue
			}
			take(entry)
			continue
		}
		if entryCursor >= len(entryOrder) {
			take(&view.overlay[overlayIdx[overlayCursor]])
			overlayCursor++
			continue
		}
		overlayLight := &view.overlay[overlayIdx[overlayCursor]]
		entry := &view.entries[entryOrder[entryCursor]]
		if shardSortLess(*entry, *overlayLight, key) {
			entryCursor++
			if overlayIDs[entry.ID] {
				continue
			}
			take(entry)
			continue
		}
		overlayCursor++
		take(overlayLight)
	}
	if total == 0 {
		return nativeCatalogResult{}, false
	}
	return nativeCatalogResult{
		Items: items, Total: total, Page: page,
		HasMore: start+int64(len(items)) < int64(total), Fresh: true,
	}, true
}

// localShardSearch 搜索匹配标题/分类/标签（简介已剥离不驻留，在线搜索仍可
// 命中简介）。索引已驻留时直接扫内存；未驻留时流式扫磁盘索引文件，不
// 安装 shardCache（多源轮流搜索不互相顶掉浏览缓存）。
func (engine *nativeEngine) localShardSearch(source, categoryName string, year int, cutoff string, isend int, words []string, sortName string, page int, overlayItems []nativeDrama) (nativeCatalogResult, bool) {
	cache := engine.residentShardIndex(source)
	overlay := make([]shardLight, 0, len(overlayItems))
	overlayIDs := make(map[string]bool, len(overlayItems))
	for _, item := range overlayItems {
		if item.ID == "" || overlayIDs[item.ID] {
			continue
		}
		overlayIDs[item.ID] = true
		overlay = append(overlay, shardLightFromDrama(item, ""))
	}
	if cache == nil && len(overlay) == 0 && len(engine.shardIndexFiles(source)) == 0 {
		return nativeCatalogResult{}, false
	}
	matches := make([]shardLight, 0, 64)
	consider := func(light shardLight) {
		if light.ID == "" {
			return
		}
		if categoryName != "" && !shardLightInCategory(&light, categoryName) {
			return
		}
		if year > 0 && !strings.HasPrefix(light.OnlineDate, strconv.Itoa(year)) {
			return
		}
		if cutoff != "" && (light.OnlineDate == "" || light.OnlineDate < cutoff) {
			return
		}
		if isend == 1 && light.ReleaseStatus != "finished" {
			return
		}
		if isend == 0 && light.ReleaseStatus == "finished" {
			return
		}
		text := strings.ToLower(light.Title + " " + light.Category + " " +
			strings.ReplaceAll(light.Tags, "\x1f", " "))
		for _, word := range words {
			if !strings.Contains(text, word) {
				return
			}
		}
		matches = append(matches, light)
	}
	for _, light := range overlay {
		consider(light)
	}
	if cache != nil {
		for index := range cache.entries {
			light := cache.entries[index]
			if overlayIDs[light.ID] {
				continue
			}
			consider(light)
		}
	} else {
		engine.streamShardIndex(source, func(light shardLight) {
			if overlayIDs[light.ID] {
				return
			}
			consider(light)
		})
	}
	key := shardSortKey(sortName)
	if len(matches) > 1 {
		sort.SliceStable(matches, func(i, j int) bool {
			return shardSortLess(matches[i], matches[j], key)
		})
	}
	const pageSize = 60
	page = max(1, page)
	start := shardPageStart(page, pageSize)
	result := nativeCatalogResult{
		Items: []nativeDrama{}, Total: len(matches), Page: page,
		LocalSearch: true, Fresh: true,
	}
	if start >= int64(len(matches)) {
		return result, true
	}
	end := min(int(start)+pageSize, len(matches))
	result.Items = make([]nativeDrama, 0, end-int(start))
	for _, light := range matches[int(start):end] {
		result.Items = append(result.Items, light.drama(source))
	}
	result.HasMore = end < len(matches)
	return result, true
}
