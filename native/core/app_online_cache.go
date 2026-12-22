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
//     首屏秒开与在线失败时的离线回退；2048 可以用本地缓存筛选
//     （分类 / 搜索先本地过滤，在线请求补新数据）。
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
	case sourceSenlin, sourceAI2048, source155, sourceNaixx, sourceChangzhang, sourceHeitao:
		return true
	}
	return false
}

func catalogFreshTTL(source string) time.Duration {
	base, _, _ := strings.Cut(source, "|")
	switch canonicalProviderSource(base) {
	case sourceSenlin, sourceAI2048, source155, sourceNaixx, sourceChangzhang, sourceHeitao:
		return localCatalogTTL
	}
	return nativeCatalogTTL
}

// pruneLocalCatalogCacheLocked 在 engine.mu 已持有时调用：给森林与
// 2048 的本地目录缓存封顶（截断长简介、每桶 400、每站总量 6000；
// 超总量按 LRU 淘汰最久未访问的分类桶，基础桶最后淘汰）。
func (engine *nativeEngine) pruneLocalCatalogCacheLocked() bool {
	changed := false
	for _, source := range []string{sourceSenlin, sourceAI2048, source155, sourceNaixx, sourceChangzhang, sourceHeitao} {
		if engine.pruneBoundedSourceLocked(source) {
			changed = true
		}
	}
	return changed
}

func (engine *nativeEngine) pruneBoundedSourceLocked(source string) bool {
	changed := false
	var keys []string
	total := 0
	for key, items := range engine.catalogs {
		base, _, _ := strings.Cut(key, "|")
		if canonicalProviderSource(base) != source {
			continue
		}
		for index := range items {
			if runes := []rune(items[index].Description); len(runes) > localCatalogDescMaxRunes {
				items[index].Description = string(runes[:localCatalogDescMaxRunes])
				changed = true
			}
		}
		// 快照基础桶（黑桃/2048 全量目录）豁免 400 上限，否则同步灌入后
		// 立即被截断、健康判定又反复重下。在线分类桶仍封顶。
		snapshotBase := key == source && (source == sourceHeitao || source == sourceAI2048)
		if !snapshotBase && len(items) > localCatalogBucketCap {
			items = items[:localCatalogBucketCap]
			engine.catalogs[key] = items
			changed = true
		}
		keys = append(keys, key)
		if !snapshotBase {
			total += len(items)
		}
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
		if key == source && (source == sourceHeitao || source == sourceAI2048) {
			continue // 快照基础桶不参与总量淘汰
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
// 目录页直接给缓存桶（无对应桶时在全部本地条目里按分类过滤）；
// 搜索在本地条目里按标题 + 分类匹配。森林正常筛选仍走在线接口，
// 这里只是断网兜底并带提示，不冒充在线结果。
func (engine *nativeEngine) localCachedFallback(source, category, query string, page int) (nativeCatalogResult, bool) {
	if !isBoundedCatalogSource(source) {
		return nativeCatalogResult{}, false
	}
	if query == "" {
		cached := engine.nativeCached(nativeCatalogKey(source, category))
		if len(cached.Items) == 0 && category != "" {
			engine.mu.Lock()
			seen := map[string]bool{}
			for key, bucket := range engine.catalogs {
				base, _, _ := strings.Cut(key, "|")
				if canonicalProviderSource(base) != source {
					continue
				}
				for _, item := range bucket {
					if !seen[item.ID] && boundedItemMatchesCategory(source, category, item) {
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
		return cached, true
	}
	engine.mu.Lock()
	seen := map[string]bool{}
	var items []nativeDrama
	for key, bucket := range engine.catalogs {
		base, _, _ := strings.Cut(key, "|")
		if canonicalProviderSource(base) != source {
			continue
		}
		for _, item := range bucket {
			if seen[item.ID] || !strings.Contains(item.Title, query) {
				continue
			}
			if category != "" && !boundedItemMatchesCategory(source, category, item) {
				continue
			}
			seen[item.ID] = true
			items = append(items, item)
		}
	}
	engine.mu.Unlock()
	if len(items) == 0 {
		return nativeCatalogResult{}, false
	}
	return nativeCatalogResult{
		Items: items, Page: max(1, page), HasMore: false,
		Warning: "网络请求失败，已显示本地缓存中的匹配结果",
	}, true
}

func boundedItemMatchesCategory(source, category string, item nativeDrama) bool {
	switch canonicalProviderSource(source) {
	case sourceSenlin, source155, sourceNaixx, sourceChangzhang, sourceHeitao:
		typeID, _, _ := parseSenlinCategory(category)
		if typeID == "" {
			return true
		}
		profile, found := maccmsAPIProfileFor(source)
		if !found {
			return false
		}
		for _, entry := range profile.categories {
			if entry.ID != typeID {
				continue
			}
			if item.Category == entry.Name {
				return true
			}
			// 厂长登记了父分类（1 电影片 / 2 连续剧 …），按父类筛选时站方
			// 返回的条目 Category 是子分类名（动作片 / 国产剧 …），按实测
			// 父子归属表判断。
			if canonicalProviderSource(source) == sourceChangzhang {
				if children := changzhangParentTypes[typeID]; children != nil {
					for _, child := range profile.categories {
						if children[child.ID] && item.Category == child.Name {
							return true
						}
					}
				}
			}
			return false
		}
		return false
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
