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
	catalogSnapshotGcoreBase  = "https://gcore.jsdelivr.net/gh/ai0by/zhenguojianTV@"
	catalogSnapshotIndexURL   = catalogSnapshotFastlyBase + catalogSnapshotIndexBranch + "/index.json"
	// 兜底：加速站代理 raw.githubusercontent。分支名由 catalogSnapshotURLs 拼上。
	catalogSnapshotMirrorBase = "https://gh-proxy.org/https://raw.githubusercontent.com/ai0by/zhenguojianTV/"

	// 单次下载超时（单个文件）。
	//
	// 0.8.20 补齐全站目录后单文件最大能到 11MB（网果 / 无果各 3.8 万部），
	// 20 秒意味着要 550KB/s，手机流量下必然失败 —— 那时候的表现是「同步了
	// 但网果还是空的」。90 秒对应 128KB/s，弱网也能过。
	catalogSnapshotTimeout = 90 * time.Second
	// index 只有几 KB，多线路并行短超时取最新，避免一条挂死拖满预算。
	catalogSnapshotIndexTimeout = 15 * time.Second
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
	// Assets 记录每个站源已灌文件的 sha256：新版 index 里 sha 没变的站源
	// 不必重下；老状态文件没有这个字段，首次同步后补齐。
	Assets map[string]string `json:"assets,omitempty"`
}

// nativeCatalogSnapshotSyncResult 是一轮同步的结果（失败必须显形，不能再
// 用「没有新版本」掩盖下载/校验失败）。
type nativeCatalogSnapshotSyncResult struct {
	Changed  bool     `json:"changed"`
	UpToDate bool     `json:"upToDate"`
	Updated  []string `json:"updated,omitempty"`
	Failed   []string `json:"failed,omitempty"`
	Failure  string   `json:"failure,omitempty"`
	Route    string   `json:"route,omitempty"`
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
	// Route 是这份 index 实际来自哪条线路（多线路取最新时记录）。
	Route string `json:"route,omitempty"`
}

// nativeCatalogSnapshotInfo 读远端索引，返回给站源管理页做提示。
func (engine *nativeEngine) nativeCatalogSnapshotInfo(ctx context.Context) (nativeCatalogSnapshotInfo, error) {
	// 索引本身只有几 KB，但 jsDelivr 冷启动偶尔要等十几秒；两次镜像尝试
	// 各 20 秒，这里给 45 秒总预算（Dart 侧 `_call` 给 55 秒）。
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	// 与同步判定用同一份「多线路取最新」的 index，避免信息行显示旧版、
	// 同步却按新版判定（或反过来），误导排查。
	index, route, err := engine.fetchCatalogSnapshotIndex(ctx)
	if err != nil {
		return nativeCatalogSnapshotInfo{}, err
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
		Route:              route,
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
// catalogSnapshotRoute 是一条快照下载线路。index 与分片必须能对上版本：
// 记录 index 来自哪条线路，分片优先走同一条（同源优先），校验失败再换线。
type catalogSnapshotRoute struct {
	Name string
	Base string
	// Mirror 为 true 时 Base 是 gh-proxy 类代理，路径不带 jsDelivr 的 @。
	Mirror bool
}

func catalogSnapshotRoutes() []catalogSnapshotRoute {
	return []catalogSnapshotRoute{
		{Name: "fastly", Base: catalogSnapshotFastlyBase},
		{Name: "cdn", Base: catalogSnapshotCDNBase},
		{Name: "gcore", Base: catalogSnapshotGcoreBase},
		{Name: "gh-proxy", Base: catalogSnapshotMirrorBase, Mirror: true},
		{Name: "gh-proxy-v6", Base: "https://v6.gh-proxy.org/https://raw.githubusercontent.com/ai0by/zhenguojianTV/", Mirror: true},
		{Name: "gh-proxy-v4", Base: "https://v4.gh-proxy.org/https://raw.githubusercontent.com/ai0by/zhenguojianTV/", Mirror: true},
		{Name: "gh-proxy-com", Base: "https://gh-proxy.com/https://raw.githubusercontent.com/ai0by/zhenguojianTV/", Mirror: true},
	}
}

func (route catalogSnapshotRoute) url(branch, file string) string {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		branch = catalogSnapshotLegacyBranch
	}
	file = strings.TrimPrefix(strings.TrimSpace(file), "/")
	return route.Base + branch + "/" + file
}

// orderedCatalogSnapshotRoutes 把 prefer 线路排到最前（分片与 index 同源优先）。
func catalogSnapshotRoutePriority(name string) int {
	for index, route := range catalogSnapshotRoutes() {
		if route.Name == name {
			return index
		}
	}
	return len(catalogSnapshotRoutes())
}

func orderedCatalogSnapshotRoutes(prefer string) []catalogSnapshotRoute {
	routes := catalogSnapshotRoutes()
	if prefer == "" {
		return routes
	}
	ordered := make([]catalogSnapshotRoute, 0, len(routes))
	for _, route := range routes {
		if route.Name == prefer {
			ordered = append(ordered, route)
		}
	}
	for _, route := range routes {
		if route.Name != prefer {
			ordered = append(ordered, route)
		}
	}
	return ordered
}

func catalogSnapshotURLs(branch, file string) []string {
	routes := catalogSnapshotRoutes()
	urls := make([]string, 0, len(routes))
	for _, route := range routes {
		urls = append(urls, route.url(branch, file))
	}
	return urls
}

// catalogSnapshotURL 保留单地址形式，便于单测断言；mirror=true 取 gh-proxy 兜底。
func catalogSnapshotURL(branch, file string, mirror bool) string {
	for _, route := range catalogSnapshotRoutes() {
		if route.Mirror == mirror {
			return route.url(branch, file)
		}
	}
	return catalogSnapshotRoutes()[0].url(branch, file)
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
func (engine *nativeEngine) fetchCatalogSnapshotIndex(ctx context.Context) (catalogSnapshotIndex, string, error) {
	type outcome struct {
		index catalogSnapshotIndex
		route string
		err   error
	}
	routes := catalogSnapshotRoutes()
	results := make(chan outcome, len(routes))
	for _, route := range routes {
		go func(route catalogSnapshotRoute) {
			reqCtx, cancel := context.WithTimeout(ctx, catalogSnapshotIndexTimeout)
			defer cancel()
			body, err := engine.fetchCatalogSnapshotOnce(reqCtx, route.url(catalogSnapshotIndexBranch, "index.json"), catalogSnapshotMaxIndex)
			if err != nil {
				results <- outcome{route: route.Name, err: err}
				return
			}
			var index catalogSnapshotIndex
			if err := json.Unmarshal(body, &index); err != nil {
				results <- outcome{route: route.Name, err: err}
				return
			}
			if index.Version < 1 || index.GeneratedAt == "" || len(index.Sources) == 0 {
				results <- outcome{route: route.Name, err: errors.New("剧集快照索引不完整")}
				return
			}
			results <- outcome{index: index, route: route.Name}
		}(route)
	}
	var (
		best      catalogSnapshotIndex
		bestRoute string
		lastErr   error
	)
	for range routes {
		got := <-results
		if got.err != nil {
			lastErr = got.err
			continue
		}
		// RFC3339 字符串按字典序比较即时间序，不引入额外解析。
		// 同版时按线路优先级定胜负（并行到达顺序不定，结果必须确定）。
		if bestRoute == "" || got.index.GeneratedAt > best.GeneratedAt ||
			(got.index.GeneratedAt == best.GeneratedAt &&
				catalogSnapshotRoutePriority(got.route) < catalogSnapshotRoutePriority(bestRoute)) {
			best, bestRoute = got.index, got.route
		}
	}
	if bestRoute == "" {
		if lastErr == nil {
			lastErr = errors.New("剧集快照索引下载失败")
		}
		return best, "", lastErr
	}
	return best, bestRoute, nil
}

// fetchCatalogSnapshotPayload 下载一个站源分片并在 fetch 循环内完成校验：
// 逐线路下载 → 验 sha256 → 解密 → 解析，任一步失败就换下一条线路。
//
// 旧实现「首个 HTTP 200 即停、拿到后再校验」在 index 与分片跨线路版本
// 不一致时必然失败（index 取最新、分片先走 fastly 拿到另一版文件，sha
// 对不上又不换线），整轮同步被吞成「没有新版本」——2026-12-19 用户实测
// 2048 停在 357 条就是这条链。prefer 是 index 来源线路，同源优先。
func (engine *nativeEngine) fetchCatalogSnapshotPayload(ctx context.Context, asset catalogSnapshotAsset, prefer string) (catalogSnapshotPayload, error) {
	var lastErr error
	for _, route := range orderedCatalogSnapshotRoutes(prefer) {
		if ctx.Err() != nil {
			return catalogSnapshotPayload{}, ctx.Err()
		}
		reqCtx, cancel := context.WithTimeout(ctx, catalogSnapshotTimeout)
		raw, err := engine.fetchCatalogSnapshotOnce(reqCtx, route.url(asset.Shard, asset.File), catalogSnapshotMaxFile)
		cancel()
		if err != nil {
			lastErr = fmt.Errorf("%s 线路：%w", route.Name, err)
			continue
		}
		if asset.SHA256 != "" {
			sum := sha256.Sum256(raw)
			if !strings.EqualFold(hex.EncodeToString(sum[:]), asset.SHA256) {
				lastErr = fmt.Errorf("%s 线路：剧集快照校验失败", route.Name)
				continue
			}
		}
		plain, err := decryptCatalogSnapshot(raw)
		if err != nil {
			lastErr = fmt.Errorf("%s 线路：%w", route.Name, err)
			continue
		}
		var payload catalogSnapshotPayload
		if err := json.Unmarshal(plain, &payload); err != nil {
			lastErr = fmt.Errorf("%s 线路：剧集快照内容无法解析", route.Name)
			continue
		}
		if len(payload.Items) == 0 {
			lastErr = fmt.Errorf("%s 线路：剧集快照为空", route.Name)
			continue
		}
		return payload, nil
	}
	if lastErr == nil {
		lastErr = errors.New("剧集快照下载失败")
	}
	return catalogSnapshotPayload{}, lastErr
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
	result, err := engine.syncCatalogSnapshot(ctx, allowed, false)
	return result.Changed, err
}

// catalogSnapshotBucketHealthy 本地桶条数与 index count 差超过 10% 视为
// 没灌满（或残留没清），即使状态文件记了已灌也要重灌——自愈判定。
func (engine *nativeEngine) catalogSnapshotBucketHealthy(source string, asset catalogSnapshotAsset) bool {
	if asset.Count <= 0 {
		return true
	}
	engine.mu.Lock()
	count := len(engine.catalogs[source])
	engine.mu.Unlock()
	diff := count - asset.Count
	if diff < 0 {
		diff = -diff
	}
	return diff*10 <= asset.Count
}

func (engine *nativeEngine) syncCatalogSnapshot(ctx context.Context, allowed []string, force bool) (nativeCatalogSnapshotSyncResult, error) {
	ctx, cancel := context.WithTimeout(ctx, catalogSnapshotTotalTimeout)
	defer cancel()
	index, route, err := engine.fetchCatalogSnapshotIndex(ctx)
	if err != nil {
		return nativeCatalogSnapshotSyncResult{}, err
	}
	result := nativeCatalogSnapshotSyncResult{Route: route}

	available := make(map[string]bool, len(index.Sources))
	assets := make(map[string]catalogSnapshotAsset, len(index.Sources))
	for source, asset := range index.Sources {
		if source = canonicalProviderSource(source); source != "" && nativeSourceAvailable(source) {
			available[source] = true
			assets[source] = asset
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
	sort.Strings(wanted)
	if len(wanted) == 0 {
		return result, nil
	}

	applied := engine.loadCatalogSnapshotState()
	// 不回退：本机已灌更新版时更旧 index 不生效（force 也不降级）。
	if applied.GeneratedAt != "" && index.GeneratedAt < applied.GeneratedAt {
		result.UpToDate = true
		return result, nil
	}
	seeded := append([]string{}, applied.Sources...)
	appliedAssets := make(map[string]string, len(applied.Assets))
	for source, sha := range applied.Assets {
		appliedAssets[source] = sha
	}
	var firstErr error
	skipped := 0
	for _, source := range wanted {
		if ctx.Err() != nil {
			break
		}
		asset := assets[source]
		if asset.File == "" {
			continue
		}
		// 只下变更站源：已灌 sha 与 index 一致且本地桶健康就跳过；
		// 桶条数对不上（没灌满/残留）则自愈重灌。force 绕过全部判定。
		if !force && containsSource(applied.Sources, source) &&
			appliedAssets[source] != "" && strings.EqualFold(appliedAssets[source], asset.SHA256) &&
			engine.catalogSnapshotBucketHealthy(source, asset) {
			skipped++
			continue
		}
		if !force && applied.GeneratedAt == index.GeneratedAt &&
			containsSource(applied.Sources, source) && appliedAssets[source] == "" &&
			engine.catalogSnapshotBucketHealthy(source, asset) {
			// 老状态文件没有 sha 记录：同版且桶健康视为已灌，补记 sha。
			appliedAssets[source] = asset.SHA256
			skipped++
			continue
		}
		if err := engine.seedCatalogSnapshot(ctx, source, asset, route); err != nil {
			result.Failed = append(result.Failed, source)
			if firstErr == nil && ctx.Err() == nil {
				firstErr = err
			}
			continue
		}
		result.Updated = append(result.Updated, source)
		appliedAssets[source] = asset.SHA256
		if !containsSource(seeded, source) {
			seeded = append(seeded, source)
		}
	}
	result.Changed = len(result.Updated) > 0
	result.UpToDate = !result.Changed && len(result.Failed) == 0 && skipped > 0
	if firstErr != nil {
		result.Failure = firstErr.Error()
	}
	if result.Changed || skipped > 0 {
		engine.saveCatalogSnapshotState(catalogSnapshotState{
			GeneratedAt: index.GeneratedAt,
			AppliedAt:   time.Now(),
			Sources:     seeded,
			Assets:      appliedAssets,
		})
	}
	// 全部失败且一个都没灌进去：把首因报上去，不再假装「没有新版本」。
	if !result.Changed && len(result.Failed) > 0 && firstErr != nil && skipped == 0 {
		return result, firstErr
	}
	return result, nil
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

func (engine *nativeEngine) seedCatalogSnapshot(ctx context.Context, source string, asset catalogSnapshotAsset, preferRoute string) error {
	payload, err := engine.fetchCatalogSnapshotPayload(ctx, asset, preferRoute)
	if err != nil {
		return err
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
	// 客户端 replace 语义：快照是该站源这一轮的权威目录，本地桶里快照
	// 没有的条目（已下架残留，如 51 旧快照的 89% 死条目）必须清掉，
	// 不能并集合并越积越多。仍在快照里的条目保留本地补齐字段（封面/
	// 简介/集数回落）；收藏与历史是独立存储、按 id 引用，不受影响。
	keep := make(map[string]bool, len(items))
	for _, item := range items {
		keep[item.ID] = true
	}
	local := make([]nativeDrama, 0, len(items))
	for _, item := range engine.catalogs[source] {
		if keep[item.ID] {
			local = append(local, item)
		}
	}
	engine.catalogs[source] = mergeNativeCatalog(local, items)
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
