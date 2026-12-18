package core

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// 剧集快照（0.8.19）。
//
// 背景：每台设备都按 2 小时一轮自己去各站源抓目录，冷启动尤其难受 ——
// 第一次进首页要等一轮抓取。用户提的方案是"仓库单独建一个剧集缓存分支，
// 加密存剧集信息，定期更新，App 优先拉这个分支（还能走 CDN）"。
//
// 结构（仓库 `catalog` 分支）：
//
//	index.json                    明文：版本 / 生成时间 / 每个站源的文件名与 sha256
//	sources/<站源>.json.enc       AES-256-GCM 加密的剧集数组
//
// 加密只是为了"别让人随手把目录拖走"，密钥随 APK 分发 —— **这是混淆，
// 不是安全边界**。真正的价值在于：一份快照由 CI 统一生成，所有客户端共享，
// 不必各自去踩站源的限流。
const (
	// 快照索引单独放在 catalog-v2 分支：只有几 KB，jsDelivr 不会被 50MB 整包
	// 限制挡住。站源文件则按 index 条目里的 shard 字段分散到 catalog-sN 分支。
	catalogSnapshotIndexBranch  = "catalog-v2"
	catalogSnapshotLegacyBranch = "catalog"
	// jsDelivr 两个官方入口都试：fastly 在国内普遍可达，cdn 在部分网络可用。
	// 两边都失败再走 gh-proxy 代理 raw.githubusercontent。
	catalogSnapshotFastlyBase = "https://fastly.jsdelivr.net/gh/ai0by/zhenguojianTV@"
	catalogSnapshotCDNBase    = "https://cdn.jsdelivr.net/gh/ai0by/zhenguojianTV@"
	catalogSnapshotIndexURL   = catalogSnapshotFastlyBase + catalogSnapshotIndexBranch + "/index.json"
	// 兜底：加速站代理 raw.githubusercontent。分支名由 catalogSnapshotURLs 拼上。
	catalogSnapshotMirrorBase = "https://gh-proxy.org/https://raw.githubusercontent.com/ai0by/zhenguojianTV/"

	// 单次下载超时（单个文件）。
	//
	// 0.8.20 补齐全站目录后单文件最大能到 11MB（网果 / 无果各 3.8 万部），
	// 20 秒意味着要 550KB/s，手机流量下必然失败 —— 那时候的表现是「同步了
	// 但网果还是空的」。90 秒对应 128KB/s，弱网也能过。
	catalogSnapshotTimeout = 90 * time.Second
	// 整轮同步超时。十几个站源、大的单个十几 MB，逐个下载；这个动作是用户
	// 手动点的，慢一点可以接受，但要给足预算，别让最后一个站源永远轮不到。
	catalogSnapshotTotalTimeout = 400 * time.Second

	catalogSnapshotMaxIndex  = 256 << 10
	catalogSnapshotMaxFile   = 24 << 20
	catalogSnapshotMaxBytes  = catalogSnapshotMaxFile + 64
	catalogSnapshotStateName = "catalog-snapshot.json"

	// 密钥材料。与 `scripts/build_catalog_snapshot.py` 里的 SECRET 必须一致。
	catalogSnapshotSecret = "zhenguojianTV/catalog-snapshot/v1"
)

type catalogSnapshotAsset struct {
	File string `json:"file"`
	// Shard 是这个文件所在的分支（catalog-s1 / catalog-s2 / ...）。老索引没有
	// 这个字段，留空时回落到 catalog 分支，保证旧快照仍可读取。
	Shard  string `json:"shard,omitempty"`
	SHA256 string `json:"sha256"`
	Count  int    `json:"count"`
}

type catalogSnapshotIndex struct {
	Version     int                             `json:"version"`
	GeneratedAt string                          `json:"generatedAt"`
	Algorithm   string                          `json:"algorithm"`
	Sources     map[string]catalogSnapshotAsset `json:"sources"`
}

type catalogSnapshotPayload struct {
	Source      string        `json:"source"`
	GeneratedAt string        `json:"generatedAt"`
	Items       []nativeDrama `json:"items"`
}

// catalogSnapshotState 记录"已经灌过哪一版快照"，避免每次启动都重复下载。
type catalogSnapshotState struct {
	GeneratedAt string    `json:"generatedAt"`
	AppliedAt   time.Time `json:"appliedAt"`
	Sources     []string  `json:"sources"`
}

// nativeCatalogSnapshotInfo 是「同步远程数据源」按钮要显示的那点信息（0.8.20）。
//
// 只读远端 index.json（几 KB），**不下载任何站源文件** —— 站源管理页每次打开
// 都会读一次，如果这里顺手把十几个站源全下一遍，光打开设置页就要几十 MB。
//
//	GeneratedAt        远端这一版快照的生成时间（内容没变时不会前进）
//	AppliedAt          本机最后一次真正灌进快照的时间
//	AppliedGeneratedAt 本机已经灌过的那一版（与 GeneratedAt 相同即"已是最新"）
//	Counts             各站源在快照里的条数，按这份构建可用的站源过滤过
type nativeCatalogSnapshotInfo struct {
	GeneratedAt        string         `json:"generatedAt"`
	AppliedAt          string         `json:"appliedAt"`
	AppliedGeneratedAt string         `json:"appliedGeneratedAt"`
	Counts             map[string]int `json:"counts"`
	Sources            []string       `json:"sources"`
}

// nativeCatalogSnapshotInfo 读远端索引，返回给站源管理页做提示。
func (engine *nativeEngine) nativeCatalogSnapshotInfo(ctx context.Context) (nativeCatalogSnapshotInfo, error) {
	// 索引本身只有几 KB，但 jsDelivr 冷启动偶尔要等十几秒；两次镜像尝试
	// 各 20 秒，这里给 45 秒总预算（Dart 侧 `_call` 给 55 秒）。
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	body, err := engine.fetchCatalogSnapshot(ctx, catalogSnapshotIndexBranch, "index.json", catalogSnapshotMaxIndex)
	if err != nil {
		return nativeCatalogSnapshotInfo{}, err
	}
	var index catalogSnapshotIndex
	if err := json.Unmarshal(body, &index); err != nil {
		return nativeCatalogSnapshotInfo{}, errors.New("剧集快照索引无效")
	}
	if index.Version < 1 || index.GeneratedAt == "" || len(index.Sources) == 0 {
		return nativeCatalogSnapshotInfo{}, errors.New("剧集快照索引不完整")
	}
	counts := make(map[string]int, len(index.Sources))
	sources := make([]string, 0, len(index.Sources))
	seen := make(map[string]bool, len(index.Sources))
	for source, asset := range index.Sources {
		// 索引里可能同时有别名（`huangguo` / `huangguoai`），规范化后去重，
		// 否则同一个站源会被数两次、条数也跟着翻倍。
		source = canonicalProviderSource(source)
		if source == "" || !nativeSourceAvailable(source) || seen[source] {
			continue
		}
		seen[source] = true
		counts[source] = asset.Count
		sources = append(sources, source)
	}
	sort.Strings(sources)
	applied := engine.loadCatalogSnapshotState()
	info := nativeCatalogSnapshotInfo{
		GeneratedAt:        index.GeneratedAt,
		AppliedGeneratedAt: applied.GeneratedAt,
		Counts:             counts,
		Sources:            sources,
	}
	if !applied.AppliedAt.IsZero() {
		info.AppliedAt = applied.AppliedAt.UTC().Format(time.RFC3339)
	}
	return info, nil
}

func catalogSnapshotKey() [32]byte {
	return sha256.Sum256([]byte(catalogSnapshotSecret))
}

// CatalogSnapshotSources 返回"当前构建包含、且值得进快照"的站源 id（0.8.19）。
//
// 只给 CI 的导出工具（`native/cmd/catalogdump`）用：它需要知道该抓哪些站源。
// 用 `nativeSourceAvailable` 过滤，所以 `-ldflags -X ...buildAllSources=true`
// 构建出来的工具会覆盖全部站源，正式 APK 则只有红果。
func CatalogSnapshotSources() []string {
	candidates := []string{
		sourceHongguo,
		sourceHuangdou,
		sourceHuangju,
		sourceHuangguoAI,
		sourceHuangguoVideo,
		sourceCloudFront,
		sourceDuanju51,
		sourceYeguo,
		sourceEZDMW,
		sourceSorani,
		sourceHema,
		sourceJinguo,
		sourceHuaguo,
		sourceWangguo,
		sourceFaguo,
		sourceWuguo,
		sourceMxdm,
		sourceJcydm,
		sourceAI2048,
		source91DJ,
		sourceRelang,
	}
	sources := make([]string, 0, len(candidates))
	for _, source := range candidates {
		if nativeSourceAvailable(source) {
			sources = append(sources, source)
		}
	}
	return sources
}

// catalogSnapshotURLs 把 index 里的相对路径拼成一组按优先级排列的下载地址。
//
// branch 为空时回落到旧的 catalog 分支：老索引没有 shard 字段，旧版快照
// 文件也还在那个分支上。新索引的每个站源条目都带 shard，jsDelivr 因此只
// 需要处理一个小于 50MB 的分支，不会再整包 403。
func catalogSnapshotURLs(branch, file string) []string {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		branch = catalogSnapshotLegacyBranch
	}
	file = strings.TrimPrefix(strings.TrimSpace(file), "/")
	path := branch + "/" + file
	return []string{
		catalogSnapshotFastlyBase + path,
		catalogSnapshotCDNBase + path,
		catalogSnapshotMirrorBase + path,
	}
}

// catalogSnapshotURL 保留单地址形式，便于单测断言；mirror=true 取最后一个兜底。
func catalogSnapshotURL(branch, file string, mirror bool) string {
	urls := catalogSnapshotURLs(branch, file)
	if mirror {
		return urls[len(urls)-1]
	}
	return urls[0]
}

func (engine *nativeEngine) catalogSnapshotPath(name string) string {
	return filepath.Join(engine.directory, name)
}

func (engine *nativeEngine) loadCatalogSnapshotState() catalogSnapshotState {
	var state catalogSnapshotState
	body, err := os.ReadFile(engine.catalogSnapshotPath(catalogSnapshotStateName))
	if err != nil {
		return state
	}
	_ = json.Unmarshal(body, &state)
	return state
}

func (engine *nativeEngine) saveCatalogSnapshotState(state catalogSnapshotState) {
	body, err := json.Marshal(state)
	if err != nil {
		return
	}
	_ = writeNativeCacheFile(engine.catalogSnapshotPath(catalogSnapshotStateName), body)
}

// fetchCatalogSnapshot 拉一段快照内容（fastly → cdn → 加速站，逐个兜底）。
func (engine *nativeEngine) fetchCatalogSnapshot(ctx context.Context, branch, file string, limit int64) ([]byte, error) {
	var lastErr error
	for _, url := range catalogSnapshotURLs(branch, file) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// 每个请求单独限时：整轮预算 400 秒，但单个文件不该拖满整轮。
		reqCtx, cancel := context.WithTimeout(ctx, catalogSnapshotTimeout)
		body, err := engine.fetchCatalogSnapshotOnce(reqCtx, url, limit)
		cancel()
		if err == nil {
			return body, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("剧集快照下载失败")
	}
	return nil, lastErr
}

// fetchCatalogSnapshotIndex 在多条 CDN 之间挑**最新**的一份 index.json。
//
// 为什么不能"谁先回包就用谁"（0.8.43 实测）：
//   - jsDelivr 对分支引用有小时级缓存，`catalog-v2` 刚发布的新索引在 fastly
//     上还会返回上一版（实测 fastly 给 12-07 的旧索引、gh-proxy 已经是
//     12-08 的新索引）。客户端按「fastly → cdn → gh-proxy」短路取第一个成功，
//     于是拿到旧索引 → 与已灌版本号相同 → 判定"已是最新" → 整轮同步空转。
//   - 用户那边看到的就是"我明明刚更新了站源数据，App 里还是老目录"。
//
// 索引只有几 KB，多打两三个请求的代价可以忽略；取 generatedAt 最大的那一份，
// 就能绕开任意单条 CDN 的缓存滞后。
func (engine *nativeEngine) fetchCatalogSnapshotIndex(ctx context.Context) ([]byte, catalogSnapshotIndex, error) {
	var (
		best     catalogSnapshotIndex
		bestBody []byte
		lastErr  error
	)
	for _, url := range catalogSnapshotURLs(catalogSnapshotIndexBranch, "index.json") {
		if ctx.Err() != nil {
			return nil, best, ctx.Err()
		}
		reqCtx, cancel := context.WithTimeout(ctx, catalogSnapshotTimeout)
		body, err := engine.fetchCatalogSnapshotOnce(reqCtx, url, catalogSnapshotMaxIndex)
		cancel()
		if err != nil {
			lastErr = err
			continue
		}
		var index catalogSnapshotIndex
		if err := json.Unmarshal(body, &index); err != nil {
			lastErr = err
			continue
		}
		if index.Version < 1 || index.GeneratedAt == "" || len(index.Sources) == 0 {
			lastErr = errors.New("剧集快照索引不完整")
			continue
		}
		// RFC3339 字符串按字典序比较即时间序，不引入额外解析。
		if bestBody == nil || index.GeneratedAt > best.GeneratedAt {
			best, bestBody = index, body
		}
	}
	if bestBody == nil {
		if lastErr == nil {
			lastErr = errors.New("剧集快照索引下载失败")
		}
		return nil, best, lastErr
	}
	return bestBody, best, nil
}

func (engine *nativeEngine) fetchCatalogSnapshotOnce(ctx context.Context, url string, limit int64) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", userAgent)
	request.Header.Set("Accept", "application/json, */*")
	client := engine.downloader.client
	if client == nil {
		client = http.DefaultClient
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	// 先读完并关掉 body，再解密：与源级并发门"先 Close 再处理"是同一条纪律。
	body, readErr := io.ReadAll(io.LimitReader(response.Body, limit+1))
	response.Body.Close()
	if readErr != nil {
		return nil, readErr
	}
	if response.StatusCode != http.StatusOK {
		return nil, errors.New("剧集快照下载失败：HTTP " + response.Status)
	}
	if int64(len(body)) > limit {
		return nil, errors.New("剧集快照文件过大")
	}
	return body, nil
}

// decryptCatalogSnapshot 解开 `[12 字节 nonce][密文]` 的 AES-256-GCM 数据。
func decryptCatalogSnapshot(data []byte) ([]byte, error) {
	key := catalogSnapshotKey()
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	size := aead.NonceSize()
	if len(data) <= size {
		return nil, errors.New("剧集快照内容无效")
	}
	plain, err := aead.Open(nil, data[:size], data[size:], nil)
	if err != nil {
		return nil, errors.New("剧集快照解密失败")
	}
	return plain, nil
}

// nativeSyncCatalogSnapshot 同步一次剧集快照（0.8.19）。
//
// [allowed] 是调用方（Dart 首页）当前启用的站源：只下载用户真的会看到的那些。
// 整份快照 12 个站源约 8 MB，而只开红果的用户只需要其中 1.9 MB —— 不按
// 启用列表过滤的话，最省流量的用法反而要付最贵的账单。传空表示"全都要"。
//
// 返回是否真的灌进了新数据。整个过程**不阻塞任何 UI**：调用方在后台发起，
// 失败就当作没这回事，现场抓取照旧。
func (engine *nativeEngine) nativeSyncCatalogSnapshot(ctx context.Context, allowed []string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, catalogSnapshotTotalTimeout)
	defer cancel()
	_, index, err := engine.fetchCatalogSnapshotIndex(ctx)
	if err != nil {
		return false, err
	}

	// 把"用户启用的"与"这份构建里可用的"求交集，得到这一轮真正要灌的站源。
	available := make(map[string]bool, len(index.Sources))
	for source := range index.Sources {
		if source = canonicalProviderSource(source); source != "" && nativeSourceAvailable(source) {
			available[source] = true
		}
	}
	wanted := make([]string, 0, len(available))
	if len(allowed) == 0 {
		for source := range available {
			wanted = append(wanted, source)
		}
	} else {
		seen := make(map[string]bool, len(allowed))
		for _, source := range allowed {
			source = canonicalProviderSource(source)
			if source == "" || !available[source] || seen[source] {
				continue
			}
			seen[source] = true
			wanted = append(wanted, source)
		}
	}
	if len(wanted) == 0 {
		return false, nil
	}

	applied := engine.loadCatalogSnapshotState()
	// 不回退（0.8.43）：本机已经灌过更新的一版时，任何更旧的索引都不该生效。
	// 这一条防的是 CDN 缓存错乱 —— 例如某条线路仍返回上一版索引，而另一条
	// 已经是最新，用户点同步反而把目录"降级"回旧数据。
	if applied.GeneratedAt != "" && index.GeneratedAt < applied.GeneratedAt {
		return false, nil
	}
	sameVersion := applied.GeneratedAt == index.GeneratedAt
	if sameVersion && coveredBy(applied.Sources, wanted) {
		return false, nil
	}
	seeded := make([]string, 0, len(wanted)+len(applied.Sources))
	if sameVersion {
		// 同一版快照，只是用户又开了几个站源：保留已灌过的，补新的。
		seeded = append(seeded, applied.Sources...)
	}
	// 0.8.45：单个站源失败仍然不拖累其它站源，但**全都失败**时必须把原因
	// 报上去。以前这里一律 `continue`，最后一个都没灌进去也返回「没有新版本」，
	// 用户看到的是「同步成功但没有变化」——真实原因（剧库落盘失败 / 空间不足 /
	// 下载被挡）被彻底吞掉，根本无从排查。
	var firstErr error
	for _, source := range wanted {
		if ctx.Err() != nil {
			break
		}
		if sameVersion && containsSource(applied.Sources, source) {
			continue
		}
		asset, ok := index.Sources[source]
		if !ok {
			// 索引里可能是别名（例如 huangguo 的其它入口）。
			for key, candidate := range index.Sources {
				if canonicalProviderSource(key) == source {
					asset, ok = candidate, true
					break
				}
			}
		}
		if !ok || asset.File == "" {
			continue
		}
		if err := engine.seedCatalogSnapshot(ctx, source, asset); err != nil {
			if firstErr == nil && ctx.Err() == nil {
				firstErr = err
			}
			// 单个站源失败不影响其他站源，也不影响现场抓取。
			continue
		}
		if !containsSource(seeded, source) {
			seeded = append(seeded, source)
		}
	}
	if len(seeded) == 0 {
		// 只有「本机存不下」这一类失败才值得冒泡：那是用户能动手解决的
		// （清空间 / 清旧数据）。校验失败、单个站源 404 这些仍然按"这一轮
		// 没有新版本"处理 —— 它们下次同步自己会好，报出来只会吓人。
		if isLocalSaveFailure(firstErr) {
			return false, firstErr
		}
		return false, nil
	}
	engine.saveCatalogSnapshotState(catalogSnapshotState{
		GeneratedAt: index.GeneratedAt,
		AppliedAt:   time.Now(),
		Sources:     seeded,
	})
	return true, nil
}

// isLocalSaveFailure 判断失败是不是「本机存不下」（空间不足 / 超过上限）。
// 这类错误用户能自己解决，值得原样报到界面上；网络类失败不值得。
func isLocalSaveFailure(err error) bool {
	if err == nil {
		return false
	}
	var space *nativeSpaceError
	if errors.As(err, &space) {
		return true
	}
	return errors.Is(err, errNativeCatalogLimit)
}

func containsSource(sources []string, target string) bool {
	for _, source := range sources {
		if source == target {
			return true
		}
	}
	return false
}

func coveredBy(have, wanted []string) bool {
	for _, source := range wanted {
		if !containsSource(have, source) {
			return false
		}
	}
	return true
}

func (engine *nativeEngine) seedCatalogSnapshot(ctx context.Context, source string, asset catalogSnapshotAsset) error {
	raw, err := engine.fetchCatalogSnapshot(ctx, asset.Shard, asset.File, catalogSnapshotMaxFile)
	if err != nil {
		return err
	}
	if asset.SHA256 != "" {
		sum := sha256.Sum256(raw)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), asset.SHA256) {
			return errors.New("剧集快照校验失败")
		}
	}
	plain, err := decryptCatalogSnapshot(raw)
	if err != nil {
		return err
	}
	var payload catalogSnapshotPayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		return errors.New("剧集快照内容无法解析")
	}
	if len(payload.Items) == 0 {
		return errors.New("剧集快照为空")
	}
	items := make([]nativeDrama, 0, len(payload.Items))
	mismatched, invalid := 0, 0
	for _, item := range payload.Items {
		item = migrateNativeDrama(item)
		// id 必须能拆成 `站源:sourceID` 两段。拆不出来的条目（空 id、
		// `huangju:` 这种只有前缀没有尾巴的）既解析不出 provider —— 点开
		// 就是黑屏 —— 也没有稳定的去重键，留在库里只会变成一张点不开的卡。
		idSource, sourceID, found := strings.Cut(strings.TrimSpace(item.ID), ":")
		sourceID = strings.TrimSpace(sourceID)
		if !found || sourceID == "" {
			invalid++
			continue
		}
		// 一份快照文件对应一个站源，条目自己又同时带 `source` 字段和
		// `source:id` 前缀。三者本该一致 —— 不一致说明这份文件被串过
		// （手工拼接、脚本回归、或者 index 里的文件名写错）。**宁可少一条
		// 也不能塞进错误的桶**：桶是分站源的，塞错之后点开会拿另一个站源
		// 去解析播放地址，直接播不出来，而且用户在剧库里看到的是"打不开
		// 的剧"，比少一条难排查得多。
		if canonicalProviderSource(idSource) != canonicalProviderSource(source) {
			mismatched++
			continue
		}
		// 前缀是别名时改写成桶里的写法（`huangguo:123` → `huangguoai:123`）。
		// 不改的话，同一部剧会和现场抓到的 `huangguoai:123` 各留一份 ——
		// 桶是同一个，id 却有两个，去重根本挡不住。
		item.ID = providerDramaID(source, sourceID)
		if item.Source != "" && canonicalProviderSource(item.Source) != canonicalProviderSource(source) {
			mismatched++
			continue
		}
		// 顺手把别名（`huangguo` → `huangguoai`）和空 source 归一，
		// 免得同一部剧因为写法不同在桶里留下两份。
		item.Source = source
		items = append(items, item)
	}
	if len(items) == 0 {
		return errors.New("剧集快照没有有效剧集")
	}
	engine.mu.Lock()
	if engine.catalogs == nil {
		engine.catalogs = map[string][]nativeDrama{}
	}
	if engine.catalogStates == nil {
		engine.catalogStates = map[string]nativeCatalogState{}
	}
	// 远端快照是这一轮权威数据，必须覆盖本机旧缓存。
	//
	// 之前写成 mergeNativeCatalog(items, engine.catalogs[source])，本地是
	// "fresh"：只要旧缓存里有非零 Episodes，就会盖掉快照里的新集数。站源
	// 改版后，用户却一直看到旧数据（典型表现：51 / 红果列表里全是 3 集，
	// 点进详情却是几十集），甚至拿旧地址播放失败。
	//
	// 反过来合并后，快照字段优先；快照里为空的封面 / 简介 / 集数仍由
	// mergeNativeDrama 回落到本地补齐，不会丢用户已有资料。
	engine.catalogs[source] = mergeNativeCatalog(engine.catalogs[source], items)
	state := engine.catalogStates[source]
	state.Page = max(1, state.Page)
	state.HasMore = true
	if mismatched > 0 || invalid > 0 {
		// 正常快照不会走到这里。真走到了，界面上要能看见 —— 否则用户只会
		// 觉得"某个站源怎么少了几十部"，根本查不到是快照串了站源。
		state.Warning = joinNativeWarnings(state.Warning, fmt.Sprintf(
			"快照里有 %d 条属于别的站源、%d 条 id 不完整，已跳过", mismatched, invalid))
	}
	// 视为"刚刚更新过"：15 分钟内首页直接吃缓存，不必再等一轮抓取。
	// 之后照常走原有的现场抓取 / 定时更新，快照只是把冷启动那一次省掉。
	state.UpdatedAt = time.Now()
	engine.catalogStates[source] = state
	// 灌完立刻落盘，进程被杀也不会白下这一份。
	err = engine.writeCatalogDiskLocked()
	engine.mu.Unlock()
	return err
}
