package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 2048AI（2048ai）—— 成人向 AI 短剧 JSON API 站源，2026-12 接入。
// 默认隐藏在黑洞站源里（lib/models.dart 的 blackholeIds）。
//
// 上游接口（站点 https://2048ai.vip/media/ 的 SPA 前端实测）：
//
//	GET /short-dramas?productId=1&sortBy=heat&page=&size=   短剧目录（热度序）
//	GET /videos?productId=1&categoryId=&page=&size=         视频目录（新到旧）
//	GET /search?productId=1&q=&page=&size=&contentType=all&sortBy=relevance  搜索
//	GET /short-dramas/<id>?productId=1                      短剧详情（+ episodes[]）
//	GET /videos/<id>?productId=1                            视频详情（单集）
//
// 目录两路并集：短剧约 359 部、视频约 2.2 万条（2026-12 实测），帖子
// 不纳入。视频里 categoryId=29 是成人短剧的分集单视频，与短剧重复，
// 排除。短剧与视频是两套独立编号，ID 加 d/v 前缀区分（2048ai:d123 /
// 2048ai:v456），存量裸 id 2048ai:123 回落为短剧。
//
// API 在独立域名上，与站点域名分开轮换，所以基址单独维护，不走
// config/source_mirrors.json 的站点镜像。响应统一是
// {code,message,data:{items,total,page,size,totalPages}} 信封，详情的
// data 直接是剧对象。未登录即可目录 / 搜索 / 详情 / 播放，无验证码。
//
// 播放：episodes[].videoUrl 是 /jpg/... 形态的 m3u8 路径，直连回 403，
// 前端会改写到解码代理 https://gwbe.jw5cqzrc.work/api/resource-pool/
// m3u8/decode/by/path?path=<路径>，代理回的播放列表里分片与 AES-128
// key 都是绝对地址。改写规则照抄前端 videoPlayback 模块，见
// ai2048PlaybackURL。详情里只存 2048ai-play://<集号> 占位，播放时
// 重新拉详情换新鲜地址，避免缓存里的域名轮换后失效。
//
// 封面：coverUrl 是普通图片地址，但 /hr-ai/images/madou/ 等路径下的
// 图片前 100 字节被 XOR 混淆（前端 SecureImage 解密后转 base64 显示）。
// App 封面管线在 nativeDecodeCover 里尝试同一把钥匙还原。
const (
	sourceAI2048 = "2048ai"

	ai2048PageSize   = 24
	ai2048RequestTTL = 12 * time.Second
	ai2048MaxRows    = 5000
	ai2048MaxID      = 32
	ai2048MaxQuery   = 128
)

// 0.9.4：详情 404（资源已下架 / 老缓存 ID 失效）时用于触发按标题重定位。
var errAI2048Gone = errors.New("2048AI 资源已下架或不存在")

// ai2048SiteBaseURL 是站点地址（Referer / 封面来源），也是单测覆盖点。
// 远程镜像配置（config/source_mirrors.json 的 2048ai 段）优先于它。
var ai2048SiteBaseURL = "https://2048ai.vip"

// ai2048APIBaseURL 是接口基址，单测覆盖点。站点换域名时接口域名
// 通常一起轮换，届时改这里（或后续接入镜像配置）。
var ai2048APIBaseURL = "https://mdaiapi.2346dv1m.work/api/v1"

// ai2048M3U8DecodeBase 是前端改写 m3u8 时用的解码代理。
var ai2048M3U8DecodeBase = "https://gwbe.jw5cqzrc.work/api/resource-pool/m3u8/decode/by/path"

type ai2048Drama struct {
	ID           int64    `json:"id"`
	Title        string   `json:"title"`
	CoverURL     string   `json:"coverUrl"`
	Rating       float64  `json:"rating"`
	Completed    bool     `json:"completed"`
	EpisodeCount int      `json:"episodeCount"`
	Tags         []string `json:"tags"`
	HeatCount    int64    `json:"heatCount"`
	ViewCount    int64    `json:"viewCount"`
	ContentType  string   `json:"contentType"`
	Description  string   `json:"description"`
	CategoryID   int      `json:"categoryId"`
	CategoryName string   `json:"categoryName"`
	PublishedAt  string   `json:"publishedAt"`
	DurationSec  int      `json:"durationSec"`
	VideoURL     string   `json:"videoUrl"`
	BackupURLs   []string `json:"backupVideoUrls"`
}

const ai2048ExcludedVideoCategory = 29

var ai2048Categories = []nativeCategory{
	{ID: "drama", Name: "短剧·热门"},
	{ID: "drama:latest", Name: "短剧·最新"},
	{ID: "v:27", Name: "原创精选·每日更新"},
	{ID: "v:10", Name: "原创精选·联合原创"},
	{ID: "v:6", Name: "原创精选·麻豆原创AI"},
	{ID: "v:14", Name: "原创精选·重口调教"},
	{ID: "v:15", Name: "原创精选·直播大秀"},
	{ID: "v:9", Name: "原创精选·麻豆传媒"},
	{ID: "v:16", Name: "原创精选·网红主播"},
	{ID: "v:17", Name: "原创精选·媚黑母狗"},
	{ID: "v:1", Name: "国产视频·国产自拍"},
	{ID: "v:21", Name: "国产视频·反差母狗"},
	{ID: "v:7", Name: "国产视频·91大神"},
	{ID: "v:28", Name: "国产视频·世界杯专栏"},
	{ID: "v:22", Name: "国产视频·白虎嫩妹"},
	{ID: "v:24", Name: "国产视频·熟女偷情"},
	{ID: "v:25", Name: "国产视频·网黄原创"},
	{ID: "v:2", Name: "中文AV·中文字幕"},
}

func validAI2048Category(category string) bool {
	for _, entry := range ai2048Categories {
		if category == entry.ID {
			return true
		}
	}
	return false
}

func ai2048VideoCategoryAllowed(id int) bool {
	return validAI2048Category("v:" + strconv.Itoa(id))
}
func ai2048TitleAllowed(title string) bool {
	lower := strings.ToLower(title)
	for _, word := range adultTitleDeny {
		if strings.Contains(lower, strings.ToLower(word)) {
			return false
		}
	}
	return true
}
func ai2048RowAllowed(row ai2048Drama, kind string) bool {
	if !ai2048TitleAllowed(row.Title) {
		return false
	}
	if kind == "v" {
		return ai2048VideoCategoryAllowed(row.CategoryID)
	}
	return true
}

func ai2048ParseSourceID(value string) (kind, numeric string, ok bool) {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "d") || strings.HasPrefix(value, "v") {
		kind, numeric = value[:1], value[1:]
	} else {
		kind, numeric = "d", value
	}
	return kind, numeric, ai2048NumericID(numeric)
}

type ai2048Episode struct {
	VideoID        int64    `json:"videoId"`
	EpisodeNo      int      `json:"episodeNo"`
	Title          string   `json:"title"`
	TitleOverride  string   `json:"titleOverride"`
	VideoURL       string   `json:"videoUrl"`
	BackupVideoURL []string `json:"backupVideoUrls"`
	DurationSec    int      `json:"durationSec"`
}

type ai2048Detail struct {
	ai2048Drama
	Episodes []ai2048Episode `json:"episodes"`
}

type ai2048Page struct {
	Items      []ai2048Drama `json:"items"`
	Total      int           `json:"total"`
	Page       int           `json:"page"`
	Size       int           `json:"size"`
	TotalPages int           `json:"totalPages"`
}

func (d *Downloader) ai2048Request(ctx context.Context, route string, values url.Values) (json.RawMessage, error) {
	base := strings.TrimRight(ai2048APIBaseURL, "/")
	if base == "" || !isProviderHTTPMediaURL(base) {
		return nil, errors.New("2048AI 接口地址无效")
	}
	address := base + route
	if len(values) > 0 {
		address += "?" + values.Encode()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, errors.New("无法创建 2048AI 请求")
	}
	site := strings.TrimRight(d.providerBaseURL(sourceAI2048), "/")
	request.Header.Set("Accept", "application/json, text/plain, */*")
	request.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	request.Header.Set("User-Agent", soraniUserAgent)
	request.Header.Set("Origin", site)
	request.Header.Set("Referer", site+"/media/")
	response, err := d.doCatalogRequestWithTimeout(request, ai2048RequestTTL)
	if err != nil {
		return nil, fmt.Errorf("2048AI 连接失败：%w", publicError(err))
	}
	body, readErr := io.ReadAll(io.LimitReader(response.Body, providerMaxBodyBytes+1))
	response.Body.Close()
	observeSourceResponse(ctx, response)
	if readErr != nil || int64(len(body)) > providerMaxBodyBytes {
		return nil, errors.New("2048AI 返回的数据过大或读取失败")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		// 上游详情不存在时回 HTTP 404 + {"code":404,"message":"短剧不存在"}。
		// 以前直接抛英文 HTTP 404，用户只看到「没有这个资源」摸不着头脑；
		// 这里把业务文案带出来，并标成 errAI2048Gone 让详情层按标题重定位。
		var gone struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		}
		if json.Unmarshal(body, &gone) == nil && (response.StatusCode == http.StatusNotFound || gone.Code == 404) {
			return nil, fmt.Errorf("%w：%s", errAI2048Gone, truncate(strings.TrimSpace(gone.Message), 120))
		}
		return nil, d.catalogResponseError(request, response, body)
	}
	var envelope struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&envelope); err != nil || len(envelope.Data) == 0 {
		return nil, errors.New("2048AI 数据格式无效")
	}
	if envelope.Code != 0 && envelope.Code != 200 {
		if detail := strings.TrimSpace(envelope.Message); detail != "" {
			if envelope.Code == 404 {
				return nil, fmt.Errorf("%w：%s", errAI2048Gone, truncate(detail, 120))
			}
			return nil, errors.New("2048AI 接口错误：" + truncate(detail, 120))
		}
		return nil, fmt.Errorf("2048AI 接口错误（code=%d）", envelope.Code)
	}
	return envelope.Data, nil
}

func ai2048NumericID(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > ai2048MaxID {
		return false
	}
	number, err := strconv.ParseInt(value, 10, 64)
	return err == nil && number > 0
}

func ai2048DramaFromRow(row ai2048Drama, kind string) Drama {
	id := kind + strconv.FormatInt(row.ID, 10)
	tags := make([]string, 0, len(row.Tags))
	seen := map[string]bool{}
	for _, tag := range row.Tags {
		tag = strings.TrimSpace(tag)
		if tag == "" || seen[tag] || len([]rune(tag)) > 32 || len(tags) >= 16 {
			continue
		}
		seen[tag] = true
		tags = append(tags, tag)
	}
	category := strings.TrimSpace(row.CategoryName)
	if kind == "v" && row.CategoryID > 0 {
		for _, entry := range ai2048Categories {
			if entry.ID == "v:"+strconv.Itoa(row.CategoryID) && (category == "" || strings.HasSuffix(entry.Name, "·"+category)) {
				category = entry.Name
				break
			}
		}
	}
	if category == "" && len(tags) > 0 {
		category = tags[0]
	}
	if category == "" && kind == "d" {
		category = "短剧"
	}
	heat := row.HeatCount
	if heat == 0 {
		heat = row.ViewCount
	}
	episodes := row.EpisodeCount
	if kind == "v" {
		episodes = 1
	}
	online := strings.TrimSpace(row.PublishedAt)
	if len(online) > 10 {
		online = online[:10]
	}
	return Drama{
		ID:           sourceAI2048 + ":" + id,
		Source:       sourceAI2048,
		SourceID:     id,
		Title:        strings.TrimSpace(row.Title),
		Desc:         strings.TrimSpace(row.Description),
		Cover:        providerCoverAddress(row.CoverURL, ai2048SiteBaseURL+"/"),
		EpisodeCount: episodes,
		Category:     category,
		Tags:         tags,
		Heat:         strconv.FormatInt(heat, 10),
		OnlineDate:   online,
		ChannelName:  "2048AI",
	}
}

func (d *Downloader) ai2048FetchPage(ctx context.Context, route string, values url.Values) (ai2048Page, error) {
	data, err := d.ai2048Request(ctx, route, values)
	if err != nil {
		return ai2048Page{}, err
	}
	var payload ai2048Page
	if err := json.Unmarshal(data, &payload); err != nil {
		return ai2048Page{}, errors.New("2048AI 目录数据格式无效")
	}
	if len(payload.Items) > ai2048MaxRows {
		return ai2048Page{}, errors.New("2048AI 目录结果过大")
	}
	return payload, nil
}

func ai2048PageValues(page int) url.Values {
	return url.Values{
		"productId": {"1"},
		"page":      {strconv.Itoa(page)},
		"size":      {strconv.Itoa(ai2048PageSize)},
	}
}

func ai2048RowsToDramas(rows []ai2048Drama, kind string) []Drama {
	items := make([]Drama, 0, len(rows))
	seen := map[int64]bool{}
	for _, row := range rows {
		if row.ID <= 0 || seen[row.ID] || strings.TrimSpace(row.Title) == "" {
			continue
		}
		if !ai2048RowAllowed(row, kind) {
			continue
		}
		seen[row.ID] = true
		items = append(items, ai2048DramaFromRow(row, kind))
	}
	return items
}

func ai2048HasMore(payload ai2048Page, page int) bool {
	if payload.TotalPages > 0 {
		return payload.TotalPages > page
	}
	return len(payload.Items) >= ai2048PageSize
}

// ai2048ResolveSearchRows 补齐搜索行的分类。/search 返回行不带
// categoryId/categoryName（2026-12-27 实测），而视频行过滤靠
// CategoryID 白名单，缺字段会被整页丢弃、搜索恒空。分类内搜索
// 服务端已按 categoryId 过滤，直接用请求分类；全站搜索逐行查
// /videos/<id> 详情补分类（详情带 categoryId），查不到或分类
// 不在白名单的行保持 CategoryID=0，后续过滤 fail-closed 丢弃，
// 排除类不会因为缺字段漏进来。
func (d *Downloader) ai2048ResolveSearchRows(ctx context.Context, rows []ai2048Drama, category string) {
	if strings.HasPrefix(category, "v:") {
		if id, err := strconv.Atoi(strings.TrimPrefix(category, "v:")); err == nil {
			for index := range rows {
				if rows[index].ContentType == "video" && rows[index].CategoryID == 0 {
					rows[index].CategoryID = id
				}
			}
		}
		return
	}
	semaphore := make(chan struct{}, 6)
	var wait sync.WaitGroup
	for index := range rows {
		row := &rows[index]
		if row.ContentType != "video" || row.CategoryID != 0 || row.ID <= 0 {
			continue
		}
		wait.Add(1)
		go func() {
			defer wait.Done()
			select {
			case semaphore <- struct{}{}:
				defer func() { <-semaphore }()
			case <-ctx.Done():
				return
			}
			data, err := d.ai2048Request(ctx, "/videos/"+strconv.FormatInt(row.ID, 10), url.Values{"productId": {"1"}})
			if err != nil {
				return
			}
			var detail ai2048Drama
			if json.Unmarshal(data, &detail) != nil || detail.ID != row.ID {
				return
			}
			row.CategoryID = detail.CategoryID
			row.CategoryName = detail.CategoryName
			if len(row.Tags) == 0 {
				row.Tags = detail.Tags
			}
			if row.Description == "" {
				row.Description = detail.Description
			}
		}()
	}
	wait.Wait()
}

func (d *Downloader) fetchAI2048CatalogPage(ctx context.Context, page int, category, query string) ([]Drama, bool, error) {
	return d.fetchAI2048CatalogPageSort(ctx, page, category, query, "")
}

// fetchAI2048CatalogPageSort：目录 views 映射 sortBy=views
// （short-dramas 与 videos 两分支都认），搜索 heat 映射
// sortBy=heat；无显式 sort 保持现兼容（drama 热门/latest、
// 搜索 relevance、全部按发布时间合并）。
func (d *Downloader) fetchAI2048CatalogPageSort(ctx context.Context, page int, category, query, sort string) ([]Drama, bool, error) {
	sort = normalizeCatalogSort(sort)
	if page < 1 || page > 10000 {
		return nil, false, errors.New("2048AI 目录页码无效")
	}
	query = strings.TrimSpace(query)
	if len([]rune(query)) > ai2048MaxQuery {
		return nil, false, errors.New("2048AI 搜索关键词过长")
	}
	if query != "" {
		values := ai2048PageValues(page)
		values.Set("q", query)
		values.Set("contentType", "all")
		if sort == "heat" {
			values.Set("sortBy", "heat")
		} else {
			values.Set("sortBy", "relevance")
		}
		// 分类内搜索走接口参数（实测 categoryId/contentType 生效），
		// 不在本地缓存结果里过滤。
		switch {
		case category == "drama" || category == "drama:latest":
			values.Set("contentType", "drama")
		case strings.HasPrefix(category, "v:"):
			values.Set("contentType", "video")
			values.Set("categoryId", strings.TrimPrefix(category, "v:"))
		case category != "":
			return nil, false, errors.New("2048AI 分类无效")
		}
		payload, err := d.ai2048FetchPage(ctx, "/search", values)
		if err != nil {
			return nil, false, err
		}
		d.ai2048ResolveSearchRows(ctx, payload.Items, category)
		items := make([]Drama, 0, len(payload.Items))
		seen := map[string]bool{}
		for _, row := range payload.Items {
			kind := ""
			switch row.ContentType {
			case "drama":
				kind = "d"
			case "video":
				kind = "v"
			default:
				continue
			}
			if row.ID <= 0 || strings.TrimSpace(row.Title) == "" {
				continue
			}
			if !ai2048RowAllowed(row, kind) {
				continue
			}
			key := kind + strconv.FormatInt(row.ID, 10)
			if seen[key] {
				continue
			}
			seen[key] = true
			items = append(items, ai2048DramaFromRow(row, kind))
		}
		return items, ai2048HasMore(payload, page), nil
	}
	if category == "drama" || category == "drama:latest" {
		values := ai2048PageValues(page)
		switch {
		case sort == "views":
			values.Set("sortBy", "views")
		case category == "drama:latest":
			values.Set("sortBy", "latest")
		default:
			values.Set("sortBy", "heat")
		}
		payload, err := d.ai2048FetchPage(ctx, "/short-dramas", values)
		if err != nil {
			return nil, false, err
		}
		return ai2048RowsToDramas(payload.Items, "d"), ai2048HasMore(payload, page), nil
	}
	if strings.HasPrefix(category, "v:") {
		categoryID := strings.TrimPrefix(category, "v:")
		if !ai2048NumericID(categoryID) || !validAI2048Category(category) {
			return nil, false, errors.New("2048AI 分类无效")
		}
		values := ai2048PageValues(page)
		values.Set("categoryId", categoryID)
		if sort == "views" {
			values.Set("sortBy", "views")
		}
		payload, err := d.ai2048FetchPage(ctx, "/videos", values)
		if err != nil {
			return nil, false, err
		}
		return ai2048RowsToDramas(payload.Items, "v"), ai2048HasMore(payload, page), nil
	}
	if category != "" {
		return nil, false, errors.New("2048AI 分类无效")
	}
	videoValues := ai2048PageValues(page)
	dramaValues := ai2048PageValues(page)
	if sort == "views" {
		videoValues.Set("sortBy", "views")
		dramaValues.Set("sortBy", "views")
	} else {
		dramaValues.Set("sortBy", "latest")
	}
	videoPayload, videoErr := d.ai2048FetchPage(ctx, "/videos", videoValues)
	dramaPayload, dramaErr := d.ai2048FetchPage(ctx, "/short-dramas", dramaValues)
	if videoErr != nil && dramaErr != nil {
		return nil, false, videoErr
	}
	type datedDrama struct {
		drama       Drama
		publishedAt string
	}
	merged := make([]datedDrama, 0, len(videoPayload.Items)+len(dramaPayload.Items))
	for _, row := range videoPayload.Items {
		if row.ID <= 0 || strings.TrimSpace(row.Title) == "" || !ai2048RowAllowed(row, "v") {
			continue
		}
		merged = append(merged, datedDrama{ai2048DramaFromRow(row, "v"), row.PublishedAt})
	}
	for _, row := range dramaPayload.Items {
		if row.ID <= 0 || strings.TrimSpace(row.Title) == "" || !ai2048TitleAllowed(row.Title) {
			continue
		}
		merged = append(merged, datedDrama{ai2048DramaFromRow(row, "d"), row.PublishedAt})
	}
	// 显式 views 时两路都已按播放量返回，不再按发布时间重排。
	if sort != "views" {
		for i := 1; i < len(merged); i++ {
			for j := i; j > 0 && merged[j].publishedAt > merged[j-1].publishedAt; j-- {
				merged[j], merged[j-1] = merged[j-1], merged[j]
			}
		}
	}
	items := make([]Drama, 0, len(merged))
	seen := map[string]bool{}
	for _, entry := range merged {
		if seen[entry.drama.ID] {
			continue
		}
		seen[entry.drama.ID] = true
		items = append(items, entry.drama)
	}
	hasMore := ai2048HasMore(videoPayload, page) || ai2048HasMore(dramaPayload, page)
	return items, hasMore, errors.Join(videoErr, dramaErr)
}

// 0.9.4：详情 404（老缓存 ID 已下架）时按标题去搜索接口重定位新 ID。
// 2048 每天上下架资源，旧剧库里会留着已删除的 ID；直接报错用户只能看到
// 「没有这个资源」。搜索接口按标题能精确找回重新上架的同一部剧。
func ai2048NormalizeTitle(title string) string {
	title = strings.TrimSpace(title)
	var builder strings.Builder
	for _, r := range title {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			continue
		}
		if r >= 0xFF01 && r <= 0xFF5E {
			r -= 0xFEE0
		}
		builder.WriteRune(r)
	}
	return strings.ToLower(builder.String())
}

func (d *Downloader) ai2048RelocateByTitle(ctx context.Context, title, wantKind string) (kind, numeric string, ok bool) {
	title = strings.TrimSpace(title)
	if title == "" || len([]rune(title)) > ai2048MaxQuery {
		return "", "", false
	}
	values := ai2048PageValues(1)
	values.Set("q", title)
	values.Set("contentType", "all")
	values.Set("sortBy", "relevance")
	payload, err := d.ai2048FetchPage(ctx, "/search", values)
	if err != nil {
		return "", "", false
	}
	want := ai2048NormalizeTitle(title)
	for _, row := range payload.Items {
		if row.ID <= 0 || strings.TrimSpace(row.Title) == "" {
			continue
		}
		candidate := ""
		switch row.ContentType {
		case "drama":
			candidate = "d"
		case "video":
			candidate = "v"
		default:
			continue
		}
		if wantKind != "" && candidate != wantKind {
			continue
		}
		if ai2048NormalizeTitle(row.Title) != want {
			continue
		}
		return candidate, strconv.FormatInt(row.ID, 10), true
	}
	return "", "", false
}

func (d *Downloader) fetchAI2048Detail(ctx context.Context, sourceID string) (Drama, []Chapter, error) {
	return d.fetchAI2048DetailWithTitle(ctx, sourceID, "")
}

func (d *Downloader) fetchAI2048DetailWithTitle(ctx context.Context, sourceID, title string) (Drama, []Chapter, error) {
	kind, numericID, valid := ai2048ParseSourceID(sourceID)
	if !valid {
		return Drama{}, nil, errors.New("2048AI 剧集 ID 无效")
	}
	bare := sourceID == numericID
	if kind == "v" {
		drama, chapters, err := d.fetchAI2048VideoDetail(ctx, numericID)
		if errors.Is(err, errAI2048Gone) {
			if _, foundID, ok := d.ai2048RelocateByTitle(ctx, title, "v"); ok {
				return d.fetchAI2048VideoDetail(ctx, foundID)
			}
		}
		return drama, chapters, err
	}
	drama, chapters, err := d.fetchAI2048DramaDetail(ctx, numericID, bare)
	if errors.Is(err, errAI2048Gone) {
		if foundKind, foundID, ok := d.ai2048RelocateByTitle(ctx, title, ""); ok {
			if foundKind == "v" {
				return d.fetchAI2048VideoDetail(ctx, foundID)
			}
			if relocated, relocatedChapters, relocatedErr := d.fetchAI2048DramaDetail(ctx, foundID, false); relocatedErr == nil {
				return relocated, relocatedChapters, nil
			}
		}
	}
	return drama, chapters, err
}

func (d *Downloader) fetchAI2048DramaDetail(ctx context.Context, numericID string, legacyBareID bool) (Drama, []Chapter, error) {
	data, err := d.ai2048Request(ctx, "/short-dramas/"+url.PathEscape(numericID), url.Values{"productId": {"1"}})
	if err != nil {
		return Drama{}, nil, err
	}
	var payload ai2048Detail
	if err := json.Unmarshal(data, &payload); err != nil {
		return Drama{}, nil, errors.New("2048AI 详情数据格式无效")
	}
	if payload.ID <= 0 || strconv.FormatInt(payload.ID, 10) != numericID {
		return Drama{}, nil, errors.New("2048AI 详情与请求剧集不符")
	}
	if !ai2048TitleAllowed(payload.Title) {
		return Drama{}, nil, errContentExcluded
	}
	if len(payload.Episodes) == 0 || len(payload.Episodes) > 10000 {
		return Drama{}, nil, errors.New("2048AI 分集目录格式无效")
	}
	drama := ai2048DramaFromRow(payload.ai2048Drama, "d")
	if legacyBareID {
		drama.ID = sourceAI2048 + ":" + numericID
		drama.SourceID = numericID
	}
	if payload.EpisodeCount <= 0 {
		drama.EpisodeCount = len(payload.Episodes)
	}
	site := strings.TrimRight(d.providerBaseURL(sourceAI2048), "/")
	chapters := make([]Chapter, 0, len(payload.Episodes))
	seen := map[int]bool{}
	for _, episode := range payload.Episodes {
		number := episode.EpisodeNo
		if number <= 0 || seen[number] {
			continue
		}
		seen[number] = true
		title := strings.TrimSpace(episode.TitleOverride)
		if title == "" {
			title = strings.TrimSpace(episode.Title)
		}
		if title == "" {
			title = fmt.Sprintf("第%d集", number)
		}
		chapters = append(chapters, Chapter{
			ID:             strconv.Itoa(number),
			Source:         sourceAI2048,
			Title:          title,
			VideoURL:       "2048ai-play://" + strconv.Itoa(number),
			CurrentEpisode: json.RawMessage(strconv.Itoa(number)),
			Referer:        site + "/media/",
		})
	}
	if len(chapters) == 0 {
		return Drama{}, nil, errors.New("2048AI 未返回可用分集")
	}
	// 上游 episodes 不保证按集号排序，选集 UI 按数组顺序展示。
	for i := 1; i < len(chapters); i++ {
		for j := i; j > 0; j-- {
			left, _ := strconv.Atoi(chapters[j-1].ID)
			right, _ := strconv.Atoi(chapters[j].ID)
			if left <= right {
				break
			}
			chapters[j-1], chapters[j] = chapters[j], chapters[j-1]
		}
	}
	return drama, chapters, nil
}

func (d *Downloader) fetchAI2048VideoDetail(ctx context.Context, numericID string) (Drama, []Chapter, error) {
	data, err := d.ai2048Request(ctx, "/videos/"+url.PathEscape(numericID), url.Values{"productId": {"1"}})
	if err != nil {
		return Drama{}, nil, err
	}
	var payload ai2048Drama
	if err := json.Unmarshal(data, &payload); err != nil {
		return Drama{}, nil, errors.New("2048AI 详情数据格式无效")
	}
	if payload.ID <= 0 || strconv.FormatInt(payload.ID, 10) != numericID {
		return Drama{}, nil, errors.New("2048AI 详情与请求视频不符")
	}
	if !ai2048RowAllowed(payload, "v") {
		return Drama{}, nil, errContentExcluded
	}
	if strings.TrimSpace(payload.VideoURL) == "" && len(payload.BackupURLs) == 0 {
		return Drama{}, nil, errors.New("该视频暂无可用播放地址")
	}
	drama := ai2048DramaFromRow(payload, "v")
	site := strings.TrimRight(d.providerBaseURL(sourceAI2048), "/")
	chapters := []Chapter{{
		ID:             "1",
		Source:         sourceAI2048,
		Title:          "正片",
		VideoURL:       "2048ai-vplay://" + numericID,
		CurrentEpisode: json.RawMessage("1"),
		Referer:        site + "/media/",
	}}
	return drama, chapters, nil
}

// ai2048PlaybackURL 照抄前端 videoPlayback 模块的改写规则：
// /jpg/、/jpd/ 开头且无查询串的 m3u8 路径必须经解码代理；
// short-drama-preview/ 走接口域名的代理；其余绝对地址直连。
func ai2048PlaybackURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	path := strings.TrimLeft(parsed.Path, "/")
	if parsed.Query().Get("path") != "" &&
		(strings.HasSuffix(parsed.Path, "/m3u8/proxy") || strings.HasSuffix(parsed.Path, "/m3u8/decode/by/path")) {
		path = strings.TrimLeft(parsed.Query().Get("path"), "/")
	}
	if !strings.HasSuffix(strings.ToLower(path), ".m3u8") {
		return raw
	}
	if strings.HasPrefix(path, "short-drama-preview/") {
		apiOrigin := strings.TrimSuffix(strings.TrimRight(ai2048APIBaseURL, "/"), "/api/v1")
		return apiOrigin + "/api/v1/m3u8/proxy?path=" + url.QueryEscape(path)
	}
	if strings.HasSuffix(parsed.Path, "/m3u8/decode/by/path") {
		return raw
	}
	isProxy := strings.HasSuffix(parsed.Path, "/m3u8/proxy")
	lower := strings.ToLower(path)
	if (parsed.Scheme == "http" || parsed.Scheme == "https") && !isProxy &&
		(!(strings.HasPrefix(lower, "jpd/") || strings.HasPrefix(lower, "jpg/")) || parsed.RawQuery != "") {
		return raw
	}
	return ai2048M3U8DecodeBase + "?path=" + url.QueryEscape(path)
}

func (d *Downloader) resolveAI2048Playback(ctx context.Context, task Task) (providerMedia, error) {
	site := strings.TrimRight(d.providerBaseURL(sourceAI2048), "/")
	videoURL := strings.TrimSpace(task.Chapter.VideoURL)
	if strings.HasPrefix(videoURL, "2048ai-vplay://") {
		numericID := strings.TrimPrefix(videoURL, "2048ai-vplay://")
		if !ai2048NumericID(numericID) {
			_, sourceID, valid := splitProviderDramaID(task.DramaID)
			kind, parsed, ok := ai2048ParseSourceID(sourceID)
			if !valid || !ok || kind != "v" {
				return providerMedia{}, errors.New("2048AI 视频信息无效，请刷新剧库")
			}
			numericID = parsed
		}
		data, err := d.ai2048Request(ctx, "/videos/"+url.PathEscape(numericID), url.Values{"productId": {"1"}})
		if err != nil {
			return providerMedia{}, err
		}
		var payload ai2048Drama
		if err := json.Unmarshal(data, &payload); err != nil {
			return providerMedia{}, errors.New("2048AI 详情数据格式无效")
		}
		if !ai2048RowAllowed(payload, "v") {
			return providerMedia{}, errContentExcluded
		}
		for _, candidate := range append([]string{payload.VideoURL}, payload.BackupURLs...) {
			address := ai2048PlaybackURL(candidate)
			if address != "" && isProviderHTTPMediaURL(address) {
				return providerMedia{URL: address, Referer: site + "/media/"}, nil
			}
		}
		return providerMedia{}, errors.New("该视频暂无可用播放地址")
	}
	episodeText := strings.TrimPrefix(videoURL, "2048ai-play://")
	episodeNo, err := strconv.Atoi(episodeText)
	if err != nil || episodeNo <= 0 {
		return providerMedia{}, errors.New("2048AI 分集无效")
	}
	_, sourceID, valid := splitProviderDramaID(task.DramaID)
	kind, numericID, ok := ai2048ParseSourceID(sourceID)
	if !valid || !ok || kind != "d" {
		return providerMedia{}, errors.New("2048AI 剧集信息无效，请刷新剧库")
	}
	data, err := d.ai2048Request(ctx, "/short-dramas/"+url.PathEscape(numericID), url.Values{"productId": {"1"}})
	if err != nil {
		return providerMedia{}, err
	}
	var payload ai2048Detail
	if err := json.Unmarshal(data, &payload); err != nil {
		return providerMedia{}, errors.New("2048AI 详情数据格式无效")
	}
	for _, episode := range payload.Episodes {
		if episode.EpisodeNo != episodeNo {
			continue
		}
		candidates := append([]string{episode.VideoURL}, episode.BackupVideoURL...)
		for _, candidate := range candidates {
			address := ai2048PlaybackURL(candidate)
			if address != "" && isProviderHTTPMediaURL(address) {
				return providerMedia{URL: address, Referer: site + "/media/"}, nil
			}
		}
		return providerMedia{}, errors.New("该分集暂无可用播放地址")
	}
	return providerMedia{}, errors.New("该分集暂无可用播放地址")
}
