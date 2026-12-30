package core

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 全站分片缓存本地优先（2026-12-26 用户定版）：森林/桃花/鲨鱼/155/奶香香大站
// 快照分片下载进本地剧库后，目录/搜索/筛选先吃缓存，点列表同时后台
// 刷新远程第 1 页合并进缓存（不阻塞 UI）；未下载分片的分类本地无数据
// 时回落在线。Force（下拉刷新）始终在线。

func isShardCacheSource(source string) bool {
	switch canonicalProviderSource(source) {
	case sourceSenlin, sourceTaohua, sourceShayu, source155, sourceNaixx:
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
	entries := engine.loadShardIndex(source)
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

// localShardCatalog 从轻量索引按分类/时间/年份/完结/搜索过滤分页。
// 返回 ok=false 表示本地无可用数据，调用方回落在线。搜索匹配标题/
// 分类/标签（简介已剥离不驻留，在线搜索仍可命中简介）。
func (engine *nativeEngine) localShardCatalog(source, category, query, sortName string, page int) (nativeCatalogResult, bool) {
	source = canonicalProviderSource(source)
	engine.mu.Lock()
	categories := append([]nativeCategory{}, engine.categoryOptions[source]...)
	engine.mu.Unlock()
	view := engine.shardViewFor(source)
	if view == nil {
		return nativeCatalogResult{}, false
	}
	categoryName := ""
	var hours, year int
	isend := -1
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
	categoryName = strings.TrimPrefix(categoryName, "local:")
	cutoff := ""
	if hours > 0 {
		cutoff = time.Now().Add(-time.Duration(hours) * time.Hour).
			Format("2006-01-02 15:04:05")
	}
	words := strings.Fields(strings.ToLower(query))
	overlayIDs := make(map[string]bool, len(view.overlay))
	for _, item := range view.overlay {
		overlayIDs[item.ID] = true
	}
	filtered := make([]int32, 0, 1024)
	for index := 0; index < view.len(); index++ {
		item := view.at(int32(index))
		if index >= len(view.overlay) && overlayIDs[item.ID] {
			continue
		}
		if categoryName != "" && item.Category != categoryName {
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
		if len(words) > 0 {
			text := strings.ToLower(item.Title + " " + item.Category + " " +
				strings.ReplaceAll(item.Tags, "\x1f", " "))
			match := true
			for _, word := range words {
				if !strings.Contains(text, word) {
					match = false
					break
				}
			}
			if !match {
				continue
			}
		}
		filtered = append(filtered, int32(index))
	}
	if len(filtered) == 0 {
		return nativeCatalogResult{}, false
	}
	switch sortName {
	case "views", "heat":
		sort.SliceStable(filtered, func(i, j int) bool {
			return view.at(filtered[i]).Views > view.at(filtered[j]).Views
		})
	case "score":
		sort.SliceStable(filtered, func(i, j int) bool {
			return view.at(filtered[i]).Score > view.at(filtered[j]).Score
		})
	case "name":
		sort.SliceStable(filtered, func(i, j int) bool {
			return view.at(filtered[i]).Title < view.at(filtered[j]).Title
		})
	default:
		sort.SliceStable(filtered, func(i, j int) bool {
			return view.at(filtered[i]).OnlineDate > view.at(filtered[j]).OnlineDate
		})
	}
	const pageSize = 60
	page = max(1, page)
	start := (page - 1) * pageSize
	if start >= len(filtered) {
		return nativeCatalogResult{Items: []nativeDrama{}, Page: page}, true
	}
	end := min(start+pageSize, len(filtered))
	items := make([]nativeDrama, 0, end-start)
	for _, index := range filtered[start:end] {
		items = append(items, view.at(index).drama(source))
	}
	return nativeCatalogResult{
		Items: items, Total: len(filtered), Page: page,
		HasMore: end < len(filtered), Fresh: true,
		LocalSearch: query != "",
	}, true
}
