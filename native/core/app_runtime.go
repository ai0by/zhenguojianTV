package core

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Config struct {
	dataDir          string
	MaxPagesPerSort  int
	PageSize         int
	Retries          int
	InsecureTLS      bool
	HuangguoAIURL    string
	HuangguoVideoURL string
	HuangdouURL      string
	HongguoURL       string
	HuangjuURL       string
	HuangjuAPIURL    string
	Token            string
	AESKeyHex        string
	InterfaceKey     string
	ParamKey         string
	ParamIV          string
	APIBase          string
	CDNURL           string
}

type Downloader struct {
	rankings              rankingCache
	computedRankings      computedRankingCache
	rankingLibrary        func(source string) []nativeDrama
	cfg                   Config
	client                *http.Client
	huangdouDetails       map[string]huangdouDetailEntry
	huangdouDetailPending map[string]*huangdouDetailCall
	huangdouVIPProbes     map[string]huangdouVIPProbe
	providerMu            sync.Mutex
	providerHosts         map[string]string
	// maccmsClassMu/Classes：目录请求响应自带的 class 分类缓存，
	// 分类菜单请求可直接复用，不再为菜单重复竞速线路。
	maccmsClassMu sync.Mutex
	maccmsClasses map[string][]nativeCategory
	limiter       *requestLimiter
	proxyRouter   *proxyRouter
	hongguoOnce   sync.Once
	hongguo       *hongguoAppClient
	// disableHongguoV5 只给单测用：fixture transport 拦截了 v4 路由，v5 请求
	// 会误命中同一批 mock 响应，破坏针对 v4 的重试 / 签名断言。生产零值为 false，
	// 即默认走 v5。
	disableHongguoV5       bool
	huangjuOnce            sync.Once
	huangju                *huangjuAPIClient
	soraniOnce             sync.Once
	sorani                 *soraniAPIClient
	jinguoOnce             sync.Once
	jinguo                 *jinguoAPIClient
	diagnostics            *diagnosticLog
	apiMu                  sync.Mutex
	apiBase                string
	apiFailures            map[string]time.Time
	legacyOnce             sync.Once
	legacy                 *legacyAPIClient
	previewMu              sync.Mutex
	previewSessions        map[string]*huangguoPreviewSession
	yeguoCryptoMu          sync.Mutex
	yeguoCrypto            yeguoCryptoConfig
	yeguoCryptoExpires     time.Time
	yeguoCryptoRetryAfter  time.Time
	xiangjiaoSessionMu     sync.Mutex
	xiangjiaoDeviceID      string
	xiangjiaoAccessToken   string
	xiangjiaoAccessExpires time.Time
}

func defaultConfig() Config { return Config{MaxPagesPerSort: 1, PageSize: 30, Retries: 2} }

type nativeDrama struct {
	MetadataSchema int      `json:"metadataSchema"`
	ID             string   `json:"id"`
	Source         string   `json:"source"`
	SourceID       string   `json:"sourceId"`
	Title          string   `json:"title"`
	Description    string   `json:"description"`
	Cover          string   `json:"cover"`
	Episodes       int      `json:"episodes"`
	Category       string   `json:"category"`
	VIP            *bool    `json:"vip"`
	Heat           string   `json:"heat,omitempty"`
	Views          string   `json:"views,omitempty"`
	Score          string   `json:"score,omitempty"`
	Remark         string   `json:"remark,omitempty"`
	OnlineDate     string   `json:"onlineDate,omitempty"`
	Tags           []string `json:"tags,omitempty"`
	ReleaseStatus  string   `json:"releaseStatus,omitempty"`
	PlayURL        string   `json:"playUrl,omitempty"`
}

type nativeInput struct {
	LAN json.RawMessage `json:"lan"`
	// SigningProfile（0.8.35）是远程下发的红果取流签名档：可以是预置档名
	// （如 "v04.06.04"）或完整档 JSON 对象。仅 configureHongguoSigning 使用。
	SigningProfile   json.RawMessage         `json:"signingProfile"`
	ExpectedVersions map[string]string       `json:"expectedVersions"`
	SystemProxy      nativeSystemProxy       `json:"systemProxy"`
	Settings         nativeResourceSettings  `json:"settings"`
	JobIDs           []string                `json:"jobIds"`
	Board            string                  `json:"board"`
	Entries          []nativeDownloadEpisode `json:"entries"`
	JobID            string                  `json:"jobId"`
	// LeaseHeld（0.8.47）只由 finalizeDownload 带上：调用方已经持有 `media`
	// 本地任务租约（正在做 HLS→MP4 重封装），此时允许它自己收尾，不受
	// mediaBusy 拦截；其他情况下 mediaBusy 仍保护正在被 FFmpeg 读取的分片。
	LeaseHeld bool   `json:"leaseHeld"`
	Command   string `json:"command"`
	Action    string `json:"action"`
	Directory string `json:"directory"`
	Source    string `json:"source"`
	Page      int    `json:"page"`
	Query     string `json:"query"`
	// SearchMode（0.9.5）：搜索方式。'remote'（默认/空值）远程优先，分片
	// 大站源远程失败时降级本地分片索引并提示；'local' 只搜本地缓存，
	// 不发起任何远程搜索请求。由 Dart 搜索框的「远程搜索 / 本地缓存」
	// 选择传入，见 normalizeSearchMode。
	SearchMode string `json:"searchMode"`
	// Television（0.9.5）TV 模式标记：分片拼音搜索驻留首字母键 blob，
	// 纯字母拼音词先查本地分片全量；手机模式不驻留、远程路径不变。
	Television bool   `json:"television"`
	Category   string `json:"category"`
	// Sort 是 Dart CatalogSort 名（source/name/season/date/heat/
	// views/score），空=默认。非法/站源不支持回落默认不报错，
	// 见 normalizeCatalogSort / effectiveCatalogSort。
	Sort     string      `json:"sort"`
	Drama    nativeDrama `json:"drama"`
	Chapter  Chapter     `json:"chapter"`
	Index    int         `json:"index"`
	Quality  int         `json:"quality"`
	Session  string      `json:"session"`
	Sequence int64       `json:"sequence"`
	Force    bool        `json:"force"`
	// Manual（封面手动刷新）：用户点了封面刷新按钮接管，cover action
	// 透传给封面链走手动预算；旧调用不带 = 自动。只对 cover 有意义。
	Manual bool `json:"manual"`
	// BypassCache（0.8.30）只由播放失败重试的 `resolveFresh` 带上：把这一集
	// 在进程内的红果片源短缓存作废，强制重新问上游。与 Force 分开 ——
	// Force 是 resolveOnline / 目录刷新的「别用已下载本地文件 / 别用目录缓存」，
	// 两者语义不同，不能互相代替。正常切集不带这个字段，仍然零请求命中缓存。
	BypassCache bool `json:"bypassCache"`
	// AllCategories 让 categories 返回**未截断**的完整分类表（0.8.24）。
	//
	// UI 的横向 chip 条只放得下 40 个分类（河马上游有 126 项），但抓目录时
	// 必须按全部分类各翻一遍才能补全剧库 —— 只抓 UI 暴露的那几十个，其余
	// 分类下的剧永远进不了快照，用户在本机点那些分类后反而比远端多。
	AllCategories bool `json:"allCategories"`
	// 弹幕（0.8.11）：按播放会话 + 时间窗拉取，见 app_danmaku.go。
	PlaybackSession string `json:"playbackSession"`
	StartMS         int64  `json:"startMs"`
	DurationMS      int64  `json:"durationMs"`
	// 弹幕（0.8.19）：`DanmakuID` 是红果的视频 id（`nativePlan.DanmakuID`）。
	// 带上它以后弹幕**不再依赖播放会话还活着** —— 会话被预载/预缓存顶掉、
	// 或超过 12 小时过期，弹幕照样能取。详见 app_danmaku.go。
	DanmakuID string `json:"danmakuId"`
	// 剧集快照（0.8.19）：`CatalogSources` 是用户当前启用的站源。
	// 整份快照 12 个站源约 8 MB，只开红果的用户只需要 1.9 MB，
	// 所以按这个列表过滤后再下载。留空表示"全都要"。
	CatalogSources []string `json:"catalogSources"`
	CatalogParts   []string `json:"catalogParts"`
	// 预缓存（0.8.12）：`Entry` 是已预载好的本机播放地址，`Budget` 是
	// 本次允许写入磁盘的字节数，`Limit` 是缓存容量上限，见 app_precache.go。
	// `ReuseSession` 用来复用已预载的播放会话 —— 不能复用 `Session` 字段，
	// 那个字段被读请求的"调用方标识"占用了（`_read` 会覆盖它）。
	Entry        string `json:"entry"`
	ReuseSession string `json:"reuseSession"`
	Budget       int64  `json:"budget"`
	Limit        int64  `json:"limit"`
}

type nativeCatalogResult struct {
	Items       []nativeDrama `json:"items"`
	Total       int           `json:"total,omitempty"`
	HasMore     bool          `json:"hasMore"`
	Page        int           `json:"page"`
	Warning     string        `json:"warning,omitempty"`
	LocalSearch bool          `json:"localSearch"`
	Fresh       bool          `json:"fresh"`
	hongguo     *hongguoCatalogState
	saveError   error
}

type nativePlan struct {
	ExpiresAt       int64             `json:"expiresAt,omitempty"`
	PrefetchedBytes int64             `json:"prefetchedBytes,omitempty"`
	Local           bool              `json:"local"`
	URL             string            `json:"url"`
	Headers         map[string]string `json:"headers"`
	Key             string            `json:"decryptionKey,omitempty"`
	Quality         int               `json:"quality"`
	Qualities       []int             `json:"qualities"`
	Session         string            `json:"session,omitempty"`
	RouteIndex      int               `json:"routeIndex"`
	RouteCount      int               `json:"routeCount"`
	// 弹幕（0.8.11）：只有红果能给出这个 id，其余站源为空，前端据此隐藏弹幕入口。
	DanmakuID string `json:"danmakuId,omitempty"`
	// Source 标记取流通道（仅红果）："app" / "web"，前端据此在界面上区分来源。
	Source string `json:"source,omitempty"`
}

type nativeEngine struct {
	lanMu           sync.Mutex
	lan             *nativeLANServer
	settingsMu      sync.Mutex
	settings        nativeResourceSettings
	readMu          sync.Mutex
	reads           map[string]nativeReadRequest
	readCount       int
	work            map[string]bool
	downloads       *nativeDownloads
	downloader      *Downloader
	directory       string
	mu              sync.Mutex
	catalogs        map[string][]nativeDrama
	catalogStates   map[string]nativeCatalogState
	categoryOptions map[string][]nativeCategory
	// categoryStale：旧版（v<4）静态分类菜单保留作兜底、待动态菜单
	// 拉取成功后替换的站源集合。
	categoryStale    map[string]bool
	hongguoCatalog   *hongguoCatalogState
	recommendations  map[string]nativeRecommendationState
	catalogSaveError error
	catalogIndex     map[string]catalogIndexEntry
	// 分片源落盘存储：只驻留当前源的轻量索引，见 app_shard_store.go。
	shardMu         sync.Mutex
	shardCache      *shardIndexCache
	sourceSaveError error
	covers          *nativeCoverCache
	// 播放分片的磁盘缓存（0.8.12），引擎级持有：设置页要在**没播过任何东西**
	// 的情况下也能读到占用与上限，所以不能挂在懒创建的流服务上。
	media     *nativeMediaCache
	stream    *nativeStreamServer
	playbacks map[string]nativePlaybackChoice
	// 弹幕坐标登记表（0.8.19）：key = 红果视频 id。
	//
	// 以前弹幕只认 `playbacks[session]`，会话被预载/预缓存挤掉（上限 8 个）
	// 或过期（12 小时）就报"播放会话已过期"，用户看到的就是"弹幕没了"。
	// 这里单独按视频 id 记一份坐标，与会话生命周期彻底解耦。
	danmakuTargets   map[string]nativeDanmakuTarget
	playbackMu       sync.Mutex
	playbackSequence int64
	playbackCancel   context.CancelFunc
	// 快照同步进度（atomic，catalogSnapshotProgress 查询）与统一
	// 下载引擎（线路吞吐/熔断状态）；catalogDiskWrites 计剧库落盘
	// 次数，验证整轮同步只落盘一次。
	snapshotProgress  catalogSnapshotProgressState
	fetchMu           sync.Mutex
	fetchEngine       *downloadEngine
	catalogDiskWrites atomic.Int64
	sourceTasks       map[string]*nativeSourceTask
	sourceRecords     map[string]nativeSourceRecord
	sourceCatalogMu   sync.Mutex
	sourceCatalogs    map[string]chan struct{}
}

var nativeState struct {
	sync.Mutex
	engine *nativeEngine
}

func nativeText(value any) string {
	switch v := value.(type) {
	case string:
		return strings.TrimSpace(v)
	case map[string]any:
		for _, key := range []string{"url", "src", "cover", "image", "pic"} {
			if text := nativeText(v[key]); text != "" {
				return text
			}
		}
	case []any:
		for _, entry := range v {
			if text := nativeText(entry); text != "" {
				return text
			}
		}
	case json.Number:
		return string(v)
	case float64:
		return strconv.Itoa(int(v))
	case int:
		return strconv.Itoa(v)
	}
	return ""
}

func nativeNormalize(drama Drama) nativeDrama {
	cover := ""
	for _, value := range []any{drama.Cover, drama.CoverURL, drama.CoverURLSnake, drama.Image, drama.ImageURL, drama.ImageURLSnake, drama.Img, drama.Pic, drama.Picture, drama.Poster, drama.Thumb, drama.Thumbnail} {
		candidate := nativeText(value)
		if strings.HasPrefix(candidate, "//") {
			candidate = "https:" + candidate
		}
		if isProviderHTTPMediaURL(candidate) {
			cover = candidate
			break
		}
	}
	episodes := 0
	for _, value := range []any{drama.TotalEpisode, drama.TotalEpisodeSnake, drama.EpisodeCount, drama.EpisodeCountSnake,
		drama.ChapterCount, drama.ChapterCountSnake, drama.Total, drama.Episodes,
		drama.EpisodeNum, drama.EpisodeNumSnake, drama.TotalEpisodes, drama.TotalEpisodesSnake} {
		if count := nativeEpisodeCount(value); count > episodes {
			episodes = count
		}
	}
	source, sourceID, _ := splitProviderDramaID(drama.ID)
	return nativeDrama{MetadataSchema: 1, ID: drama.ID, Source: source, SourceID: sourceID, Title: drama.DisplayTitle(),
		Description: firstNonEmpty(drama.Desc, drama.Intro), Cover: cover, Episodes: episodes,
		Category: nativeDramaCategory(drama), VIP: drama.VIP,
		Heat: drama.Heat, Views: drama.Views, Score: drama.Score, Remark: drama.Remark,
		OnlineDate: providerReleaseDate(drama.OnlineDate),
		Tags:       append([]string(nil), drama.Tags...), ReleaseStatus: drama.ReleaseStatus, PlayURL: drama.PlayURL}
}

// nativeEpisodeCount 从"集数"候选字段里取集数（0.8.10 第三批）。
//
// 用户反馈"有几个源不支持共 X 集展示"。排查下来这些源并不是没给集数，
// 而是给的不是纯数字：`更新至80集`、`共 80 集`、`全80话`、`80集全`、
// `80`（字符串）、`80.0`（浮点）都有。原来一律 `strconv.Atoi`，
// 只要带一个汉字就归零，卡片上于是没有"共 X 集"。
//
// 这里先按纯数字解析，失败再取**第一段连续数字**；完全没有数字时返回 0。
// 只对集数候选字段调用，不会把标题里的年份误当集数。
func nativeEpisodeCount(value any) int {
	text := strings.TrimSpace(nativeText(value))
	if text == "" {
		return 0
	}
	if count, err := strconv.Atoi(text); err == nil {
		return max(count, 0)
	}
	start := -1
	for index := 0; index < len(text); index++ {
		digit := text[index] >= '0' && text[index] <= '9'
		if digit {
			if start < 0 {
				start = index
			}
			continue
		}
		if start >= 0 {
			if count, err := strconv.Atoi(text[start:index]); err == nil && count > 0 {
				return count
			}
			start = -1
		}
	}
	if start >= 0 {
		if count, err := strconv.Atoi(text[start:]); err == nil && count > 0 {
			return count
		}
	}
	return 0
}

func nativeDramaCategory(drama Drama) string {
	category := firstNonEmpty(drama.CategoryName, drama.CategoryNameSnake, drama.TypeName, drama.TypeNameSnake, drama.SortName, drama.SortNameSnake, drama.Category)
	if category != "" {
		return category
	}
	switch drama.ChannelName {
	case "真人剧", "短剧", "漫剧", "AI 剧", "AI剧", "AI 短剧", "AI 漫剧", "AI 换脸", "AI 魔改":
		return drama.ChannelName
	}
	return ""
}

func newNativeEngine(directory string) (*nativeEngine, error) {
	// Go 堆软上限：大库常驻时代峰值冲到 GB 级被系统杀进程；
	// 分片落盘后常驻已降到单源轻量索引量级，上限让 GC 提前回收
	// 同步/解码的瞬时大对象，而不是等系统低内存杀。采集工具不设。
	if !catalogDumpNoDiskWrite() {
		debug.SetMemoryLimit(512 << 20)
	}
	if !filepath.IsAbs(directory) {
		return nil, errors.New("应用数据目录无效")
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	cfg := defaultConfig()
	cfg.dataDir = directory
	router := &proxyRouter{}
	d := &Downloader{cfg: cfg, providerHosts: map[string]string{}, proxyRouter: router,
		limiter: newRequestLimiter(3, 250*time.Millisecond), diagnostics: newDiagnosticLog(directory)}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	transport.MaxIdleConnsPerHost = 8
	transport.ResponseHeaderTimeout = 20 * time.Second
	// 0.8.10：显式给 DialContext，才能在"这条链路 IPv6 被 RST"时按请求退回 IPv4
	// （香蕉站源的典型症状）。不设置时上下文拿不到，没法按请求区分。
	transport.DialContext = newForceableDialer()
	transport.Proxy = router.proxy
	cdn := newCDNTransport(transport, newDNSResolver(transport))
	d.client = &http.Client{Transport: newHuangguoBrowserTransport(cdn, d), Timeout: 45 * time.Second,
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("站源重定向次数过多")
			}
			if len(via) > 0 && !strings.EqualFold(request.URL.Host, via[0].URL.Host) {
				request.Header.Del("X-Preview-Token")
			}
			return nil
		}}
	engine := &nativeEngine{downloader: d, directory: directory, catalogs: map[string][]nativeDrama{}, catalogStates: map[string]nativeCatalogState{}}
	d.rankingLibrary = func(source string) []nativeDrama {
		engine.mu.Lock()
		defer engine.mu.Unlock()
		return append([]nativeDrama{}, engine.catalogs[source]...)
	}
	engine.loadResourceSettings()
	d.loadRankingCache()
	engine.loadCatalogCache()
	engine.loadSourceRecords()
	engine.covers = newNativeCoverCache(directory, d)
	engine.media = newNativeMediaCache(directory)
	engine.downloads = newNativeDownloads(engine)
	return engine, nil
}

// mediaCache 取引擎级的分片磁盘缓存，没初始化时按需补上
// （单测里会直接构造 `nativeEngine`，不走 `newNativeEngine`）。
func (engine *nativeEngine) mediaCache() *nativeMediaCache {
	engine.mu.Lock()
	defer engine.mu.Unlock()
	if engine.media == nil {
		engine.media = newNativeMediaCache(engine.directory)
	}
	return engine.media
}

func NativeRequest(raw string) (result string) {
	defer func() {
		if recover() != nil {
			result = `{"ok":false,"error":"本地核心处理失败，请重试"}`
		}
	}()
	var input nativeInput
	if len(raw) > 1<<20 || json.Unmarshal([]byte(raw), &input) != nil {
		return `{"ok":false,"error":"请求格式无效"}`
	}
	data, err := nativeDispatch(input)
	envelope := map[string]any{"ok": err == nil}
	if err != nil {
		envelope["error"] = publicError(err).Error()
		if errors.Is(err, errNativeLocalFile) {
			envelope["code"] = "local_media"
		}
		// 0.8.22：把"这次没取到片源"单列出来。
		//
		// 这类失败绝大多数是瞬时的（服务端某一发降级，用户点重试立刻就好），
		// 前端据此**自己静默重来一次**，而不是先把错误亮给用户、再让他点。
		// 判据只看哨兵值 —— 真的下架 / 设备注册失败不会命中这里，
		// 那两种照旧直接报错。
		if errors.Is(err, errNativeMediaTransient) {
			envelope["code"] = "media_transient"
		}
		var backoff *requestBackoff
		if errors.As(err, &backoff) {
			envelope["code"] = "source_blocked"
			envelope["retryAt"] = backoff.until
		}
		source := canonicalProviderSource(input.Source)
		if source == "" {
			source = sourceFromDramaID(input.Drama.ID)
		}
		if !errors.Is(err, context.Canceled) && (input.Action == "catalog" || input.Action == "detail" || input.Action == "resolve") {
			nativeState.Lock()
			engine := nativeState.engine
			nativeState.Unlock()
			if engine != nil && nativeSourceAvailable(source) {
				engine.changeSourceRecord(source, func(record *nativeSourceRecord) {
					record.Error = publicError(err).Error()
					if backoff != nil {
						record.RetryAt = backoff.until
					}
					if !record.Running {
						record.Stage, record.FinishedAt = "访问失败", time.Now()
					}
				})
			}
		}
	} else {
		envelope["data"] = data
	}
	body, marshalErr := json.Marshal(envelope)
	if marshalErr != nil {
		return `{"ok":false,"error":"无法读取站源返回的数据"}`
	}
	return string(body)
}

// nativeDispatchDuration 是每个动作的 dispatch 层总时长。快照整轮预算
// 400s（catalogSnapshotTotalTimeout），dispatch 必须给足 420s；旧默认
// 60s 会把同步在总预算前掐断，且首因被吞，用户只看到无具体错误的失败。
func nativeDispatchDuration(action string) time.Duration {
	switch action {
	case "syncCatalogSnapshot":
		return 1260 * time.Second
	case "moveDownloads":
		return 10 * time.Minute
	case "preload":
		return 15 * time.Second
	case "precache":
		// 整集预缓存要下几十 MB，给足时间；用户切走时由 `cancelPrecache` 中断。
		return 3 * time.Minute
	case "danmaku":
		// 弹幕是"当下就要"的数据：一个 30 秒窗口的弹幕晚到 20 秒已经没有意义，
		// 与其让它拖满 60 秒、期间一直占着请求名额，不如早点失败让前端重试。
		return 20 * time.Second
	case "cover", "prepareCover":
		return 35 * time.Second
	default:
		return 60 * time.Second
	}
}

func nativeDispatch(input nativeInput) (any, error) {
	if err := nativeAuthorizeInput(input); err != nil {
		return nil, err
	}
	nativeState.Lock()
	if input.Action == "initialize" {
		if nativeState.engine == nil {
			engine, err := newNativeEngine(input.Directory)
			if err != nil {
				nativeState.Unlock()
				return nil, err
			}
			nativeState.engine = engine
		}
		nativeState.Unlock()
		return map[string]any{"version": "0.2.16", "standalone": true, "allSources": buildAllSources == "true"}, nil
	}
	engine := nativeState.engine
	nativeState.Unlock()
	if engine == nil {
		return nil, errors.New("应用核心尚未就绪，请重新打开应用")
	}
	ctx, cancel := context.WithTimeout(context.Background(), nativeDispatchDuration(input.Action))
	defer cancel()
	// 0.8.21：弹幕也登记成"可取消的读请求"。
	//
	// 以前 `danmaku` 不在这里，前端 `cancelDanmaku()` 到原生侧找不到对应会话，
	// 取消是空操作 —— 用户拖动进度条 / 连切几集之后，旧窗口的请求还在跑，
	// 新的窗口请求只能排队等同一把站源闸门，表现出来就是"弹幕半天不出来"。
	// 登记之后：同一会话来了更大的 sequence 会先取消上一发，用户退出时也能
	// 真正停下来。
	// 弹幕只在**带了请求标记**时才登记（老调用方 / 单测不传 session，
	// 直接走不可取消的路径，行为与以前一致）。
	cancelableDanmaku := input.Action == "danmaku" && input.Session != "" && input.Sequence > 0
	if input.Action == "preload" || input.Action == "precache" || input.Action == "prepareHandoff" || cancelableDanmaku || input.Session != "" && (input.Action == "catalog" || input.Action == "categories" || input.Action == "suggestions" || input.Action == "recommendations" || input.Action == "metadata") {
		work, finish, err := engine.beginRead(ctx, input)
		if err != nil {
			return nil, err
		}
		defer finish()
		ctx = work
	}
	switch input.Action {
	case "configureHongguoSigning":
		name, err := engine.configureHongguoSigning(input.SigningProfile)
		if err != nil {
			return nil, err
		}
		return map[string]any{"active": name, "status": hongguoSigningStatus()}, nil
	case "hongguoSigningStatus":
		return hongguoSigningStatus(), nil
	case "lan":
		return engine.nativeLAN(ctx, input.Command, input.LAN)
	case "updateSystemProxy":
		return true, engine.updateSystemProxy(input.SystemProxy)
	case "resourceSettings":
		return engine.resourceSettings(), nil
	case "saveResourceSettings":
		return engine.saveResourceSettings(input.Settings)
	case "controlDownloadBatch":
		return engine.downloads.controlBatchExpected(ctx, input.JobIDs, input.Command, input.ExpectedVersions)
	case "preload":
		return engine.nativePreload(ctx, input)
	case "precache":
		// 0.8.12：把整集分片落到磁盘，见 app_precache.go。
		return engine.nativePrecache(ctx, input)
	case "mediaCacheStats":
		return engine.nativeMediaCacheStats(), nil
	case "clearMediaCache":
		return engine.nativeClearMediaCache(), nil
	case "setMediaCacheLimit":
		return engine.nativeSetMediaCacheLimit(input.Limit), nil
	case "clearSourceLocalData":
		return engine.clearSourceLocalData(input.Source), nil
	case "prepareHandoff":
		return engine.nativeResolve(ctx, input)
	case "cancelRead":
		engine.cancelRead(input)
		return true, nil
	case "recommendations":
		return engine.nativeRecommendations(ctx, input)
	case "cachedRecommendations":
		return engine.cachedRecommendations(input.Category)
	case "rankingBoards":
		boards := []rankingBoard{}
		for _, board := range rankingBoards {
			if nativeSourceAvailable(board.Source) {
				boards = append(boards, board)
			}
		}
		return map[string]any{"items": boards}, nil
	case "rankings":
		return engine.nativeRanking(ctx, input)
	case "suggestions":
		items, err := engine.suggestions(ctx, input.Query)
		return map[string]any{"items": items}, err
	case "downloadDirectory":
		engine.downloads.mu.Lock()
		root := engine.downloads.root
		engine.downloads.mu.Unlock()
		return map[string]string{"directory": root}, nil
	case "storage":
		return engine.storage()
	case "moveDownloads":
		return true, engine.moveDownloads(ctx, input.Directory)
	case "workLease":
		count, err := engine.workLease(input.JobID, input.Command)
		return map[string]int{"count": count}, err
	case "downloads":
		jobs, err := engine.downloads.snapshot()
		return map[string]any{"jobs": jobs}, err
	case "enqueueDownloads":
		added, err := engine.downloads.enqueueContext(ctx, input)
		return map[string]int{"added": added}, err
	case "controlDownloads":
		return true, engine.downloads.control(input.JobID, input.Command)
	case "finalizeDownload":
		// 0.8.47：Dart 侧把 HLS 分片合并成 media.mp4 后，在这里替换记录并清理分片。
		job, err := engine.downloads.finalizeMedia(input.JobID, input.ExpectedVersions[input.JobID], input.LeaseHeld)
		return map[string]any{"job": job}, err
	case "localPlayback":
		plan, _, err := engine.downloads.localPlan(input.Drama.ID, input.Index)
		return plan, err
	case "catalog":
		return engine.nativeCatalog(ctx, input)
	case "syncCatalogSnapshot":
		// 剧集快照（0.8.19）：优先吃仓库 catalog 分支的加密快照，
		// 冷启动不必等一轮现场抓取。返回 true 表示这次真的灌进了新数据。
		// `CatalogSources` 是用户当前启用的站源，只下载这些，省流量。
		// Force = 强制重新同步：绕过版本/sha/条数判定整份重灌。
		return engine.syncCatalogSnapshotParts(ctx, input.CatalogSources, input.Force, input.CatalogParts)
	case "catalogSnapshotProgress":
		// 同步进度查询：done/total 按站源，bytes/totalBytes 为真实字节。
		return engine.catalogSnapshotProgress(), nil
	case "catalogSnapshotInfo":
		// 剧集快照索引摘要（0.8.20）：只读 index.json，给「同步远程数据源」
		// 按钮显示远端数据的同步时间与规模，不下载任何站源文件。
		return engine.nativeCatalogSnapshotInfo(ctx)
	case "stage":
		return engine.nativeStage(input.Source), nil
	case "cached":
		if !validNativeCategory(canonicalProviderSource(input.Source), input.Category) {
			return nil, errors.New("内容分类无效")
		}
		if isShardCacheSource(input.Source) && engine.shardLocalFirstEnabled(input.Source) {
			if local, ok := engine.localShardCatalog(canonicalProviderSource(input.Source),
				strings.TrimSpace(input.Category), "", normalizeCatalogSort(input.Sort), max(1, input.Page)); ok {
				return local, nil
			}
		}
		return engine.nativeCachedPage(nativeCatalogKey(input.Source, input.Category, input.Sort), input.Page), nil
	case "categories":
		items, err := engine.nativeCategoriesFull(ctx, input.Source, input.Force, input.AllCategories)
		return map[string]any{"items": items}, err
	case "sourceStatus":
		return engine.sourceStatus(input.Source), nil
	case "sourceJob":
		return engine.startSourceTask(input.Source, input.Command, input.Drama)
	case "cancelSourceJob":
		return engine.cancelSourceTask(input.Source), nil
	case "cancelCovers":
		engine.covers.cancelExcept(input.CatalogSources)
		return true, nil
	case "cover":
		return engine.loadCover(ctx, input.Drama, input.Force, input.Manual)
	case "prepareCover":
		return engine.prepareCover(ctx, input.Drama)
	case "detail":
		return engine.nativeDetail(ctx, input.Drama, input.Force)
	case "metadata":
		return engine.nativeMetadata(ctx, input.Drama)
	case "resolve", "fallback":
		playback, finish, err := engine.nativeBeginPlayback(ctx, input.Sequence)
		if err != nil {
			return nil, err
		}
		defer finish()
		if input.Action == "fallback" {
			return engine.nativeNextPlayback(playback, input.Session)
		}
		return engine.nativeResolve(playback, input)
	case "cancelPlayback":
		engine.nativeCancelPlayback(input.Sequence)
		return true, nil
	case "release":
		engine.nativeReleasePlayback(input.Session)
		return true, nil
	case "danmaku":
		// 0.8.11：按播放会话 + 时间窗拉红果弹幕，见 app_danmaku.go。
		return engine.nativeDanmaku(ctx, input)
	default:
		return nil, errors.New("不支持的应用操作")
	}
}

// nativeCatalog 是目录拉取的统一入口，负责处理 host 级退避（0.8.10）。
//
// 用户反馈：红果源偶发一直转圈不可播放，手机下拉刷新一直提示"查找新剧"
// 但永远不成功，去设置里点一次「检查链接」就好了。
//
// 根因是限流器：请求被 Cloudflare / 403 拦过一次后，会给该 host 挂上
// 最长 30 分钟的退避，此后所有普通请求**在 acquire 阶段就直接失败**，
// 客户端看到的只有一个不会结束的转圈。「检查链接」能救回来，是因为它带
// Force 并重新竞速镜像，天然绕开了被退避的 host。
//
// 现在三件事保证这种状态不会长期存在：
//  1. Force（下拉刷新 / 重试 / 检查链接）先清退避，等价于"重新试一次"；
//  2. 普通请求失败后**自动清退避并重试一次**，不必等用户去设置里点检查；
//  3. 重试只做一次，站源真挂了也不会把请求量翻倍。
//
// 第 2 条是 0.8.10 第二批反馈补的：用户澄清"红果不是永远失败，只是有时候
// 会失败，失败后一直卡着"。只对退避类失败重试覆盖不到真正偶发的超时 /
// 连接重置，而那正是"有时候"的主要来源 —— 「检查链接」之所以能救，
// 本质上就是"清退避 + 重新走一遍"，这里把同样的动作补到普通目录加载上。
func (engine *nativeEngine) nativeCatalog(ctx context.Context, input nativeInput) (nativeCatalogResult, error) {
	ctx = withProxySource(ctx, input.Source)
	limiter := engine.downloader.limiter
	if input.Force && limiter != nil {
		limiter.clearBackoffs()
	}
	result, err := engine.nativeCatalogOnce(ctx, input)
	if err == nil {
		return result, nil
	}
	// 用户已经离开 / 上下文到期时不再重试，避免白白多打一轮请求。
	if limiter == nil || ctx.Err() != nil {
		return engine.remoteSearchFallback(input, result, err)
	}
	limiter.clearBackoffs()
	result, err = engine.nativeCatalogOnce(ctx, input)
	if err != nil {
		return engine.remoteSearchFallback(input, result, err)
	}
	return result, nil
}

const (
	// searchModeRemote 远程优先：具备在线搜索能力的站源一律请求站源接口，
	// 分片大站源远程失败时降级本地分片索引（带 warning 提示）。
	searchModeRemote = "remote"
	// searchModeLocal 仅本地缓存：搜索只查本地分片索引 / 本地剧库，不联网。
	searchModeLocal = "local"
	// localSearchEmptyWarning 本地缓存搜索无命中时的提示，引导用户切回远程。
	localSearchEmptyWarning = "本地缓存中没有匹配内容，可切换到远程搜索"
)

func normalizeSearchMode(value string) string {
	if strings.EqualFold(strings.TrimSpace(value), searchModeLocal) {
		return searchModeLocal
	}
	return searchModeRemote
}

// remoteSearchFallback 远程搜索失败时的兜底：只有「远程搜索」方式下的
// 分片大站源会降级到本地分片索引，并在结果里明确提示已用本地缓存；
// 本地模式不会走到这里（本地模式不发起远程请求），非分片源维持原样
// 直接报错，不拿有界本地缓存冒充搜索结果。
func (engine *nativeEngine) remoteSearchFallback(input nativeInput, result nativeCatalogResult, err error) (nativeCatalogResult, error) {
	source := canonicalProviderSource(input.Source)
	query := strings.TrimSpace(input.Query)
	if query == "" ||
		normalizeSearchMode(input.SearchMode) != searchModeRemote ||
		!isShardCacheSource(source) ||
		!engine.shardLocalFirstEnabled(source) {
		return result, err
	}
	local, ok := engine.localShardCatalogTV(source, input.Category, query, input.Sort, max(1, input.Page), input.Television)
	if !ok {
		return result, err
	}
	local.LocalSearch = true
	local.Warning = "远程搜索失败，已显示本地缓存结果"
	return local, nil
}

// localLibrarySearch 在本地剧库里按关键词过滤标题 / 简介 / 标签。
// 用于没有在线搜索能力的站源（remote 模式）和「本地缓存」搜索方式。
func (engine *nativeEngine) localLibrarySearch(source string, page int, query string) nativeCatalogResult {
	engine.mu.Lock()
	items := append([]nativeDrama{}, engine.catalogs[source]...)
	engine.mu.Unlock()
	result := nativeCatalogResult{
		Items: []nativeDrama{}, Page: max(1, page), LocalSearch: true,
	}
	for _, item := range items {
		text := hongguoSearchText(item.Title + " " + item.Description + " " + strings.Join(item.Tags, " "))
		matches := true
		for _, word := range strings.Fields(query) {
			matches = matches && strings.Contains(text, hongguoSearchText(word))
		}
		if matches {
			result.Items = append(result.Items, item)
		}
	}
	result.Total = len(result.Items)
	return result
}

func (engine *nativeEngine) nativeCatalogOnce(ctx context.Context, input nativeInput) (nativeCatalogResult, error) {
	source := canonicalProviderSource(input.Source)
	if !isHuangguoProviderSource(source) {
		return nativeCatalogResult{}, errors.New("请选择有效站源")
	}
	category := strings.TrimSpace(input.Category)
	if !validNativeCategory(source, category) {
		return nativeCatalogResult{}, errors.New("内容分类无效")
	}
	sort := normalizeCatalogSort(input.Sort)
	cacheKey := nativeCatalogKey(source, category, sort)
	if err := ctx.Err(); err != nil {
		return nativeCatalogResult{}, err
	}
	page := max(1, input.Page)
	query := strings.TrimSpace(input.Query)
	searchMode := normalizeSearchMode(input.SearchMode)
	if query == "" {
		if retried, err := engine.retryCatalogSave(); retried {
			cached := engine.nativeCachedPage(cacheKey, page)
			if err != nil || len(cached.Items) > 0 {
				return cached, nil
			}
		}
	}
	// 全站分片缓存本地优先：已下载分片目录浏览（query 为空）与「本地缓存」
	// 搜索方式吃缓存；「远程搜索」方式下关键词搜索不走本地优先，直接在线
	// 请求站源，远程失败再由 nativeCatalog 的 remoteSearchFallback 降级。
	if (!input.Force || searchMode == searchModeLocal) && isShardCacheSource(source) && engine.shardLocalFirstEnabled(source) {
		// TV 拼音词远程接口不支持（wd=cs 基本 0 命中），先查本地分片
		// 全量首字母键，命中直接返回；本地无命中再走原远程路径（英文
		// 标题等），手机远程搜索路径不变。
		if input.Television && query != "" && searchMode == searchModeRemote &&
			isPinyinQueryWord(strings.ToLower(query)) {
			if local, ok := engine.localShardCatalogTV(source, category, query, sort, page, true); ok && local.Total > 0 {
				return local, nil
			}
		}
		if query == "" || searchMode == searchModeLocal {
			if local, ok := engine.localShardCatalogTV(source, category, query, sort, page, input.Television); ok {
				if query == "" {
					engine.maybeBackgroundRefreshCatalog(input)
				} else if len(local.Items) == 0 {
					local.Warning = localSearchEmptyWarning
				}
				return local, nil
			}
			if searchMode == searchModeLocal {
				return nativeCatalogResult{
					Items: []nativeDrama{}, Page: page, LocalSearch: true,
					Warning: localSearchEmptyWarning,
				}, nil
			}
		}
	}
	// 「本地缓存」搜索方式：不联网，只搜本地剧库（分片索引已在上方处理）。
	if query != "" && searchMode == searchModeLocal {
		local := engine.localLibrarySearch(source, page, query)
		if len(local.Items) == 0 {
			local.Warning = localSearchEmptyWarning
		}
		return local, nil
	}
	// 缓存先行后台刷（统一全源）：第 1 页有本地缓存立即返回，
	// 不新鲜触发后台刷新合并，不阻塞首屏等网络；无缓存才在线。
	// 采集（catalogdump）必须逐页在线，不吃缓存先行。
	if query == "" && page == 1 && !input.Force && !catalogDumpNoDiskWrite() {
		if cached := engine.nativeCachedPage(cacheKey, page); len(cached.Items) > 0 {
			if !cached.Fresh {
				engine.maybeBackgroundRefreshCatalog(input)
				cached.Warning = ""
			}
			return cached, nil
		}
	}
	d := engine.downloader
	result := nativeCatalogResult{Items: []nativeDrama{}, Page: page}
	if query != "" && source == sourceHongguo {
		entry, err := d.searchHongguoDramas(ctx, query)
		if err != nil {
			return result, err
		}
		for _, drama := range entry.Dramas {
			result.Items = append(result.Items, nativeNormalize(drama))
		}
		result.Warning, result.Page = entry.Warning, 1
		// 0.8.19：红果的"综合搜索"（`/search/<关键词>` 的 SSR）已永久失效，
		// 现在只剩按剧名匹配。搜不到时给一句能指导下一步的话，
		// 而不是让用户对着空列表反复重试。
		if len(result.Items) == 0 && result.Warning == "" {
			result.Warning = "红果只支持按剧名匹配，换个更完整的剧名试试"
		} else if entry.Limited && result.Warning == "" {
			result.Warning = "已显示当前可获取的匹配结果，使用更完整的剧名可继续查找"
		}
		// 0.9.0：搜索结果自动纳入本地剧库缓存 —— 用户搜到就能在本地筛选
		// （标签 / 热度）里找到它，下次不联网也在。
		engine.cacheHongguoSearch(&result)
		return result, nil
	}
	if query != "" && source == sourceHuangju {
		items, more, err := d.fetchHuangjuCatalogPageSortBy(ctx, page, category, query, sort)
		if err != nil {
			return result, err
		}
		for _, drama := range items {
			result.Items = append(result.Items, nativeNormalize(drama))
		}
		result.HasMore = more
		return result, nil
	}
	if query != "" && source == sourceDuanju51 {
		items, more, err := d.fetchDuanju51CatalogPage(ctx, page, "", query)
		if err != nil {
			return result, err
		}
		for _, drama := range items {
			result.Items = append(result.Items, nativeNormalize(drama))
		}
		result.HasMore = more
		return result, nil
	}
	if query != "" && source == sourceYeguo {
		items, more, err := d.fetchYeguoCatalogPage(ctx, page, query)
		if err != nil {
			return result, err
		}
		for _, drama := range items {
			result.Items = append(result.Items, nativeNormalize(drama))
		}
		result.HasMore = more
		return result, nil
	}
	if query != "" && source == sourceXiangjiao {
		items, more, err := d.fetchXiangjiaoCatalogPage(ctx, page, query)
		if err != nil {
			return result, err
		}
		for _, drama := range items {
			result.Items = append(result.Items, nativeNormalize(drama))
		}
		result.HasMore = more
		return result, nil
	}
	if query != "" && source == sourceEZDMW {
		items, more, err := d.fetchEZDMWCatalogPage(ctx, page, "", query)
		if err != nil {
			return result, err
		}
		for _, drama := range items {
			result.Items = append(result.Items, nativeNormalize(drama))
		}
		result.HasMore = more
		return result, nil
	}
	// Giri动漫（2026-12）：搜索与分类参数可叠加，一起透传。
	if query != "" && source == sourceGiri {
		items, more, err := d.fetchGiriCatalogPageSort(ctx, page, category, query, sort)
		if err != nil {
			return result, err
		}
		for _, drama := range items {
			result.Items = append(result.Items, nativeNormalize(drama))
		}
		result.HasMore = more
		return result, nil
	}
	// 青空次元（0.8.15）：搜索走同一个目录接口，只是换路由与参数。
	if query != "" && source == sourceSorani {
		items, more, err := d.fetchSoraniCatalogPage(ctx, page, "", query)
		if err != nil {
			return result, err
		}
		for _, drama := range items {
			result.Items = append(result.Items, nativeNormalize(drama))
		}
		result.HasMore = more
		return result, nil
	}
	// 河马剧场（0.8.17）：搜索走站点的 /seo/video/6007，和分类目录是两条链路。
	if query != "" && source == sourceHema {
		items, more, err := d.fetchHemaCatalogPage(ctx, page, "", query)
		if err != nil {
			return result, err
		}
		for _, drama := range items {
			result.Items = append(result.Items, nativeNormalize(drama))
		}
		result.HasMore = more
		return result, nil
	}
	// 禁果（2026-12）：搜索走 /dramas?sort=latest&q=，与 HOME_FEED 目录分开。
	if query != "" && source == sourceJinguo {
		items, more, err := d.fetchJinguoCatalogPage(ctx, page, "", query)
		if err != nil {
			return result, err
		}
		for _, drama := range items {
			result.Items = append(result.Items, nativeNormalize(drama))
		}
		result.HasMore = more
		return result, nil
	}
	// 91短剧 / 热浪短剧（2026-12）：成人向，搜索走 /api/search/result。
	if query != "" && (source == source91DJ || source == sourceRelang) {
		items, more, err := d.fetchPlayletCatalogPage(ctx, source, page, "", query)
		if err != nil {
			return result, err
		}
		for _, drama := range items {
			result.Items = append(result.Items, nativeNormalize(drama))
		}
		result.HasMore = more
		return result, nil
	}
	// 2048AI（2026-12）：搜索走 /search?contentType=drama，与目录同一套 JSON。
	// 搜索一律在线：失败直接报错，不再回退本地缓存冒充搜索结果。
	if query != "" && source == sourceAI2048 {
		items, more, err := d.fetchAI2048CatalogPageSort(ctx, page, category, query, sort)
		if err != nil {
			return result, err
		}
		for _, drama := range items {
			result.Items = append(result.Items, nativeNormalize(drama))
		}
		result.HasMore = more
		return result, nil
	}
	// 黄果AI（2026-12）：搜索走 /api/search?q=，与目录同一套 JSON 卡片。
	if query != "" && source == sourceHuangguoAI {
		items, more, err := d.fetchHuangguoAISearchPage(ctx, page, query)
		if err != nil {
			return result, err
		}
		for _, drama := range items {
			result.Items = append(result.Items, nativeNormalize(drama))
		}
		result.HasMore = more
		return result, nil
	}
	if query != "" && source == sourceXigua {
		items, more, err := d.fetchXiguaSearchPage(ctx, page, query)
		if err != nil {
			return result, err
		}
		for _, drama := range items {
			result.Items = append(result.Items, nativeNormalize(drama))
		}
		result.HasMore = more
		return result, nil
	}
	if query != "" && source == sourceCloudFront {
		items, more, err := d.searchLegacyDramas(ctx, page, query)
		if err != nil {
			return result, err
		}
		for _, drama := range items {
			result.Items = append(result.Items, nativeNormalize(drama))
		}
		result.HasMore = more
		return result, nil
	}
	// 森林资源（2026-12）：MacCMS JSON 采集接口，搜索走 wd 参数，
	// 结果只按标题边界词过滤（分类白名单已删除，不再按分类过滤）。
	if query != "" {
		if _, found := maccmsAPIProfileFor(source); found {
			items, more, err := d.fetchMaccmsAPICatalogPage(ctx, source, page, category, query)
			if err != nil {
				return result, err
			}
			for _, drama := range items {
				result.Items = append(result.Items, nativeNormalize(drama))
			}
			result.HasMore = more
			return result, nil
		}
	}
	if query != "" {
		if profile, found := maccmsProfileFor(source); found && profile.SearchURL != nil {
			items, more, err := d.fetchMaccmsCatalogPage(ctx, source, page, query)
			if err != nil {
				return result, err
			}
			for _, drama := range items {
				result.Items = append(result.Items, nativeNormalize(drama))
			}
			result.HasMore = more
			return result, nil
		}
	}
	if query != "" {
		// 剩下的是没有在线搜索能力的站源（黄豆 / 网果 / 黄果剧场 / 黄果旧版）。
		// 这些站源保留离线搜索：在本地剧库里按关键词过滤标题 / 描述 / 标签
		// 返回，并标记 LocalSearch（2026-12 用户明确要求：没有搜索能力的
		// 站源仍保留离线搜索；有在线搜索能力的站源才一律走在线）。
		return engine.localLibrarySearch(source, page, query), nil
	}
	unlock, lockErr := engine.lockSourceCatalog(ctx, source)
	if lockErr != nil {
		return nativeCatalogResult{}, lockErr
	}
	defer unlock()
	if err := ctx.Err(); err != nil {
		return result, err
	}
	var items []Drama
	var err error
	switch source {
	case sourceHongguo:
		engine.mu.Lock()
		known := make(map[string]bool, len(engine.catalogs[cacheKey]))
		for _, drama := range engine.catalogs[cacheKey] {
			known[drama.ID] = true
		}
		engine.mu.Unlock()
		ctx = context.WithValue(ctx, libraryKnownKey{}, known)
		if page > 1 {
			ctx = context.WithValue(ctx, libraryMoreKey{}, true)
		}
		items, err = d.fetchHongguoAppCatalogCategory(ctx, category, sort)
		state := d.hongguoCatalogSnapshot()
		result.hongguo = state
		result.HasMore = hongguoCatalogHasMore(state)
		if category != "" && state != nil {
			result.HasMore = !state.Feeds[hongguoFeedKey(category, category, sort)].Exhausted
		}
		if len(items) == 0 && err != nil && ctx.Err() == nil && (category == "" || category == "short_play") {
			var totalPages int
			items, totalPages, err = d.fetchHongguoCategoryPage(ctx, "real-drama?page="+strconv.Itoa(page), "真人剧")
			result.HasMore = page < totalPages
		}
	case sourceHuangdou:
		client := newHuangdouAPIClient(d)
		// 黄豆的 `/drama/list` 有**硬性流量上限**：单排序最多服务到第 100 页
		// （要第 101 页它把 page 夹回 100，返回的还是那 30 条），30 条/页
		// ⇒ 3000 部。而 `category` 参数会被服务端**忽略**（传任何值都回同一批），
		// 只有 `order` 真的改排序：实测三种排序各自 3000 条、两两不同，
		// 并集 5000 条 —— 快照原来只有 3000，缺 40%。
		//
		// 所以用 `order:` 前缀把排序编码进 category，让 catalogdump 能像
		// 分类那样遍历多个排序取并集（它与分类走同一条 `source|category` 路径）。
		order := huangdouOrderFor(category, sort)
		params := map[string]any{"page": strconv.Itoa(page), "page_size": "30"}
		if order != "" {
			params["order"] = order
		}
		var decoded any
		err = client.call(ctx, "/drama/list", params, &decoded)
		if err == nil {
			rows := huangdouList(decoded)
			for _, row := range rows {
				if drama := huangdouDramaFromMap(row); drama.ID != "" {
					items = append(items, drama)
				}
			}
			result.HasMore = len(rows) >= 30
		}
	case sourceHuangguoAI:
		items, result.HasMore, err = d.fetchHuangguoAICatalogPageSort(ctx, page, category, sort)
	case sourceXigua:
		items, result.HasMore, err = d.fetchXiguaCatalogPageSort(ctx, page, category, sort)
	case sourceHuangju:
		items, result.HasMore, err = d.fetchHuangjuCatalogPageSortBy(ctx, page, category, "", sort)
	case sourceDuanju51:
		items, result.HasMore, err = d.fetchDuanju51CatalogPage(ctx, page, category, "")
	case sourceYeguo:
		items, result.HasMore, err = d.fetchYeguoCatalogPageSort(ctx, page, "", sort)
	case sourceXiangjiao:
		items, result.HasMore, err = d.fetchXiangjiaoCatalogPage(ctx, page, "")
	case sourceEZDMW:
		items, result.HasMore, err = d.fetchEZDMWCatalogPage(ctx, page, category, "")
	case sourceSorani:
		items, result.HasMore, err = d.fetchSoraniCatalogPage(ctx, page, category, "")
	case sourceGiri:
		items, result.HasMore, err = d.fetchGiriCatalogPageSort(ctx, page, category, "", sort)
	case sourceHema:
		items, result.HasMore, err = d.fetchHemaCatalogPage(ctx, page, category, "")
	case sourceJinguo:
		items, result.HasMore, err = d.fetchJinguoCatalogPage(ctx, page, category, "")
	case sourceAI2048:
		items, result.HasMore, err = d.fetchAI2048CatalogPageSort(ctx, page, category, "", sort)
	case source91DJ, sourceRelang:
		items, result.HasMore, err = d.fetchPlayletCatalogPageSort(ctx, source, page, category, "", sort)
	case sourceSenlin, source155, sourceNaixx, sourceChangzhang, sourceHeitao, sourceModu, sourceModuR18, sourceTaohua, source91MD, sourceShayu:
		items, result.HasMore, err = d.fetchMaccmsAPICatalogPage(ctx, source, page, category, "")
	case sourceHuaguo, sourceWangguo, sourceFaguo, sourceWuguo,
		sourceMxdm, sourceJcydm:
		items, result.HasMore, err = d.fetchMaccmsCatalogPage(ctx, source, page, "")
	case sourceHuangguoVideo:
		address := fmt.Sprintf("%s/videos?page=%d", d.providerBaseURL(source), page)
		if category != "" {
			address += "&category=" + url.QueryEscape(category)
		}
		var body string
		body, err = d.fetchProviderText(ctx, address, d.providerBaseURL(source)+"/")
		if err == nil {
			items = parseHuangguoVideoCards(body, address)
		}
		result.HasMore = len(items) >= 20
	case sourceCloudFront:
		items, result.HasMore, err = d.fetchLegacyCatalogCategoryPage(ctx, page, category)
	}
	if err != nil && len(items) == 0 {
		if cached, found := engine.localCachedFallback(source, category, sort, "", page); found {
			return cached, nil
		}
		return result, err
	}
	if len(items) == 0 && page == 1 && source != sourceHuangju {
		return result, errors.New("站源暂未返回剧集，请稍后刷新")
	}
	if err != nil {
		result.Warning = publicError(err).Error()
	}
	seen := map[string]bool{}
	for _, drama := range items {
		if drama.ID == "" || seen[drama.ID] {
			continue
		}
		seen[drama.ID] = true
		result.Items = append(result.Items, nativeNormalize(drama))
	}
	engine.saveCatalogCache(cacheKey, &result)
	return result, nil
}

func (engine *nativeEngine) nativeDetail(ctx context.Context, drama nativeDrama, force ...bool) (any, error) {
	forceRefresh := len(force) > 0 && force[0]
	source, sourceID, valid := splitProviderDramaID(drama.ID)
	if !valid {
		return nil, errors.New("剧集信息无效，请刷新剧库")
	}
	ctx = withProxySource(ctx, source)
	var title string
	var raw Drama
	var chapters []Chapter
	var err error
	if drama.PlayURL == "" {
		engine.mu.Lock()
		for _, item := range engine.catalogs[source] {
			if item.ID == drama.ID && item.PlayURL != "" {
				drama.PlayURL = item.PlayURL
				if drama.Description == "" {
					drama.Description = item.Description
				}
				if drama.Category == "" {
					drama.Category = item.Category
				}
				break
			}
		}
		engine.mu.Unlock()
	}
	// 分片源条目不在内存桶里：按 id 读分片单条补简介/分集地址，
	// 本地快路与在线失败兜底都靠这份 PlayURL。
	if (drama.PlayURL == "" || drama.Episodes <= 0) && isShardCacheSource(source) {
		if stored, found := engine.shardLookupDrama(drama.ID); found {
			drama = mergeNativeDrama(stored, drama)
			if drama.PlayURL == "" {
				drama.PlayURL = stored.PlayURL
			}
			if drama.Description == "" {
				drama.Description = stored.Description
			}
		}
	}
	profile, isMaccmsAPI := maccmsAPIProfileFor(source)
	// forceRefresh（详情页点刷新）：绕过本地快路真问在线接口，
	// 否则黑桃等快照源刷新永远回本地旧分集，看起来不好使。
	// 在线失败仍走下方本地兜底，不把可用详情刷没。
	if !forceRefresh && isMaccmsAPI && profile.storeEpisodeURLs && drama.PlayURL != "" {
		if parsed := parseMaccmsAPIPlayURL(drama.PlayURL); len(parsed) > 0 {
			chapters = parsed
		} else if isProviderHTTPMediaURL(drama.PlayURL) {
			chapters = []Chapter{{ID: "1", Title: "第1集", VideoURL: drama.PlayURL,
				CurrentEpisode: json.RawMessage("1")}}
		}
		if len(chapters) > 0 {
			referer := maccmsAPIProfiles[source].siteBase + "/"
			for index := range chapters {
				chapters[index].Source = source
				chapters[index].Referer = referer
				chapters[index].VideoURL = rewriteMaccmsAPIMediaHost(source, chapters[index].VideoURL)
			}
			go func() {
				if engine.downloader == nil {
					return
				}
				bgCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
				defer cancel()
				if fresh, freshChapters, ferr := engine.downloader.fetchMaccmsAPIDetail(bgCtx, source, sourceID); ferr == nil && fresh.ID == drama.ID {
					updated := mergeNativeDrama(drama, nativeNormalize(fresh))
					updated.Episodes = len(freshChapters)
					_ = engine.saveDetailMetadata(updated)
				}
			}()
			drama.Source, drama.SourceID, drama.Episodes = source, sourceID, len(chapters)
			return map[string]any{"drama": drama, "chapters": chapters, "warning": ""}, nil
		}
	}
	// 2048AI 详情本地快路：分集本就是 2048ai-play://<集号> 占位、
	// 播放时才解析真地址，本地条目有集数即可先出分集，不等接口；
	// 后台刷新详情合并元数据（集数变化下次打开生效），force 时走在线。
	if !forceRefresh && source == sourceAI2048 {
		if kind, numericID, validID := ai2048ParseSourceID(sourceID); validID {
			site := strings.TrimRight(engine.downloader.providerBaseURL(sourceAI2048), "/")
			if kind == "v" {
				chapters = []Chapter{{
					ID: "1", Source: source, Title: "正片",
					VideoURL:       "2048ai-vplay://" + numericID,
					CurrentEpisode: json.RawMessage("1"),
					Referer:        site + "/media/",
				}}
			} else if drama.Episodes > 0 && drama.Episodes <= 10000 {
				chapters = make([]Chapter, 0, drama.Episodes)
				for number := 1; number <= drama.Episodes; number++ {
					chapters = append(chapters, Chapter{
						ID: strconv.Itoa(number), Source: source,
						Title:          "第" + strconv.Itoa(number) + "集",
						VideoURL:       "2048ai-play://" + strconv.Itoa(number),
						CurrentEpisode: json.RawMessage(strconv.Itoa(number)),
						Referer:        site + "/media/",
					})
				}
			}
			if len(chapters) > 0 {
				go func() {
					if engine.downloader == nil {
						return
					}
					bgCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
					defer cancel()
					bgCtx = withProxySource(bgCtx, source)
					if fresh, freshChapters, ferr := engine.downloader.fetchAI2048DetailWithTitle(bgCtx, sourceID, drama.Title); ferr == nil && fresh.ID == drama.ID {
						updated := mergeNativeDrama(drama, nativeNormalize(fresh))
						updated.Episodes = len(freshChapters)
						_ = engine.saveDetailMetadata(updated)
					}
				}()
				drama.Source, drama.SourceID, drama.Episodes = source, sourceID, len(chapters)
				return map[string]any{"drama": drama, "chapters": chapters, "warning": ""}, nil
			}
		}
	}
	switch source {
	case sourceHuangguoAI:
		raw, chapters, err = engine.downloader.fetchHuangguoAIDetail(ctx, sourceID)
	case sourceXigua:
		raw, chapters, err = engine.downloader.fetchXiguaDetail(ctx, sourceID)
	case sourceHuangguoVideo:
		raw, chapters, err = engine.downloader.fetchHuangguoVideoDetail(ctx, sourceID)
	case sourceCloudFront:
		raw, chapters, err = engine.downloader.fetchLegacyDetail(ctx, sourceID)
	case sourceHuangju:
		raw, chapters, err = engine.downloader.fetchHuangjuDetail(ctx, sourceID)
	case sourceDuanju51:
		raw, chapters, err = engine.downloader.fetchDuanju51Detail(ctx, sourceID)
	case sourceYeguo:
		raw, chapters, err = engine.downloader.fetchYeguoDetail(ctx, sourceID)
	case sourceXiangjiao:
		raw, chapters, err = engine.downloader.fetchXiangjiaoDetail(ctx, sourceID)
	case sourceEZDMW:
		raw, chapters, err = engine.downloader.fetchEZDMWDetail(ctx, sourceID)
	case sourceSorani:
		raw, chapters, err = engine.downloader.fetchSoraniDetail(ctx, sourceID)
	case sourceGiri:
		raw, chapters, err = engine.downloader.fetchGiriDetail(ctx, sourceID)
	case sourceHema:
		raw, chapters, err = engine.downloader.fetchHemaDetail(ctx, sourceID)
	case sourceJinguo:
		raw, chapters, err = engine.downloader.fetchJinguoDetail(ctx, sourceID)
	case sourceAI2048:
		// 0.9.4：老缓存 ID 已下架时按标题重定位新 ID，避免「点详情提示没有这个资源」。
		raw, chapters, err = engine.downloader.fetchAI2048DetailWithTitle(ctx, sourceID, drama.Title)
	case source91DJ, sourceRelang:
		raw, chapters, err = engine.downloader.fetchPlayletDetail(ctx, source, sourceID)
	case sourceSenlin, source155, sourceNaixx, sourceChangzhang, sourceHeitao, sourceModu, sourceModuR18, sourceTaohua, source91MD, sourceShayu:
		raw, chapters, err = engine.downloader.fetchMaccmsAPIDetail(ctx, source, sourceID)
	case sourceHuaguo, sourceWangguo, sourceFaguo, sourceWuguo,
		sourceMxdm, sourceJcydm:
		raw, chapters, err = engine.downloader.fetchMaccmsDetail(ctx, source, sourceID)
	default:
		title, chapters, err = engine.downloader.GetHuangguoChapters(ctx, source, sourceID)
	}
	forceFallback := false
	if err != nil && !errors.Is(err, errContentExcluded) && drama.PlayURL != "" {
		// 接口域名不可达但播放域名可达（奶香香大陆全灭、黑桃主接口
		// 用户网络不通）：快照/缓存条目带播放地址，详情失败本地兜底。
		// 黑桃存的是全部分集（名称$地址#…），单集站存裸地址。
		if parsed := parseMaccmsAPIPlayURL(drama.PlayURL); len(parsed) > 0 {
			chapters = parsed
		} else if isProviderHTTPMediaURL(drama.PlayURL) {
			chapters = []Chapter{{ID: "1", Title: "第1集", VideoURL: drama.PlayURL,
				CurrentEpisode: json.RawMessage("1")}}
		}
		if len(chapters) > 0 {
			referer := maccmsAPIProfiles[source].siteBase + "/"
			if source == sourceGiri {
				referer = giriSiteBaseURL + "/"
			}
			for index := range chapters {
				chapters[index].Source = source
				chapters[index].Referer = referer
				chapters[index].VideoURL = rewriteMaccmsAPIMediaHost(source, chapters[index].VideoURL)
			}
			err = nil
			forceFallback = forceRefresh
		}
	}
	if err != nil {
		return nil, err
	}
	if len(chapters) == 0 {
		return nil, errors.New("该剧暂时没有可播放的分集")
	}
	if title != "" && title != "短剧" {
		drama.Title = title
	}
	if raw.ID == drama.ID {
		drama = mergeNativeDrama(drama, nativeNormalize(raw))
	}
	if source == sourceHongguo {
		raw := engine.downloader.hongguoCachedDrama(Drama{ID: drama.ID, Title: drama.Title, Source: source})
		drama = mergeNativeDrama(drama, nativeNormalize(raw))
	}
	if source == sourceHuangdou {
		if row, err := engine.downloader.huangdouDetail(ctx, sourceID); err == nil {
			// 详情接口对试看剧不带 VIP 标记；若刚才的探询已有结论，
			// 用它回写 Drama.VIP，否则界面会一直显示“VIP 状态待补齐”。
			var vipOverride *bool
			if known, hasVIP := engine.downloader.huangdouVIPProbeResult(sourceID); known {
				vipOverride = &hasVIP
			}
			fresh := nativeNormalize(huangdouDramaFromMapVIP(row, vipOverride))
			if fresh.ID == drama.ID {
				drama = mergeNativeDrama(drama, fresh)
			}
		}
	}
	drama.Source, drama.SourceID, drama.Episodes = source, sourceID, len(chapters)
	if source == sourceHuangju {
		drama.Episodes = max(drama.Episodes, nativeNormalize(raw).Episodes)
	}
	warning := ""
	if forceFallback {
		warning = "在线刷新失败，已显示本地缓存分集"
	}
	if err := engine.saveDetailMetadata(drama); err != nil && warning == "" {
		warning = err.Error()
	}
	return map[string]any{"drama": drama, "chapters": chapters, "warning": warning}, nil
}

// nativeForgetPlaybackCache 把「失败重试」的穿透语义落到取流层。
//
// 只对红果生效：其它站源没有 hongguo-cenc:// 这个 videoID，也没有这层
// 10 分钟短缓存。预载 / 预缓存 / 下载任务同样走 nativeResolve，但它们不带
// BypassCache，正常连播的缓存命中率不受影响。
func nativeForgetPlaybackCache(downloader *Downloader, task Task, bypass bool) {
	if !bypass || downloader == nil {
		return
	}
	if _, videoID, ok := hongguoPlaybackIDs(task); ok {
		downloader.hongguoMediaCacheForget(videoID)
	}
}

func (engine *nativeEngine) nativeResolve(ctx context.Context, input nativeInput) (nativePlan, error) {
	if _, _, valid := splitProviderDramaID(input.Drama.ID); !valid {
		return nativePlan{}, errors.New("剧集信息无效")
	}
	if !input.Force && engine.downloads != nil {
		if plan, found, err := engine.downloads.localPlan(input.Drama.ID, input.Index); found || err != nil {
			if input.Action != "prepareHandoff" || !errors.Is(err, errNativeLocalFile) {
				return plan, err
			}
		}
	}
	task := Task{DramaID: input.Drama.ID, DramaTitle: input.Drama.Title, Chapter: input.Chapter, Index: input.Index}
	// 0.8.30：重试先把这一集的坏缓存删掉，否则 resolveProviderMedia 会
	// 直接返回刚才那份地址，页面内怎么重试都跟没点一样。
	nativeForgetPlaybackCache(engine.downloader, task, input.BypassCache)
	media, err := engine.downloader.resolveProviderMedia(ctx, task)
	// 0.8.10：被 host 退避挡住时自动重试一次（与 `nativeCatalog` 同一套理由）。
	// 否则一次 403 就会让整个站源的播放"一直转圈"，只能靠手动检查链接恢复。
	var backoff *requestBackoff
	if err != nil && errors.As(err, &backoff) && engine.downloader.limiter != nil && ctx.Err() == nil {
		engine.downloader.limiter.clearBackoffs()
		media, err = engine.downloader.resolveProviderMedia(ctx, task)
	}
	if err != nil {
		return nativePlan{}, err
	}
	choice := nativePlaybackChoices(media, input.Quality)
	// 弹幕（0.8.11）：只有红果的播放地址带 `hongguo-cenc://<videoId>`，
	// 能从中取出剧集 id / 视频 id；其余站源留空，前端据此隐藏弹幕开关。
	if seriesID, videoID, ok := hongguoPlaybackIDs(task); ok {
		choice.danmakuSeries, choice.danmakuVideo = seriesID, videoID
	}
	return engine.nativeOpenPlayback(ctx, choice)
}
