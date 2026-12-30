package core

import (
	"strings"
)

// 按站源清除本机数据（0.8.36）。
//
// 用户反馈"本机数据可能已经不能用了"，需要只清某一站的剧库 / 详情 /
// 预缓存，不动其他站，更不碰已下载剧集（下载目录由用户自己管理）。
//
// 清理范围（与设置页文案保持一致）：
//   - catalogs.json 里该站的剧库、分页状态、分类缓存；
//   - sources.json 里该站的更新任务记录（含健康检查结论）；
//   - catalog-snapshot.json 里"该站已灌过快照"的标记，否则用户点同步时
//     原生会认为同版本已覆盖而直接跳过；
//   - media-v1/ 里 meta.source 指向该站的预缓存分片；
//   - covers-v2/<source>/ 里该站的封面缓存；
//   - Dart 侧 detail_cache 由 core_bridge 同步清（见 clearSourceLocalData）。
//
// 刻意不清：
//   - 下载目录里的视频文件；
//   - 历史 / 收藏 / 播放进度（LocalStore 的用户记录）；
//   - 其他站源的封面缓存。
type nativeSourceClearSummary struct {
	Source       string `json:"source"`
	CatalogKeys  int    `json:"catalogKeys"`
	CategoryKeys int    `json:"categoryKeys"`
	Snapshot     bool   `json:"snapshot"`
	MediaFiles   int    `json:"mediaFiles"`
	MediaBytes   int64  `json:"mediaBytes"`
	CoverFiles   int    `json:"coverFiles"`
	CoverBytes   int64  `json:"coverBytes"`
	SourceJobs   int    `json:"sourceJobs"`
}

func (engine *nativeEngine) clearSourceLocalData(source string) nativeSourceClearSummary {
	target := canonicalProviderSource(source)
	result := nativeSourceClearSummary{Source: target}
	if target == "" {
		return result
	}
	matches := func(key string) bool {
		base, _, _ := strings.Cut(key, "|")
		return canonicalProviderSource(base) == target
	}

	engine.mu.Lock()
	for key := range engine.catalogs {
		if matches(key) {
			delete(engine.catalogs, key)
			result.CatalogKeys++
		}
	}
	for key := range engine.catalogStates {
		if matches(key) {
			delete(engine.catalogStates, key)
			result.CatalogKeys++
		}
	}
	for key := range engine.categoryOptions {
		if matches(key) {
			delete(engine.categoryOptions, key)
			result.CategoryKeys++
		}
	}
	// 必须在写剧库之前删掉任务记录：writeCatalogDiskLocked 会给
	// 仍有 catalogs 分桶的站源打 NeedsSave，删晚了就会把刚清掉的记录写回来。
	for key := range engine.sourceRecords {
		if canonicalProviderSource(key) == target {
			delete(engine.sourceRecords, key)
			result.SourceJobs++
		}
	}
	if result.SourceJobs > 0 {
		_ = engine.saveSourceRecordsLocked()
	}
	// 即便一项都没删也要重写一次：catalogSaveError 这类状态要跟着复位。
	_ = engine.writeCatalogDiskLocked()
	engine.mu.Unlock()

	engine.clearShardStore(target)
	state := engine.loadCatalogSnapshotState()
	kept := make([]string, 0, len(state.Sources))
	changed := false
	for _, item := range state.Sources {
		if canonicalProviderSource(item) == target {
			changed = true
			continue
		}
		kept = append(kept, item)
	}
	for key := range state.Parts {
		if partSource, _, found := strings.Cut(key, "/"); found &&
			canonicalProviderSource(partSource) == target {
			delete(state.Parts, key)
			changed = true
		}
	}
	for key := range state.Assets {
		if canonicalProviderSource(key) == target {
			delete(state.Assets, key)
			changed = true
		}
	}
	if changed {
		state.Sources = kept
		engine.saveCatalogSnapshotState(state)
		result.Snapshot = true
	}

	result.MediaFiles, result.MediaBytes = engine.mediaCache().clearSource(target)
	if engine.covers != nil {
		result.CoverFiles, result.CoverBytes = engine.covers.clearSource(target)
	}
	return result
}
