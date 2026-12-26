package core

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 全站分片缓存本地优先（2026-12-26 用户定版）：森林/桃花/鲨鱼大站
// 快照分片下载进本地剧库后，目录/搜索/筛选先吃缓存，点列表同时后台
// 刷新远程第 1 页合并进缓存（不阻塞 UI）；未下载分片的分类本地无数据
// 时回落在线。Force（下拉刷新）始终在线。

func isShardCacheSource(source string) bool {
	switch canonicalProviderSource(source) {
	case sourceSenlin, sourceTaohua, sourceShayu:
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
	return false
}

var shardRefreshMu sync.Mutex
var shardRefreshAt = map[string]time.Time{}

// maybeBackgroundRefreshCatalog 后台刷新远程目录第 1 页合并进缓存，
// 每源 30 分钟至多一轮；失败静默，缓存照旧可用。
func (engine *nativeEngine) maybeBackgroundRefreshCatalog(source string) {
	shardRefreshMu.Lock()
	if time.Since(shardRefreshAt[source]) < 30*time.Minute {
		shardRefreshMu.Unlock()
		return
	}
	shardRefreshAt[source] = time.Now()
	shardRefreshMu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		_, _ = engine.nativeCatalogOnce(ctx, nativeInput{
			Action: "catalog", Source: source, Page: 1, Force: true,
		})
	}()
}

// localShardCatalog 从本地剧库按分类/时间/年份/完结/搜索过滤分页。
// 返回 ok=false 表示本地无可用数据，调用方回落在线。
func (engine *nativeEngine) localShardCatalog(source, category, query, sortName string, page int) (nativeCatalogResult, bool) {
	engine.mu.Lock()
	items := append([]nativeDrama{}, engine.catalogs[source]...)
	engine.mu.Unlock()
	if len(items) == 0 {
		return nativeCatalogResult{}, false
	}
	profile, _ := maccmsAPIProfileFor(source)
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
			for _, entry := range profile.categories {
				if entry.ID == segment {
					categoryName = entry.Name
				}
			}
			if categoryName == "" {
				categoryName = segment
			}
		}
	}
	cutoff := time.Time{}
	if hours > 0 {
		cutoff = time.Now().Add(-time.Duration(hours) * time.Hour)
	}
	words := strings.Fields(strings.ToLower(query))
	filtered := make([]nativeDrama, 0, len(items))
	for _, item := range items {
		// 旧分片/缓存里的排除类条目（如森林91探花）本地目录/搜索
		// 一律不露，灌库复检之外的第二道。
		if !maccmsFallbackAllowed(source, item) {
			continue
		}
		if categoryName != "" && item.Category != categoryName {
			continue
		}
		if year > 0 && !strings.HasPrefix(item.OnlineDate, strconv.Itoa(year)) {
			continue
		}
		if !cutoff.IsZero() {
			when, err := time.ParseInLocation("2006-01-02 15:04:05", item.OnlineDate, time.Local)
			if err != nil || when.Before(cutoff) {
				continue
			}
		}
		if isend == 1 && item.ReleaseStatus != "finished" {
			continue
		}
		if isend == 0 && item.ReleaseStatus == "finished" {
			continue
		}
		if len(words) > 0 {
			text := strings.ToLower(item.Title + " " + item.Description + " " + strings.Join(item.Tags, " "))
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
		filtered = append(filtered, item)
	}
	if len(filtered) == 0 {
		return nativeCatalogResult{}, false
	}
	switch sortName {
	case "views", "heat":
		sort.SliceStable(filtered, func(i, j int) bool {
			return filtered[i].Views > filtered[j].Views
		})
	case "score":
		sort.SliceStable(filtered, func(i, j int) bool {
			return filtered[i].Score > filtered[j].Score
		})
	case "name":
		sort.SliceStable(filtered, func(i, j int) bool {
			return filtered[i].Title < filtered[j].Title
		})
	default:
		sort.SliceStable(filtered, func(i, j int) bool {
			return filtered[i].OnlineDate > filtered[j].OnlineDate
		})
	}
	const pageSize = 60
	start := (page - 1) * pageSize
	if start >= len(filtered) {
		return nativeCatalogResult{Items: []nativeDrama{}, Page: page}, true
	}
	end := start + pageSize
	if end > len(filtered) {
		end = len(filtered)
	}
	return nativeCatalogResult{
		Items: filtered[start:end], Page: page,
		HasMore: end < len(filtered), Fresh: true,
		LocalSearch: query != "",
	}, true
}
