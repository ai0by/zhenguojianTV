package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const huangjuNewestCategory = "@new"

// huangjuBoundaryWords 是成人边界词：分类 slug/名称命中即排除，
// 分类表生成、validNativeCategory、目录/详情行级三处共用同一谓词，
// 避免未成年/非自愿/偷拍/流出类分类从任一路径漏进来。
var huangjuBoundaryWords = []string{
	"未成年", "幼女", "萝莉", "学生", "校园", "校服",
	"强奸", "迷奸", "下药", "非自愿", "偷拍", "偷窥",
	"流出", "黑料", "换脸", "乱伦", "母子", "父女",
	"探花", "网曝", "网爆",
}

// huangjuBoundarySlugTokens 按 slug 分段精确匹配的英文边界词，
// 避免子串误伤（如 latest 含 test 类问题）。
var huangjuBoundarySlugTokens = map[string]bool{
	"loli": true, "lolita": true, "student": true, "schoolgirl": true,
	"underage": true, "minor": true, "teen": true, "jk": true,
	"rape": true, "forced": true, "voyeur": true, "leak": true,
	"leaked": true, "deepfake": true, "incest": true, "tanhua": true,
}

func huangjuCategoryExcluded(slug, name string) bool {
	for _, text := range []string{slug, name} {
		lower := strings.ToLower(text)
		for _, word := range huangjuBoundaryWords {
			if strings.Contains(lower, word) {
				return true
			}
		}
		if strings.Contains(lower, "jk") && text == name {
			return true
		}
	}
	for _, token := range strings.FieldsFunc(strings.ToLower(slug), func(r rune) bool {
		return r == '-' || r == '_' || r == ' '
	}) {
		if huangjuBoundarySlugTokens[token] {
			return true
		}
	}
	return false
}

func huangjuRowExcluded(row map[string]any) bool {
	for _, name := range huangjuCategoryNames(row) {
		if huangjuCategoryExcluded("", name) {
			return true
		}
	}
	return false
}

func validHuangjuID(value string) bool {
	return value != "" && len(value) <= 450 && strings.TrimSpace(value) == value && value != "." && value != ".." &&
		!strings.ContainsAny(value, "/\\:?#%|\"<>") && strings.IndexFunc(value, unicode.IsControl) < 0
}

func huangjuInteger(value any, maximum int) (int, bool) {
	text := nativeText(value)
	number, err := strconv.Atoi(text)
	return number, err == nil && number >= 0 && number <= maximum
}

func huangjuCategoryNames(row map[string]any) []string {
	var names []string
	seen := map[string]bool{}
	add := func(value any) {
		name := ""
		switch value := value.(type) {
		case map[string]any:
			name, _ = value["name"].(string)
		case string:
			name = value
		}
		name = strings.TrimSpace(name)
		if name != "" && len([]rune(name)) <= 48 && !seen[name] && len(names) < 24 {
			seen[name] = true
			names = append(names, name)
		}
	}
	add(row["category"])
	if entries, ok := row["categories"].([]any); ok {
		for _, entry := range entries {
			add(entry)
		}
	}
	return names
}

func huangjuDramaFromMap(row map[string]any, site, sourceID string) (Drama, error) {
	id := mapString(row, "id")
	slug := mapString(row, "slug")
	title, _ := row["title"].(string)
	if !validHuangjuID(id) || strings.TrimSpace(title) == "" {
		return Drama{}, errors.New("黄剧返回的剧集信息不完整")
	}
	if sourceID == "" {
		if !validHuangjuID(slug) {
			return Drama{}, errors.New("黄剧返回的剧集地址无效")
		}
		sourceID = slug + "-" + id
	}
	if !validHuangjuID(sourceID) || !strings.HasSuffix(sourceID, "-"+id) {
		return Drama{}, errors.New("黄剧详情与请求剧集不符")
	}
	episodes := 0
	if row["totalEpisodes"] != nil {
		var valid bool
		episodes, valid = huangjuInteger(row["totalEpisodes"], 100000)
		if !valid {
			return Drama{}, errors.New("黄剧集数格式无效")
		}
	}
	categories := huangjuCategoryNames(row)
	category := "短剧"
	if len(categories) > 0 {
		category = categories[0]
	}
	tags := append([]string{}, categories...)
	if region := mapString(row, "region"); region != "" {
		tags = append(tags, truncate(region, 48))
	}
	if year, valid := huangjuInteger(row["year"], 9999); valid && year >= 1000 {
		tags = append(tags, strconv.Itoa(year)+"年")
	}
	score := mapString(row, "score")
	if value, err := strconv.ParseFloat(score, 64); err == nil && value > 0 && value <= 10 && !math.IsNaN(value) && !math.IsInf(value, 0) {
		tags = append(tags, "评分 "+score)
	} else {
		score = ""
	}
	status := mapString(row, "status")
	if status != "completed" && status != "ongoing" {
		status = ""
	}
	// 0.8.36：上游目录带 publishedAt / updatedAt 的 ISO 时间，
	// 之前没解析，UI 的「上线日期」排序对黄剧等于全 0（顺序不掉）。
	// 优先用发布时间；没有就用更新时间，至少能按新近程度排。
	onlineDate := mapString(row, "publishedAt")
	if onlineDate == "" {
		onlineDate = mapString(row, "updatedAt")
	}
	description, _ := row["description"].(string)
	cover := providerCoverAddress(row["coverUrl"], site+"/")
	return Drama{
		ID: providerDramaID(sourceHuangju, sourceID), Source: sourceHuangju, SourceID: sourceID,
		Title: truncate(title, 256), Name: truncate(title, 256), Desc: truncate(description, 12000), Intro: truncate(description, 12000),
		Cover: cover, CoverURL: cover, TotalEpisode: episodes, EpisodeCount: episodes,
		Category: category, ChannelName: "黄剧", Tags: tags, ReleaseStatus: status, Score: score,
		OnlineDate: onlineDate,
	}, nil
}

func (d *Downloader) fetchHuangjuCategories(ctx context.Context) ([]nativeCategory, error) {
	response, err := d.huangjuClient().get(ctx, "/categories", nil, 256<<10)
	if err != nil {
		return nil, err
	}
	rows, valid := huangjuPayload(response.value).([]any)
	// 0.8.24：上限 300 → 2000。
	//
	// 站点分类会一直长（2026-11-05 实测已有 **377** 个）。原来那道
	// `len(rows) > 300` 一触发就整份判"格式无效"，结果**黄剧的分类列表
	// 全空** —— App 端看不到分类，catalogdump 也没法按分类补全目录
	// （这两个后果都是用户能直接感知的）。上限只是防滥用，给足即可。
	if !valid || len(rows) > 2000 {
		return nil, errors.New("黄剧分类数据格式无效")
	}
	categories := []nativeCategory{{ID: huangjuNewestCategory, Name: "最新"}}
	seen := map[string]bool{huangjuNewestCategory: true}
	// 0.8.24：单条无效改为**跳过**，不再整份失败。
	//
	// 分类是站点内容运营配置的，随时可能冒出空名称、超长名、重复 slug。
	// 以前任一条不合格就 `return nil, error`，等于让一条脏数据废掉整个
	// 分类功能；跳过之后最坏只是少一个分类入口。
	for _, entry := range rows {
		row, _ := entry.(map[string]any)
		id, name := mapString(row, "slug"), mapString(row, "name")
		if id == "hot" || id == "" || name == "" || len([]rune(name)) > 48 || seen[id] {
			continue
		}
		if huangjuCategoryExcluded(id, name) {
			continue
		}
		if !validNativeCategory(sourceHuangju, id) {
			continue
		}
		seen[id] = true
		categories = append(categories, nativeCategory{ID: id, Name: name})
	}
	return categories, nil
}

func (d *Downloader) fetchHuangjuCatalogPage(ctx context.Context, page int, category, query string) ([]Drama, bool, error) {
	return d.fetchHuangjuCatalogPageSort(ctx, page, category, query, "")
}

// fetchHuangjuCatalogPageSortBy 把 CatalogSort 映射到黄剧 sort：
// heat->hot、date->new，其余回落默认（@new/空分类默认 new）。
func (d *Downloader) fetchHuangjuCatalogPageSortBy(ctx context.Context, page int, category, query, sort string) ([]Drama, bool, error) {
	override := ""
	switch normalizeCatalogSort(sort) {
	case "heat":
		override = "hot"
	case "date":
		override = "new"
	}
	return d.fetchHuangjuCatalogPageSort(ctx, page, category, query, override)
}

// fetchHuangjuCatalogPageSort 允许榜单显式指定 sort（hot/new）；
// sortOverride 为空时保持目录默认序（new）。0.8.36 目录默认改 new 后
// 榜单热播榜曾连带变成最新榜，这里把两条路径分开。
func (d *Downloader) fetchHuangjuCatalogPageSort(ctx context.Context, page int, category, query, sortOverride string) ([]Drama, bool, error) {
	if page < 1 || page > 1000000 || len(query) > 1024 || !validNativeCategory(sourceHuangju, category) {
		return nil, false, errors.New("黄剧目录查询参数无效")
	}
	// category / q / sort 独立拼参可叠加（筛选 P0）：显式 sort 优先；
	// 无显式时 @new/空分类默认 new（0.8.36 默认目录按时间从新到旧，
	// 以前的 sort=hot 让黄剧一进来就是热门老剧），分类内/搜索保持
	// 站方默认序不带 sort。
	values := url.Values{"page": {strconv.Itoa(page)}}
	if query != "" {
		values.Set("q", query)
	}
	if category != "" && category != huangjuNewestCategory {
		values.Set("category", category)
	}
	switch {
	case sortOverride == "hot" || sortOverride == "new":
		values.Set("sort", sortOverride)
	case query == "" && (category == huangjuNewestCategory || category == ""):
		values.Set("sort", "new")
	}
	response, err := d.huangjuClient().get(ctx, "/dramas", values, 4<<20)
	if err != nil {
		return nil, false, err
	}
	row, _ := huangjuPayload(response.value).(map[string]any)
	rows, valid := row["items"].([]any)
	if !valid || len(rows) > 500 {
		return nil, false, errors.New("黄剧目录数据格式无效")
	}
	pageSize := 20
	if row["pageSize"] != nil {
		pageSize, valid = huangjuInteger(row["pageSize"], 500)
		if !valid || pageSize < 1 {
			return nil, false, errors.New("黄剧分页数据格式无效")
		}
	}
	if row["page"] != nil {
		actualPage, valid := huangjuInteger(row["page"], 1000000)
		if !valid {
			return nil, false, errors.New("黄剧返回的页码无效")
		}
		// 站点把页码夹住了（要第 101 页，它回第 100 页）—— 说明它只服务到
		// 这里，再往后没有数据了。这是**正常收尾**，不是错误：
		// 当成错误会让整站目录被判"不完整"而丢弃，2000 部退回旧的 1200 部。
		if actualPage < page {
			return nil, false, nil
		}
		if actualPage != page {
			return nil, false, errors.New("黄剧返回的页码与请求不符")
		}
	}
	if len(rows) > pageSize {
		return nil, false, errors.New("黄剧分页数据格式无效")
	}
	hasMore := len(rows) >= pageSize
	if row["total"] != nil {
		total, valid := huangjuInteger(row["total"], 100000000)
		if !valid || total < len(rows) {
			return nil, false, errors.New("黄剧分页总数无效")
		}
		hasMore = page < (total+pageSize-1)/pageSize
	}
	if hasMore && len(rows) == 0 {
		return nil, false, errors.New("黄剧未返回应有的目录页，请重试")
	}
	items := make([]Drama, 0, len(rows))
	seen := map[string]bool{}
	for _, entry := range rows {
		value, _ := entry.(map[string]any)
		if huangjuRowExcluded(value) {
			continue
		}
		drama, err := huangjuDramaFromMap(value, d.providerBaseURL(sourceHuangju), "")
		if err != nil {
			return nil, false, err
		}
		if seen[drama.ID] {
			return nil, false, errors.New("黄剧目录包含重复剧集，请重试")
		}
		seen[drama.ID] = true
		items = append(items, drama)
	}
	return items, hasMore, nil
}

func (d *Downloader) fetchHuangjuDetail(ctx context.Context, sourceID string) (Drama, []Chapter, error) {
	if !validHuangjuID(sourceID) {
		return Drama{}, nil, errors.New("黄剧剧集地址无效")
	}
	response, err := d.huangjuClient().get(ctx, "/dramas/"+url.PathEscape(sourceID), nil, 8<<20)
	if err != nil {
		return Drama{}, nil, err
	}
	row, _ := huangjuPayload(response.value).(map[string]any)
	if huangjuRowExcluded(row) {
		return Drama{}, nil, errContentExcluded
	}
	drama, err := huangjuDramaFromMap(row, d.providerBaseURL(sourceHuangju), sourceID)
	if err != nil {
		return Drama{}, nil, err
	}
	rows, valid := row["episodes"].([]any)
	if !valid || len(rows) > 10000 {
		return Drama{}, nil, errors.New("黄剧分集目录格式无效")
	}
	chapters := make([]Chapter, 0, len(rows))
	seenIDs, seenNumbers := map[string]bool{}, map[int]bool{}
	for index, entry := range rows {
		episode, _ := entry.(map[string]any)
		if playable, ok := episode["playable"].(bool); ok && !playable {
			continue
		}
		id := mapString(episode, "id")
		if !validHuangjuID(id) || seenIDs[id] {
			return Drama{}, nil, errors.New("黄剧分集目录包含无效或重复分集")
		}
		number := index + 1
		if episode["epNo"] != nil {
			var valid bool
			number, valid = huangjuInteger(episode["epNo"], 100000)
			if !valid {
				return Drama{}, nil, errors.New("黄剧分集编号无效")
			}
			if number == 0 {
				number = index + 1
			}
		}
		if seenNumbers[number] {
			return Drama{}, nil, errors.New("黄剧分集编号重复，请刷新目录")
		}
		seenIDs[id], seenNumbers[number] = true, true
		chapters = append(chapters, Chapter{
			ID: providerChapterID(sourceHuangju, sourceID, id), Source: sourceHuangju,
			Title: fmt.Sprintf("第 %d 集", number), CurrentEpisode: json.RawMessage(strconv.Itoa(number)),
			VideoURL: "huangju-play://" + url.PathEscape(id), Referer: d.providerBaseURL(sourceHuangju) + "/",
		})
	}
	sort.SliceStable(chapters, func(i, j int) bool {
		left, _ := strconv.Atoi(chapters[i].EpisodeString(i + 1))
		right, _ := strconv.Atoi(chapters[j].EpisodeString(j + 1))
		return left < right
	})
	return drama, chapters, nil
}

var huangjuSignedCookie = regexp.MustCompile(`(?:^|[,;\s])CloudFront-(Policy|Signature|Key-Pair-Id)\s*=\s*([^;,\s"']+)`)

func huangjuExpiration(value any) time.Time {
	text := nativeText(value)
	if stamp, err := strconv.ParseInt(text, 10, 64); err == nil && stamp > 0 && stamp <= 253402300799000 {
		if stamp > 100000000000 {
			return time.UnixMilli(stamp)
		}
		return time.Unix(stamp, 0)
	}
	parsed, _ := time.Parse(time.RFC3339Nano, text)
	return parsed
}

func huangjuMediaCredentials(headers http.Header, address, site string, expiration any) (*providerMediaCredentials, error) {
	cookies := map[string]string{}
	expires := huangjuExpiration(expiration)
	rememberExpiry := func(value time.Time) {
		if !value.IsZero() && (expires.IsZero() || value.Before(expires)) {
			expires = value
		}
	}
	response := &http.Response{Header: headers}
	for _, cookie := range response.Cookies() {
		switch cookie.Name {
		case "CloudFront-Policy", "CloudFront-Signature", "CloudFront-Key-Pair-Id":
			cookies[cookie.Name] = cookie.Value
			rememberExpiry(cookie.Expires)
			if cookie.MaxAge != 0 {
				rememberExpiry(time.Now().Add(time.Duration(min(cookie.MaxAge, 86400*365)) * time.Second))
			}
		}
	}
	for _, header := range headers.Values("Set-Cookie") {
		for _, match := range huangjuSignedCookie.FindAllStringSubmatch(header, 12) {
			cookies["CloudFront-"+match[1]] = match[2]
		}
	}
	var values []string
	for _, name := range []string{"CloudFront-Policy", "CloudFront-Signature", "CloudFront-Key-Pair-Id"} {
		value := cookies[name]
		if value == "" || len(value) > 8192 || strings.ContainsAny(value, ",;\"\\") || strings.IndexFunc(value, func(r rune) bool { return r <= 32 || r >= 127 }) >= 0 {
			return nil, errors.New("黄剧未返回完整的媒体凭证，请重试")
		}
		values = append(values, name+"="+value)
	}
	if !expires.IsZero() && !time.Now().Before(expires) {
		return nil, errors.New("黄剧媒体凭证已过期，请检查设备时间后重试")
	}
	parsed, err := url.Parse(address)
	if err != nil || !isProviderHTTPMediaURL(address) || parsed.User != nil {
		return nil, errors.New("黄剧播放地址无效")
	}
	credentials := &providerMediaCredentials{
		cookie: strings.Join(values, "; "), origin: providerMediaOrigin(parsed),
		referer: site + "/", userAgent: huangjuUserAgent, expires: expires,
	}
	// 播放地址已改写到 CloudFront 分发域，请求时 Host 头要还原成
	// video.huangju.net（签名 Cookie 的 Resource 与 CloudFront 路由都按真实域名）。
	if huangjuHostForCloudFront(parsed.Hostname()) == "video.huangju.net" {
		credentials.hostOverride = "video.huangju.net"
	}
	return credentials, nil
}

// huangjuMediaAddress 把黄剧视频地址改写到 CloudFront 分发域。
// video.huangju.net 无代理直连会被 RST，分发域可直连；Host 头由
// providerMediaCredentials.hostOverride 还原成真实域名。
func huangjuMediaAddress(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || huangjuMediaCloudFrontHost == "" {
		return raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(parsed.Hostname(), "video.huangju.net") {
		return raw
	}
	parsed.Host = huangjuMediaCloudFrontHost
	return parsed.String()
}

// applyHuangjuVideoHost 把发往 video.huangju.net 的普通 GET（封面等无签名请求）
// 改写到 CloudFront 分发域，并用 Host 头保留真实域名。
func applyHuangjuVideoHost(request *http.Request) {
	if request == nil || request.URL == nil || huangjuMediaCloudFrontHost == "" {
		return
	}
	if !strings.EqualFold(request.URL.Hostname(), "video.huangju.net") {
		return
	}
	request.Host = "video.huangju.net"
	request.URL.Host = huangjuMediaCloudFrontHost
}

func (d *Downloader) resolveHuangjuMedia(ctx context.Context, task Task) (providerMedia, error) {
	source, sourceID, valid := splitProviderDramaID(task.DramaID)
	prefix := providerChapterID(sourceHuangju, sourceID, "")
	if !valid || source != sourceHuangju || !validHuangjuID(sourceID) || !strings.HasPrefix(task.Chapter.ID, prefix) {
		return providerMedia{}, errors.New("黄剧播放分集信息无效，请刷新详情")
	}
	id := strings.TrimPrefix(task.Chapter.ID, prefix)
	if !validHuangjuID(id) {
		return providerMedia{}, errors.New("黄剧分集地址无效")
	}
	response, err := d.huangjuClient().get(ctx, "/play/"+url.PathEscape(id), nil, 64<<10)
	if err != nil {
		return providerMedia{}, err
	}
	row, _ := huangjuPayload(response.value).(map[string]any)
	address, _ := row["url"].(string)
	address = huangjuMediaAddress(address)
	credentials, err := huangjuMediaCredentials(response.headers, address, d.providerBaseURL(sourceHuangju), row["expiresAt"])
	if err != nil {
		return providerMedia{}, err
	}
	media := providerMedia{URL: address, Referer: credentials.referer, credentials: credentials}
	parsed, _ := url.Parse(address)
	if strings.HasSuffix(strings.ToLower(parsed.Path), ".m3u8") {
		media.Playlist, media.URL, err = d.fetchMediaPlaylist(providerMediaContext(ctx, credentials), media.URL, media.Referer)
		if err != nil {
			return providerMedia{}, fmt.Errorf("获取黄剧播放列表失败：%w", err)
		}
		media.Duration = m3u8Duration(media.Playlist)
	}
	return media, nil
}
