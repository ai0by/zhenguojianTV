// catalogdump 是 CI 用的剧集目录导出工具（0.8.19）。
//
// 它只做一件事：调 `core.NativeRequest` 把每个站源的目录翻完，按站源导出成
// `{"source": "...", "generatedAt": "...", "items": [...]}` 的 JSON。
// 加密与索引由 `scripts/build_catalog_snapshot.py` 负责，App 侧读取见
// `core/app_catalog_snapshot.go`。
//
// 用法（必须在 native 目录下执行，且带 buildAllSources=true 才能覆盖全部站源）：
//
//	go run -ldflags "-X duanjuapp/native/core.buildAllSources=true" \
//	  ./cmd/catalogdump -dir /tmp/dump -out /tmp/out -pages 6
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"duanjuapp/native/core"
)

type envelope struct {
	OK    bool            `json:"ok"`
	Data  json.RawMessage `json:"data"`
	Error string          `json:"error"`
}

type catalogPage struct {
	Items   []json.RawMessage `json:"items"`
	HasMore bool              `json:"hasMore"`
	Page    int               `json:"page"`
	Warning string            `json:"warning"`
}

type sourceDump struct {
	Source      string `json:"source"`
	GeneratedAt string `json:"generatedAt"`
	// Truncated / Pages 是**给下游的判据**，不是给人看的日志（0.8.24）。
	//
	// 以前「撞到翻页上限」只打到 stderr，产物 JSON 里一点痕迹都没有，
	// `build_catalog_snapshot.py` 于是把一份截断的 dump 当成完整快照写进
	// index.json。网果就是这么坏的：国内手工 dump 时用 `-pages 1600`，
	// 站点真实 2116 页 → 快照只有 38349 条，而实际有 50767 条。
	// 境外 runner 对网果恒 403 抓不到，`previous_entries` 又把这份截断结果
	// 永久沿用，于是**永远不会自愈**，用户看到的就是"本机比远端全"。
	//
	// 写进产物之后，下游才能在覆盖旧快照之前知道"这一份本身就不全"。
	Truncated bool `json:"truncated,omitempty"`
	Pages     int  `json:"pages,omitempty"`
	// Replace 表示运维手动全量且显式指定了 sources：发布侧跳过
	// 「子集/truncated 保留旧快照」兜底，新结果直接覆盖（清下架残留）。
	// 自动增量与全量全站不带此标记，兜底照旧。
	Replace bool              `json:"replace,omitempty"`
	Items   []json.RawMessage `json:"items"`
}

func call(payload map[string]any) (json.RawMessage, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	raw := core.NativeRequest(string(body))
	var env envelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		return nil, fmt.Errorf("原生核心返回无法解析: %w", err)
	}
	if !env.OK {
		if env.Error == "" {
			env.Error = "未知错误"
		}
		return nil, fmt.Errorf("%s", env.Error)
	}
	return env.Data, nil
}

func main() {
	// 采集跳过剧库落盘（见 core.catalogDumpNoDiskWrite）：逐页/逐条
	// gzip 重写整个剧库会把全量采集拖慢一个量级。
	os.Setenv("DUANJU_CATALOG_DUMP", "1")
	dir := flag.String("dir", "", "工作目录（存原生缓存的临时目录，必填）")
	out := flag.String("out", "", "输出目录（每个站源一个 <source>.json）")
	pages := flag.Int("pages", 6, "每个站源最多翻多少页")
	only := flag.String("sources", "", "只导出这些站源（逗号分隔，留空表示全部）")
	// 分类枚举开关（0.8.24）。全量模式必须开（否则黄剧只拿 2000/2932、
	// 河马只拿 40 个分类）；**增量模式必须关** —— 增量只翻 3 页是为了
	// "拿最新几部剧"，而分类枚举会把请求量放大几十倍（黄剧 378 个分类 ×
	// 3 页 = 1134 请求，整轮从 42 涨到 2000+），纯属自找风控。
	enumerateCategories := flag.Bool("categories", true, "是否逐分类枚举（全量开、增量关）")
	// 分类枚举并发路数：主排序串行翻完后，分类间并发（每路内部仍逐页串行）。
	// 大库源（森林/桃花/鲨鱼）分类合计上千页，串行枚举是全量采集的主要耗时；
	// 4 路与快照同步的站源并发同档，再高只会放大风控（429 有重试兜底）。
	workers := flag.Int("workers", 4, "分类枚举并发路数")
	// 补集数开关（0.8.43）。51 短剧的「AI 换脸 / AI 魔改」卡片**完全不带集数**
	// （连 data-ep-base 都没有），列表里就是空白，而详情页有 18 / 35 集。
	// 这类条目只能回查一次详情页数分集链接，纯靠列表永远补不上。
	enrich := flag.Bool("enrich", false, "对卡片缺集数的条目回查详情页补集数")
	enrichMax := flag.Int("enrich-max", 1000, "补集数最多回查多少条")
	// 补集数是有上限的：站点偶发超时会把单条拖到 25 秒，几千条一起等就能把
	// 120 分钟的 job 顶满。给一个墙钟预算，超了就带着已补好的部分收工。
	enrichBudget := flag.Duration("enrich-budget", 25*time.Minute, "补集数最多花多久")
	flag.Parse()

	if *dir == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "-dir 与 -out 都必须指定")
		os.Exit(2)
	}
	if err := os.MkdirAll(*dir, 0o700); err != nil {
		fmt.Fprintf(os.Stderr, "创建工作目录失败: %v\n", err)
		os.Exit(1)
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "创建输出目录失败: %v\n", err)
		os.Exit(1)
	}
	if _, err := call(map[string]any{"action": "initialize", "directory": *dir}); err != nil {
		fmt.Fprintf(os.Stderr, "原生核心初始化失败: %v\n", err)
		os.Exit(1)
	}

	wanted := map[string]bool{}
	for _, item := range strings.Split(*only, ",") {
		if item = strings.TrimSpace(item); item != "" {
			wanted[item] = true
		}
	}
	sources := core.CatalogSnapshotSources()
	if len(sources) == 0 {
		fmt.Fprintln(os.Stderr, "没有可用站源（是否漏了 buildAllSources=true？）")
		os.Exit(1)
	}

	failed := 0
	// 失败的站源单独记名字：CI 日志里只写"3 个站源失败"没法判断是偶发
	// 还是这几站长期拦境外 IP（花果 / 网果 / 发果就是长期 403）。
	var failedSources []string
	// 撞到翻页上限的站源也单独记（0.8.20）。以前这种事完全静默 ——
	// `-pages 60` 翻到第 60 页就直接收工，看起来"成功"，实际只是前 60 页，
	// 红果 3595 部被截成 2868 部，用户那边本机反而比远端多。
	var truncatedSources []string
	for _, source := range sources {
		if len(wanted) > 0 && !wanted[source] {
			continue
		}
		sourcePages := effectivePages(source, *pages, *enumerateCategories)
		items, truncated, err := dumpSource(source, sourcePages, *enumerateCategories, *workers)
		if err != nil {
			// 单个站源失败不终止整体：快照少一个站源，App 侧会继续现场抓取。
			fmt.Fprintf(os.Stderr, "[warn] %s: %v\n", source, err)
			failed++
			failedSources = append(failedSources, source)
			continue
		}
		if truncated {
			fmt.Fprintf(os.Stderr,
				"[warn] %s: 已抓 %d 条但有翻页/分类未完整（原因见上方 [warn]），快照不完整 —— 把 -pages 调大\n",
				source, len(items))
			truncatedSources = append(truncatedSources, source)
		}
		// Giri 目录行不带播放地址，快照分集只能采集时回查详情补齐；
		// 增量也必须补——增量合并时本轮条目优先，缺 playUrl 的新条目
		// 会盖掉上一轮带分集地址的旧条目。增量只翻 3 页（72 条），
		// 回查量可控；全量约 3800 条详情请求，只在手动全量第一轮跑。
		if *enrich || snapshotEpisodeSources[source] {
			limit := *enrichMax
			if snapshotEpisodeSources[source] {
				limit = len(items)
			}
			items = enrichEpisodeCounts(source, items, limit, *enrichBudget)
		}
		payload := sourceDump{
			Source:      source,
			GeneratedAt: time.Now().UTC().Format(time.RFC3339),
			Truncated:   truncated,
			Pages:       sourcePages,
			Replace:     len(wanted) > 0 && *enumerateCategories,
			Items:       items,
		}
		body, err := json.Marshal(payload)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[warn] %s: 序列化失败 %v\n", source, err)
			failed++
			failedSources = append(failedSources, source)
			continue
		}
		path := filepath.Join(*out, source+".json")
		if err := os.WriteFile(path, body, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "[warn] %s: 写文件失败 %v\n", source, err)
			failed++
			failedSources = append(failedSources, source)
			continue
		}
		fmt.Printf("[ok] %s: %d 条 -> %s\n", source, len(items), path)
	}
	if failed > 0 {
		fmt.Printf("完成，%d 个站源失败：%s\n", failed, strings.Join(failedSources, ", "))
	}
	if len(truncatedSources) > 0 {
		fmt.Printf("完成，%d 个站源被翻页上限截断：%s\n", len(truncatedSources), strings.Join(truncatedSources, ", "))
	}
}

// dumpSource 翻完一个站源的目录。
//
// 第二个返回值表示"撞到翻页上限还没到底"——数据仍然写出去（总比沿用更旧的
// 强），但调用方必须打日志，否则残缺快照会被当成完整快照发布。
//
// 第三批（0.8.24）：**除主排序外还要逐个分类再翻一遍**。
//
// 为什么必须这么做 —— 这是「手机端比远端全」的另一半原因：
//
// 黄剧的 `/dramas` 单排序最多只服务到第 100 页（要第 101 页它把 page 夹回
// 100），20 条/页 ⇒ 全站单一排序只能拿 2000 部，而它 `total` 报的是 2932、
// `adult` 一个分类自己就有 1441 部。黄豆更狠：第 98~100 页是 15 个分类
// **各 2 条**的均匀配额，100 页 × 30 条 = 3000 就是流量上限。
//
// 而 App 端浏览分类时走的是 `source|category` 这个 cacheKey，结果会
// `mergeNativeCatalog` 回 base 桶（app_catalog_cache.go:252）—— 用户随手点
// 几个分类，本机目录就比远端快照多出几百上千部。这不是客户端"抓得更全"，
// 是远端**只抓了一个维度**。
//
// 所以这里对支持分类的源，主排序之后再按分类各翻一遍取并集。
// 主排序串行，分类间按 -workers 并发（seen/items 加锁去重）。

// bigCatalogSources 是大库分片快照源（森林/桃花/鲨鱼/155/奶香香/91麻豆/2048AI）。
// 全量主排序页数估算（2026-12-26）：鲨鱼 2965 页、桃花 1298 页、
// 森林约 2700 页；分类枚举每类页数不超过主排序量级。
var bigCatalogSources = map[string]bool{
	"senlin": true,
	"taohua": true,
	"shayu":  true,
	"zy155":  true,
	"naixx":  true,
	"91md":   true,
	"2048ai": true,
}

// effectivePages 大库源全量采集时自动放宽翻页上限：CI 全量传
// -pages 2000（或本地默认 6）对大库源都不够（2026-12-29 实测五源全部
// 撞到 4000 页仍未到底，已抓 16~30 万条）。pages 恰为默认值 6/2000 且
// 开分类枚举（全量口径）时放宽到 10000 页，覆盖增长余量；显式传其它值
// （如手动 -pages 100 试抓）尊重原值，增量（不开分类枚举）不放宽。
func effectivePages(source string, pages int, enumerateCategories bool) int {
	if enumerateCategories && bigCatalogSources[source] && (pages == 6 || pages == 2000) {
		return 10000
	}
	return pages
}

// errEmptyCategory 表示分类（或主排序）第 1 页就没有任何条目：空父分类、
// 空站属于正常情况，不采集、不置 truncated、不告警。
var errEmptyCategory = errors.New("空分类")

// isEmptyCategoryError 识别站源对空分类返回的「站源暂未返回剧集」错误。
func isEmptyCategoryError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "站源暂未返回剧集")
}

// catalogCollector 是主排序与并发分类枚举共享的去重收集器：
// seen/items 全部加锁，分类间并发追加不丢条目、不重复。
type catalogCollector struct {
	mu    sync.Mutex
	seen  map[string]bool
	items []json.RawMessage
}

func newCatalogCollector() *catalogCollector {
	return &catalogCollector{seen: map[string]bool{}, items: make([]json.RawMessage, 0, 256)}
}

// add 按 id 去重追加，返回是否新增。空 id 直接丢弃。
func (collector *catalogCollector) add(item json.RawMessage) bool {
	key := dramaID(item)
	if key == "" {
		return false
	}
	collector.mu.Lock()
	defer collector.mu.Unlock()
	if collector.seen[key] {
		return false
	}
	collector.seen[key] = true
	collector.items = append(collector.items, item)
	return true
}

func (collector *catalogCollector) count() int {
	collector.mu.Lock()
	defer collector.mu.Unlock()
	return len(collector.items)
}

func dumpSource(source string, pages int, enumerateCategories bool, workers int) ([]json.RawMessage, bool, error) {
	return dumpSourceWith(fetchCatalogPage, catalogCategories, source, pages, enumerateCategories, workers)
}

func dumpSourceWith(fetch catalogFetcher, listCategories func(string) ([]string, error),
	source string, pages int, enumerateCategories bool, workers int) ([]json.RawMessage, bool, error) {
	collector := newCatalogCollector()
	truncated := false

	// 第一阶段：主排序（不带 category）串行翻完，先拿到全站最新序的
	// 主体，分类枚举只补主排序流量上限之外的部分。
	more, err := dumpCatalogPagesCollector(fetch, source, "", pages, collector)
	if err != nil && !errors.Is(err, errEmptyCategory) {
		return nil, false, err
	}
	if err == nil && more {
		truncated = true
		fmt.Fprintf(os.Stderr, "[warn] %s: 主排序翻到第 %d 页上限还没到底（已抓 %d 条）\n",
			source, pages, collector.count())
	}

	// 增量模式到此为止：它要的是"最新几部剧"，主排序前几页就是全部新剧；
	// 逐分类枚举只会把请求量放大几十倍，纯属自找风控。
	if !enumerateCategories {
		return collector.items, truncated, nil
	}

	// 第二阶段：分类枚举。拿不到分类列表就跳过（多数 maccms 站没有）。
	categories, err := listCategories(source)
	if err != nil || len(categories) == 0 {
		return collector.items, truncated, nil
	}
	pending := make([]string, 0, len(categories))
	for _, category := range categories {
		if category != "" {
			pending = append(pending, category)
		}
	}
	before := collector.count()
	if workers < 1 {
		workers = 1
	}
	if workers > len(pending) {
		workers = len(pending)
	}
	var (
		stateMu sync.Mutex
		wg      sync.WaitGroup
	)
	jobs := make(chan string)
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for category := range jobs {
				more, err := dumpCatalogPagesCollector(fetch, source, category, pages, collector)
				if err == nil && !more {
					continue
				}
				// 空分类（第 1 页就没有条目 / 站源回「暂未返回剧集」）属于
				// 正常情况：跳过、不告警、不置 truncated。
				if errors.Is(err, errEmptyCategory) {
					continue
				}
				// 单个分类失败/撞上限不毁掉整站：主排序结果已拿到，
				// 分类只是补充。但必须置 truncated —— 只打日志不写
				// 产物，下游会把残缺 dump 当完整快照（2048AI 全分类
				// 首采就是这么静默少了五千条）。
				stateMu.Lock()
				truncated = true
				if err != nil {
					fmt.Fprintf(os.Stderr, "[warn] %s: 分类 %q 抓取失败（已抓到 %d 条）：%v\n",
						source, category, collector.count(), err)
				} else {
					fmt.Fprintf(os.Stderr, "[warn] %s: 分类 %q 撞到第 %d 页上限\n", source, category, pages)
				}
				stateMu.Unlock()
			}
		}()
	}
	for _, category := range pending {
		jobs <- category
	}
	close(jobs)
	wg.Wait()
	if added := collector.count() - before; added > 0 {
		fmt.Fprintf(os.Stderr, "[info] %s: 分类枚举补充了 %d 条（共 %d 个分类，%d 路并发）\n",
			source, added, len(pending), workers)
	}
	return collector.items, truncated, nil
}

// catalogFetcher 取一页目录。抽成函数类型是为了单测能注入假分页，
// 不必真连站源验证翻页收尾与 429 重试逻辑。
type catalogFetcher func(source, category string, page int) (catalogPage, error)

func fetchCatalogPage(source, category string, page int) (catalogPage, error) {
	payload := map[string]any{
		"action": "catalog",
		"source": source,
		"page":   page,
		// 第一页强制刷新，后面按原生侧的分页状态走。
		"force": page == 1,
	}
	if category != "" {
		payload["category"] = category
	}
	raw, err := call(payload)
	if err != nil {
		return catalogPage{}, err
	}
	var result catalogPage
	if err := json.Unmarshal(raw, &result); err != nil {
		return catalogPage{}, fmt.Errorf("返回无法解析：%w", err)
	}
	return result, nil
}

// rateLimitWait 解析 429 错误里站方给的等待提示（如「请在 60 秒后重试」）。
// 解析不到就按尝试次数退避。等待封顶 90 秒，避免单页把 job 拖死。
var rateLimitHint = regexp.MustCompile(`(\d+)\s*秒`)

func rateLimitWait(err error, attempt int) time.Duration {
	if match := rateLimitHint.FindStringSubmatch(err.Error()); match != nil {
		if seconds, convErr := strconv.Atoi(match[1]); convErr == nil && seconds > 0 {
			if seconds > 90 {
				seconds = 90
			}
			return time.Duration(seconds) * time.Second
		}
	}
	wait := 30 * time.Second << attempt
	if wait > 90*time.Second {
		wait = 90 * time.Second
	}
	return wait
}

// sleepBeforeRetry 单测里替换掉，避免真等 60 秒。
var sleepBeforeRetry = time.Sleep

// pagePaceSleep 单测里替换掉。51 目录翻页间隔 300ms 限速：
// 600+ 页 × 7 分类路由无间隔连打会撞站方 429。
var pagePaceSleep = time.Sleep

func catalogPagePace(source string) time.Duration {
	if source == "51duanju" {
		return 300 * time.Millisecond
	}
	return 0
}

const maxRateLimitRetries = 3

// fetchCatalogPageWithRetry 对 429 等待重试同一页（51 全量翻页中途撞 429，
// 整源被判不完整、旧快照沿用，清残留无从生效 —— 等一分钟重试就能过）。
// 非 429 错误直接返回，交给调用方按失败处理。
func fetchCatalogPageWithRetry(fetch catalogFetcher, source, category string, page int) (catalogPage, error) {
	for attempt := 0; ; attempt++ {
		result, err := fetch(source, category, page)
		if err == nil {
			return result, nil
		}
		if !strings.Contains(err.Error(), "429") || attempt >= maxRateLimitRetries {
			return catalogPage{}, err
		}
		wait := rateLimitWait(err, attempt)
		fmt.Fprintf(os.Stderr, "[warn] %s%s第 %d 页撞 429，%s 后重试（第 %d/%d 次）：%v\n",
			source, catalogScope(category), page, wait, attempt+1, maxRateLimitRetries, err)
		sleepBeforeRetry(wait)
	}
}

// dumpCatalogPagesWith 翻完一个 source（可带 category）的分页，把新条目
// 追加进共享 collector（主排序 + 并发分类枚举天然按 id 去重）。
// 返回的 more 表示"撞到 pages 上限还没到底"。seen/items 旧签名只给单测用。
func dumpCatalogPagesWith(fetch catalogFetcher, source, category string, pages int, seen map[string]bool, items []json.RawMessage) ([]json.RawMessage, bool, error) {
	collector := &catalogCollector{seen: seen, items: items}
	more, err := dumpCatalogPagesCollector(fetch, source, category, pages, collector)
	return collector.items, more, err
}

func dumpCatalogPagesCollector(fetch catalogFetcher, source, category string, pages int, collector *catalogCollector) (bool, error) {
	exhausted := false
	var previousPageIDs map[string]bool
	for page := 1; page <= pages; page++ {
		result, err := fetchCatalogPageWithRetry(fetch, source, category, page)
		if err != nil {
			// 第 1 页就空/站源回「暂未返回剧集」= 空分类，不算失败。
			if page == 1 && isEmptyCategoryError(err) {
				return false, errEmptyCategory
			}
			// **翻到一半失败必须当成失败**（0.8.20）。
			//
			// 原先只要抓到过一页就把已有条目当成功返回，于是「第 1 页成功、
			// 第 2 页被 403」的花果会以 36 条（真实目录 2000+）覆盖掉上一轮
			// 的完整快照。快照残缺比稍微陈旧更糟：用户会以为这个站只剩几十部。
			// 报错后 `previous_entries` 会沿用上一轮的完整文件。
			if collector.count() > 0 {
				return true, fmt.Errorf(
					"%s第 %d 页失败（已抓到 %d 条，视为不完整）：%w", catalogScope(category), page, collector.count(), err)
			}
			return true, err
		}
		// 第 1 页就是空列表：空分类，直接跳过（有数据的单页分类照常收集）。
		if page == 1 && len(result.Items) == 0 {
			return false, errEmptyCategory
		}
		pageIDs := map[string]bool{}
		for _, item := range result.Items {
			key := dramaID(item)
			if key == "" {
				continue
			}
			pageIDs[key] = true
			collector.add(item)
		}
		// 收尾只认「没有下一页」或「空页」。
		//
		// **零新增不等于到底**（2026-12-19 实测）：2048AI 主排序每页混排
		// 视频+短剧，被排除分类占满一页时整页零新增；逐分类枚举时某分类
		// 第一页又可能全是主排序已抓到的最新条目。旧逻辑一页零新增就收工，
		// 「每日更新 / 国产自拍」两分类各少抓两千多条且不标 truncated。
		if !result.HasMore || len(result.Items) == 0 {
			exhausted = true
			break
		}
		// 防服务端忽略 page 参数、每页回同一批数据时空转到上限：
		// 连续两页 id 集合完全相同才判定到底。零新增但 id 不同说明还在往后翻。
		if len(pageIDs) > 0 && sameIDSet(pageIDs, previousPageIDs) {
			exhausted = true
			break
		}
		previousPageIDs = pageIDs
		if pace := catalogPagePace(source); pace > 0 && page < pages {
			pagePaceSleep(pace)
		}
	}
	return !exhausted, nil
}

func sameIDSet(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for key := range a {
		if !b[key] {
			return false
		}
	}
	return true
}

// catalogScope 用于错误信息，区分"主排序"与"某个分类"。
func catalogScope(category string) string {
	if category == "" {
		return ""
	}
	return fmt.Sprintf("分类 %q ", category)
}

// catalogCategories 取一个站源的分类列表（拿不到就返回空，调用方跳过分类枚举）。
//
// 只有部分站源能枚举分类：黄剧有 `/categories`、黄豆的 category 字段是
// 剧集自带的标签（不是可用筛选条件，实测传任何值都返回同一批数据），
// 苹果CMS 那几个没有分类接口。所以这里失败是**常态**，不能报错。
func catalogCategories(source string) ([]string, error) {
	raw, err := call(map[string]any{
		"action": "categories",
		"source": source,
		// 要**未截断**的完整分类表：UI 那条 chip 条只放得下几十个，抓目录却
		// 必须按全部分类各翻一遍，否则漏掉的分类下的剧永远进不了快照。
		"allCategories": true,
	})
	if err != nil {
		return nil, err
	}
	// 原生侧的 categories 响应是 `{"items":[{"id","name"},…]}`（见
	// app_runtime.go 的 `case "categories"`），不是裸数组。
	//
	// 而且 **catalog 的 category 参数要的是 id**（黄剧就是 slug，如 "adult"），
	// 不是显示名 —— 用 name 传进去，站点会当成不存在的分类返回空列表。
	var payload struct {
		Items []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(payload.Items))
	for _, entry := range payload.Items {
		id := strings.TrimSpace(entry.ID)
		// 「全部」那条是 Name="全部" + 空 ID，等价于不带 category，跳过。
		if id == "" {
			continue
		}
		out = append(out, id)
	}
	return out, nil
}

func dramaID(item json.RawMessage) string {
	var probe struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(item, &probe) != nil {
		return ""
	}
	return probe.ID
}

// enrichEpisodeCounts 给「卡片上根本没写集数」的条目补上真实集数（0.8.43）。
//
// 51 短剧的 AI 换脸 / AI 魔改卡片连 `data-ep-base` 都没有，列表侧再怎么解析
// 也只能得到 0；而详情页的选集区有 18 / 35 个分集链接。以前的做法是等用户
// 点进详情、`saveDetailMetadata` 把 `Episodes` 写回目录，列表才自愈 —— 用户
// 看到的就是「外面没集数、里面 18 集」。
//
// 所以全量 dump 时回查一次详情页，把集数写进快照。只对「列表缺集数」的条目
// 发请求，条数由 -enrich-max 兜底；单条失败只跳过，不影响整站。
func enrichEpisodeCounts(source string, items []json.RawMessage, limit int, budget time.Duration) []json.RawMessage {
	if !enrichSources[source] && !snapshotEpisodeSources[source] || limit <= 0 {
		return items
	}
	type target struct {
		index int
		item  map[string]any
	}
	var pending []target
	for index, raw := range items {
		var probe struct {
			Episodes int    `json:"episodes"`
			PlayURL  string `json:"playUrl"`
		}
		if json.Unmarshal(raw, &probe) != nil {
			continue
		}
		// 51 只缺集数；Giri 缺分集地址（集数卡片上有，但详情兜底要地址）。
		if snapshotEpisodeSources[source] {
			if probe.PlayURL != "" {
				continue
			}
		} else if probe.Episodes > 0 {
			continue
		}
		var item map[string]any
		if json.Unmarshal(raw, &item) != nil {
			continue
		}
		pending = append(pending, target{index: index, item: item})
	}
	if len(pending) == 0 {
		return items
	}
	if limit < len(pending) {
		pending = pending[:limit]
	}
	fmt.Fprintf(os.Stderr, "[info] %s: %d 条回查详情补齐集数/分集地址\n", source, len(pending))

	workers := 2
	if snapshotEpisodeSources[source] {
		// Giri 全量约 3800 条详情，2 并发会顶满预算；接口是 JSON API，
		// 4 并发与快照同步的站源并发同档。
		workers = 4
	}
	var (
		mu     sync.Mutex
		filled int
		wg     sync.WaitGroup
	)
	jobs := make(chan target)
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobs {
				chapters, playURL, err := detailChapters(job.item)
				if err != nil || chapters <= 0 {
					continue
				}
				mu.Lock()
				job.item["episodes"] = chapters
				if snapshotEpisodeSources[source] && playURL != "" {
					job.item["playUrl"] = playURL
				}
				encoded, err := json.Marshal(job.item)
				if err == nil {
					items[job.index] = encoded
					filled++
				}
				mu.Unlock()
			}
		}()
	}
	deadline := time.Now().Add(budget)
	dispatched := 0
	for _, job := range pending {
		if budget > 0 && time.Now().After(deadline) {
			fmt.Fprintf(os.Stderr, "[warn] %s: 补集数已用完 %s 预算，剩余 %d 条留到下一轮\n",
				source, budget, len(pending)-dispatched)
			break
		}
		jobs <- job
		dispatched++
	}
	close(jobs)
	wg.Wait()
	fmt.Fprintf(os.Stderr, "[info] %s: 回查补齐成功 %d / %d 条（计划 %d 条）\n", source, filled, dispatched, len(pending))
	if snapshotEpisodeSources[source] && filled < dispatched {
		fmt.Fprintf(os.Stderr, "[warn] %s: %d 条未补到分集地址，快照详情兜底覆盖率不足\n",
			source, dispatched-filled)
	}
	return items
}

// enrichSources 是允许回查详情补集数的站源白名单。
//
// 只放「列表确实拿不到集数」的站源：51 的 AI 卡片就是这一类。红果 / 黄果的
// 列表自带集数，多打一轮详情只会放大风控风险。
var enrichSources = map[string]bool{
	"51duanju": true,
}

// snapshotEpisodeSources 是目录行不带播放地址、快照分集靠采集回查详情
// 补齐的站源（Giri）。魔都/黑桃目录行自带 vod_play_url，不走这里。
var snapshotEpisodeSources = map[string]bool{
	"giri": true,
}

// detailChapters 回查详情，返回集数与编码后的全部分集地址
// （与目录行 storeEpisodeURLs 同一 playUrl 格式）。
func detailChapters(item map[string]any) (int, string, error) {
	id, _ := item["id"].(string)
	source, _ := item["source"].(string)
	if id == "" || source == "" {
		return 0, "", fmt.Errorf("缺少 id/source")
	}
	raw, err := call(map[string]any{
		"action": "detail",
		"drama":  map[string]any{"id": id, "source": source, "sourceId": item["sourceId"]},
	})
	if err != nil {
		return 0, "", err
	}
	var detail struct {
		Chapters []struct {
			Title    string `json:"title"`
			VideoURL string `json:"videoUrl"`
		} `json:"chapters"`
	}
	if err := json.Unmarshal(raw, &detail); err != nil {
		return 0, "", err
	}
	titles := make([]string, 0, len(detail.Chapters))
	urls := make([]string, 0, len(detail.Chapters))
	for _, chapter := range detail.Chapters {
		if chapter.VideoURL == "" {
			continue
		}
		titles = append(titles, chapter.Title)
		urls = append(urls, chapter.VideoURL)
	}
	if len(urls) == 1 {
		return len(detail.Chapters), urls[0], nil
	}
	return len(detail.Chapters), core.EncodeSnapshotPlayURL(titles, urls), nil
}
