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
	return engine.localShardCatalogTV(source, category, query, sortName, page, false)
}

// localShardCatalogTV television=true 时拼音搜索驻留首字母键 blob；
// 手机模式不驻留，拼音词逐条现算匹配。
func (engine *nativeEngine) localShardCatalogTV(source, category, query, sortName string, page int, television bool) (nativeCatalogResult, bool) {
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
		return engine.localShardSearch(source, categoryName, year, cutoff, isend, words, sortName, page, overlayItems, television)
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
// 命中简介）；纯字母词额外匹配标题首字母拼音键（cs 命中「重生」，全拼
// 不做）。索引已驻留时直接扫内存，TV 模式拼音键打包 blob 驻留、手机
// 模式逐条现算不驻留；未驻留时流式扫磁盘索引文件，不安装 shardCache
// （多源轮流搜索不互相顶掉浏览缓存）。
func (engine *nativeEngine) localShardSearch(source, categoryName string, year int, cutoff string, isend int, words []string, sortName string, page int, overlayItems []nativeDrama, television bool) (nativeCatalogResult, bool) {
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
	pinyinWords := false
	for _, word := range words {
		if isPinyinQueryWord(word) {
			pinyinWords = true
			break
		}
	}
	if television && pinyinWords && cache != nil {
		engine.ensurePinyinKeys(cache)
	}
	type shardMatch struct {
		light *shardLight
		tier  int
		seq   int32
	}
	matches := make([]shardMatch, 0, 64)
	consider := func(light *shardLight, pinyinKey []byte) {
		if light.ID == "" {
			return
		}
		if categoryName != "" && !shardLightInCategory(light, categoryName) {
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
		tier := 0
		for _, word := range words {
			if isPinyinQueryWord(word) {
				if pinyinKey == nil {
					pinyinKey = pinyinInitialKey(light.Title)
				}
				if matched := matchPinyinKey(pinyinKey, word); matched != 0 {
					if matched > tier {
						tier = matched
					}
					continue
				}
			}
			if containsFoldWord(light.Title, word) ||
				containsFoldWord(light.Category, word) ||
				containsFoldWord(light.Tags, word) {
				continue
			}
			return
		}
		matches = append(matches, shardMatch{light: light, tier: tier, seq: int32(len(matches))})
	}
	for index := range overlay {
		consider(&overlay[index], nil)
	}
	if cache != nil {
		for index := range cache.entries {
			light := &cache.entries[index]
			if overlayIDs[light.ID] {
				continue
			}
			consider(light, cache.pinyinKeyAt(index))
		}
	} else {
		engine.streamShardIndex(source, func(light shardLight) {
			if overlayIDs[light.ID] {
				return
			}
			copied := light
			consider(&copied, nil)
		})
	}
	key := shardSortKey(sortName)
	lessMatch := func(left, right shardMatch) bool {
		if left.tier != right.tier {
			return left.tier < right.tier
		}
		if shardSortLess(*left.light, *right.light, key) {
			return true
		}
		if shardSortLess(*right.light, *left.light, key) {
			return false
		}
		return left.seq < right.seq
	}
	const pageSize = 60
	page = max(1, page)
	start := shardPageStart(page, pageSize)
	total := len(matches)
	result := nativeCatalogResult{
		Items: []nativeDrama{}, Total: total, Page: page,
		LocalSearch: true, Fresh: true,
	}
	if start >= int64(total) {
		return result, true
	}
	end := min(int(start)+pageSize, total)
	// 大命中集（如 cs 命中数万）只取当前页所需的前 end 条做堆选择，
	// 避免整表排序；total 仍为全量命中数。
	if end < total {
		heap := make([]shardMatch, 0, end)
		for _, match := range matches {
			if len(heap) < end {
				heap = append(heap, match)
				for child := len(heap) - 1; child > 0; {
					parent := (child - 1) / 2
					if !lessMatch(heap[parent], heap[child]) {
						break
					}
					heap[parent], heap[child] = heap[child], heap[parent]
					child = parent
				}
				continue
			}
			if !lessMatch(match, heap[0]) {
				continue
			}
			heap[0] = match
			for parent := 0; ; {
				child := parent*2 + 1
				if child >= len(heap) {
					break
				}
				if child+1 < len(heap) && lessMatch(heap[child], heap[child+1]) {
					child++
				}
				if !lessMatch(heap[parent], heap[child]) {
					break
				}
				heap[parent], heap[child] = heap[child], heap[parent]
				parent = child
			}
		}
		matches = heap
	}
	if len(matches) > 1 {
		sort.Slice(matches, func(i, j int) bool {
			return lessMatch(matches[i], matches[j])
		})
	}
	result.Items = make([]nativeDrama, 0, end-int(start))
	for _, match := range matches[int(start):end] {
		result.Items = append(result.Items, match.light.drama(source))
	}
	result.HasMore = end < total
	return result, true
}

// containsFoldWord 大小写不敏感子串匹配（word 已小写）：ASCII 字母折叠
// 比较，中文按字节精确匹配，不分配小写副本（全量扫描 27 万条时原实现
// 每条拼 text+ToLower 是搜索耗时大头）。
func containsFoldWord(text, word string) bool {
	if word == "" {
		return true
	}
	if len(word) > len(text) {
		return false
	}
	ascii := true
	for index := 0; index < len(word); index++ {
		if word[index] >= 0x80 {
			ascii = false
			break
		}
	}
	if !ascii {
		return strings.Contains(text, word)
	}
	for start := 0; start+len(word) <= len(text); start++ {
		matched := true
		for index := 0; index < len(word); index++ {
			char := text[start+index]
			if char >= 'A' && char <= 'Z' {
				char += 'a' - 'A'
			}
			if char != word[index] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}
