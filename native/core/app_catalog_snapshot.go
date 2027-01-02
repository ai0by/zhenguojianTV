package core

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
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

	// 站源间并发下载数与单文件分块并发数。21 个站源串行 + 七线路串行
	// 试错是旧链路同步慢的根源；现在站源 4 并发、文件内走下载引擎
	// 竞速选线 + 分块并行（见 app_download_engine.go），单文件不再有
	// 整请求硬超时，只有 stall 判死与整轮总预算。
	catalogSnapshotSourceConcurrency = 4
	catalogSnapshotChunkWorkers      = 4
	// index 只有几 KB，多线路并行短超时取最新，避免一条挂死拖满预算。
	catalogSnapshotIndexTimeout = 15 * time.Second
	// 整轮同步超时。十几个站源、大的单个十几 MB，逐个下载；这个动作是用户
	// 手动点的，慢一点可以接受，但要给足预算，别让最后一个站源永远轮不到。
	catalogSnapshotTotalTimeout = 1200 * time.Second

	catalogSnapshotMaxIndex = 1 << 20
	catalogSnapshotMaxFile  = 24 << 20
	// 分片单片压缩后目标 5-10MB，下载上限留余量。
	catalogSnapshotMaxPart   = 16 << 20
	catalogSnapshotMaxBytes  = catalogSnapshotMaxFile + 64
	catalogSnapshotStateName = "catalog-snapshot.json"

	// 密钥材料。与 `scripts/build_catalog_snapshot.py` 里的 SECRET 必须一致。
	catalogSnapshotSecret = "zhenguojianTV/catalog-snapshot/v1"
)

type catalogSnapshotPart struct {
	ID       string `json:"id"`
	Label    string `json:"label,omitempty"`
	File     string `json:"file"`
	Shard    string `json:"shard,omitempty"`
	SHA256   string `json:"sha256"`
	Count    int    `json:"count"`
	Size     int64  `json:"size,omitempty"`
	Encoding string `json:"encoding,omitempty"`
}

// catalogSnapshotDelta 是增量片（0.10.6 增量片叠加）：基础 parts 冻结，
// 每轮增量只产一个 delta 装新增/变更条目与删除墓碑，App 只下缺失的。
type catalogSnapshotDelta struct {
	ID              string `json:"id"`
	File            string `json:"file"`
	Shard           string `json:"shard,omitempty"`
	SHA256          string `json:"sha256"`
	Count           int    `json:"count"`
	Size            int64  `json:"size,omitempty"`
	Encoding        string `json:"encoding,omitempty"`
	BaseGeneratedAt string `json:"baseGeneratedAt,omitempty"`
	CreatedAt       string `json:"createdAt,omitempty"`
}

type catalogSnapshotAsset struct {
	File string `json:"file"`
	// Shard 是这个文件所在的分支（catalog-s1 / catalog-s2 / ...）。老索引没有
	// 这个字段，留空时回落到 catalog 分支，保证旧快照仍可读取。
	Shard  string `json:"shard,omitempty"`
	SHA256 string `json:"sha256"`
	Count  int    `json:"count"`
	// 全站分片（index v2）：大源 File 留空、Parts 为分片清单，旧客户端
	// 见 File 空直接跳过该源不崩；新客户端按用户勾选下载分片。
	Size     int64                 `json:"size,omitempty"`
	Encoding string                `json:"encoding,omitempty"`
	Parts    []catalogSnapshotPart `json:"parts,omitempty"`
	// Deltas 是叠加在基础 parts 上的增量链（旧 index 无此字段）；
	// BaseGeneratedAt 标识基础版，变化即 compaction，本地 delta 全清。
	Deltas          []catalogSnapshotDelta `json:"deltas,omitempty"`
	BaseGeneratedAt string                 `json:"baseGeneratedAt,omitempty"`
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
	Part        string        `json:"part,omitempty"`
	Label       string        `json:"label,omitempty"`
	Items       []nativeDrama `json:"items"`
	Deleted     []string      `json:"deleted,omitempty"`
}

// catalogSnapshotState 记录"已经灌过哪一版快照"，避免每次启动都重复下载。
type catalogSnapshotState struct {
	GeneratedAt string    `json:"generatedAt"`
	AppliedAt   time.Time `json:"appliedAt"`
	Sources     []string  `json:"sources"`
	// Assets 记录每个站源已灌文件的 sha256：新版 index 里 sha 没变的站源
	// 不必重下；老状态文件没有这个字段，首次同步后补齐。
	Assets map[string]string `json:"assets,omitempty"`
	// Parts 记录已下载分片 "source/partId" -> sha256，用户勾选子集时
	// 只下选中的，未选分片不进本地剧库。
	Parts map[string]string `json:"parts,omitempty"`
	// Deltas 记录已应用增量片 "source/deltaId" -> sha256；
	// BaseGeneratedAt 记录每源本地基础版，与 index 不一致即 compaction。
	Deltas          map[string]string `json:"deltas,omitempty"`
	BaseGeneratedAt map[string]string `json:"baseGeneratedAt,omitempty"`
}

// nativeCatalogSnapshotSyncResult 是一轮同步的结果（失败必须显形，不能再
// 用「没有新版本」掩盖下载/校验失败）。
type nativeCatalogSnapshotSyncResult struct {
	Changed  bool     `json:"changed"`
	UpToDate bool     `json:"upToDate"`
	Updated  []string `json:"updated,omitempty"`
	Failed   []string `json:"failed,omitempty"`
	// Failure 是全部失败站源的首因汇总（逐站源一行），不再只报第一个、
	// 更不能被总预算超时吞掉；Failures 是同一信息的结构化形式。
	Failure  string            `json:"failure,omitempty"`
	Failures map[string]string `json:"failures,omitempty"`
	Route    string            `json:"route,omitempty"`
	// Fallback 记录靠次新版 index 回退才灌成功的站源。
	Fallback []string `json:"fallback,omitempty"`
}

// nativeCatalogSnapshotProgress 是同步进度（catalogSnapshotProgress 动作
// 返回）：Done/Total 按站源计，Bytes/TotalBytes 是真实下载字节
// （TotalBytes 随各站源探针拿到总长逐步补齐）。
type nativeCatalogSnapshotProgress struct {
	Running    bool  `json:"running"`
	Done       int   `json:"done"`
	Total      int   `json:"total"`
	Bytes      int64 `json:"bytes"`
	TotalBytes int64 `json:"totalBytes"`
	Updated    int   `json:"updated"`
	Failed     int   `json:"failed"`
}

// catalogSnapshotProgressState 是引擎内 atomic 进度，同步 goroutine 写、
// catalogSnapshotProgress 查询读，互不阻塞。
type catalogSnapshotProgressState struct {
	running    atomic.Bool
	done       atomic.Int64
	total      atomic.Int64
	updated    atomic.Int64
	failed     atomic.Int64
	bytes      atomic.Int64
	totalBytes atomic.Int64
	mu         sync.Mutex
	perSource  map[string]int64
	perTotal   map[string]int64
}

func (state *catalogSnapshotProgressState) reset(total int) {
	state.done.Store(0)
	state.total.Store(int64(total))
	state.updated.Store(0)
	state.failed.Store(0)
	state.bytes.Store(0)
	state.totalBytes.Store(0)
	state.mu.Lock()
	state.perSource = map[string]int64{}
	state.perTotal = map[string]int64{}
	state.mu.Unlock()
}

func (state *catalogSnapshotProgressState) addBytes(source string, downloaded, total int64) {
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.perSource == nil {
		state.perSource = map[string]int64{}
		state.perTotal = map[string]int64{}
	}
	if total > 0 {
		state.perTotal[source] = total
		if downloaded > total {
			downloaded = total
		}
	}
	// 换线/次新回退重下时字节从头计，取历史 max 保持进度单调。
	if downloaded > state.perSource[source] {
		state.perSource[source] = downloaded
	}
	var bytes, totalBytes int64
	for _, value := range state.perSource {
		bytes += value
	}
	for _, value := range state.perTotal {
		totalBytes += value
	}
	state.bytes.Store(bytes)
	state.totalBytes.Store(totalBytes)
}

func (state *catalogSnapshotProgressState) finishSource(ok bool) {
	state.done.Add(1)
	if ok {
		state.updated.Add(1)
	} else {
		state.failed.Add(1)
	}
}

func (state *catalogSnapshotProgressState) snapshot() nativeCatalogSnapshotProgress {
	return nativeCatalogSnapshotProgress{
		Running:    state.running.Load(),
		Done:       int(state.done.Load()),
		Total:      int(state.total.Load()),
		Bytes:      state.bytes.Load(),
		TotalBytes: state.totalBytes.Load(),
		Updated:    int(state.updated.Load()),
		Failed:     int(state.failed.Load()),
	}
}

func (engine *nativeEngine) catalogSnapshotProgress() nativeCatalogSnapshotProgress {
	return engine.snapshotProgress.snapshot()
}

// downloadEngine 取引擎级下载引擎（线路吞吐/熔断状态跨文件、跨轮次复用）。
func (engine *nativeEngine) downloadEngine() *downloadEngine {
	engine.fetchMu.Lock()
	defer engine.fetchMu.Unlock()
	if engine.fetchEngine == nil {
		engine.fetchEngine = newDownloadEngine()
	}
	return engine.fetchEngine
}

func (engine *nativeEngine) downloadClient() *http.Client {
	if engine.downloader != nil && engine.downloader.client != nil {
		return engine.downloader.client
	}
	return http.DefaultClient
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
	GeneratedAt        string                     `json:"generatedAt"`
	AppliedAt          string                     `json:"appliedAt"`
	AppliedGeneratedAt string                     `json:"appliedGeneratedAt"`
	Counts             map[string]int             `json:"counts"`
	Sources            []string                   `json:"sources"`
	Shards             []catalogSnapshotShardInfo `json:"shards,omitempty"`
	// Route 是这份 index 实际来自哪条线路（多线路取最新时记录）。
	Route string `json:"route,omitempty"`
}

// nativeCatalogSnapshotInfo 读远端索引，返回给站源管理页做提示。
type catalogSnapshotShardInfo struct {
	Source     string `json:"source"`
	PartID     string `json:"partId"`
	Label      string `json:"label"`
	Count      int    `json:"count"`
	Size       int64  `json:"size"`
	Downloaded bool   `json:"downloaded"`
}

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
	var shards []catalogSnapshotShardInfo
	for source, asset := range index.Sources {
		source = canonicalProviderSource(source)
		if source == "" || !nativeSourceAvailable(source) {
			continue
		}
		for _, part := range asset.Parts {
			shards = append(shards, catalogSnapshotShardInfo{
				Source: source, PartID: part.ID, Label: part.Label,
				Count: part.Count, Size: part.Size,
				Downloaded: part.SHA256 != "" && strings.EqualFold(applied.Parts[source+"/"+part.ID], part.SHA256),
			})
		}
	}
	sort.Slice(shards, func(i, j int) bool {
		if shards[i].Source != shards[j].Source {
			return shards[i].Source < shards[j].Source
		}
		return shards[i].PartID < shards[j].PartID
	})
	info := nativeCatalogSnapshotInfo{
		Shards:             shards,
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
		sourceXigua,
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
		// 厂长按森林原则在线目录+在线筛选+有界LRU缓存，不进快照；
		// 黑桃进快照采集缓存。
		sourceHeitao,
		// 魔都动漫/魔都里番/Giri动漫（2026-12 用户要求）：进远端采集，
		// 快照带全部分集地址，详情在线失败时本地兜底起播；筛选仍走
		// 在线接口（Dart onlineFilterSources），快照供冷启动剧库、
		// 离线回退与本地搜索池。里番快照只含 t=6；
		// 分类白名单与标题过滤均已删除，灌库不再按分类/标题挡。
		sourceModu,
		sourceModuR18,
		// 91麻豆约 2 万条估算约 10MB，进远端采集，
		// 快照供冷启动剧库、离线回退与播放量榜全库口径。
		source91MD,
		// 森林/桃花/鲨鱼/155/奶香香大库源进远端采集：pagesize=100 +
		// ac=detail 目录行带分集地址与简介（storeEpisodeURLs），
		// catalogdump 全量时自动放宽翻页上限并分类并发枚举；
		// 在线筛选仍走接口参数，快照供冷启动/离线兜底/本地搜索池。
		sourceSenlin,
		sourceTaohua,
		sourceShayu,
		source155,
		sourceNaixx,
		sourceGiri,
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

// catalogSnapshotIndexes 是多线路 index 的挑选结果：最新版 + 次新版。
// 次新版用于回退配对：最新版分片在所有线路上都拿不到与 index 匹配的
// 版本时（jsDelivr 12h 缓存 vs 6h 发布，index 与分片跨版），用次新版
// index 的 asset 重试 —— 次新版的 index 与分片大概率已在各线路缓存
// 里对齐，灌一版稍旧但完整的数据远好过整轮失败。
type catalogSnapshotIndexes struct {
	best        catalogSnapshotIndex
	route       string
	second      catalogSnapshotIndex
	secondRoute string
	hasSecond   bool
}

func (engine *nativeEngine) fetchCatalogSnapshotIndex(ctx context.Context) (catalogSnapshotIndex, string, error) {
	indexes, err := engine.fetchCatalogSnapshotIndexes(ctx)
	return indexes.best, indexes.route, err
}

// fetchCatalogSnapshotIndexes 在多条 CDN 之间挑**最新**与**次新**两份 index.json。
//
// 为什么不能"谁先回包就用谁"（0.8.43 实测）：
//   - jsDelivr 对分支引用有小时级缓存，`catalog-v2` 刚发布的新索引在 fastly
//     上还会返回上一版（实测 fastly 给 12-07 的旧索引、gh-proxy 已经是
//     12-08 的新索引）。客户端按「fastly → cdn → gh-proxy」短路取第一个成功，
//     于是拿到旧索引 → 与已灌版本号相同 → 判定"已是最新" → 整轮同步空转。
//   - 用户那边看到的就是"我明明刚更新了站源数据，App 里还是老目录"。
//
// 索引只有几 KB，多打几个请求的代价可以忽略；取 generatedAt 最大的那一份，
// 就能绕开任意单条 CDN 的缓存滞后。次新版（严格小于最新版的最大者）
// 保留作分片回退配对，见 catalogSnapshotIndexes。
func (engine *nativeEngine) fetchCatalogSnapshotIndexes(ctx context.Context) (catalogSnapshotIndexes, error) {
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
	var successes []outcome
	var failures []error
	for range routes {
		got := <-results
		if got.err != nil {
			failures = append(failures, fmt.Errorf("%s 线路：%w", got.route, got.err))
			continue
		}
		successes = append(successes, got)
	}
	if len(successes) == 0 {
		if len(failures) == 0 {
			failures = append(failures, errors.New("剧集快照索引下载失败"))
		}
		return catalogSnapshotIndexes{}, errors.Join(failures...)
	}
	// RFC3339 字符串按字典序比较即时间序，不引入额外解析。
	// 同版时按线路优先级定胜负（并行到达顺序不定，结果必须确定）。
	sort.SliceStable(successes, func(i, j int) bool {
		if successes[i].index.GeneratedAt != successes[j].index.GeneratedAt {
			return successes[i].index.GeneratedAt > successes[j].index.GeneratedAt
		}
		return catalogSnapshotRoutePriority(successes[i].route) < catalogSnapshotRoutePriority(successes[j].route)
	})
	indexes := catalogSnapshotIndexes{best: successes[0].index, route: successes[0].route}
	for _, got := range successes[1:] {
		if got.index.GeneratedAt < indexes.best.GeneratedAt {
			indexes.second, indexes.secondRoute, indexes.hasSecond = got.index, got.route, true
			break
		}
	}
	return indexes, nil
}

// fetchCatalogSnapshotPayload 经统一下载引擎取一个站源分片：七线路竞速
// 选优（prefer=index 来源线路，同源版本配对优先）、分块并行、Range
// 续传、stall 判死、整文件 sha256 校验（不符整文件换线，见引擎文件头
// 的版本错配说明）。解密/解析失败同样换线重试（index 无 sha 时的兜底），
// 全部失败返回逐线路汇总的首因。
func (engine *nativeEngine) fetchCatalogSnapshotPart(ctx context.Context, part catalogSnapshotPart, prefer string, onProgress func(downloaded, total int64)) (catalogSnapshotPayload, error) {
	return engine.fetchCatalogSnapshotAsset(ctx, catalogSnapshotAsset{
		File: part.File, Shard: part.Shard, SHA256: part.SHA256, Count: part.Count,
	}, catalogSnapshotMaxPart, prefer, onProgress)
}

// fetchCatalogSnapshotPartPlain 只下载+解密分片，返回未解压 payload
// 字节，调用方流式 decode 落盘，不整片 unmarshal。
func (engine *nativeEngine) fetchCatalogSnapshotPartPlain(ctx context.Context, part catalogSnapshotPart, prefer string, onProgress func(downloaded, total int64)) ([]byte, error) {
	return engine.fetchCatalogSnapshotAssetPlain(ctx, catalogSnapshotAsset{
		File: part.File, Shard: part.Shard, SHA256: part.SHA256, Count: part.Count,
	}, catalogSnapshotMaxPart, prefer, onProgress)
}

func (engine *nativeEngine) fetchCatalogSnapshotPayload(ctx context.Context, asset catalogSnapshotAsset, prefer string, onProgress func(downloaded, total int64)) (catalogSnapshotPayload, error) {
	return engine.fetchCatalogSnapshotAsset(ctx, asset, catalogSnapshotMaxFile, prefer, onProgress)
}

func (engine *nativeEngine) fetchCatalogSnapshotAsset(ctx context.Context, asset catalogSnapshotAsset, maxBytes int64, prefer string, onProgress func(downloaded, total int64)) (catalogSnapshotPayload, error) {
	plain, err := engine.fetchCatalogSnapshotAssetPlain(ctx, asset, maxBytes, prefer, onProgress)
	if err != nil {
		return catalogSnapshotPayload{}, err
	}
	plain, err = gunzipCatalogSnapshot(plain)
	if err == nil {
		var payload catalogSnapshotPayload
		if err = json.Unmarshal(plain, &payload); err != nil {
			err = errors.New("剧集快照内容无法解析")
		} else if len(payload.Items) == 0 {
			err = errors.New("剧集快照为空")
		} else {
			return payload, nil
		}
	}
	return catalogSnapshotPayload{}, err
}

func (engine *nativeEngine) fetchCatalogSnapshotAssetPlain(ctx context.Context, asset catalogSnapshotAsset, maxBytes int64, prefer string, onProgress func(downloaded, total int64)) ([]byte, error) {
	ordered := orderedCatalogSnapshotRoutes(prefer)
	routes := make([]downloadRoute, 0, len(ordered))
	for _, route := range ordered {
		routes = append(routes, downloadRoute{Name: route.Name, URL: route.url(asset.Shard, asset.File)})
	}
	exclude := map[string]bool{}
	var failures []error
	for len(exclude) < len(routes) {
		result, err := engine.downloadEngine().download(ctx, engine.downloadClient(), routes, downloadOptions{
			MaxBytes:       maxBytes,
			ExpectedSHA256: asset.SHA256,
			Workers:        catalogSnapshotChunkWorkers,
			Headers:        map[string]string{"User-Agent": userAgent, "Accept": "application/json, */*"},
			Exclude:        exclude,
			OnProgress:     onProgress,
		})
		if err != nil {
			failures = append(failures, err)
			break
		}
		plain, err := decryptCatalogSnapshot(result.Data)
		if err == nil && len(plain) > 0 {
			return plain, nil
		}
		if err == nil {
			err = errors.New("剧集快照为空")
		}
		failures = append(failures, fmt.Errorf("%s 线路：%w", result.Route, err))
		exclude[result.Route] = true
		if ctx.Err() != nil {
			failures = append(failures, ctx.Err())
			break
		}
	}
	if len(failures) == 0 {
		failures = append(failures, errors.New("剧集快照下载失败"))
	}
	return nil, errors.Join(failures...)
}

func (engine *nativeEngine) fetchCatalogSnapshotOnce(ctx context.Context, url string, limit int64) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", userAgent)
	request.Header.Set("Accept", "application/json, */*")
	// 克隆并去掉整请求硬超时（45s）：index 由调用方 ctx 限时，
	// 不该再被底层 client 的固定超时二次掐断。
	cloned := *engine.downloadClient()
	cloned.Timeout = 0
	client := &cloned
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

// gunzipCatalogSnapshot 分片 payload 先 gzip 再加密；旧单文件明文 JSON
// 无 gzip 魔数原样返回，兼容旧快照。
func gunzipCatalogSnapshot(data []byte) ([]byte, error) {
	if len(data) < 2 || data[0] != 0x1f || data[1] != 0x8b {
		return data, nil
	}
	reader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("剧集快照解压失败")
	}
	defer reader.Close()
	plain, err := io.ReadAll(io.LimitReader(reader, 256<<20))
	if err != nil {
		return nil, errors.New("剧集快照解压失败")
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
	count := 0
	if isShardCacheSource(source) {
		count = engine.shardStoreCount(source)
	} else {
		engine.mu.Lock()
		count = len(engine.catalogs[source])
		engine.mu.Unlock()
	}
	diff := count - asset.Count
	if diff < 0 {
		diff = -diff
	}
	return diff*10 <= asset.Count
}

// syncCatalogSnapshot 执行一轮同步：站源间并发下载（4 并发）、整轮只
// 落盘一次、进度可经 catalogSnapshotProgress 查询、失败逐站源汇总首因
// （含总预算超时，不再吞掉）、最新版分片全线路失败时用次新版 index
// 的 asset 回退重试。
func (engine *nativeEngine) syncCatalogSnapshot(ctx context.Context, allowed []string, force bool) (nativeCatalogSnapshotSyncResult, error) {
	return engine.syncCatalogSnapshotParts(ctx, allowed, force, nil)
}

type catalogDeltaAction int

const (
	catalogDeltaApply catalogDeltaAction = iota
	// catalogDeltaClearLocal 基础换版（compaction）：清本地 delta 后按新基础同步。
	catalogDeltaClearLocal
	// catalogDeltaFullResync 链断裂：本地 delta 与远程链对不上，整源重下。
	catalogDeltaFullResync
)

// catalogDeltaPlan 判定一源增量链怎么走：远程 delta 的 base 与 index
// 基础版不一致、或本地已应用的 delta 不在远程链里（中间片被远程
// 撤掉）都是链断裂；本地基础版与远程不一致是 compaction。
func catalogDeltaPlan(asset catalogSnapshotAsset, localBase string, localDeltas map[string]string, source string) catalogDeltaAction {
	base := asset.BaseGeneratedAt
	remoteIDs := make(map[string]bool, len(asset.Deltas))
	for _, delta := range asset.Deltas {
		remoteIDs[delta.ID] = true
		if delta.BaseGeneratedAt != "" && base != "" && delta.BaseGeneratedAt != base {
			return catalogDeltaFullResync
		}
		if base == "" {
			base = delta.BaseGeneratedAt
		}
	}
	for key := range localDeltas {
		if id, found := strings.CutPrefix(key, source+"/"); found && !remoteIDs[id] {
			if localBase != "" && base != "" && localBase != base {
				return catalogDeltaClearLocal
			}
			return catalogDeltaFullResync
		}
	}
	if localBase != "" && base != "" && localBase != base {
		return catalogDeltaClearLocal
	}
	return catalogDeltaApply
}

// selectedParts 为用户勾选分片 "source/partId"；空表示全部分片。
func (engine *nativeEngine) syncCatalogSnapshotParts(ctx context.Context, allowed []string, force bool, selectedParts []string) (nativeCatalogSnapshotSyncResult, error) {
	if !engine.snapshotProgress.running.CompareAndSwap(false, true) {
		return nativeCatalogSnapshotSyncResult{}, errors.New("剧集快照正在同步中")
	}
	defer engine.snapshotProgress.running.Store(false)
	engine.snapshotProgress.reset(0)
	ctx, cancel := context.WithTimeout(ctx, catalogSnapshotTotalTimeout)
	defer cancel()
	indexes, err := engine.fetchCatalogSnapshotIndexes(ctx)
	if err != nil {
		return nativeCatalogSnapshotSyncResult{}, err
	}
	index, route := indexes.best, indexes.route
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
		engine.snapshotProgress.reset(len(wanted))
		engine.snapshotProgress.done.Store(int64(len(wanted)))
		return result, nil
	}
	seeded := append([]string{}, applied.Sources...)
	appliedAssets := make(map[string]string, len(applied.Assets))
	for source, sha := range applied.Assets {
		appliedAssets[source] = sha
	}
	appliedParts := make(map[string]string, len(applied.Parts))
	for key, sha := range applied.Parts {
		appliedParts[key] = sha
	}
	appliedDeltas := make(map[string]string, len(applied.Deltas))
	for key, sha := range applied.Deltas {
		appliedDeltas[key] = sha
	}
	appliedBase := make(map[string]string, len(applied.BaseGeneratedAt))
	for source, base := range applied.BaseGeneratedAt {
		appliedBase[source] = base
	}
	selected := make(map[string]bool, len(selectedParts))
	for _, key := range selectedParts {
		selected[strings.TrimSpace(key)] = true
	}

	// 次新版回退 asset 表：次新版不旧于本机已灌版、且与最新版 asset
	// 不同、且本机还没灌过这份次新 asset（或桶不健康）时才回退，
	// 避免把已灌的新版桶降级或重复下载同一份。
	fallbackAssets := map[string]catalogSnapshotAsset{}
	if indexes.hasSecond && indexes.second.GeneratedAt >= applied.GeneratedAt {
		for source, asset := range indexes.second.Sources {
			source = canonicalProviderSource(source)
			latest, ok := assets[source]
			if source == "" || !ok || asset.File == "" {
				continue
			}
			if strings.EqualFold(asset.SHA256, latest.SHA256) {
				continue
			}
			if strings.EqualFold(appliedAssets[source], asset.SHA256) &&
				engine.catalogSnapshotBucketHealthy(source, asset) {
				continue
			}
			fallbackAssets[source] = asset
		}
	}

	type syncJob struct {
		source string
		asset  catalogSnapshotAsset
		part   *catalogSnapshotPart
		delta  *catalogSnapshotDelta
	}
	var jobs []syncJob
	skipped := 0
	deltaForce := map[string]bool{}
	for _, source := range wanted {
		asset := assets[source]
		if len(asset.Parts) > 0 {
			switch catalogDeltaPlan(asset, appliedBase[source], appliedDeltas, source) {
			case catalogDeltaClearLocal:
				engine.clearShardDeltas(source)
				for key := range appliedDeltas {
					if strings.HasPrefix(key, source+"/") {
						delete(appliedDeltas, key)
					}
				}
			case catalogDeltaFullResync:
				engine.dropShardPartsNotIn(source, map[string]bool{})
				for key := range appliedDeltas {
					if strings.HasPrefix(key, source+"/") {
						delete(appliedDeltas, key)
					}
				}
				for key := range appliedParts {
					if strings.HasPrefix(key, source+"/") {
						delete(appliedParts, key)
					}
				}
				deltaForce[source] = true
			}
			for index := range asset.Parts {
				part := asset.Parts[index]
				key := source + "/" + part.ID
				if len(selected) > 0 && !selected[key] {
					continue
				}
				if !force && !deltaForce[source] && part.SHA256 != "" && strings.EqualFold(appliedParts[key], part.SHA256) {
					skipped++
					continue
				}
				partCopy := part
				jobs = append(jobs, syncJob{source: source, asset: asset, part: &partCopy})
			}
			for index := range asset.Deltas {
				delta := asset.Deltas[index]
				key := source + "/" + delta.ID
				if !force && !deltaForce[source] && delta.SHA256 != "" && strings.EqualFold(appliedDeltas[key], delta.SHA256) {
					skipped++
					continue
				}
				deltaCopy := delta
				jobs = append(jobs, syncJob{source: source, asset: asset, delta: &deltaCopy})
			}
			continue
		}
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
		jobs = append(jobs, syncJob{source: source, asset: asset})
	}
	engine.snapshotProgress.reset(len(jobs))
	if len(jobs) == 0 {
		// 全部跳过（已是最新）：进度直接报满，免得 UI 显示 0/0。
		engine.snapshotProgress.reset(len(wanted))
		engine.snapshotProgress.done.Store(int64(len(wanted)))
	}

	type syncOutcome struct {
		source   string
		asset    catalogSnapshotAsset
		part     *catalogSnapshotPart
		delta    *catalogSnapshotDelta
		fallback bool
		err      error
	}
	outcomes := make(chan syncOutcome, len(jobs))
	jobQueue := make(chan syncJob)
	workers := catalogSnapshotSourceConcurrency
	// 分片逐片流式 apply：一片下载/解密/落盘完再下一片，
	// 峰值只是一片的量级，不再 4 片并发叠加整库拷贝。
	for _, job := range jobs {
		if job.part != nil || job.delta != nil {
			workers = 1
			break
		}
	}
	if workers > len(jobs) {
		workers = len(jobs)
	}
	var group sync.WaitGroup
	for range workers {
		group.Add(1)
		go func() {
			defer group.Done()
			for job := range jobQueue {
				outcome := syncOutcome{source: job.source, asset: job.asset, part: job.part, delta: job.delta}
				if err := ctx.Err(); err != nil {
					// 总预算超时也要记首因，不能让没轮到的站源无声消失。
					outcome.err = fmt.Errorf("同步总预算超时，未能下载：%w", err)
					engine.snapshotProgress.finishSource(false)
					outcomes <- outcome
					continue
				}
				progressKey := job.source
				if job.part != nil {
					progressKey = job.source + "/" + job.part.ID
				}
				if job.delta != nil {
					progressKey = job.source + "/" + job.delta.ID
				}
				onProgress := func(downloaded, total int64) {
					engine.snapshotProgress.addBytes(progressKey, downloaded, total)
				}
				tryAsset := func(asset catalogSnapshotAsset, prefer string) error {
					payload, err := engine.fetchCatalogSnapshotPayload(ctx, asset, prefer, onProgress)
					if err != nil {
						return err
					}
					return engine.applyCatalogSnapshotPayload(job.source, payload)
				}
				if job.delta != nil {
					plain, err := engine.fetchCatalogSnapshotPartPlain(ctx, catalogSnapshotPart{
						ID: job.delta.ID, File: job.delta.File, Shard: job.delta.Shard,
						SHA256: job.delta.SHA256, Count: job.delta.Count,
					}, route, onProgress)
					if err == nil {
						err = engine.applyCatalogSnapshotPartStream(
							job.source, shardDeltaPartPrefix+job.delta.ID, plain)
					}
					outcome.err = err
				} else if job.part != nil {
					plain, err := engine.fetchCatalogSnapshotPartPlain(ctx, *job.part, route, onProgress)
					if err == nil {
						err = engine.applyCatalogSnapshotPartStream(job.source, job.part.ID, plain)
					}
					outcome.err = err
				} else {
					outcome.err = tryAsset(job.asset, route)
				}
				if outcome.err != nil && job.part == nil && job.delta == nil {
					if fallbackAsset, ok := fallbackAssets[job.source]; ok && ctx.Err() == nil {
						if fallbackErr := tryAsset(fallbackAsset, indexes.secondRoute); fallbackErr == nil {
							outcome.asset = fallbackAsset
							outcome.fallback = true
							outcome.err = nil
						} else {
							outcome.err = fmt.Errorf("%w；次新版（%s）回退亦失败：%v",
								outcome.err, indexes.second.GeneratedAt, fallbackErr)
						}
					}
				}
				engine.snapshotProgress.finishSource(outcome.err == nil)
				outcomes <- outcome
			}
		}()
	}
	for _, job := range jobs {
		jobQueue <- job
	}
	close(jobQueue)
	group.Wait()
	close(outcomes)
	var outcomeList []syncOutcome
	for outcome := range outcomes {
		outcomeList = append(outcomeList, outcome)
	}
	// 按 wanted 顺序汇总，结果确定；失败逐站源记首因。
	var firstErr error
	for _, outcome := range outcomeList {
		job := syncJob{source: outcome.source, asset: outcome.asset, part: outcome.part, delta: outcome.delta}
		if outcome.err != nil {
			if !containsSource(result.Failed, job.source) {
				result.Failed = append(result.Failed, job.source)
			}
			if result.Failures == nil {
				result.Failures = map[string]string{}
			}
			result.Failures[job.source] = outcome.err.Error()
			if firstErr == nil {
				firstErr = outcome.err
			}
			continue
		}
		if !containsSource(result.Updated, job.source) {
			result.Updated = append(result.Updated, job.source)
		}
		if outcome.fallback {
			result.Fallback = append(result.Fallback, job.source)
		}
		if job.delta != nil {
			appliedDeltas[job.source+"/"+job.delta.ID] = job.delta.SHA256
		} else if job.part != nil {
			appliedParts[job.source+"/"+job.part.ID] = job.part.SHA256
		} else {
			appliedAssets[job.source] = outcome.asset.SHA256
		}
		if !containsSource(seeded, job.source) {
			seeded = append(seeded, job.source)
		}
	}
	result.Changed = len(result.Updated) > 0
	result.UpToDate = !result.Changed && len(result.Failed) == 0 && skipped > 0

	for _, source := range wanted {
		asset := assets[source]
		if len(asset.Parts) == 0 || containsSource(result.Failed, source) {
			continue
		}
		keep := make(map[string]bool, len(asset.Parts)+len(asset.Deltas))
		complete := true
		for _, part := range asset.Parts {
			keep[part.ID] = true
			if !strings.EqualFold(appliedParts[source+"/"+part.ID], part.SHA256) {
				complete = false
			}
		}
		for _, delta := range asset.Deltas {
			keep[shardDeltaPartPrefix+delta.ID] = true
			if !strings.EqualFold(appliedDeltas[source+"/"+delta.ID], delta.SHA256) {
				complete = false
			}
		}
		if complete {
			engine.dropShardPartsNotIn(source, keep)
		}
		for key := range appliedParts {
			if id, found := strings.CutPrefix(key, source+"/"); found && !keep[id] {
				delete(appliedParts, key)
			}
		}
		for key := range appliedDeltas {
			if id, found := strings.CutPrefix(key, source+"/"); found &&
				!keep[shardDeltaPartPrefix+id] {
				delete(appliedDeltas, key)
			}
		}
		if asset.BaseGeneratedAt != "" {
			appliedBase[source] = asset.BaseGeneratedAt
		}
		if complete {
			engine.setShardStoreTotal(source, asset.Count)
		}
	}

	// 整轮只落盘一次：apply 阶段只改内存，这里统一写剧库。
	// 旧实现每站源 seed 后全量 gzip 落盘，21 站源写 21 次。
	var writeErr error
	if result.Changed {
		engine.mu.Lock()
		writeErr = engine.writeCatalogDiskLocked()
		engine.mu.Unlock()
	}
	if writeErr != nil {
		if result.Failures == nil {
			result.Failures = map[string]string{}
		}
		result.Failures["落盘"] = writeErr.Error()
	}
	if len(result.Failures) > 0 {
		lines := make([]string, 0, len(result.Failures))
		for _, source := range result.Failed {
			lines = append(lines, source+"："+result.Failures[source])
		}
		if writeErr != nil {
			lines = append(lines, "落盘："+writeErr.Error())
		}
		result.Failure = strings.Join(lines, "\n")
	}
	// 落盘失败不记状态：下轮整份重试，而不是记了已灌却没落盘。
	if writeErr == nil && (result.Changed || skipped > 0) {
		engine.saveCatalogSnapshotState(catalogSnapshotState{
			GeneratedAt:     index.GeneratedAt,
			AppliedAt:       time.Now(),
			Sources:         seeded,
			Assets:          appliedAssets,
			Parts:           appliedParts,
			Deltas:          appliedDeltas,
			BaseGeneratedAt: appliedBase,
		})
	}
	if writeErr != nil {
		return result, writeErr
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

// seedCatalogSnapshot 单站源下载+灌库+落盘（保留给单源调用方）。
// 整轮同步不走这里：sync 并发下载后逐个 apply、最后统一落盘一次。
func (engine *nativeEngine) seedCatalogSnapshot(ctx context.Context, source string, asset catalogSnapshotAsset, preferRoute string) error {
	payload, err := engine.fetchCatalogSnapshotPayload(ctx, asset, preferRoute, nil)
	if err != nil {
		return err
	}
	if err := engine.applyCatalogSnapshotPayload(source, payload); err != nil {
		return err
	}
	engine.mu.Lock()
	defer engine.mu.Unlock()
	return engine.writeCatalogDiskLocked()
}

// applyCatalogSnapshotPayload 把一份已下载校验的 payload 灌进内存剧库，
// **不落盘**（整轮同步结束统一 writeCatalogDiskLocked 一次）。
func (engine *nativeEngine) applyCatalogSnapshotPart(source string, payload catalogSnapshotPayload) error {
	if isShardCacheSource(source) && engine.directory != "" {
		_, mismatched, invalid, err := engine.applyShardPartItems(source, payload.Part, payload.Items)
		if err != nil {
			return err
		}
		engine.noteShardApply(source, mismatched, invalid)
		return nil
	}
	return engine.applyCatalogSnapshotPayloadMode(source, payload, true)
}

// applyCatalogSnapshotPartStream 分片流式落盘入口（同步主路径）。
func (engine *nativeEngine) applyCatalogSnapshotPartStream(source, partID string, plain []byte) error {
	_, mismatched, invalid, err := engine.applyShardPartStream(source, partID, plain)
	if err != nil {
		return err
	}
	engine.noteShardApply(source, mismatched, invalid)
	return nil
}

func (engine *nativeEngine) noteShardApply(source string, mismatched, invalid int) {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.catalogStates == nil {
		engine.catalogStates = map[string]nativeCatalogState{}
	}
	if engine.catalogs == nil {
		engine.catalogs = map[string][]nativeDrama{}
	}
	state := engine.catalogStates[source]
	state.Page = max(1, state.Page)
	state.HasMore = true
	if mismatched > 0 || invalid > 0 {
		state.Warning = joinNativeWarnings(state.Warning, fmt.Sprintf(
			"快照里有 %d 条属于别的站源、%d 条 id 不完整，已跳过", mismatched, invalid))
	}
	state.UpdatedAt = time.Now()
	engine.catalogStates[source] = state
}

func (engine *nativeEngine) applyCatalogSnapshotPayload(source string, payload catalogSnapshotPayload) error {
	if isShardCacheSource(source) && engine.directory != "" {
		// 分片源整源快照：落成 full 片并清掉旧分片（replace 语义），
		// 不再灌进内存基础桶。
		_, mismatched, invalid, err := engine.applyShardPartItems(source, "full", payload.Items)
		if err != nil {
			return err
		}
		engine.dropShardPartsExcept(source, "full")
		engine.noteShardApply(source, mismatched, invalid)
		return nil
	}
	return engine.applyCatalogSnapshotPayloadMode(source, payload, false)
}

func (engine *nativeEngine) applyCatalogSnapshotPayloadMode(source string, payload catalogSnapshotPayload, partial bool) error {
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
	if partial {
		// 分片子集：只合并本片，不清其他分片/在线条目。
		engine.catalogs[source] = mergeNativeCatalog(engine.catalogs[source], items)
	} else {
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
	}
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
	engine.mu.Unlock()
	return nil
}
