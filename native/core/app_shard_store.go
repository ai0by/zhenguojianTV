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
	Episodes      int32  `json:"n,omitempty"`
	VIP           int8   `json:"p,omitempty"` // 0 未知 1 是 -1 否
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

type shardIndexCache struct {
	source  string
	entries []shardLight
	byID    map[string]int
}

type shardStoreMeta struct {
	Parts map[string]int `json:"parts"`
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
	total := 0
	for _, count := range engine.loadShardMetaLocked(source).Parts {
		total += count
	}
	return total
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
		// 拷贝而非原地 splice：同步期间 UI 可能正在读旧索引切片。
		kept := make([]shardLight, 0, len(engine.shardCache.entries)+len(writer.lights))
		for _, entry := range engine.shardCache.entries {
			if entry.Part != writer.part {
				kept = append(kept, entry)
			}
		}
		engine.shardCache.entries = append(kept, writer.lights...)
		engine.shardCache.byID = nil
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
	}
	if !foundItems || writer.count == 0 {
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
	source = canonicalProviderSource(source)
	if engine.directory == "" || !isShardCacheSource(source) {
		return nil
	}
	engine.shardMu.Lock()
	defer engine.shardMu.Unlock()
	if engine.shardCache != nil && engine.shardCache.source == source {
		return engine.shardCache.entries
	}
	dir := engine.shardStoreDir(source)
	files, err := filepath.Glob(filepath.Join(dir, "*.idx.json.gz"))
	if err != nil || len(files) == 0 {
		engine.shardCache = nil
		return nil
	}
	// 真分片优先于 legacy 迁移片，同 id 去重保留先到者。
	sort.Slice(files, func(i, j int) bool {
		legacyI := strings.HasSuffix(files[i], shardLegacyPart+".idx.json.gz")
		legacyJ := strings.HasSuffix(files[j], shardLegacyPart+".idx.json.gz")
		if legacyI != legacyJ {
			return legacyJ
		}
		return files[i] < files[j]
	})
	meta := engine.loadShardMetaLocked(source)
	total := 0
	for _, count := range meta.Parts {
		total += count
	}
	entries := make([]shardLight, 0, total)
	seen := make(map[string]bool, total)
	categories := map[string]string{}
	for _, file := range files {
		part := strings.TrimSuffix(filepath.Base(file), ".idx.json.gz")
		part = strings.TrimSuffix(part, ".idx")
		part = strings.TrimSuffix(part, ".json")
		part = strings.TrimSuffix(part, ".gz")
		// 文件名形如 p001.idx.json.gz，上面的 TrimSuffix 链只剥一层；
		// 直接按 ".idx." 切最稳。
		if index := strings.Index(filepath.Base(file), ".idx."); index > 0 {
			part = filepath.Base(file)[:index]
		}
		streamShardLightFile(file, func(light shardLight) {
			if light.ID == "" || seen[light.ID] {
				return
			}
			seen[light.ID] = true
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
	engine.shardCache = &shardIndexCache{source: source, entries: entries}
	return entries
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
func (engine *nativeEngine) shardLookupDrama(id string) (nativeDrama, bool) {
	source, _, valid := splitProviderDramaID(id)
	if !valid || !isShardCacheSource(source) {
		return nativeDrama{}, false
	}
	entries := engine.loadShardIndex(source)
	if len(entries) == 0 {
		return nativeDrama{}, false
	}
	engine.shardMu.Lock()
	part := ""
	if engine.shardCache != nil && engine.shardCache.source == source {
		if engine.shardCache.byID == nil {
			engine.shardCache.byID = make(map[string]int, len(entries))
			for index, entry := range entries {
				engine.shardCache.byID[entry.ID] = index
			}
		}
		if index, found := engine.shardCache.byID[id]; found {
			part = entries[index].Part
		}
	}
	engine.shardMu.Unlock()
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
	for decoder.More() {
		var item nativeDrama
		if err := decoder.Decode(&item); err != nil {
			return nativeDrama{}, false
		}
		if item.ID == id {
			return migrateNativeDrama(item), true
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
		engine.shardCache.entries = kept
		engine.shardCache.byID = nil
	}
}
