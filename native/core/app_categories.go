package core

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

type nativeCategory struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	ParentID string `json:"parentId,omitempty"`
}

var nativeAICategories = []nativeCategory{
	{ID: "ai-duanju", Name: "AI 短剧"},
	{ID: "ai-manju", Name: "AI 漫剧"},
	{ID: "ai-huanlian", Name: "AI 换脸"},
	{ID: "ai-mogai", Name: "AI 魔改"},
}

// normalizeCatalogSort 归一 Dart CatalogSort 名（source/name/season/
// date/heat/views/score）。source 即站源默认序，与空等价；非法值回落
// 默认不报错。name/season 是本地排序，远程不下发，保留原值由
// effectiveCatalogSort 按站源支持表决定是否分桶。
func normalizeCatalogSort(sort string) string {
	switch strings.TrimSpace(sort) {
	case "name", "season", "date", "heat", "views", "score":
		return strings.TrimSpace(sort)
	}
	return ""
}

// effectiveCatalogSort 返回真正走远程排序、需要独立缓存桶的 sort：
// 站源不支持该排序时回落默认（空），与旧缓存桶共用，不重复存一份
// 同序数据。搜索分支的排序（如 2048 heat）不进目录桶，不在此表。
func effectiveCatalogSort(source, sort string) string {
	sort = normalizeCatalogSort(sort)
	if sort == "" {
		return ""
	}
	supported := false
	switch canonicalProviderSource(source) {
	case sourceHongguo:
		supported = sort == "heat" || sort == "views" || sort == "date"
	case sourceHuangju, sourceYeguo, source91DJ, sourceRelang, sourceHuangdou:
		supported = sort == "heat" || sort == "date"
	case sourceAI2048:
		supported = sort == "views"
	case sourceHuangguoAI:
		// heat 即默认 hot，同序不分桶；只有 date 改变远程序。
		supported = sort == "date"
	case sourceXigua:
		// sort 实测 hot/new/score 三档真生效；heat/views 即默认 hot 不分桶。
		supported = sort == "date" || sort == "score"
	case sourceGiri:
		supported = sort == "views" || sort == "score" || sort == "heat" || sort == "date"
	}
	if supported {
		return sort
	}
	return ""
}

// nativeCatalogKey 目录缓存桶 key。sort 为空（或该站源不支持该远程
// 排序）时与旧 key 逐字一致（旧缓存兼容）；显式远程排序追加
// `|sort:<名>` 独立分桶，category 不含 `|`（validNativeCategory
// 已拦），无歧义。
func nativeCatalogKey(source, category, sort string) string {
	source = canonicalProviderSource(source)
	key := source
	if category = strings.TrimSpace(category); category != "" {
		key = source + "|" + category
	}
	if sort = effectiveCatalogSort(source, sort); sort != "" {
		key += "|sort:" + sort
	}
	return key
}

func validNativeCategory(source, category string) bool {
	if category == "" {
		return true
	}
	if len(category) > 128 || strings.ContainsAny(category, "|/\\\x00\r\n") {
		return false
	}
	switch source {
	case sourceHongguo:
		for _, genre := range hongguoAppGenres {
			if category == genre.key {
				return true
			}
		}
	case sourceXigua:
		for _, entry := range xiguaCategories {
			if category == entry.ID {
				return true
			}
		}
	case sourceHuangguoAI:
		for _, entry := range nativeAICategories {
			if category == entry.ID {
				return true
			}
		}
	case sourceHuangguoVideo:
		id, err := strconv.Atoi(category)
		return err == nil && id > 0
	case sourceCloudFront:
		return strings.TrimSpace(category) == category
	case sourceHuangju:
		return category == huangjuNewestCategory ||
			validHuangjuID(category) && !strings.HasPrefix(category, "@")
	case sourceDuanju51:
		return validDuanju51Category(category)
	case sourceAI2048:
		return validAI2048Category(category)
	case sourceSorani:
		return validSoraniCategory(category)
	case sourceGiri:
		return validGiriCategory(category)
	case sourceHema:
		return validHemaCategory(category)
	case sourceSenlin, source155, sourceNaixx, sourceChangzhang, sourceHeitao, sourceModu, sourceModuR18, sourceTaohua, source91MD, sourceShayu:
		profile, found := maccmsAPIProfileFor(source)
		filter, valid := parseSenlinCategory(category)
		// 魔都双源保留分类白名单（魔都动漫只收 1–5、魔都里番只收 6）：
		// 入口校验与取数层 fetchMaccmsAPICatalogPage 保持一致，避免非法
		// 分类先通过入口再落到缓存/分片分支。
		return found && valid && profile.filterAllowed(filter) && profile.allowedCategoryID(filter.typeID)
	case sourceHuangdou:
		// 黄豆 UI 没有分类，但目录抓取用 `order:<v>` 切换排序维度
		// （单排序被站点卡在 3000 部，三种排序并集才是 5000）。
		if !strings.HasPrefix(category, huangdouOrderCategoryPrefix) {
			return false
		}
		order := strings.TrimPrefix(category, huangdouOrderCategoryPrefix)
		for _, known := range huangdouOrderCategories() {
			if order == known {
				return true
			}
		}
		return false
	}
	return false
}

// localLibraryCategories 从本地剧库条目分类名拼兜底菜单（ID 带
// local: 前缀表示只能本地筛选，没有站方 type_id）。按存货从多到少、
// 同数按名称排序，保证确定性；上限 40 类。
func (engine *nativeEngine) localLibraryCategories(source string) []nativeCategory {
	counts := map[string]int{}
	if isShardCacheSource(source) {
		// 二级下标自带分类计数（分类名 + tags 归属），不用再逐条扫索引。
		if cache := engine.shardIndexFor(source); cache != nil {
			for name, count := range cache.categoryCounts {
				if name != "" && name != "未分类" {
					counts[name] += count
				}
			}
		}
	}
	engine.mu.Lock()
	defer engine.mu.Unlock()
	for key, items := range engine.catalogs {
		if key != source && !strings.HasPrefix(key, source+"|") {
			continue
		}
		for _, item := range items {
			if item.Source != "" && item.Source != source {
				continue
			}
			name := strings.TrimSpace(item.Category)
			if name == "" || name == "未分类" {
				continue
			}
			counts[name]++
		}
	}
	names := make([]string, 0, len(counts))
	for name := range counts {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		if counts[names[i]] != counts[names[j]] {
			return counts[names[i]] > counts[names[j]]
		}
		return names[i] < names[j]
	})
	if len(names) > 40 {
		names = names[:40]
	}
	categories := make([]nativeCategory, 0, len(names))
	for _, name := range names {
		categories = append(categories, nativeCategory{ID: "local:" + name, Name: name})
	}
	return categories
}

func (engine *nativeEngine) nativeCategories(ctx context.Context, source string, force bool) ([]nativeCategory, error) {
	return engine.nativeCategoriesFull(ctx, source, force, false)
}

// filterCategoriesWithLocalData 只保留本地分片索引里有数据的分类名（空分类
// 不缓存、不进菜单）。没有本地索引时原样返回；过滤后一个不剩也原样返回，
// 宁可多给菜单也不让菜单变空。
func (engine *nativeEngine) filterCategoriesWithLocalData(source string, categories []nativeCategory) []nativeCategory {
	cache := engine.shardIndexFor(source)
	if cache == nil || len(cache.categoryCounts) == 0 {
		return categories
	}
	filtered := make([]nativeCategory, 0, len(categories))
	for _, category := range categories {
		if cache.categoryCounts[strings.TrimSpace(category.Name)] > 0 {
			filtered = append(filtered, category)
		}
	}
	if len(filtered) == 0 {
		return categories
	}
	return filtered
}

// filterMenuCategoriesWithLocalData 过滤整份菜单（保留全部/时间筛选/本地兜底项）。
func (engine *nativeEngine) filterMenuCategoriesWithLocalData(source string, categories []nativeCategory) []nativeCategory {
	cache := engine.shardIndexFor(source)
	if cache == nil || len(cache.categoryCounts) == 0 {
		return categories
	}
	isAuxiliary := func(id string) bool {
		return id == "" || strings.HasPrefix(id, "local:") ||
			strings.HasPrefix(id, "h:") || strings.HasPrefix(id, "y:") ||
			strings.HasPrefix(id, "e:")
	}
	filtered := make([]nativeCategory, 0, len(categories))
	hasSiteCategory := false
	for _, category := range categories {
		if isAuxiliary(category.ID) {
			filtered = append(filtered, category)
			continue
		}
		if cache.categoryCounts[strings.TrimSpace(category.Name)] > 0 {
			filtered = append(filtered, category)
			hasSiteCategory = true
		}
	}
	// 过滤后没有任何站方分类时退回原菜单：可能只是本地索引还没下载/分类名
	// 对不上，不能把菜单清空成只剩「全部」。
	if !hasSiteCategory {
		return categories
	}
	return filtered
}

// nativeCategoriesFull 是 nativeCategories 的完整版，多一个 allCategories 开关。
//
// `allCategories=true` 时河马会返回**未截断**的完整分类表（126 项而不是 UI 用
// 的 40 项）。catalogdump 需要它来按分类补全整个剧库，见 hemaWantsAllCategories。
func (engine *nativeEngine) nativeCategoriesFull(ctx context.Context, source string, force, allCategories bool) ([]nativeCategory, error) {
	source = canonicalProviderSource(source)
	all := []nativeCategory{{Name: "全部"}}
	switch source {
	case sourceHongguo:
		for _, genre := range hongguoAppGenres {
			all = append(all, nativeCategory{ID: genre.key, Name: genre.name})
		}
		return all, nil
	case sourceHuangguoAI:
		return append(all, nativeAICategories...), nil
	case sourceXigua:
		return append(all, xiguaCategories...), nil
	case sourceHuangdou:
		// UI 侧黄豆没有分类（上游 = 一个混排列表）。
		if !allCategories {
			return all, nil
		}
		// 但目录抓取必须按**排序维度**遍历：单排序被服务端卡在 3000 部，
		// 三种排序的并集才是 5000。传 `order:<v>` 给 catalog 就能切换排序。
		for _, order := range huangdouOrderCategories() {
			if order == huangdouOrderCategoryAll {
				continue
			}
			all = append(all, nativeCategory{
				ID:   huangdouOrderCategoryPrefix + order,
				Name: "排序:" + order,
			})
		}
		return all, nil
	case sourceDuanju51:
		return append(all, duanju51Categories...), nil
	case sourceAI2048:
		return append(all, ai2048Categories...), nil
	// 青空次元（0.8.15）：上游只有三个固定一级分类，不需要远端探测。
	case sourceSorani:
		return append(all, soraniCategories...), nil
	case sourceGiri:
		if allCategories {
			// catalogdump 全量枚举：Giri 主排序单序全量（total 已知），
			// 季度/年份枚举只是子集重抓，跳过。
			return all, nil
		}
		return append(all, giriCategories...), nil
	case sourceYeguo, sourceXiangjiao, sourceEZDMW, sourceHuaguo, sourceWangguo, sourceFaguo, sourceWuguo,
		sourceMxdm, sourceJcydm:
		return all, nil
	case sourceSenlin, source155, sourceNaixx, sourceChangzhang, sourceHeitao, sourceModu, sourceModuR18, sourceTaohua, source91MD, sourceShayu:
		profile, _ := maccmsAPIProfileFor(source)
		if source == sourceModuR18 {
			// 里番菜单收回 t=6 单类（与目录钉死口径一致），不联网拉
			// 全站 42 类：单类时首页恢复轮播舞台，菜单也不再是
			// 首页前置条件。采集枚举同样只需「全部」。
			if allCategories {
				return all, nil
			}
			if profile.timeFilter {
				all = append(all, senlinTimeCategories...)
			}
			return append(all, nativeCategory{ID: profile.defaultTypeID, Name: "里番动漫"}), nil
		}
		engine.mu.Lock()
		cachedMenu := append([]nativeCategory{}, engine.categoryOptions[source]...)
		staleMenu := engine.categoryStale[source]
		engine.mu.Unlock()
		if !force && !allCategories && !staleMenu && len(cachedMenu) > 1 {
			return engine.filterMenuCategoriesWithLocalData(source, cachedMenu), nil
		}
		if profile.timeFilter && !allCategories {
			// 时间分类是各分类的子集，采集枚举时跳过，避免重复翻页。
			all = append(all, senlinTimeCategories...)
		}
		// 分类菜单直接取接口 class 全量（含父/子分类），不维护白名单。
		categories, fetchErr := engine.downloader.fetchMaccmsAPICategoriesForce(ctx, profile, force || allCategories || staleMenu)
		if fetchErr != nil {
			if allCategories {
				// 采集枚举拉不到分类必须报错，不能拿兜底菜单冒充全量。
				return nil, fetchErr
			}
			// 菜单拉失败不报错断首页：依次退回上次缓存菜单 → 本地
			// 剧库条目分类名（local: 前缀，Dart 侧按本地分类建卡
			// 并本地筛选）→ 只有全部+时间分类。舞台先建起来，
			// 菜单下次进入再重试拉取。
			if len(cachedMenu) > 1 {
				return engine.filterMenuCategoriesWithLocalData(source, cachedMenu), nil
			}
			if local := engine.localLibraryCategories(source); len(local) > 0 {
				return append(all, local...), nil
			}
			return all, nil
		}
		// 空分类不缓存分类名：UI 菜单只保留本地分片里有数据的分类；
		// 全量枚举（采集）必须拿完整分类表，不过滤。
		if fetchErr == nil && !allCategories {
			categories = engine.filterCategoriesWithLocalData(source, categories)
		}
		all = append(all, categories...)
		// 全量枚举（采集）不覆盖 UI 分类缓存：那份不含时间筛选子项。
		if !allCategories {
			engine.mu.Lock()
			if engine.categoryOptions == nil {
				engine.categoryOptions = map[string][]nativeCategory{}
			}
			engine.categoryOptions[source] = all
			delete(engine.categoryStale, source)
			engine.writeCatalogDiskLocked()
			engine.mu.Unlock()
		}
		return all, nil
	}
	engine.mu.Lock()
	cached := append([]nativeCategory{}, engine.categoryOptions[source]...)
	engine.mu.Unlock()
	// 全量模式不能吃缓存：缓存里存的是 UI 那 40 项，用它抓目录会漏分类。
	if len(cached) > 1 && !force && !allCategories {
		return cached, nil
	}
	d := engine.downloader
	var err error
	switch source {
	case sourceCloudFront:
		// 新站（2026-12-31）分类改为短剧专题：热门推荐 / 最新上架 / 大家爱看。
		var categories []nativeCategory
		categories, err = d.fetchLegacyTopics(ctx)
		if err == nil {
			all = append(all, categories...)
		}
	case sourceHuangguoVideo:
		address := d.providerBaseURL(source) + "/videos"
		var body string
		body, err = d.fetchProviderText(ctx, address, d.providerBaseURL(source)+"/")
		if err == nil {
			all = append(all, parseHuangguoVideoCategories(body)...)
		}
	case sourceHuangju:
		var categories []nativeCategory
		categories, err = d.fetchHuangjuCategories(ctx)
		if err == nil {
			all = append(all, categories...)
		}
	// 河马剧场（0.8.17）：分类表在 /browse 的页面数据里，上游有 126 项，
	// fetchHemaCategories 会按「热门优先 + 站点原序」截到 hemaMaxCategories。
	// 抓目录时（allCategories）不截断 —— 否则只抓 40 个分类，其余分类下的剧
	// 永远进不了快照，用户在手机上点那些分类反而让本机比远端多。
	case sourceHema:
		previous := hemaWantsAllCategories
		hemaWantsAllCategories = allCategories
		var categories []nativeCategory
		categories, err = d.fetchHemaCategories(ctx)
		hemaWantsAllCategories = previous
		if err == nil {
			all = append(all, categories...)
		}
	default:
		return nil, errors.New("请选择有效站源")
	}
	if err != nil {
		return nil, err
	}
	if len(all) == 1 {
		return nil, errors.New("站源暂未返回内容分类，请稍后重试")
	}
	engine.mu.Lock()
	if engine.categoryOptions == nil {
		engine.categoryOptions = map[string][]nativeCategory{}
	}
	engine.categoryOptions[source] = all
	engine.writeCatalogDiskLocked()
	engine.mu.Unlock()
	return all, nil
}

var categoryAnchorPattern = regexp.MustCompile(`(?is)<a\b([^>]*)>(.*?)</a>`)
var categoryTextPattern = regexp.MustCompile(`(?s)<[^>]*>`)

func parseHuangguoVideoCategories(body string) []nativeCategory {
	var categories []nativeCategory
	seen := map[string]bool{}
	for _, match := range categoryAnchorPattern.FindAllStringSubmatch(body, -1) {
		href := html.UnescapeString(extractAttr("<a "+match[1]+">", "href"))
		address, err := url.Parse(href)
		if err != nil || address.Path != "" && strings.TrimRight(address.Path, "/") != "/videos" {
			continue
		}
		id := address.Query().Get("category")
		name := strings.TrimSpace(html.UnescapeString(categoryTextPattern.ReplaceAllString(match[2], "")))
		if !validNativeCategory(sourceHuangguoVideo, id) || id == "" || seen[id] || name == "" || len([]rune(name)) > 24 {
			continue
		}
		seen[id] = true
		categories = append(categories, nativeCategory{ID: id, Name: name})
	}
	return categories
}

func (d *Downloader) fetchHuangguoAICatalogPage(ctx context.Context, page int, category string) ([]Drama, bool, error) {
	return d.fetchHuangguoAICatalogPageSort(ctx, page, category, "")
}

// fetchHuangguoAICatalogPageSort：目录接口 sort 只认 hot/new，
// date 映射 new，其余（含空/heat）保持默认 hot。
func (d *Downloader) fetchHuangguoAICatalogPageSort(ctx context.Context, page int, category, sort string) ([]Drama, bool, error) {
	sortValue := "hot"
	if normalizeCatalogSort(sort) == "date" {
		sortValue = "new"
	}
	categories := nativeAICategories
	if category != "" {
		for _, entry := range categories {
			if entry.ID == category {
				categories = []nativeCategory{entry}
				break
			}
		}
	}
	type categoryResult struct {
		items []Drama
		err   error
	}
	results := make([]categoryResult, len(categories))
	slots := make(chan struct{}, 2)
	var group sync.WaitGroup
	for index, entry := range categories {
		group.Add(1)
		go func(index int, entry nativeCategory) {
			defer group.Done()
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
				results[index].err = ctx.Err()
				return
			}
			address := fmt.Sprintf("%s/api/videos/category/%s?sort=%s&page=%d&size=24", d.providerBaseURL(sourceHuangguoAI), url.PathEscape(entry.ID), sortValue, page)
			body, err := d.fetchProviderText(ctx, address, d.providerBaseURL(sourceHuangguoAI)+"/"+entry.ID+"/")
			if err == nil {
				results[index].items = parseHuangguoAIJSONCards([]byte(body), address, entry.Name)
			}
			if err != nil {
				results[index].err = fmt.Errorf("%s: %w", entry.Name, err)
			}
		}(index, entry)
	}
	group.Wait()
	var items []Drama
	var failures []error
	more := false
	for _, result := range results {
		items = append(items, result.items...)
		more = more || len(result.items) >= 24 || result.err != nil
		if result.err != nil {
			failures = append(failures, result.err)
		}
	}
	return items, more, errors.Join(failures...)
}
