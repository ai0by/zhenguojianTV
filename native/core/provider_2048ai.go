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
	"time"
)

// 2048AI（2048ai）—— 成人向 AI 短剧 JSON API 站源，2026-12 接入。
// 默认隐藏在黑洞站源里（lib/models.dart 的 blackholeIds）。
//
// 上游接口（站点 https://2048ai.vip/media/ 的 SPA 前端实测）：
//
//	GET /short-dramas?productId=1&sortBy=heat&page=&size=   目录（热度序）
//	GET /search?productId=1&q=&page=&size=&contentType=drama&sortBy=relevance  搜索
//	GET /short-dramas/<id>?productId=1                      详情（剧集信息 + episodes[]）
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

func ai2048DramaFromRow(row ai2048Drama) Drama {
	id := strconv.FormatInt(row.ID, 10)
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
	category := ""
	if len(tags) > 0 {
		category = tags[0]
	}
	heat := row.HeatCount
	if heat == 0 {
		heat = row.ViewCount
	}
	return Drama{
		ID:           sourceAI2048 + ":" + id,
		Source:       sourceAI2048,
		SourceID:     id,
		Title:        strings.TrimSpace(row.Title),
		Desc:         strings.TrimSpace(row.Description),
		Cover:        providerCoverAddress(row.CoverURL, ai2048SiteBaseURL+"/"),
		EpisodeCount: row.EpisodeCount,
		Category:     category,
		Tags:         tags,
		Heat:         strconv.FormatInt(heat, 10),
		ChannelName:  "2048AI",
	}
}

func (d *Downloader) fetchAI2048CatalogPage(ctx context.Context, page int, category, query string) ([]Drama, bool, error) {
	if page < 1 || page > 10000 {
		return nil, false, errors.New("2048AI 目录页码无效")
	}
	query = strings.TrimSpace(query)
	if len([]rune(query)) > ai2048MaxQuery {
		return nil, false, errors.New("2048AI 搜索关键词过长")
	}
	values := url.Values{
		"productId": {"1"},
		"page":      {strconv.Itoa(page)},
		"size":      {strconv.Itoa(ai2048PageSize)},
	}
	route := "/short-dramas"
	if query != "" {
		route = "/search"
		values.Set("q", query)
		values.Set("contentType", "drama")
		values.Set("sortBy", "relevance")
	} else {
		values.Set("sortBy", "heat")
	}
	data, err := d.ai2048Request(ctx, route, values)
	if err != nil {
		return nil, false, err
	}
	var payload ai2048Page
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, false, errors.New("2048AI 目录数据格式无效")
	}
	if len(payload.Items) > ai2048MaxRows {
		return nil, false, errors.New("2048AI 目录结果过大")
	}
	items := make([]Drama, 0, len(payload.Items))
	seen := map[int64]bool{}
	for _, row := range payload.Items {
		if row.ID <= 0 || seen[row.ID] || strings.TrimSpace(row.Title) == "" {
			continue
		}
		// 搜索 contentType=drama 时只应回短剧；混进来的单视频没有
		// 选集结构，跳过以免详情链路对不上。
		if row.ContentType != "" && row.ContentType != "drama" {
			continue
		}
		seen[row.ID] = true
		items = append(items, ai2048DramaFromRow(row))
	}
	hasMore := payload.TotalPages > page
	if payload.TotalPages == 0 {
		hasMore = len(payload.Items) >= ai2048PageSize
	}
	return items, hasMore, nil
}

func (d *Downloader) fetchAI2048Detail(ctx context.Context, sourceID string) (Drama, []Chapter, error) {
	if !ai2048NumericID(sourceID) {
		return Drama{}, nil, errors.New("2048AI 剧集 ID 无效")
	}
	data, err := d.ai2048Request(ctx, "/short-dramas/"+url.PathEscape(sourceID), url.Values{"productId": {"1"}})
	if err != nil {
		return Drama{}, nil, err
	}
	var payload ai2048Detail
	if err := json.Unmarshal(data, &payload); err != nil {
		return Drama{}, nil, errors.New("2048AI 详情数据格式无效")
	}
	if payload.ID <= 0 || strconv.FormatInt(payload.ID, 10) != sourceID {
		return Drama{}, nil, errors.New("2048AI 详情与请求剧集不符")
	}
	if len(payload.Episodes) == 0 || len(payload.Episodes) > 10000 {
		return Drama{}, nil, errors.New("2048AI 分集目录格式无效")
	}
	drama := ai2048DramaFromRow(payload.ai2048Drama)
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
	episodeText := strings.TrimPrefix(strings.TrimSpace(task.Chapter.VideoURL), "2048ai-play://")
	episodeNo, err := strconv.Atoi(episodeText)
	if err != nil || episodeNo <= 0 {
		return providerMedia{}, errors.New("2048AI 分集无效")
	}
	_, sourceID, valid := splitProviderDramaID(task.DramaID)
	if !valid || !ai2048NumericID(sourceID) {
		return providerMedia{}, errors.New("2048AI 剧集信息无效，请刷新剧库")
	}
	data, err := d.ai2048Request(ctx, "/short-dramas/"+url.PathEscape(sourceID), url.Values{"productId": {"1"}})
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
				site := strings.TrimRight(d.providerBaseURL(sourceAI2048), "/")
				return providerMedia{URL: address, Referer: site + "/media/"}, nil
			}
		}
		return providerMedia{}, errors.New("该分集暂无可用播放地址")
	}
	return providerMedia{}, errors.New("该分集暂无可用播放地址")
}
