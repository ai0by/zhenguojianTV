package core

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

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

// loadCatalogCache 流式加载剧库：逐桶 decode，分片源基础桶逐条
// 处理——旧版整桶（可达 27 万条）迁移进落盘 legacy 分片，内存只留
// overlay 前 400 条。旧实现 ReadAll+整库 Unmarshal，冷启动即 OOM。
func (engine *nativeEngine) loadCatalogCache() {
	file, err := os.Open(filepath.Join(engine.directory, "catalogs.json"))
	if err != nil {
		return
	}
	defer file.Close()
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
	decoder := json.NewDecoder(io.LimitReader(reader, nativeCatalogMaxBytes+1))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return
	}
	disk := nativeCatalogDisk{
		Catalogs: map[string][]nativeDrama{},
		States:   map[string]nativeCatalogState{},
	}
	migrated := false
	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			return
		}
		key, _ := keyToken.(string)
		switch key {
		case "version":
			if err := decoder.Decode(&disk.Version); err != nil {
				return
			}
		case "catalogs":
			if err := engine.streamCatalogBuckets(decoder, disk.Catalogs, &migrated); err != nil {
				return
			}
		case "states":
			if err := decoder.Decode(&disk.States); err != nil {
				return
			}
		case "categories":
			if err := decoder.Decode(&disk.Categories); err != nil {
				return
			}
		case "hongguoApp":
			if err := decoder.Decode(&disk.HongguoApp); err != nil {
				return
			}
		case "recommendations":
			if err := decoder.Decode(&disk.Recommendations); err != nil {
				return
			}
		default:
			// 旧格式：顶层直接是桶名 -> 条目数组。
			items, err := engine.streamCatalogBucket(decoder, key, &migrated)
			if err != nil {
				return
			}
			disk.Catalogs[key] = items
			if disk.Version == 0 {
				disk.Version = 1
			}
		}
	}
	if disk.Version != 1 && disk.Version != 2 && disk.Version != 3 && disk.Version != 4 {
		return
	}
	engine.catalogs = disk.Catalogs
	for _, items := range engine.catalogs {
		for index := range items {
			items[index] = migrateNativeDrama(items[index])
		}
	}
	if disk.States != nil {
		engine.catalogStates = disk.States
	}
	engine.categoryOptions = disk.Categories
	if disk.Version < 4 && engine.categoryOptions != nil {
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
	if migrated {
		// 把瘦身后的 catalogs.json 写回去，下次冷启动不再扫旧整桶。
		engine.scheduleCatalogDiskWrite()
	}
}

func (engine *nativeEngine) streamCatalogBuckets(decoder *json.Decoder, into map[string][]nativeDrama, migrated *bool) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	if token == nil {
		return nil
	}
	if token != json.Delim('{') {
		return errors.New("剧库格式无效")
	}
	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			return err
		}
		key, _ := keyToken.(string)
		items, err := engine.streamCatalogBucket(decoder, key, migrated)
		if err != nil {
			return err
		}
		into[key] = items
	}
	_, err = decoder.Token()
	return err
}

// streamCatalogBucket 读一个桶。分片源基础桶超过 overlay 上限时逐条
// 迁移进落盘 legacy 分片（已有落盘分片则丢弃多余条目，它们已在
// 分片里），内存只留前 400 条 overlay；其余桶整桶 decode。
func (engine *nativeEngine) streamCatalogBucket(decoder *json.Decoder, key string, migrated *bool) ([]nativeDrama, error) {
	base, _, categorized := strings.Cut(key, "|")
	if categorized || !isShardCacheSource(base) || engine.directory == "" {
		var items []nativeDrama
		if err := decoder.Decode(&items); err != nil {
			return nil, err
		}
		if items == nil {
			items = []nativeDrama{}
		}
		return items, nil
	}
	source := canonicalProviderSource(base)
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	if token == nil {
		return []nativeDrama{}, nil
	}
	if token != json.Delim('[') {
		return nil, errors.New("剧库格式无效")
	}
	buffered := make([]nativeDrama, 0, shardOverlayCap)
	var writer *shardPartWriter
	storeEmpty := !engine.shardStoreHasParts(source)
	count := 0
	for decoder.More() {
		var item nativeDrama
		if err := decoder.Decode(&item); err != nil {
			if writer != nil {
				writer.abort()
			}
			return nil, err
		}
		count++
		if count <= shardOverlayCap {
			buffered = append(buffered, item)
			continue
		}
		if writer == nil && storeEmpty {
			writer, err = engine.newShardPartWriter(source, shardLegacyPart)
			if err != nil {
				return nil, err
			}
			for _, bufferedItem := range buffered {
				if err := writer.write(bufferedItem); err != nil {
					writer.abort()
					return nil, err
				}
			}
		}
		if writer != nil {
			if err := writer.write(item); err != nil {
				writer.abort()
				return nil, err
			}
		}
	}
	if _, err := decoder.Token(); err != nil {
		if writer != nil {
			writer.abort()
		}
		return nil, err
	}
	if writer != nil {
		if writer.count == 0 {
			writer.abort()
		} else if err := writer.finish(); err != nil {
			return nil, err
		} else {
			*migrated = true
		}
		return buffered[:min(400, len(buffered))], nil
	}
	if count > shardOverlayCap {
		*migrated = true
		return buffered[:min(400, len(buffered))], nil
	}
	return buffered, nil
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
	shardTotal := 0
	if base, _, categorized := strings.Cut(source, "|"); !categorized && isShardCacheSource(base) {
		engine.mu.Unlock()
		shardTotal = engine.shardStoreCount(base)
		engine.mu.Lock()
	}
	state, found := engine.catalogStates[source]
	age := time.Since(state.UpdatedAt)
	result := nativeCatalogResult{
		Items: items, Page: max(1, state.Page), HasMore: !found || state.HasMore,
		Fresh:   len(items) > 0 && state.Warning == "" && !state.UpdatedAt.IsZero() && age >= 0 && age < catalogFreshTTL(strings.SplitN(source, "|", 2)[0]),
		Warning: state.Warning,
	}
	if shardTotal > len(items) {
		result.Total = shardTotal
		result.HasMore = true
	}
	if engine.catalogSaveError != nil {
		result.Warning = joinNativeWarnings(result.Warning, engine.catalogSaveError.Error())
		result.saveError = engine.catalogSaveError
		result.Fresh, result.HasMore = false, true
	}
	return result
}

const catalogPageSize = 100

// pageCatalogResult 只截一页回 UI：整桶（桃花 11 万条）过桥会在
// Dart 主线程解码建对象，首页卡死。Total 带整桶条数，HasMore 按页算。
func pageCatalogResult(result nativeCatalogResult, page int) nativeCatalogResult {
	total := len(result.Items)
	if result.Total > total {
		total = result.Total
	}
	result.Total = total
	page = max(1, page)
	start := (page - 1) * catalogPageSize
	if start >= len(result.Items) {
		result.Items = []nativeDrama{}
	} else {
		end := min(start+catalogPageSize, len(result.Items))
		result.Items = result.Items[start:end]
	}
	result.Page = page
	if page*catalogPageSize < total {
		result.HasMore = true
	}
	return result
}

func (engine *nativeEngine) nativeCachedPage(source string, page int) nativeCatalogResult {
	return pageCatalogResult(engine.nativeCached(source), page)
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
	// 轻量行（ac=list）集数未知报 0/1，不能冲掉已知的真实集数。
	if fresh.Episodes <= 1 && previous.Episodes > 1 {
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
			merged := items
			for _, item := range previous {
				if !fresh[item.ID] {
					merged = append(merged, item)
				}
			}
			// 落库用整桶 merged，响应只回本页 items：整桶写回会让
			// Dart 一次解码 11 万条（桃花首页卡死主因）。
			items = merged
			result.Total = len(merged)
			if state.Page > result.Page {
				result.Page = state.Page
			}
			if len(merged) > catalogPageSize {
				result.HasMore = true
			} else if source != sourceHongguo && state.Page > 1 {
				result.HasMore = state.HasMore
			}
		}
	} else {
		items = mergeNativeCatalog(previous, result.Items)
		result.Total = len(items)
	}
	engine.catalogs[source] = items
	if result.Total == 0 {
		result.Total = len(items)
	}
	if result.hongguo != nil {
		engine.hongguoCatalog = cloneHongguoCatalogState(result.hongguo)
	}
	if result.Warning != "" {
		result.HasMore = true
	}
	if result.Page > state.Page {
		state.Page = result.Page
	}
	state.HasMore = result.HasMore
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
	if base, _, categorized := strings.Cut(source, "|"); !categorized && isShardCacheSource(base) {
		// 基础桶只是 overlay，总数以落盘分片为准。
		if stored := engine.shardStoreCount(base); stored > result.Total {
			result.Total = stored
			result.HasMore = true
		}
	}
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

var catalogWriteMu sync.Mutex

// snapshotCatalogDiskLocked 在 engine.mu 内只做 map/切片拷贝（结构体
// 浅拷贝），marshal+gzip+fsync 移到锁外：整库几十 MB 在锁内写盘会
// 堵住封面/详情/目录全部请求。
func (engine *nativeEngine) snapshotCatalogDiskLocked() nativeCatalogDisk {
	engine.pruneLocalCatalogCacheLocked()
	disk := nativeCatalogDisk{
		Version:         4,
		Catalogs:        make(map[string][]nativeDrama, len(engine.catalogs)),
		States:          make(map[string]nativeCatalogState, len(engine.catalogStates)),
		HongguoApp:      cloneHongguoCatalogState(engine.hongguoCatalog),
		Recommendations: make(map[string]nativeRecommendationState, len(engine.recommendations)),
	}
	for key, items := range engine.catalogs {
		disk.Catalogs[key] = append([]nativeDrama{}, items...)
	}
	for key, state := range engine.catalogStates {
		disk.States[key] = state
	}
	if engine.categoryOptions != nil {
		disk.Categories = make(map[string][]nativeCategory, len(engine.categoryOptions))
		for key, items := range engine.categoryOptions {
			disk.Categories[key] = append([]nativeCategory{}, items...)
		}
	}
	for key, state := range engine.recommendations {
		disk.Recommendations[key] = state
	}
	return disk
}

type countingWriter struct {
	writer io.Writer
	count  int64
}

func (counter *countingWriter) Write(body []byte) (int, error) {
	written, err := counter.writer.Write(body)
	counter.count += int64(written)
	return written, err
}

// writeCatalogDiskSnapshot 流式写盘：逐桶 encode 直进 gzip 临时文件，
// 不再整库 Marshal 成字节数组再 gzip 复制一份（旧峰值是库体积 2 倍+）。
func (engine *nativeEngine) writeCatalogDiskSnapshot(disk nativeCatalogDisk) error {
	catalogWriteMu.Lock()
	defer catalogWriteMu.Unlock()
	engine.catalogDiskWrites.Add(1)
	err := engine.streamCatalogDisk(disk)
	return nativeSaveError("剧库", err)
}

func (engine *nativeEngine) streamCatalogDisk(disk nativeCatalogDisk) error {
	if err := os.MkdirAll(engine.directory, 0700); err != nil {
		return err
	}
	if free := nativeFreeSpace(engine.directory); free >= 0 && free < nativeWriteHeadroom {
		return &nativeSpaceError{need: nativeWriteHeadroom, free: free}
	}
	temporary, err := os.CreateTemp(engine.directory, ".cache-write-*")
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	buffered := bufio.NewWriterSize(temporary, 64<<10)
	gzipWriter, err := gzip.NewWriterLevel(buffered, gzip.BestSpeed)
	if err != nil {
		temporary.Close()
		return err
	}
	counter := &countingWriter{writer: gzipWriter}
	encoder := json.NewEncoder(counter)
	write := func(text string) error {
		_, err := io.WriteString(counter, text)
		return err
	}
	encode := func(value any) error { return encoder.Encode(value) }
	// Encoder.Encode 带换行，JSON 结构里合法。
	fail := func(err error) error {
		gzipWriter.Close()
		temporary.Close()
		if counter.count > nativeCatalogMaxBytes {
			return &nativeCatalogLimitError{size: counter.count}
		}
		return err
	}
	if err := write(`{"version":4,"catalogs":{`); err != nil {
		return fail(err)
	}
	first := true
	for key, items := range disk.Catalogs {
		if !first {
			if err := write(","); err != nil {
				return fail(err)
			}
		}
		first = false
		if err := encode(key); err != nil {
			return fail(err)
		}
		if err := write(":"); err != nil {
			return fail(err)
		}
		if items == nil {
			items = []nativeDrama{}
		}
		if err := encode(items); err != nil {
			return fail(err)
		}
		if counter.count > nativeCatalogMaxBytes {
			return fail(&nativeCatalogLimitError{size: counter.count})
		}
	}
	if err := write(`},"states":`); err != nil {
		return fail(err)
	}
	if err := encode(disk.States); err != nil {
		return fail(err)
	}
	if disk.Categories != nil {
		if err := write(`,"categories":`); err != nil {
			return fail(err)
		}
		if err := encode(disk.Categories); err != nil {
			return fail(err)
		}
	}
	if disk.HongguoApp != nil {
		if err := write(`,"hongguoApp":`); err != nil {
			return fail(err)
		}
		if err := encode(disk.HongguoApp); err != nil {
			return fail(err)
		}
	}
	if len(disk.Recommendations) > 0 {
		if err := write(`,"recommendations":`); err != nil {
			return fail(err)
		}
		if err := encode(disk.Recommendations); err != nil {
			return fail(err)
		}
	}
	if err := write("}"); err != nil {
		return fail(err)
	}
	if counter.count > nativeCatalogMaxBytes {
		return fail(&nativeCatalogLimitError{size: counter.count})
	}
	if err := gzipWriter.Close(); err != nil {
		temporary.Close()
		return err
	}
	if err := buffered.Flush(); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporary.Name(), filepath.Join(engine.directory, "catalogs.json"))
}

// writeCatalogDiskLocked 入口/出口都持有 engine.mu，中间放锁写盘。
func (engine *nativeEngine) writeCatalogDiskLocked() error {
	disk := engine.snapshotCatalogDiskLocked()
	engine.mu.Unlock()
	err := engine.writeCatalogDiskSnapshot(disk)
	engine.mu.Lock()
	engine.catalogSaveError = err
	if err == nil {
		engine.finishCatalogSaveLocked()
	} else {
		engine.markCatalogSavePendingLocked()
	}
	return err
}

var catalogWriteTimerMu sync.Mutex
var catalogWriteTimer *time.Timer

// scheduleCatalogDiskWrite 防抖落盘：封面地址/absorb 这类高频小更新
// 合并成一次整库写，2 秒内多次调用只写一遍。
func (engine *nativeEngine) scheduleCatalogDiskWrite() {
	if catalogDumpNoDiskWrite() {
		return
	}
	catalogWriteTimerMu.Lock()
	defer catalogWriteTimerMu.Unlock()
	if catalogWriteTimer != nil {
		catalogWriteTimer.Stop()
	}
	catalogWriteTimer = time.AfterFunc(2*time.Second, func() {
		engine.mu.Lock()
		defer engine.mu.Unlock()
		engine.writeCatalogDiskLocked()
	})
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
	source, _, _ := splitProviderDramaID(drama.ID)
	engine.mu.Lock()
	changed := false
	for _, ref := range engine.catalogRefsLocked(drama.ID) {
		items := engine.catalogs[ref.key]
		if ref.index < len(items) && items[ref.index].ID == drama.ID {
			items[ref.index] = mergeNativeDrama(items[ref.index], drama)
			changed = true
		}
	}
	if isShardCacheSource(source) {
		// 分片源详情元数据进 overlay 顶部，防抖落盘：开详情/播放中
		// 不再同步整库写盘叠加内存峰值。
		if !changed {
			if engine.catalogs == nil {
				engine.catalogs = map[string][]nativeDrama{}
			}
			overlay := append([]nativeDrama{drama}, engine.catalogs[source]...)
			if len(overlay) > shardOverlayCap {
				overlay = overlay[:shardOverlayCap]
			}
			engine.catalogs[source] = overlay
			changed = true
		}
		engine.mu.Unlock()
		if changed && !catalogDumpNoDiskWrite() {
			engine.scheduleCatalogDiskWrite()
		}
		return nil
	}
	defer engine.mu.Unlock()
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

type catalogRef struct {
	key   string
	index int
}

type catalogIndexEntry struct {
	fingerprint string
	refs        map[string][]catalogRef
}

// catalogRefsLocked 按 id 查条目位置（封面/详情更新用），避免每张
// 封面持锁扫满 11 万桶。索引按源缓存，桶长/首元素变化即重建；
// 原地字段合并不改变位置，索引继续有效。
func (engine *nativeEngine) catalogRefsLocked(id string) []catalogRef {
	source, _, valid := splitProviderDramaID(id)
	if !valid {
		source = strings.SplitN(id, ":", 2)[0]
	}
	var fingerprint strings.Builder
	for key, items := range engine.catalogs {
		base, _, _ := strings.Cut(key, "|")
		if canonicalProviderSource(base) != source {
			continue
		}
		fingerprint.WriteString(key)
		fingerprint.WriteByte(':')
		fingerprint.WriteString(strconv.Itoa(len(items)))
		fingerprint.WriteByte(';')
	}
	fp := fingerprint.String()
	if engine.catalogIndex == nil {
		engine.catalogIndex = map[string]catalogIndexEntry{}
	}
	entry, found := engine.catalogIndex[source]
	if !found || entry.fingerprint != fp {
		entry = catalogIndexEntry{fingerprint: fp, refs: map[string][]catalogRef{}}
		for key, items := range engine.catalogs {
			base, _, _ := strings.Cut(key, "|")
			if canonicalProviderSource(base) != source {
				continue
			}
			for index, item := range items {
				entry.refs[item.ID] = append(entry.refs[item.ID], catalogRef{key, index})
			}
		}
		engine.catalogIndex[source] = entry
	}
	return entry.refs[id]
}
