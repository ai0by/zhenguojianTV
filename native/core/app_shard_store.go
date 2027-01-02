package core

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// 分片源落盘存储（P1 根治，2026-12-30）：森林/桃花/鲨鱼/155/奶香香
// 五源全量约 111 万条带简介+分集地址，整库常驻内存 600MB-1GB，
// 同步/详情/播放叠加拷贝直接 OOM 闪退。现在：
//   - 每片全量条目原样落盘 shard-store/<source>/<part>.full.json.gz
//   - 每片一份轻量索引 <part>.idx.json.gz（剥简介与分集地址）
//   - 内存只驻留当前查看的那一个源的轻量索引，切源即淘汰
//   - 详情按 id 定位分片后流式扫描单片，只取一条补简介/分集
//   - engine.catalogs 里分片源基础桶只是在线 overlay（封顶 2000）

const shardOverlayCap = 2000
const shardLegacyPart = "legacy"

type shardLight struct {
	ID            string `json:"i"`
	Title         string `json:"t"`
	Cover         string `json:"c,omitempty"`
	Category      string `json:"g,omitempty"`
	OnlineDate    string `json:"d,omitempty"`
	Heat          string `json:"h,omitempty"`
	Views         string `json:"v,omitempty"`
	Score         string `json:"s,omitempty"`
	Remark        string `json:"r,omitempty"`
	ReleaseStatus string `json:"e,omitempty"`
	Tags          string `json:"a,omitempty"`
	Part          string `json:"-"`
	// Ordinal 是本条在该分片全量文件里的 1-based 位置（0=旧索引没有），
	// 详情按 id 读整片时可提前停；不改 gzip 结构，旧数据安全回落全扫。
	Ordinal  int32 `json:"o,omitempty"`
	Episodes int32 `json:"n,omitempty"`
	VIP      int8  `json:"p,omitempty"` // 0 未知 1 是 -1 否
	// Deleted 是增量片墓碑：该 id 已下架，合并时排除基础片同 id 条目。
	Deleted bool `json:"x,omitempty"`
}

func shardLightFromDrama(item nativeDrama, part string) shardLight {
	light := shardLight{
		ID: item.ID, Title: item.Title, Cover: item.Cover,
		Category: item.Category, OnlineDate: item.OnlineDate,
		Heat: item.Heat, Views: item.Views, Score: item.Score,
		Remark: item.Remark, ReleaseStatus: item.ReleaseStatus,
		Tags: strings.Join(item.Tags, "\x1f"), Part: part,
		Episodes: int32(item.Episodes),
	}
	if item.VIP != nil {
		if *item.VIP {
			light.VIP = 1
		} else {
			light.VIP = -1
		}
	}
	return light
}

func (light shardLight) drama(source string) nativeDrama {
	_, sourceID, _ := strings.Cut(light.ID, ":")
	drama := nativeDrama{
		MetadataSchema: 1, ID: light.ID, Source: source, SourceID: sourceID,
		Title: light.Title, Cover: repairLegacyCoverURL(nativeDrama{
			ID: light.ID, Source: source, Cover: light.Cover,
		}),
		Episodes: int(light.Episodes), Category: light.Category,
		Heat: light.Heat, Views: light.Views, Score: light.Score,
		Remark: light.Remark, OnlineDate: light.OnlineDate,
		ReleaseStatus: light.ReleaseStatus,
	}
	if light.Tags != "" {
		drama.Tags = strings.Split(light.Tags, "\x1f")
	}
	if light.VIP != 0 {
		vip := light.VIP > 0
		drama.VIP = &vip
	}
	return drama
}

// shardIndexCache 是一个站源的轻量索引与内存二级下标（2026-12-30）。
// entries 与下标构建完成后只读；换片/清片时整对象替换，读侧持有旧指针
// 也能安全读完旧数据。byCategory 把分类名与 tags（MacCMS 的 vod_class，
// 同一部片可属多个分类）都纳入，分类筛选不必再全表扫描。
type shardIndexCache struct {
	source         string
	entries        []shardLight
	byID           map[string]int32
	byCategory     map[string][]int32
	categoryCounts map[string]int
	orderMu        sync.Mutex
	orders         map[string][]int32
	// pinyinBlob/pinyinOffsets 首字母拼音键打包存储，仅 TV 拼音搜索时
	// 构建驻留（ensurePinyinKeys），手机模式恒为 nil 不占内存。
	pinyinMu      sync.Mutex
	pinyinBlob    []byte
	pinyinOffsets []int32
}

// shardCategoryNames 取一条索引条目的分类归属名：主分类 + 标签（去空、
// 去重、去首尾空白）。MacCMS 条目的 tags 来自 vod_class，本身就是分类名；
// 发布脚本把同片不同 id 合并后也会把被合并分类名并入 tags，靠它保留多分类。
func shardCategoryNames(entry shardLight) []string {
	names := make([]string, 0, 4)
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		for _, existing := range names {
			if existing == name {
				return
			}
		}
		names = append(names, name)
	}
	add(entry.Category)
	if entry.Tags != "" {
		for _, tag := range strings.Split(entry.Tags, "\x1f") {
			add(tag)
		}
	}
	return names
}

func shardLightInCategory(light *shardLight, category string) bool {
	if category == "" {
		return true
	}
	if strings.TrimSpace(light.Category) == category {
		return true
	}
	if light.Tags == "" {
		return false
	}
	for _, tag := range strings.Split(light.Tags, "\x1f") {
		if strings.TrimSpace(tag) == category {
			return true
		}
	}
	return false
}

func newShardIndexCache(source string, entries []shardLight) *shardIndexCache {
	cache := &shardIndexCache{
		source:         source,
		entries:        entries,
		byID:           make(map[string]int32, len(entries)),
		byCategory:     make(map[string][]int32, 32),
		categoryCounts: make(map[string]int, 32),
	}
	for index := range entries {
		entry := &entries[index]
		if entry.ID != "" {
			if _, exists := cache.byID[entry.ID]; !exists {
				cache.byID[entry.ID] = int32(index)
			}
		}
		for _, name := range shardCategoryNames(*entry) {
			cache.byCategory[name] = append(cache.byCategory[name], int32(index))
			cache.categoryCounts[name]++
		}
	}
	return cache
}

// shardSortKey 把排序名归一成四种比较键；"date" 与空/默认同序（与旧
// localShardCatalog 的 switch 完全一致，保证新旧实现逐条同序）。
func shardSortKey(sortName string) string {
	switch sortName {
	case "views", "heat":
		return "views"
	case "score":
		return "score"
	case "name":
		return "name"
	default:
		return "date"
	}
}

func shardSortLess(left, right shardLight, key string) bool {
	switch key {
	case "views":
		return left.Views > right.Views
	case "score":
		return left.Score > right.Score
	case "name":
		return left.Title < right.Title
	default:
		return left.OnlineDate > right.OnlineDate
	}
}

// sortedOrder 全量条目的排序下标（稳定，同键按原下标升序），懒构建缓存。
func (cache *shardIndexCache) sortedOrder(key string) []int32 {
	return cache.cachedOrder("all|"+key, key, func() []int32 {
		order := make([]int32, len(cache.entries))
		for index := range order {
			order[index] = int32(index)
		}
		return order
	})
}

// categoryOrder 某个分类（含 tags 归属）的排序下标，懒构建缓存。
func (cache *shardIndexCache) categoryOrder(key, category string) []int32 {
	indices := cache.byCategory[category]
	if len(indices) == 0 {
		return nil
	}
	return cache.cachedOrder("c:"+category+"|"+key, key, func() []int32 {
		return append([]int32(nil), indices...)
	})
}

func (cache *shardIndexCache) cachedOrder(orderKey, key string, build func() []int32) []int32 {
	cache.orderMu.Lock()
	defer cache.orderMu.Unlock()
	if cache.orders == nil {
		cache.orders = make(map[string][]int32, 4)
	}
	if order, found := cache.orders[orderKey]; found {
		return order
	}
	order := build()
	entries := cache.entries
	sort.SliceStable(order, func(i, j int) bool {
		return shardSortLess(entries[order[i]], entries[order[j]], key)
	})
	// 排序缓存有上限：分类组合很多时整体丢弃重建，避免长驻膨胀。
	if len(cache.orders) >= 12 {
		cache.orders = make(map[string][]int32, 4)
	}
	cache.orders[orderKey] = order
	return order
}

type shardStoreMeta struct {
	Parts map[string]int `json:"parts"`
	// Total 是增量叠加去重后的总条数（同步完整时由 index count 写入）；
	// Parts 求和会把 delta 覆盖的基础条目重复计，只作兜底。
	Total int `json:"total,omitempty"`
}

func sanitizeShardPart(part string) string {
	part = strings.TrimSpace(part)
	var builder strings.Builder
	for _, char := range part {
		if char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' ||
			char >= '0' && char <= '9' || char == '-' || char == '_' {
			builder.WriteRune(char)
		}
	}
	if builder.Len() == 0 {
		return "full"
	}
	return builder.String()
}

func (engine *nativeEngine) shardStoreDir(source string) string {
	return filepath.Join(engine.directory, "shard-store", canonicalProviderSource(source))
}

func (engine *nativeEngine) shardPartPaths(source, part string) (full, idx string) {
	dir := engine.shardStoreDir(source)
	part = sanitizeShardPart(part)
	return filepath.Join(dir, part+".full.json.gz"),
		filepath.Join(dir, part+".idx.json.gz")
}

func (engine *nativeEngine) loadShardMetaLocked(source string) shardStoreMeta {
	meta := shardStoreMeta{Parts: map[string]int{}}
	body, err := os.ReadFile(filepath.Join(engine.shardStoreDir(source), "meta.json"))
	if err == nil {
		_ = json.Unmarshal(body, &meta)
		if meta.Parts == nil {
			meta.Parts = map[string]int{}
		}
	}
	return meta
}

func (engine *nativeEngine) saveShardMetaLocked(source string, meta shardStoreMeta) {
	body, err := json.Marshal(meta)
	if err != nil {
		return
	}
	_ = writeNativeCacheFile(filepath.Join(engine.shardStoreDir(source), "meta.json"), body)
}

// shardStoreCount 已落盘分片总条数（meta 求和，不加载索引）。
func (engine *nativeEngine) shardStoreCount(source string) int {
	if engine.directory == "" {
		return 0
	}
	engine.shardMu.Lock()
	defer engine.shardMu.Unlock()
	meta := engine.loadShardMetaLocked(source)
	if meta.Total > 0 {
		return meta.Total
	}
	total := 0
	for _, count := range meta.Parts {
		total += count
	}
	return total
}

// setShardStoreTotal 记录增量叠加去重后的总条数（整源同步完整时调用）。
func (engine *nativeEngine) setShardStoreTotal(source string, total int) {
	if engine.directory == "" || total <= 0 {
		return
	}
	engine.shardMu.Lock()
	defer engine.shardMu.Unlock()
	meta := engine.loadShardMetaLocked(source)
	meta.Total = total
	engine.saveShardMetaLocked(source, meta)
}

func (engine *nativeEngine) shardStoreHasParts(source string) bool {
	return engine.shardStoreCount(source) > 0
}

// shardPartWriter 流式写一片：全量与轻量索引各一份 gzip JSON 数组，
// 逐条编码，不在内存里攒整片 nativeDrama。
type shardPartWriter struct {
	engine     *nativeEngine
	source     string
	part       string
	fullFile   *os.File
	idxFile    *os.File
	fullGzip   *gzip.Writer
	idxGzip    *gzip.Writer
	fullBuf    *bufio.Writer
	idxBuf     *bufio.Writer
	count      int
	tombstones int
	mismatched int
	invalid    int
	lights     []shardLight
}

func (engine *nativeEngine) newShardPartWriter(source, part string) (*shardPartWriter, error) {
	part = sanitizeShardPart(part)
	dir := engine.shardStoreDir(source)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	fullFile, err := os.CreateTemp(dir, ".part-full-*")
	if err != nil {
		return nil, err
	}
	idxFile, err := os.CreateTemp(dir, ".part-idx-*")
	if err != nil {
		fullFile.Close()
		os.Remove(fullFile.Name())
		return nil, err
	}
	writer := &shardPartWriter{
		engine: engine, source: canonicalProviderSource(source), part: part,
		fullFile: fullFile, idxFile: idxFile,
	}
	writer.fullBuf = bufio.NewWriterSize(fullFile, 64<<10)
	writer.idxBuf = bufio.NewWriterSize(idxFile, 64<<10)
	writer.fullGzip, _ = gzip.NewWriterLevel(writer.fullBuf, gzip.BestSpeed)
	writer.idxGzip, _ = gzip.NewWriterLevel(writer.idxBuf, gzip.BestSpeed)
	_, _ = writer.fullGzip.Write([]byte("["))
	_, _ = writer.idxGzip.Write([]byte("["))
	return writer, nil
}

// write 校验归一一条并流式落盘；无效/串源条目计数跳过，与旧灌库一致。
func (writer *shardPartWriter) write(item nativeDrama) error {
	item = migrateNativeDrama(item)
	idSource, sourceID, found := strings.Cut(strings.TrimSpace(item.ID), ":")
	sourceID = strings.TrimSpace(sourceID)
	if !found || sourceID == "" {
		writer.invalid++
		return nil
	}
	if canonicalProviderSource(idSource) != writer.source {
		writer.mismatched++
		return nil
	}
	if item.Source != "" && canonicalProviderSource(item.Source) != writer.source {
		writer.mismatched++
		return nil
	}
	item.ID = providerDramaID(writer.source, sourceID)
	item.Source = writer.source
	item.SourceID = sourceID
	if writer.count > 0 {
		_, _ = writer.fullGzip.Write([]byte(","))
	}
	if writer.count+writer.tombstones > 0 {
		_, _ = writer.idxGzip.Write([]byte(","))
	}
	body, err := json.Marshal(item)
	if err != nil {
		return err
	}
	if _, err := writer.fullGzip.Write(body); err != nil {
		return err
	}
	light := shardLightFromDrama(item, writer.part)
	light.Ordinal = int32(writer.count + 1)
	body, err = json.Marshal(light)
	if err != nil {
		return err
	}
	if _, err := writer.idxGzip.Write(body); err != nil {
		return err
	}
	writer.lights = append(writer.lights, light)
	writer.count++
	return nil
}

// writeTombstone 落一条删除墓碑：只进轻量索引（合并时排除基础同 id），
// 全量文件不写占位，详情定位不到即走在线兜底。
func (writer *shardPartWriter) writeTombstone(id string) error {
	idSource, sourceID, found := strings.Cut(strings.TrimSpace(id), ":")
	sourceID = strings.TrimSpace(sourceID)
	if !found || sourceID == "" || canonicalProviderSource(idSource) != writer.source {
		writer.invalid++
		return nil
	}
	light := shardLight{
		ID: providerDramaID(writer.source, sourceID), Part: writer.part, Deleted: true,
	}
	if writer.count+writer.tombstones > 0 {
		_, _ = writer.idxGzip.Write([]byte(","))
	}
	body, err := json.Marshal(light)
	if err != nil {
		return err
	}
	if _, err := writer.idxGzip.Write(body); err != nil {
		return err
	}
	writer.lights = append(writer.lights, light)
	writer.tombstones++
	return nil
}

func (writer *shardPartWriter) abort() {
	writer.fullFile.Close()
	writer.idxFile.Close()
	os.Remove(writer.fullFile.Name())
	os.Remove(writer.idxFile.Name())
}

// finish 关流、rename 就位、更新 meta 与驻留索引（同源时原地换片）。
func (writer *shardPartWriter) finish() error {
	_, _ = writer.fullGzip.Write([]byte("]"))
	_, _ = writer.idxGzip.Write([]byte("]"))
	if err := writer.fullGzip.Close(); err != nil {
		writer.abort()
		return err
	}
	if err := writer.idxGzip.Close(); err != nil {
		writer.abort()
		return err
	}
	if err := writer.fullBuf.Flush(); err != nil {
		writer.abort()
		return err
	}
	if err := writer.idxBuf.Flush(); err != nil {
		writer.abort()
		return err
	}
	if err := writer.fullFile.Sync(); err != nil {
		writer.abort()
		return err
	}
	if err := writer.idxFile.Sync(); err != nil {
		writer.abort()
		return err
	}
	writer.fullFile.Close()
	writer.idxFile.Close()
	fullPath, idxPath := writer.engine.shardPartPaths(writer.source, writer.part)
	engine := writer.engine
	engine.shardMu.Lock()
	defer engine.shardMu.Unlock()
	if err := os.Rename(writer.fullFile.Name(), fullPath); err != nil {
		os.Remove(writer.fullFile.Name())
		os.Remove(writer.idxFile.Name())
		return err
	}
	if err := os.Rename(writer.idxFile.Name(), idxPath); err != nil {
		os.Remove(writer.idxFile.Name())
		return err
	}
	meta := engine.loadShardMetaLocked(writer.source)
	meta.Parts[writer.part] = writer.count
	engine.saveShardMetaLocked(writer.source, meta)
	if engine.shardCache != nil && engine.shardCache.source == writer.source {
		// 增量叠加后合并顺序（delta 新到旧优先、墓碑排除）只能按落盘
		// 文件序重建，失效驻留索引、下次读时整表重载；旧对象只读，
		// 读侧持有也能安全读完。
		engine.shardCache = nil
	}
	return nil
}

// applyShardPartItems 把已解码的一片条目流式落盘（payload 形态入口）。
func (engine *nativeEngine) applyShardPartItems(source, part string, items []nativeDrama) (count, mismatched, invalid int, err error) {
	writer, err := engine.newShardPartWriter(source, part)
	if err != nil {
		return 0, 0, 0, err
	}
	for _, item := range items {
		if err := writer.write(item); err != nil {
			writer.abort()
			return 0, 0, 0, err
		}
	}
	if writer.count == 0 {
		writer.abort()
		return 0, writer.mismatched, writer.invalid, errors.New("剧集快照没有有效剧集")
	}
	if err := writer.finish(); err != nil {
		return 0, writer.mismatched, writer.invalid, err
	}
	return writer.count, writer.mismatched, writer.invalid, nil
}

// applyShardPartStream 从解密后的 payload 字节流式解码 items 落盘：
// plain 可能是 gzip（分片）或明文 JSON（旧单文件），逐条 decode，
// 不把整片条目 unmarshal 成切片。
func (engine *nativeEngine) applyShardPartStream(source, part string, plain []byte) (count, mismatched, invalid int, err error) {
	var reader io.Reader = bytes.NewReader(plain)
	if len(plain) >= 2 && plain[0] == 0x1f && plain[1] == 0x8b {
		gzipReader, gzipErr := gzip.NewReader(reader)
		if gzipErr != nil {
			return 0, 0, 0, errors.New("剧集快照解压失败")
		}
		defer gzipReader.Close()
		reader = gzipReader
	}
	decoder := json.NewDecoder(io.LimitReader(reader, 256<<20))
	writer, err := engine.newShardPartWriter(source, part)
	if err != nil {
		return 0, 0, 0, err
	}
	fail := func(err error) (int, int, int, error) {
		writer.abort()
		return 0, writer.mismatched, writer.invalid, err
	}
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return fail(errors.New("剧集快照内容无法解析"))
	}
	foundItems := false
	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			return fail(errors.New("剧集快照内容无法解析"))
		}
		key, _ := keyToken.(string)
		if key == "deleted" {
			var deleted []string
			if err := decoder.Decode(&deleted); err != nil {
				return fail(errors.New("剧集快照内容无法解析"))
			}
			for _, id := range deleted {
				if err := writer.writeTombstone(id); err != nil {
					return fail(err)
				}
			}
			continue
		}
		if key != "items" {
			var skip json.RawMessage
			if err := decoder.Decode(&skip); err != nil {
				return fail(errors.New("剧集快照内容无法解析"))
			}
			continue
		}
		foundItems = true
		token, err := decoder.Token()
		if err != nil || token != json.Delim('[') {
			return fail(errors.New("剧集快照内容无法解析"))
		}
		for decoder.More() {
			var item nativeDrama
			if err := decoder.Decode(&item); err != nil {
				return fail(errors.New("剧集快照内容无法解析"))
			}
			if err := writer.write(item); err != nil {
				return fail(err)
			}
		}
		if token, err := decoder.Token(); err != nil || token != json.Delim(']') {
			return fail(errors.New("剧集快照内容无法解析"))
		}
	}
	if !foundItems || writer.count+writer.tombstones == 0 {
		return fail(errors.New("剧集快照没有有效剧集"))
	}
	if err := writer.finish(); err != nil {
		return 0, writer.mismatched, writer.invalid, err
	}
	return writer.count, writer.mismatched, writer.invalid, nil
}

// loadShardIndex 载入某源轻量索引并驻留（只留一个源，切源淘汰旧的）。
// 返回的 entries 切片在下一次同源换片/切源前有效，调用方只读。
func (engine *nativeEngine) loadShardIndex(source string) []shardLight {
	if cache := engine.shardIndexFor(source); cache != nil {
		return cache.entries
	}
	return nil
}

// shardIndexFor 返回某源驻留的索引对象（含二级下标），必要时从磁盘载入。
// 只驻留一个源：切源即整对象替换，旧对象被读侧持有也安全。
func (engine *nativeEngine) shardIndexFor(source string) *shardIndexCache {
	source = canonicalProviderSource(source)
	if engine.directory == "" || !isShardCacheSource(source) {
		return nil
	}
	engine.shardMu.Lock()
	defer engine.shardMu.Unlock()
	if engine.shardCache != nil && engine.shardCache.source == source {
		return engine.shardCache
	}
	files := engine.shardIndexFiles(source)
	if len(files) == 0 {
		engine.shardCache = nil
		return nil
	}
	meta := engine.loadShardMetaLocked(source)
	total := 0
	for _, count := range meta.Parts {
		total += count
	}
	entries := make([]shardLight, 0, total)
	seen := make(map[string]bool, total)
	categories := map[string]string{}
	for _, file := range files {
		part := shardPartFromIdxFile(file)
		streamShardLightFile(file, func(light shardLight) {
			if light.ID == "" || seen[light.ID] {
				return
			}
			seen[light.ID] = true
			if light.Deleted {
				return
			}
			light.Part = part
			if shared, found := categories[light.Category]; found {
				light.Category = shared
			} else {
				categories[light.Category] = light.Category
			}
			entries = append(entries, light)
		})
	}
	if len(entries) == 0 {
		engine.shardCache = nil
		return nil
	}
	cache := newShardIndexCache(source, entries)
	engine.shardCache = cache
	return cache
}

// residentShardIndex 只读返回当前驻留且同源的索引对象，不触发载入、不
// 淘汰别的源（流式搜索用）。
func (engine *nativeEngine) residentShardIndex(source string) *shardIndexCache {
	source = canonicalProviderSource(source)
	engine.shardMu.Lock()
	defer engine.shardMu.Unlock()
	if engine.shardCache != nil && engine.shardCache.source == source {
		return engine.shardCache
	}
	return nil
}

const shardDeltaPartPrefix = "delta-"

func isShardDeltaPart(part string) bool {
	return strings.HasPrefix(part, shardDeltaPartPrefix)
}

// shardDeltaSeq 取增量片序号（delta-d<base>-<seq> 的尾段），解析不到为 0。
func shardDeltaSeq(part string) int {
	tail := part
	if index := strings.LastIndex(part, "-"); index >= 0 {
		tail = part[index+1:]
	}
	seq := 0
	for _, char := range tail {
		if char < '0' || char > '9' {
			return 0
		}
		seq = seq*10 + int(char-'0')
	}
	return seq
}

// shardIndexFiles 列出某源全部分片索引文件，顺序即增量叠加合并序：
// delta 新到旧在前（同 id 覆盖基础、墓碑排除），基础片按文件名升序，
// legacy 迁移片最后。
func (engine *nativeEngine) shardIndexFiles(source string) []string {
	dir := engine.shardStoreDir(source)
	files, err := filepath.Glob(filepath.Join(dir, "*.idx.json.gz"))
	if err != nil || len(files) == 0 {
		return nil
	}
	rank := func(file string) int {
		part := shardPartFromIdxFile(file)
		switch {
		case isShardDeltaPart(part):
			return 0
		case part == shardLegacyPart:
			return 2
		default:
			return 1
		}
	}
	sort.Slice(files, func(i, j int) bool {
		rankI, rankJ := rank(files[i]), rank(files[j])
		if rankI != rankJ {
			return rankI < rankJ
		}
		if rankI == 0 {
			seqI := shardDeltaSeq(shardPartFromIdxFile(files[i]))
			seqJ := shardDeltaSeq(shardPartFromIdxFile(files[j]))
			if seqI != seqJ {
				return seqI > seqJ
			}
		}
		return files[i] < files[j]
	})
	return files
}

func shardPartFromIdxFile(file string) string {
	base := filepath.Base(file)
	if index := strings.Index(base, ".idx."); index > 0 {
		return base[:index]
	}
	return strings.TrimSuffix(base, ".idx.json.gz")
}

// streamShardIndex 流式扫描某源索引文件而不驻留、不碰 shardCache（搜索用，
// 多源并发/轮流搜索时不互相顶掉浏览缓存，也不拉高常驻内存）。文件顺序与
// loadShardIndex 完全一致；只有存在 legacy 迁移片时才建去重表（正常分片
// 在发布侧已按 id 去重）。
func (engine *nativeEngine) streamShardIndex(source string, visit func(shardLight)) {
	files := engine.shardIndexFiles(source)
	if len(files) == 0 {
		return
	}
	// seen 只记 delta 与 legacy 的 id（量小）：delta 覆盖/墓碑靠它挡住
	// 基础片同 id；基础片内部发布侧已去重，不必全表建表拉高常驻。
	seen := make(map[string]bool, 1024)
	for _, file := range files {
		part := shardPartFromIdxFile(file)
		overlay := isShardDeltaPart(part) || part == shardLegacyPart
		streamShardLightFile(file, func(light shardLight) {
			if light.ID == "" || seen[light.ID] {
				return
			}
			if overlay {
				seen[light.ID] = true
			}
			if light.Deleted {
				return
			}
			light.Part = part
			visit(light)
		})
	}
}

func streamShardLightFile(path string, visit func(shardLight)) {
	file, err := os.Open(path)
	if err != nil {
		return
	}
	defer file.Close()
	gzipReader, err := gzip.NewReader(file)
	if err != nil {
		return
	}
	defer gzipReader.Close()
	decoder := json.NewDecoder(gzipReader)
	if token, err := decoder.Token(); err != nil || token != json.Delim('[') {
		return
	}
	for decoder.More() {
		var light shardLight
		if err := decoder.Decode(&light); err != nil {
			return
		}
		visit(light)
	}
}

// shardLookupDrama 按 id 从分片全量文件流式取一条（简介/分集齐全）。
// 索引带 Ordinal 时解到目标位置即停，旧索引（Ordinal=0）安全回落全扫。
func (engine *nativeEngine) shardLookupDrama(id string) (nativeDrama, bool) {
	source, _, valid := splitProviderDramaID(id)
	if !valid || !isShardCacheSource(source) {
		return nativeDrama{}, false
	}
	cache := engine.shardIndexFor(source)
	if cache == nil || len(cache.entries) == 0 {
		return nativeDrama{}, false
	}
	index, found := cache.byID[id]
	if !found {
		return nativeDrama{}, false
	}
	entry := cache.entries[index]
	part := entry.Part
	if part == "" {
		return nativeDrama{}, false
	}
	fullPath, _ := engine.shardPartPaths(source, part)
	file, err := os.Open(fullPath)
	if err != nil {
		return nativeDrama{}, false
	}
	defer file.Close()
	gzipReader, err := gzip.NewReader(file)
	if err != nil {
		return nativeDrama{}, false
	}
	defer gzipReader.Close()
	decoder := json.NewDecoder(gzipReader)
	if token, err := decoder.Token(); err != nil || token != json.Delim('[') {
		return nativeDrama{}, false
	}
	position := int32(0)
	for decoder.More() {
		var item nativeDrama
		if err := decoder.Decode(&item); err != nil {
			return nativeDrama{}, false
		}
		position++
		if item.ID == id {
			return migrateNativeDrama(item), true
		}
		if entry.Ordinal > 0 && position >= entry.Ordinal {
			// 已越过索引标注的位置还没见到目标：索引与全量文件不一致，
			// 继续扫下去也不会命中，直接失败让调用方走在线兜底。
			return nativeDrama{}, false
		}
	}
	return nativeDrama{}, false
}

// clearShardStore 清某源全部分片落盘与驻留索引（清站源数据用）。
func (engine *nativeEngine) clearShardStore(source string) {
	source = canonicalProviderSource(source)
	engine.shardMu.Lock()
	if engine.shardCache != nil && engine.shardCache.source == source {
		engine.shardCache = nil
	}
	engine.shardMu.Unlock()
	if engine.directory != "" {
		_ = os.RemoveAll(engine.shardStoreDir(source))
	}
}

// dropShardPartsNotIn 同步后清理 index 中已不存在的本地 part/delta 文件
// 与 meta 残留（keep 为 index 全部 part id + delta-<id>）。
func (engine *nativeEngine) dropShardPartsNotIn(source string, keep map[string]bool) {
	source = canonicalProviderSource(source)
	engine.shardMu.Lock()
	defer engine.shardMu.Unlock()
	meta := engine.loadShardMetaLocked(source)
	changed := false
	for _, file := range engine.shardIndexFiles(source) {
		part := shardPartFromIdxFile(file)
		if keep[part] {
			continue
		}
		fullPath, idxPath := engine.shardPartPaths(source, part)
		_ = os.Remove(fullPath)
		_ = os.Remove(idxPath)
		delete(meta.Parts, part)
		changed = true
	}
	for part := range meta.Parts {
		if !keep[part] {
			delete(meta.Parts, part)
			changed = true
		}
	}
	if changed {
		engine.saveShardMetaLocked(source, meta)
		if engine.shardCache != nil && engine.shardCache.source == source {
			engine.shardCache = nil
		}
	}
}

// clearShardDeltas 基础换版（compaction）时清掉本地全部增量片。
func (engine *nativeEngine) clearShardDeltas(source string) {
	source = canonicalProviderSource(source)
	keep := map[string]bool{}
	for _, file := range engine.shardIndexFiles(source) {
		part := shardPartFromIdxFile(file)
		if !isShardDeltaPart(part) {
			keep[part] = true
		}
	}
	engine.dropShardPartsNotIn(source, keep)
}

// dropShardPartsExcept 整源 replace 时删掉除 keep 外的分片文件。
func (engine *nativeEngine) dropShardPartsExcept(source, keep string) {
	source = canonicalProviderSource(source)
	keep = sanitizeShardPart(keep)
	engine.shardMu.Lock()
	defer engine.shardMu.Unlock()
	meta := engine.loadShardMetaLocked(source)
	for part := range meta.Parts {
		if part == keep {
			continue
		}
		fullPath, idxPath := engine.shardPartPaths(source, part)
		_ = os.Remove(fullPath)
		_ = os.Remove(idxPath)
		delete(meta.Parts, part)
	}
	engine.saveShardMetaLocked(source, meta)
	if engine.shardCache != nil && engine.shardCache.source == source {
		kept := make([]shardLight, 0, len(engine.shardCache.entries))
		for _, entry := range engine.shardCache.entries {
			if entry.Part == keep {
				kept = append(kept, entry)
			}
		}
		if len(kept) == 0 {
			engine.shardCache = nil
		} else {
			engine.shardCache = newShardIndexCache(source, kept)
		}
	}
}
