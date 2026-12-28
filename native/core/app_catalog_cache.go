package core

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// gzipBytes 把剧库 JSON 压成 gzip（0.8.45）。压缩失败时由调用方回退明文。
func gzipBytes(data []byte) ([]byte, error) {
	var buffer bytes.Buffer
	writer, err := gzip.NewWriterLevel(&buffer, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	if _, err := writer.Write(data); err != nil {
		writer.Close()
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

const nativeCatalogTTL = 15 * time.Minute

type nativeCatalogState struct {
	UpdatedAt time.Time `json:"updatedAt"`
	// AccessedAt 最近访问时间，森林/2048 有界缓存 LRU 淘汰依据；
	// 与 UpdatedAt 分开，避免读缓存延长新鲜期。
	AccessedAt time.Time `json:"accessedAt,omitempty"`
	Page       int       `json:"page"`
	HasMore    bool      `json:"hasMore"`
	Warning    string    `json:"warning,omitempty"`
}

type nativeCatalogDisk struct {
	Version         int                                  `json:"version"`
	Catalogs        map[string][]nativeDrama             `json:"catalogs"`
	States          map[string]nativeCatalogState        `json:"states"`
	Categories      map[string][]nativeCategory          `json:"categories,omitempty"`
	HongguoApp      *hongguoCatalogState                 `json:"hongguoApp,omitempty"`
	Recommendations map[string]nativeRecommendationState `json:"recommendations,omitempty"`
}

func (engine *nativeEngine) loadCatalogCache() {
	file, err := os.Open(filepath.Join(engine.directory, "catalogs.json"))
	if err != nil {
		return
	}
	defer file.Close()
	// 0.8.45：剧库改成 gzip 落盘（见 writeCatalogDiskLocked）。
	// 老版本写的是明文 JSON，这里按魔数判断，两种都能读。
	reader := io.Reader(file)
	head := make([]byte, 2)
	if count, err := io.ReadFull(file, head); err == nil && count == 2 {
		if head[0] == 0x1f && head[1] == 0x8b {
			if _, err := file.Seek(0, io.SeekStart); err == nil {
				gzipReader, gzipErr := gzip.NewReader(file)
				if gzipErr != nil {
					return
				}
				defer gzipReader.Close()
				reader = gzipReader
			}
		} else if _, err := file.Seek(0, io.SeekStart); err != nil {
			return
		}
	}
	body, err := io.ReadAll(io.LimitReader(reader, nativeCatalogMaxBytes+1))
	if err != nil || int64(len(body)) > nativeCatalogMaxBytes {
		return
	}
	var disk nativeCatalogDisk
	if json.Unmarshal(body, &disk) == nil && (disk.Version == 2 || disk.Version == 3 || disk.Version == 4) {
		if disk.Catalogs != nil {
			engine.catalogs = disk.Catalogs
			for _, items := range engine.catalogs {
				for index := range items {
					items[index] = migrateNativeDrama(items[index])
				}
			}
		}
		if disk.States != nil {
			engine.catalogStates = disk.States
		}
		engine.categoryOptions = disk.Categories
		if disk.Version < 4 && engine.categoryOptions != nil {
			// v4 起 MacCMS 源分类改为从接口 class 动态获取。旧版静态菜单
			// 不清仓：线路差的源（91麻豆/155/奶香香/魔都里番）首次拉取
			// 失败时菜单全空、首页舞台建不出来。标记 stale，动态菜单
			// 拉取成功后才替换，失败继续用旧菜单兜底。
			engine.categoryStale = map[string]bool{}
			for source := range engine.categoryOptions {
				if _, found := maccmsAPIProfileFor(source); found {
					engine.categoryStale[source] = true
				}
			}
		}
		engine.recommendations = make(map[string]nativeRecommendationState)
		for genre, state := range disk.Recommendations {
			if genre == state.Query.Genre && state.Query.validate() == nil && state.Page > 0 {
				engine.recommendations[genre] = state
			}
		}
		engine.pruneLocalCatalogCacheLocked()
		engine.hongguoCatalog = cloneHongguoCatalogState(disk.HongguoApp)
		if engine.downloader != nil {
			engine.downloader.restoreHongguoCatalog(disk.HongguoApp)
			if disk.HongguoApp != nil {
				engine.hongguoCatalog = engine.downloader.hongguoCatalogSnapshot()
			}
		}
		return
	}
	var legacy map[string][]nativeDrama
	if json.Unmarshal(body, &legacy) == nil && legacy != nil {
		engine.catalogs = legacy
		engine.pruneLocalCatalogCacheLocked()
		for _, items := range engine.catalogs {
			for index := range items {
				items[index] = migrateNativeDrama(items[index])
			}
		}
	}
}

func migrateNativeDrama(drama nativeDrama) nativeDrama {
	if drama.MetadataSchema == 0 && drama.Source == sourceHuangdou && drama.VIP != nil && !*drama.VIP {
		drama.VIP = nil
	}
	drama.MetadataSchema = 1
	return drama
}

func (engine *nativeEngine) nativeCached(source string) nativeCatalogResult {
	source = canonicalProviderSource(source)
	engine.mu.Lock()
	defer engine.mu.Unlock()
	// LRU：读有界缓存桶刷新访问时间（仅内存，下次写盘时持久化）。
	if isBoundedCatalogSource(source) {
		if state, found := engine.catalogStates[source]; found {
			state.AccessedAt = time.Now()
			engine.catalogStates[source] = state
		}
	}
	items := append([]nativeDrama{}, engine.catalogs[source]...)
	for index := range items {
		items[index].Cover = repairLegacyCoverURL(items[index])
	}
	state, found := engine.catalogStates[source]
	age := time.Since(state.UpdatedAt)
	result := nativeCatalogResult{
		Items: items, Page: max(1, state.Page), HasMore: !found || state.HasMore,
		Fresh:   len(items) > 0 && state.Warning == "" && !state.UpdatedAt.IsZero() && age >= 0 && age < catalogFreshTTL(strings.SplitN(source, "|", 2)[0]),
		Warning: state.Warning,
	}
	if engine.catalogSaveError != nil {
		result.Warning = joinNativeWarnings(result.Warning, engine.catalogSaveError.Error())
		result.saveError = engine.catalogSaveError
		result.Fresh, result.HasMore = false, true
	}
	return result
}

func mergeNativeCatalog(first, second []nativeDrama) []nativeDrama {
	items := make([]nativeDrama, 0, len(first)+len(second))
	indices := make(map[string]int, len(first)+len(second))
	// first 自己也可能带重复 id：远端快照是多轮并集 + 增量合并出来的，
	// 万一哪天合并脚本出错、或者手工提交了重叠文件，这里兜住 ——
	// 否则同一部剧会在列表里出现两次，用户看到的就是"重复卡片"。
	for _, item := range first {
		if item.ID == "" {
			items = append(items, item)
			continue
		}
		if index, found := indices[item.ID]; found {
			items[index] = mergeNativeDrama(items[index], item)
			continue
		}
		indices[item.ID] = len(items)
		items = append(items, item)
	}
	for _, item := range second {
		if item.ID == "" {
			items = append(items, item)
			continue
		}
		if index, found := indices[item.ID]; found {
			items[index] = mergeNativeDrama(items[index], item)
		} else {
			indices[item.ID] = len(items)
			items = append(items, item)
		}
	}
	return items
}

func mergeNativeDrama(previous, fresh nativeDrama) nativeDrama {
	previous, fresh = migrateNativeDrama(previous), migrateNativeDrama(fresh)
	if previous.ID != "" && fresh.ID != previous.ID {
		return fresh
	}
	if fresh.Source == "" {
		fresh.Source = previous.Source
	}
	if fresh.SourceID == "" {
		fresh.SourceID = previous.SourceID
	}
	if fresh.Title == "" || fresh.Title == "短剧" {
		fresh.Title = previous.Title
	}
	if fresh.Description == "" {
		fresh.Description = previous.Description
	}
	if fresh.PlayURL == "" {
		fresh.PlayURL = previous.PlayURL
	}
	if fresh.Cover == "" {
		fresh.Cover = previous.Cover
	}
	if fresh.Category == "" || nativeGenericCategory(fresh.Category) && previous.Category != "" && !nativeGenericCategory(previous.Category) {
		fresh.Category = previous.Category
	}
	if fresh.Episodes == 0 {
		fresh.Episodes = previous.Episodes
	}
	if fresh.VIP == nil {
		fresh.VIP = previous.VIP
	}
	if fresh.Heat == "" {
		fresh.Heat = previous.Heat
	}
	if fresh.Views == "" {
		fresh.Views = previous.Views
	}
	if fresh.Score == "" {
		fresh.Score = previous.Score
	}
	if fresh.Remark == "" {
		fresh.Remark = previous.Remark
	}
	if fresh.OnlineDate == "" {
		fresh.OnlineDate = previous.OnlineDate
	}
	if len(fresh.Tags) == 0 {
		fresh.Tags = previous.Tags
	}
	if fresh.ReleaseStatus == "" || fresh.ReleaseStatus == "unknown" {
		fresh.ReleaseStatus = previous.ReleaseStatus
	}
	return fresh
}

func nativeGenericCategory(category string) bool {
	switch category {
	case "短剧", "真人剧", "漫剧", "AI剧", "AI 剧", "AI短剧", "AI 短剧", "AI漫剧", "AI 漫剧":
		return true
	}
	return false
}

// catalogDumpNoDiskWrite：catalogdump 远端采集时跳过剧库落盘。
// 采集逐页 saveCatalogCache、逐条详情 saveDetailMetadata 都会 gzip
// 重写整个剧库（魔都+Giri 全量时单次 7MB+），实测把 Giri 详情回查
// 拖到 25 分钟预算内补不完 3807 条。采集只读接口响应与内存状态，
// 不依赖磁盘缓存；App 正常运行不设此环境变量，行为不变。
func catalogDumpNoDiskWrite() bool {
	return os.Getenv("DUANJU_CATALOG_DUMP") != ""
}

func (engine *nativeEngine) saveCatalogCache(source string, result *nativeCatalogResult) error {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	previous := engine.catalogs[source]
	state := engine.catalogStates[source]
	var items []nativeDrama
	if result.Page == 1 {
		items = result.Items
		if len(previous) > 0 {
			old := make(map[string]nativeDrama, len(previous))
			for _, item := range previous {
				old[item.ID] = item
			}
			for index, item := range items {
				items[index] = mergeNativeDrama(old[item.ID], item)
			}
			fresh := make(map[string]bool, len(items))
			for _, item := range items {
				fresh[item.ID] = true
			}
			for _, item := range previous {
				if !fresh[item.ID] {
					items = append(items, item)
				}
			}
			result.Items = items
			result.Page = max(1, state.Page)
			if source != sourceHongguo && state.Page > 1 {
				result.HasMore = state.HasMore
			}
		}
	} else {
		items = mergeNativeCatalog(previous, result.Items)
		if result.Page < state.Page {
			result.Page, result.HasMore = state.Page, state.HasMore
		}
	}
	engine.catalogs[source] = items
	if result.hongguo != nil {
		engine.hongguoCatalog = cloneHongguoCatalogState(result.hongguo)
	}
	if result.Warning != "" {
		result.Page = max(1, state.Page)
		result.HasMore = true
	}
	state.Page, state.HasMore = result.Page, result.HasMore
	state.AccessedAt = time.Now()
	state.Warning = result.Warning
	if result.Warning == "" {
		state.UpdatedAt = time.Now()
		result.Fresh = true
	}
	engine.catalogStates[source] = state
	if base, _, categorized := strings.Cut(source, "|"); categorized && !isBoundedCatalogSource(base) {
		// 森林/2048 不把分类桶再并进基础桶：同一批条目存两份，
		// 浏览几个分类就能把 catalogs.json 撑大一倍。
		engine.catalogs[base] = mergeNativeCatalog(engine.catalogs[base], items)
	}
	engine.pruneLocalCatalogCacheLocked()
	var err error
	if !catalogDumpNoDiskWrite() {
		err = engine.writeCatalogDiskLocked()
	}
	result.saveError = err
	if err != nil {
		result.Warning = joinNativeWarnings(result.Warning, err.Error())
		result.Fresh, result.HasMore = false, true
	}
	return err
}

func (engine *nativeEngine) writeCatalogDiskLocked() error {
	engine.pruneLocalCatalogCacheLocked()
	engine.catalogDiskWrites.Add(1)
	body, err := json.Marshal(nativeCatalogDisk{Version: 4, Catalogs: engine.catalogs, States: engine.catalogStates, Categories: engine.categoryOptions, HongguoApp: engine.hongguoCatalog, Recommendations: engine.recommendations})
	if err == nil && int64(len(body)) > nativeCatalogMaxBytes {
		err = &nativeCatalogLimitError{size: int64(len(body))}
	}
	if err == nil {
		// 0.8.45：gzip 落盘。
		//
		// 全量快照进来之后剧库明文 JSON 有 60~70 MiB，每次保存都要写这么大一坨，
		// 冷启动还要把它整个读回来解析 —— 用户那边的体感就是"刚打开 App 卡一下"。
		// 剧集条目里大量重复的字段名和中文简介压缩率很高（实测能到 1/5 左右），
		// 写盘和读盘都跟着变快，磁盘占用也小一个量级。
		if compressed, compressErr := gzipBytes(body); compressErr == nil {
			err = writeNativeCacheFile(filepath.Join(engine.directory, "catalogs.json"), compressed)
		} else {
			err = writeNativeCacheFile(filepath.Join(engine.directory, "catalogs.json"), body)
		}
	}
	engine.catalogSaveError = nativeSaveError("剧库", err)
	if err == nil {
		engine.finishCatalogSaveLocked()
	} else {
		engine.markCatalogSavePendingLocked()
	}
	return engine.catalogSaveError
}

func writeNativeCacheFile(path string, data []byte) error {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	// 先看磁盘够不够，再动手写。
	//
	// 0.8.45：剧库现在能到 60~70 MiB，而落盘是「写临时文件 → rename」，
	// 瞬时占用接近 2 倍。手机剩余空间只有一两百兆时，写到一半才报 ENOSPC，
	// 用户看到的是笼统的「保存失败」；这里提前算出需要的空间，直接告诉他
	// 还差多少，比让他去猜有用得多。
	if free := nativeFreeSpace(directory); free >= 0 {
		need := int64(len(data)) + nativeWriteHeadroom
		if free < need {
			return &nativeSpaceError{need: need, free: free}
		}
	}
	temporary, err := os.CreateTemp(directory, ".cache-write-*")
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	_, writeErr := temporary.Write(data)
	if writeErr == nil {
		writeErr = temporary.Sync()
	}
	closeErr := temporary.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(temporary.Name(), path)
}

func (engine *nativeEngine) saveDetailMetadata(drama nativeDrama) error {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	changed := false
	for _, items := range engine.catalogs {
		for index := range items {
			if items[index].ID == drama.ID {
				items[index] = mergeNativeDrama(items[index], drama)
				changed = true
			}
		}
	}
	if changed && !catalogDumpNoDiskWrite() {
		return engine.writeCatalogDiskLocked()
	}
	return nil
}

// absorbDramas 把「目录以外」顺带拿到的剧集条目（搜索结果 / 排行榜 /
// 详情元数据）并进本地剧库缓存，让它们也能被轮播、排序、本地筛选用上
// （0.9.0，用户要求：搜索与排行榜结果自动纳入缓存）。
//
// 与 saveCatalogCache 的区别很明确：
//   - 这里**不动** catalogStates 的 Page / HasMore / UpdatedAt ——
//     翻页状态属于"目录流"，搜索和榜单不是它的一部分，乱动会让首页
//     目录误以为已经翻到第 N 页；
//   - 仍然沿用 mergeNativeDrama 做**字段级合并**：新数据里有的字段覆盖旧值
//     （热度、标签、上线日期本来就是我们要刷新的），空字段回填旧值。
//
// 返回被刷新过字段的条目数，供调用方判断要不要通知 UI。
func (engine *nativeEngine) absorbDramas(source string, items []nativeDrama) (changed int, err error) {
	source = canonicalProviderSource(source)
	if source == "" || len(items) == 0 || source == sourceSenlin || source == source155 || source == sourceNaixx || source == sourceModuR18 || source == sourceTaohua || source == source91MD || source == sourceShayu {
		return 0, nil
	}
	engine.mu.Lock()
	defer engine.mu.Unlock()
	previous := engine.catalogs[source]
	index := make(map[string]int, len(previous))
	for position, drama := range previous {
		index[drama.ID] = position
	}
	fresh := make([]nativeDrama, 0, len(items))
	for _, item := range items {
		item = migrateNativeDrama(item)
		if item.ID == "" || sourceFromDramaID(item.ID) != source {
			continue
		}
		if position, found := index[item.ID]; found {
			merged := mergeNativeDrama(previous[position], item)
			if nativeDramaEqual(previous[position], merged) {
				continue
			}
			previous[position] = merged
			changed++
			continue
		}
		index[item.ID] = len(previous) + len(fresh)
		fresh = append(fresh, item)
		changed++
	}
	if changed == 0 {
		return 0, nil
	}
	engine.catalogs[source] = append(append([]nativeDrama{}, previous...), fresh...)
	if catalogDumpNoDiskWrite() {
		return changed, nil
	}
	return changed, engine.writeCatalogDiskLocked()
}

// nativeDramaEqual 只比"用户能看到 / 筛选会用到"的字段。
//
// 用 == 直接比结构体的话，Tags 是切片没法比；全字段逐个比又太啰嗦。
// 这里只覆盖会随远程刷新变化的那些字段，够用来判断"要不要落盘"。
func nativeDramaEqual(first, second nativeDrama) bool {
	if first.Heat != second.Heat || first.Views != second.Views ||
		first.Score != second.Score || first.Remark != second.Remark ||
		first.OnlineDate != second.OnlineDate || first.ReleaseStatus != second.ReleaseStatus ||
		first.Title != second.Title || first.Cover != second.Cover ||
		first.Episodes != second.Episodes || first.Category != second.Category ||
		first.Description != second.Description || first.SourceID != second.SourceID {
		return false
	}
	if len(first.Tags) != len(second.Tags) {
		return false
	}
	for position := range first.Tags {
		if first.Tags[position] != second.Tags[position] {
			return false
		}
	}
	return true
}

// cacheHongguoSearch 把红果搜索结果并进本地剧库（0.9.0）。
//
// 搜出来的条目大多只有标题/封面/集数，标签与热度要等详情元数据补；
// 但"先入缓存"这步很关键 —— 用户搜到即收藏/播放，下次不联网也能在
// 本地筛选里找到它。
func (engine *nativeEngine) cacheHongguoSearch(result *nativeCatalogResult) {
	if result == nil || len(result.Items) == 0 {
		return
	}
	_, _ = engine.absorbDramas(sourceHongguo, result.Items)
}
