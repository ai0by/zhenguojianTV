package core

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// 分片索引首字母拼音键（2026-12-31 用户批准只首字母方案）：TV 遥控器
// 拼音搜索此前只匹配浏览过的本地剧库，分片全量标题不在候选池，cs 搜
// 不到「重生」。现在给分片轻量索引加首字母键：逐字码表生成，多音字
// 主读音与附加读音首字母都进键（重生 -> zcts，cs/zs 均可子序列命中，
// 与 Dart pinyin.dart 的词组首字母 + 逐字兜底双口径对齐）。全拼不做。
// 键打包成 blob + int32 偏移驻留，仅 TV 搜索时构建/载入，手机模式
// 不驻留（本地搜索需要时逐条现算，不占常驻内存）。

const (
	pinyinTableStart = 0x3400
	pinyinTableEnd   = 0x9FFF
)

var (
	pinyinTableOnce sync.Once
	pinyinPrimary   []byte
	pinyinAlt       map[rune]uint32
)

func loadPinyinTable() {
	pinyinTableOnce.Do(func() {
		primary, err := base64.StdEncoding.DecodeString(pinyinPrimaryTable)
		if err != nil {
			return
		}
		pinyinPrimary = primary
		alt, err := base64.StdEncoding.DecodeString(pinyinAltTable)
		if err != nil {
			return
		}
		pinyinAlt = make(map[rune]uint32, 4096)
		codePoint := rune(pinyinTableStart)
		for len(alt) > 0 {
			delta, read := binary.Uvarint(alt)
			if read <= 0 {
				break
			}
			alt = alt[read:]
			mask, read := binary.Uvarint(alt)
			if read <= 0 {
				break
			}
			alt = alt[read:]
			codePoint += rune(delta)
			pinyinAlt[codePoint] = uint32(mask)
		}
	})
}

// pinyinInitialKey 生成标题的首字母键：汉字取主读音首字母，多音字附加
// 读音首字母紧随其后；ASCII 字母数字保留并小写；其余字符丢弃。
func pinyinInitialKey(title string) []byte {
	loadPinyinTable()
	key := make([]byte, 0, len(title)/2)
	for _, char := range title {
		switch {
		case char >= 'a' && char <= 'z' || char >= '0' && char <= '9':
			key = append(key, byte(char))
		case char >= 'A' && char <= 'Z':
			key = append(key, byte(char-'A'+'a'))
		case char >= pinyinTableStart && char <= pinyinTableEnd && pinyinPrimary != nil:
			index := int(char - pinyinTableStart)
			bit := index * 5
			value := int(pinyinPrimary[bit/8]) >> (bit % 8)
			if bit%8 > 3 && bit/8+1 < len(pinyinPrimary) {
				value |= int(pinyinPrimary[bit/8+1]) << (8 - bit%8)
			}
			value &= 0x1F
			if value == 0 {
				continue
			}
			key = append(key, byte('a'+value-1))
			if mask := pinyinAlt[char]; mask != 0 {
				for letter := 0; letter < 26; letter++ {
					if mask&(1<<letter) != 0 {
						key = append(key, byte('a'+letter))
					}
				}
			}
		}
	}
	return key
}

// isPinyinQueryWord 纯字母 2..48 字符视为拼音词，口径与 Dart
// isPinyinQuery 一致。
func isPinyinQueryWord(word string) bool {
	if len(word) < 2 || len(word) > 48 {
		return false
	}
	for index := 0; index < len(word); index++ {
		char := word[index]
		if char < 'a' || char > 'z' {
			return false
		}
	}
	return true
}

// matchPinyinKey 首字母子串或模糊缩写命中（全拼按方案不做）。分片标题
// 普遍很长，无界子序列会让 cs 这类短词命中近半库（森林实测 12.4 万），
// 故模糊缩写限制相邻命中间隔至多跳 2 个首字母（多音字展开占位 + 跳字），
// hdz 命中「黄金大逆转」仍成立，噪声降到约一半。返回相关性层级：
// 1=子串命中，2=模糊缩写命中，0=不命中，搜索结果按层级排前。
func matchPinyinKey(key []byte, needle string) int {
	if len(key) == 0 || needle == "" {
		return 0
	}
	if bytes.Contains(key, []byte(needle)) {
		return 1
	}
	if len(needle) < 2 {
		return 0
	}
	if len(key) > 512 {
		return 0
	}
	// 位集 DP：prev 为上一针字符可达位置掩码，下一步可达 = 本针字符
	// 位置 ∩ (prev 左移 1..3)，即相邻命中间隔至多跳 2 个首字母。
	var prev, current [8]uint64
	for index := 0; index < len(key); index++ {
		if key[index] == needle[0] {
			prev[index/64] |= 1 << (index % 64)
		}
	}
	for step := 1; step < len(needle); step++ {
		current = [8]uint64{}
		found := false
		for index := 0; index < len(key); index++ {
			if key[index] != needle[step] {
				continue
			}
			for back := 1; back <= 3 && index-back >= 0; back++ {
				at := index - back
				if prev[at/64]&(1<<(at%64)) != 0 {
					current[index/64] |= 1 << (index % 64)
					found = true
					break
				}
			}
		}
		if !found {
			return 0
		}
		prev = current
	}
	return 2
}

// ensurePinyinKeys 构建或载入驻留索引的拼音键 blob。只由 TV 拼音搜索
// 调用；落盘缓存 shard-store/<source>/pinyin-keys.gz 以分片索引文件
// 指纹校验，同步换片后指纹变化自动重建，旧分片无键时本地重建迁移，
// 不重新下载、不阻塞首屏（只在首次 TV 拼音搜索时付出一次转换）。
func (engine *nativeEngine) ensurePinyinKeys(cache *shardIndexCache) {
	if cache == nil {
		return
	}
	cache.pinyinMu.Lock()
	defer cache.pinyinMu.Unlock()
	if cache.pinyinBlob != nil {
		return
	}
	fingerprint := engine.shardPinyinFingerprint(cache.source, len(cache.entries))
	if blob, offsets, ok := engine.loadPinyinKeys(cache.source, fingerprint, len(cache.entries)); ok {
		cache.pinyinBlob, cache.pinyinOffsets = blob, offsets
		return
	}
	offsets := make([]int32, len(cache.entries)+1)
	blob := make([]byte, 0, len(cache.entries)*24)
	for index := range cache.entries {
		offsets[index] = int32(len(blob))
		blob = append(blob, pinyinInitialKey(cache.entries[index].Title)...)
	}
	offsets[len(cache.entries)] = int32(len(blob))
	cache.pinyinBlob, cache.pinyinOffsets = blob, offsets
	engine.savePinyinKeys(cache.source, fingerprint, blob, offsets)
}

func (cache *shardIndexCache) pinyinKeyAt(index int) []byte {
	if cache.pinyinBlob == nil || index < 0 || index+1 >= len(cache.pinyinOffsets) {
		return nil
	}
	return cache.pinyinBlob[cache.pinyinOffsets[index]:cache.pinyinOffsets[index+1]]
}

func (engine *nativeEngine) shardPinyinFingerprint(source string, entries int) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "%d", entries)
	for _, file := range engine.shardIndexFiles(source) {
		info, err := os.Stat(file)
		if err != nil {
			continue
		}
		fmt.Fprintf(&builder, "|%s:%d:%d", filepath.Base(file), info.Size(), info.ModTime().UnixNano())
	}
	return builder.String()
}

func (engine *nativeEngine) pinyinKeysPath(source string) string {
	return filepath.Join(engine.shardStoreDir(source), "pinyin-keys.gz")
}

func (engine *nativeEngine) loadPinyinKeys(source, fingerprint string, entries int) ([]byte, []int32, bool) {
	if engine.directory == "" {
		return nil, nil, false
	}
	file, err := os.Open(engine.pinyinKeysPath(source))
	if err != nil {
		return nil, nil, false
	}
	defer file.Close()
	gzipReader, err := gzip.NewReader(file)
	if err != nil {
		return nil, nil, false
	}
	defer gzipReader.Close()
	body, err := io.ReadAll(io.LimitReader(gzipReader, 64<<20))
	if err != nil {
		return nil, nil, false
	}
	head, rest, found := bytes.Cut(body, []byte("\n"))
	if !found || string(head) != fingerprint {
		return nil, nil, false
	}
	if len(rest) < 4 {
		return nil, nil, false
	}
	count := int(binary.LittleEndian.Uint32(rest))
	if count != entries || len(rest) < 4+(count+1)*4 {
		return nil, nil, false
	}
	offsets := make([]int32, count+1)
	for index := range offsets {
		offsets[index] = int32(binary.LittleEndian.Uint32(rest[4+index*4:]))
	}
	blob := rest[4+(count+1)*4:]
	if offsets[count] != int32(len(blob)) {
		return nil, nil, false
	}
	for index := 1; index < len(offsets); index++ {
		if offsets[index] < offsets[index-1] {
			return nil, nil, false
		}
	}
	return blob, offsets, true
}

func (engine *nativeEngine) savePinyinKeys(source, fingerprint string, blob []byte, offsets []int32) {
	if engine.directory == "" {
		return
	}
	var buffer bytes.Buffer
	gzipWriter, _ := gzip.NewWriterLevel(&buffer, gzip.BestSpeed)
	_, _ = gzipWriter.Write([]byte(fingerprint + "\n"))
	var word [4]byte
	binary.LittleEndian.PutUint32(word[:], uint32(len(offsets)-1))
	_, _ = gzipWriter.Write(word[:])
	for _, offset := range offsets {
		binary.LittleEndian.PutUint32(word[:], uint32(offset))
		_, _ = gzipWriter.Write(word[:])
	}
	_, _ = gzipWriter.Write(blob)
	if gzipWriter.Close() != nil {
		return
	}
	_ = writeNativeCacheFile(engine.pinyinKeysPath(source), buffer.Bytes())
}
