package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Giri动漫（giriGiriLove）：纯 JSON 接口，日番季番为主（2026-12 实测
// 总量 3807，无国漫/长篇连载，字幕多为繁体）。目录/搜索走
// /api.php/Vod/get_list（offset/limit，搜索加 vod_name），详情走
// get_detail，vod_play_url 为 $$$/#/$ 分隔的 m3u8 直链，实测单域名
// 无拼接广告。vod_area 是季度（一月/四月/七月/十月），vod_year 与
// vod_area 参数实测可筛且能与搜索叠加，分类菜单只给这两组真实参数。
const (
	sourceGiri      = "giri"
	giriSiteBaseURL = "https://ani.girigirilove.com"
	// 封面主机与站点/接口主机不同：详情接口返回的 vod_pic 是相对路径
	// （upload/vod/...），按 ani 解析会得到 HTML 页面而不是图片（2026-12 实测），
	// 必须统一按 jpg 封面主机解析；目录接口返回的也正是 jpg 绝对地址。
	giriCoverBaseURL = "https://jpg.girigirilove.com/"
	giriAPIPath      = "/api.php/Vod/"
	giriPageSize     = 24
	giriMaxPage      = 100000
	giriMaxKeyword   = 128
	giriRequestTTL   = 15 * time.Second
)

var giriBuiltins = []string{"https://m3u8.girigirilove.com"}

var giriCategories = []nativeCategory{
	{ID: "s:一月", Name: "一月番"},
	{ID: "s:四月", Name: "四月番"},
	{ID: "s:七月", Name: "七月番"},
	{ID: "s:十月", Name: "十月番"},
	{ID: "y:2026", Name: "2026年"},
	{ID: "y:2025", Name: "2025年"},
	{ID: "y:2024", Name: "2024年"},
	{ID: "y:2023", Name: "2023年"},
	{ID: "y:2022", Name: "2022年"},
	{ID: "y:2021", Name: "2021年"},
	{ID: "y:2020", Name: "2020年"},
}

// parseGiriCategory 解析复合筛选编码 `s:<一月|四月|七月|十月>+y:<年份>`
// 的任意子集（段序固定 s 在前 y 在后，重复维度拒绝）。单段编码与
// 旧分类菜单 id 逐字一致，旧缓存桶兼容。
func parseGiriCategory(category string) (season, year string, ok bool) {
	category = strings.TrimSpace(category)
	if category == "" {
		return "", "", true
	}
	parts := strings.Split(category, "+")
	if len(parts) > 2 {
		return "", "", false
	}
	rank := -1
	for _, part := range parts {
		var segmentRank int
		switch {
		case strings.HasPrefix(part, "s:"):
			segmentRank = 0
			season = strings.TrimPrefix(part, "s:")
			switch season {
			case "一月", "四月", "七月", "十月":
			default:
				return "", "", false
			}
		case strings.HasPrefix(part, "y:"):
			segmentRank = 1
			year = strings.TrimPrefix(part, "y:")
			if len(year) != 4 || strings.IndexFunc(year, func(r rune) bool {
				return r < '0' || r > '9'
			}) >= 0 {
				return "", "", false
			}
		default:
			return "", "", false
		}
		if segmentRank <= rank {
			return "", "", false
		}
		rank = segmentRank
	}
	return season, year, true
}

func validGiriCategory(category string) bool {
	_, _, ok := parseGiriCategory(category)
	return ok
}

// giriOrderBy 把 CatalogSort 映射到 get_list 的 orderby 参数；
// 不支持/空返回空，不下发参数保持站方默认序。
func giriOrderBy(sort string) string {
	switch normalizeCatalogSort(sort) {
	case "views":
		return "hits"
	case "score":
		return "score"
	case "heat":
		return "hits_day"
	case "date":
		return "pubdate"
	}
	return ""
}

type giriRow struct {
	ID       maccmsFlexInt `json:"vod_id"`
	Name     string        `json:"vod_name"`
	Pic      string        `json:"vod_pic"`
	Remarks  string        `json:"vod_remarks"`
	Blurb    string        `json:"vod_blurb"`
	Content  string        `json:"vod_content"`
	Actor    string        `json:"vod_actor"`
	Score    string        `json:"vod_score"`
	Hits     maccmsFlexInt `json:"vod_hits"`
	HitsDay  maccmsFlexInt `json:"vod_hits_day"`
	HitsWeek maccmsFlexInt `json:"vod_hits_week"`
	HitsMon  maccmsFlexInt `json:"vod_hits_month"`
	Area     string        `json:"vod_area"`
	Year     string        `json:"vod_year"`
	Class    string        `json:"vod_class"`
	Time     maccmsFlexInt `json:"vod_time"`
	PlayFrom string        `json:"vod_play_from"`
	PlayURL  string        `json:"vod_play_url"`
}

type giriListPayload struct {
	Code maccmsFlexInt `json:"code"`
	Msg  string        `json:"msg"`
	Info struct {
		Total maccmsFlexInt `json:"total"`
		Rows  []giriRow     `json:"rows"`
	} `json:"info"`
}

type giriDetailPayload struct {
	Code maccmsFlexInt `json:"code"`
	Msg  string        `json:"msg"`
	Info giriRow       `json:"info"`
}

// giriAPIBases 是单测覆盖点：记住的成功线路 → 远程镜像 → 内置接口域名。
var giriAPIBases = func(d *Downloader, ctx context.Context) []string {
	return d.providerBaseCandidates(ctx, sourceGiri, giriBuiltins)
}

func (d *Downloader) giriRequest(ctx context.Context, route string, values url.Values, target any) error {
	bases := giriAPIBases(d, ctx)
	if len(bases) == 0 {
		return errors.New("Giri动漫接口地址无效")
	}
	var lastErr error
	for _, base := range bases {
		address := strings.TrimRight(base, "/") + giriAPIPath + route + "?" + values.Encode()
		if !isProviderHTTPMediaURL(address) {
			lastErr = errors.New("Giri动漫接口地址无效")
			continue
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			return errors.New("无法创建Giri动漫请求")
		}
		request.Header.Set("Accept", "application/json, text/plain, */*")
		request.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
		request.Header.Set("User-Agent", soraniUserAgent)
		request.Header.Set("Referer", giriSiteBaseURL+"/")
		response, err := d.doCatalogRequestWithTimeout(request, giriRequestTTL)
		if err != nil {
			lastErr = fmt.Errorf("Giri动漫连接失败：%w", publicError(err))
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(response.Body, providerMaxBodyBytes+1))
		response.Body.Close()
		observeSourceResponse(ctx, response)
		if readErr != nil || int64(len(body)) > providerMaxBodyBytes {
			lastErr = errors.New("Giri动漫返回的数据过大或读取失败")
			continue
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			lastErr = d.catalogResponseError(request, response, body)
			continue
		}
		if err := json.Unmarshal(body, target); err != nil {
			lastErr = fmt.Errorf("Giri动漫数据格式无效: %w", err)
			continue
		}
		if parsed, parseErr := url.Parse(base); parseErr == nil && parsed.Host != "" {
			d.rememberProviderHost(sourceGiri, parsed.Scheme+"://"+parsed.Host)
		}
		return nil
	}
	return lastErr
}

func giriEpisodeCount(remarks string) int {
	digits := strings.Builder{}
	for _, r := range remarks {
		if r >= '0' && r <= '9' {
			digits.WriteRune(r)
		} else if digits.Len() > 0 {
			break
		}
	}
	count, err := strconv.Atoi(digits.String())
	if err != nil || count <= 0 || count > 100000 {
		return 0
	}
	return count
}

// giriCoverAddress 把 Giri 的 vod_pic 统一成可访问的图片地址。
//
// 目录接口给的是 https://jpg.girigirilove.com/upload/... 绝对地址；详情接口
// 却给相对路径 upload/vod/...，且个别记录直接指向 ani.girigirilove.com
// （该主机对上传目录返回 HTML，不是图片）。统一按封面主机解析/改写。
func giriCoverAddress(pic string) string {
	address := providerCoverAddress(strings.TrimSpace(pic), giriCoverBaseURL)
	if address == "" {
		return ""
	}
	parsed, err := url.Parse(address)
	if err != nil {
		return address
	}
	switch strings.ToLower(parsed.Hostname()) {
	case "girigirilove.com", "www.girigirilove.com", "ani.girigirilove.com", "m3u8.girigirilove.com":
		parsed.Host = "jpg.girigirilove.com"
		return parsed.String()
	}
	return address
}

func giriDramaFromRow(row giriRow) Drama {
	id := strconv.FormatInt(int64(row.ID), 10)
	desc := strings.TrimSpace(row.Content)
	if desc == "" {
		desc = strings.TrimSpace(row.Blurb)
	}
	category := strings.TrimSpace(row.Area)
	if year := strings.TrimSpace(row.Year); year != "" && category != "" {
		category = year + "年" + category
	} else if year != "" {
		category = year + "年"
	}
	if category == "" {
		category = "日番"
	}
	var tags []string
	for _, tag := range strings.FieldsFunc(row.Class, func(r rune) bool { return r == ',' || r == '，' || r == '/' }) {
		if tag = strings.TrimSpace(tag); tag != "" && len(tags) < 8 {
			tags = append(tags, tag)
		}
	}
	online := ""
	if row.Time > 0 {
		online = time.Unix(int64(row.Time), 0).Format("2006-01-02")
	}
	cover := giriCoverAddress(row.Pic)
	return Drama{
		ID: providerDramaID(sourceGiri, id), Source: sourceGiri, SourceID: id,
		Title: strings.TrimSpace(row.Name), Name: strings.TrimSpace(row.Name),
		Desc: desc, Intro: desc, Cover: cover, CoverURL: cover,
		EpisodeCount: giriEpisodeCount(row.Remarks),
		Category:     category, ChannelName: "Giri动漫",
		Remark: strings.TrimSpace(row.Remarks), ReleaseStatus: knownReleaseStatus(row.Remarks),
		Score: normalizedVodScore(row.Score), Views: vodHitsText(row.Hits),
		OnlineDate: online, Tags: tags,
	}
}

func (d *Downloader) fetchGiriCatalogPage(ctx context.Context, page int, category, query string) ([]Drama, bool, error) {
	return d.fetchGiriCatalogPageSort(ctx, page, category, query, "")
}

func (d *Downloader) fetchGiriCatalogPageSort(ctx context.Context, page int, category, query, sort string) ([]Drama, bool, error) {
	if page < 1 || page > giriMaxPage {
		return nil, false, errors.New("Giri动漫目录页码无效")
	}
	if !validGiriCategory(category) {
		return nil, false, errors.New("Giri动漫分类无效")
	}
	query = strings.TrimSpace(query)
	if len([]rune(query)) > giriMaxKeyword {
		return nil, false, errors.New("Giri动漫搜索关键词过长")
	}
	values := url.Values{
		"offset": {strconv.Itoa((page - 1) * giriPageSize)},
		"limit":  {strconv.Itoa(giriPageSize)},
	}
	if query != "" {
		values.Set("vod_name", query)
	}
	season, year, _ := parseGiriCategory(category)
	if season != "" {
		values.Set("vod_area", season)
	}
	if year != "" {
		values.Set("vod_year", year)
	}
	if orderBy := giriOrderBy(sort); orderBy != "" {
		values.Set("orderby", orderBy)
	}
	var payload giriListPayload
	if err := d.giriRequest(ctx, "get_list", values, &payload); err != nil {
		return nil, false, err
	}
	if payload.Code != 1 {
		return nil, false, errors.New("Giri动漫接口错误：" + truncate(strings.TrimSpace(payload.Msg), 120))
	}
	if len(payload.Info.Rows) > maccmsAPIMaxRows {
		return nil, false, errors.New("Giri动漫目录结果过大")
	}
	items := make([]Drama, 0, len(payload.Info.Rows))
	seen := map[maccmsFlexInt]bool{}
	for _, row := range payload.Info.Rows {
		if row.ID <= 0 || seen[row.ID] || strings.TrimSpace(row.Name) == "" {
			continue
		}
		seen[row.ID] = true
		items = append(items, giriDramaFromRow(row))
	}
	hasMore := int64(page*giriPageSize) < int64(payload.Info.Total)
	return items, hasMore, nil
}

func (d *Downloader) fetchGiriDetail(ctx context.Context, sourceID string) (Drama, []Chapter, error) {
	if !ai2048NumericID(sourceID) {
		return Drama{}, nil, errors.New("Giri动漫剧集 ID 无效")
	}
	var payload giriDetailPayload
	if err := d.giriRequest(ctx, "get_detail", url.Values{"vod_id": {sourceID}}, &payload); err != nil {
		return Drama{}, nil, err
	}
	if payload.Code != 1 || strconv.FormatInt(int64(payload.Info.ID), 10) != sourceID {
		return Drama{}, nil, errors.New("Giri动漫详情未返回该剧集，可能已下架")
	}
	chapters := parseMaccmsAPIPlayURL(payload.Info.PlayURL)
	if len(chapters) == 0 {
		return Drama{}, nil, errors.New("Giri动漫未返回可用播放地址")
	}
	for index := range chapters {
		chapters[index].Source = sourceGiri
		chapters[index].Referer = giriSiteBaseURL + "/"
	}
	drama := giriDramaFromRow(payload.Info)
	drama.EpisodeCount = len(chapters)
	return drama, chapters, nil
}
