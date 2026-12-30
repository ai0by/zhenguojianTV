package core

import (
	"sort"
	"strings"
	"time"
)

// 森林 / 2048AI 的目录缓存与筛选分工（2026-12，用户定版）：
//
//   - 两者都保留有界本地目录缓存：每桶 400 条、每站总量 6000 条、
//     简介截断 160 字、新鲜期 6 小时；超总量按 LRU（最近访问时间，
//     基础桶最后）淘汰整桶。森林数据太多（约 26.9 万）不能全存，
//     只缓存浏览过的页并封顶，避免 catalogs.json 无界变大。
//   - 筛选分工不同：森林分类 / 时间 / 搜索一律带接口参数（t/h/wd）
//     在线查询，不拼本地伪分类、不把本地条目混进在线结果，缓存只作
//     首屏秒开与在线失败时的离线回退（仅目录页）；2048 可以用本地缓存
//     筛选分类（分类先本地过滤，在线请求补新数据）。
//   - 搜索分工（2026-12 用户定版，0.9.5 增加搜索方式选择）：有在线搜索
//     能力的站源默认（searchMode=remote）一律走真实在线搜索，失败不再
//     回退有界本地缓存冒充搜索结果；分片大站源远程失败时降级本地分片
//     索引并提示。searchMode=local 时只搜本地缓存、不发起远程请求。
//     没有在线搜索能力的站源（黄豆 / 网果 / 黄果剧场 / 黄果旧版）保留
//     离线搜索，在 app_runtime.go 里按本地剧库过滤并标记 LocalSearch。
const (
	localCatalogTTL          = 6 * time.Hour
	localCatalogBucketCap    = 400
	localCatalogSourceCap    = 6000
	localCatalogDescMaxRunes = 160
)

// isBoundedCatalogSource 有界本地目录缓存的站源：森林与 2048。
// 注意这只决定缓存封顶，不决定筛选方式——森林筛选仍走在线接口
// （Dart 侧 onlineFilterSources），2048 才用本地缓存筛选。
func isBoundedCatalogSource(source string) bool {
	base, _, _ := strings.Cut(source, "|")
	switch canonicalProviderSource(base) {
	case sourceSenlin, sourceAI2048, source155, sourceNaixx, sourceChangzhang, sourceHeitao, sourceModu, sourceModuR18, sourceTaohua, source91MD, sourceShayu, sourceGiri:
		return true
	}
	return false
}

func catalogFreshTTL(source string) time.Duration {
	base, _, _ := strings.Cut(source, "|")
	switch canonicalProviderSource(base) {
	case sourceSenlin, sourceAI2048, source155, sourceNaixx, sourceChangzhang, sourceHeitao, sourceModu, sourceModuR18, sourceTaohua, source91MD, sourceShayu, sourceGiri:
		return localCatalogTTL
	}
	return nativeCatalogTTL
}

// pruneLocalCatalogCacheLocked 在 engine.mu 已持有时调用：给森林与
// 2048 的本地目录缓存封顶（截断长简介、每桶 400、每站总量 6000；
// 超总量按 LRU 淘汰最久未访问的分类桶，基础桶最后淘汰）。
func (engine *nativeEngine) pruneLocalCatalogCacheLocked() bool {
	changed := false
	for _, source := range []string{sourceSenlin, sourceAI2048, source155, sourceNaixx, sourceChangzhang, sourceHeitao, sourceModu, sourceModuR18, sourceTaohua, source91MD, sourceShayu, sourceGiri} {
		if engine.pruneBoundedSourceLocked(source) {
			changed = true
		}
	}
	return changed
}

// snapshotBaseBucketExempt：进远端快照的有界源（2048/黑桃/魔都双源/Giri），
// 基础桶装的是快照灌入的权威全目录（魔都近万条），不能被每桶 400 /
// 每站 6000 的在线缓存上限截断——截了快照等于白同步，桶健康检查还会
// 每轮判定没灌满反复重下。分类桶仍封顶，简介截断仍生效。
func snapshotBaseBucketExempt(source string) bool {
	switch canonicalProviderSource(source) {
	case sourceAI2048, sourceHeitao, sourceModu, sourceModuR18, source91MD, sourceGiri, sourceSenlin, sourceTaohua, sourceShayu, source155, sourceNaixx:
		return true
	}
	return false
}

func (engine *nativeEngine) pruneBoundedSourceLocked(source string) bool {
	changed := false
	var keys []string
	total := 0
	baseExempt := snapshotBaseBucketExempt(source)
	for key, items := range engine.catalogs {
		base, _, categorized := strings.Cut(key, "|")
		if canonicalProviderSource(base) != source {
			continue
		}
		if isShardCacheSource(source) && !categorized {
			// 分片源基础桶只是在线 overlay：全量在落盘分片+轻量索引，
			// overlay 封顶并截简介，永不长回整库常驻。
			for index := range items {
				if runes := []rune(items[index].Description); len(runes) > localCatalogDescMaxRunes {
					items[index].Description = string(runes[:localCatalogDescMaxRunes])
					changed = true
				}
			}
			if len(items) > shardOverlayCap {
				engine.catalogs[key] = items[:shardOverlayCap]
				changed = true
			}
			continue
		}
		for index := range items {
			if baseExempt && !categorized {
				break
			}
			if runes := []rune(items[index].Description); len(runes) > localCatalogDescMaxRunes {
				items[index].Description = string(runes[:localCatalogDescMaxRunes])
				changed = true
			}
		}
		if baseExempt && !categorized {
			continue
		}
		if len(items) > localCatalogBucketCap {
			items = items[:localCatalogBucketCap]
			engine.catalogs[key] = items
			changed = true
		}
		keys = append(keys, key)
		total += len(items)
	}
	if total <= localCatalogSourceCap {
		return changed
	}
	sort.Slice(keys, func(i, j int) bool {
		left, right := keys[i], keys[j]
		if (left == source) != (right == source) {
			return right == source
		}
		return catalogBucketAccessTime(engine.catalogStates[left]).Before(catalogBucketAccessTime(engine.catalogStates[right]))
	})
	for _, key := range keys {
		if total <= localCatalogSourceCap {
			break
		}
		total -= len(engine.catalogs[key])
		delete(engine.catalogs, key)
		delete(engine.catalogStates, key)
		changed = true
	}
	return changed
}

// catalogBucketAccessTime LRU 淘汰依据：最近访问时间优先，
// 老缓存没有访问记录时退回最近更新时间。
func catalogBucketAccessTime(state nativeCatalogState) time.Time {
	if !state.AccessedAt.IsZero() {
		return state.AccessedAt
	}
	return state.UpdatedAt
}

// localCachedFallback 森林 / 2048 在线请求失败时回退有界本地缓存：
// 只给目录页兜底（无对应桶时在全部本地条目里按分类过滤）。搜索一律
// 在线，不在这里回退本地条目。
func (engine *nativeEngine) localCachedFallback(source, category, sort, query string, page int) (nativeCatalogResult, bool) {
	if !isBoundedCatalogSource(source) || query != "" {
		return nativeCatalogResult{}, false
	}
	if isShardCacheSource(source) && engine.shardStoreHasParts(source) {
		if local, ok := engine.localShardCatalog(source, category, "", sort, page); ok {
			local.Fresh = false
			local.Warning = "网络请求失败，已显示本地缓存"
			return local, true
		}
	}
	cached := engine.nativeCached(nativeCatalogKey(source, category, sort))
	// MacCMS 复合编码带 y/e 时不扫桶兜底：本地条目没有可靠年份/
	// 完结字段可匹配（OnlineDate 是更新时间、ReleaseStatus 多为
	// unknown），扫出来的结果会冒充年份/完结筛选。同编码同排序的
	// 精确桶（上面已查）是在线请求时按参数存的，可以用。
	scanFallback := category != ""
	if _, found := maccmsAPIProfileFor(source); found {
		if filter, valid := parseSenlinCategory(category); valid && (filter.year != "" || filter.isend != "") {
			scanFallback = false
		}
	}
	if len(cached.Items) == 0 && scanFallback {
		engine.mu.Lock()
		categories := append([]nativeCategory{}, engine.categoryOptions[canonicalProviderSource(source)]...)
		seen := map[string]bool{}
		for key, bucket := range engine.catalogs {
			base, _, _ := strings.Cut(key, "|")
			if canonicalProviderSource(base) != source {
				continue
			}
			for _, item := range bucket {
				if !seen[item.ID] && boundedItemMatchesCategoryWith(source, category, item, categories) {
					seen[item.ID] = true
					cached.Items = append(cached.Items, item)
				}
			}
		}
		engine.mu.Unlock()
	}
	if len(cached.Items) == 0 {
		return nativeCatalogResult{}, false
	}
	cached.Fresh = false
	cached.Warning = "网络请求失败，已显示本地缓存"
	return pageCatalogResult(cached, page), true
}

func boundedItemMatchesCategory(source, category string, item nativeDrama) bool {
	return boundedItemMatchesCategoryWith(source, category, item, nil)
}

func boundedItemMatchesCategoryWith(source, category string, item nativeDrama, categories []nativeCategory) bool {
	switch canonicalProviderSource(source) {
	case sourceSenlin, source155, sourceNaixx, sourceChangzhang, sourceHeitao, sourceModu, sourceModuR18, sourceTaohua, source91MD, sourceShayu:
		filter, _ := parseSenlinCategory(category)
		typeID := filter.typeID
		if typeID == "" {
			return true
		}
		// 分类菜单来自接口 class 缓存（含父子关系），按 typeID 找到分类名；
		// 按父分类筛选时，条目 Category 是子分类名，按 ParentID 归属匹配。
		for _, entry := range categories {
			if entry.ID != typeID {
				continue
			}
			if item.Category == entry.Name {
				return true
			}
			for _, child := range categories {
				if child.ParentID == typeID && item.Category == child.Name {
					return true
				}
			}
			return false
		}
		return false
	case sourceGiri:
		// 复合编码 s+y 叠加：条目 Category 是「<年份>年<季度>」，
		// 两段都要对上；排序不影响条目集合，兜底忽略 sort。
		season, year, valid := parseGiriCategory(category)
		if !valid {
			return false
		}
		if season != "" && !strings.HasSuffix(item.Category, season) {
			return false
		}
		if year != "" && !strings.HasPrefix(item.Category, year+"年") {
			return false
		}
		return true
	case sourceAI2048:
		if category == "drama" || category == "drama:latest" {
			return strings.HasPrefix(item.SourceID, "d") || ai2048NumericID(item.SourceID)
		}
		for _, entry := range ai2048Categories {
			if entry.ID == category {
				return item.Category == entry.Name
			}
		}
		return false
	}
	return true
}
