package core

import (
	"bytes"
	"context"
	"crypto/rand"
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

// 禁果短剧（jinguo）—— JSON API 站源，2026-12-07 接入。
//
// 上游接口（前端 API 客户端位于 assets/ios-install-BSqoO3DY.js）：
//
//	POST /api/v1/auth/device        设备注册，拿 Bearer token
//	GET  /api/v1/dramas?displayArea=HOME_FEED   全量目录（约 600 部，裸数组）
//	GET  /api/v1/dramas?sort=latest&q=<kw>      搜索
//	GET  /api/v1/dramas/<id>                    详情（drama + episodes[]）
//	GET  /api/v1/episodes/<epId>/play           按集取 m3u8（必须带 token）
//
// 两个实测坑（2026-12-07）：
//  1. auth/device 的 channelCode / attributionToken 必须传 **null**，传空串会
//     被上游判成异常请求并回 429「请求过于频繁」。鉴权还有 IP 频率限制，
//     所以 token 必须缓存，不能每次取流都注册设备。
//  2. 详情里的 locked / freeEpisodeCount 是**展示用标记**，实际 play 接口
//     对本抽样剧的末集仍然放行（allowance.allowed=true）。别在详情阶段
//     把 locked 的分集过滤掉，否则会白白少掉大半内容。
//
// 播放地址是明文 HLS（无 EXT-X-KEY），CDN 也不校验 Referer，播放侧只带
// 站点根地址即可，不需要额外请求头。
const (
	sourceJinguo = "jinguo"

	jinguoAPIPrefix  = "/api/v1"
	jinguoPageSize   = 24
	jinguoCatalogTTL = 10 * time.Minute
	jinguoRequestTTL = 12 * time.Second
	jinguoMaxRows    = 5000
	jinguoMaxID      = 32
	jinguoMaxQuery   = 128
)

// jinguoSiteBaseURL 是编译进 APK 的兜底地址，也是单测覆盖点。
// 远程镜像配置（config/source_mirrors.json 的 jinguo 段）优先于它。
var jinguoSiteBaseURL = "https://jinguoduanju.app"

type jinguoDrama struct {
	ID               int64    `json:"id"`
	Title            string   `json:"title"`
	Subtitle         string   `json:"subtitle"`
	CoverURL         string   `json:"coverUrl"`
	EpisodeCount     int      `json:"episodeCount"`
	FreeEpisodeCount int      `json:"freeEpisodeCount"`
	UnlockCoins      int      `json:"unlockCoins"`
	DownloadCoins    int      `json:"downloadCoins"`
	Heat             int      `json:"heat"`
	Tags             []string `json:"tags"`
	FilmType         string   `json:"filmType"`
}

type jinguoEpisode struct {
	ID              int64  `json:"id"`
	Number          int    `json:"number"`
	Title           string `json:"title"`
	DurationSeconds int    `json:"durationSeconds"`
	Locked          bool   `json:"locked"`
	Unlocked        bool   `json:"unlocked"`
}

type jinguoDetailPayload struct {
	Drama       jinguoDrama     `json:"drama"`
	Description string          `json:"description"`
	Episodes    []jinguoEpisode `json:"episodes"`
}

type jinguoPlayPayload struct {
	EpisodeID     int64  `json:"episodeId"`
	VideoURL      string `json:"videoUrl"`
	ResumeSeconds int    `json:"resumeSeconds"`
	Allowance     struct {
		Allowed          bool  `json:"allowed"`
		RemainingSeconds int64 `json:"remainingSeconds"`
	} `json:"allowance"`
}

type jinguoCatalogEntry struct {
	rows    []jinguoDrama
	expires time.Time
}

type jinguoAPIClient struct {
	downloader *Downloader
	base       string
	site       string

	mu      sync.Mutex
	token   string
	catalog jinguoCatalogEntry
}

func (d *Downloader) jinguoClient() *jinguoAPIClient {
	d.jinguoOnce.Do(func() {
		base := strings.TrimRight(d.providerBaseURL(sourceJinguo), "/")
		d.jinguo = &jinguoAPIClient{downloader: d, base: base, site: base}
	})
	return d.jinguo
}

// jinguoNewDeviceID 生成 UUID v4，格式与前端 crypto.randomUUID() 一致。
func jinguoNewDeviceID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		// crypto/rand 不可用时退回时间+计数器，至少保证格式合法且每次不同。
		now := time.Now().UnixNano()
		for i := range raw {
			raw[i] = byte(now >> (uint(i%8) * 8))
		}
	}
	raw[6] = raw[6]&0x0f | 0x40
	raw[8] = raw[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", raw[0:4], raw[4:6], raw[6:8], raw[8:10], raw[10:16])
}

func (client *jinguoAPIClient) rememberToken(token string) {
	if token == "" {
		return
	}
	client.mu.Lock()
	client.token = token
	client.mu.Unlock()
}

func (client *jinguoAPIClient) clearToken() {
	client.mu.Lock()
	client.token = ""
	client.mu.Unlock()
}

// ensureToken 注册设备并缓存 token。重复调用只发一次请求。
func (client *jinguoAPIClient) ensureToken(ctx context.Context) (string, error) {
	client.mu.Lock()
	if client.token != "" {
		token := client.token
		client.mu.Unlock()
		return token, nil
	}
	client.mu.Unlock()

	payload := map[string]any{
		"deviceId":         "h5:" + jinguoNewDeviceID(),
		"channelCode":      nil,
		"attributionToken": nil,
	}
	body, err := client.request(ctx, http.MethodPost, jinguoAPIPrefix+"/auth/device", payload, "", false)
	if err != nil {
		return "", err
	}
	var response struct {
		Token   string `json:"token"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &response); err != nil || response.Token == "" {
		if response.Message != "" {
			return "", errors.New("禁果设备注册失败：" + truncate(response.Message, 120))
		}
		return "", errors.New("禁果设备注册未返回 token")
	}
	client.rememberToken(response.Token)
	return response.Token, nil
}

// request 发一个 JSON API 请求；status 非 2xx 时返回带上游 message 的错误。
// allowRetry 为 true 且上游回 401 时，会重新注册设备再试一次。
func (client *jinguoAPIClient) request(ctx context.Context, method, route string, payload any, token string, allowRetry bool) ([]byte, error) {
	if client.base == "" || !isProviderHTTPMediaURL(client.base) {
		return nil, errors.New("禁果接口地址无效")
	}
	address := client.base + route
	var bodyReader io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		bodyReader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, address, bodyReader)
	if err != nil {
		return nil, errors.New("无法创建禁果请求")
	}
	request.Header.Set("Accept", "application/json, text/plain, */*")
	request.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	request.Header.Set("User-Agent", soraniUserAgent)
	request.Header.Set("Origin", client.site)
	request.Header.Set("Referer", client.site+"/")
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}

	response, err := client.downloader.doCatalogRequestWithTimeout(request, jinguoRequestTTL)
	if err != nil {
		return nil, fmt.Errorf("禁果连接失败：%w", publicError(err))
	}
	body, readErr := io.ReadAll(io.LimitReader(response.Body, providerMaxBodyBytes+1))
	response.Body.Close()
	observeSourceResponse(ctx, response)
	if readErr != nil || int64(len(body)) > providerMaxBodyBytes {
		return nil, errors.New("禁果返回的数据过大或读取失败")
	}
	if response.StatusCode == http.StatusUnauthorized && allowRetry {
		client.clearToken()
		fresh, tokenErr := client.ensureToken(ctx)
		if tokenErr == nil && fresh != token {
			return client.request(ctx, method, route, payload, fresh, false)
		}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		if detail := client.errorMessage(body); detail != "" {
			return nil, errors.New("禁果接口错误：" + truncate(detail, 120))
		}
		return nil, client.downloader.catalogResponseError(request, response, body)
	}
	return body, nil
}

func (client *jinguoAPIClient) errorMessage(body []byte) string {
	var response struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return ""
	}
	return response.Message
}

// catalogRows 一次拉全量目录并在进程内缓存。上游没有可靠的 offset 分页，
// 所以分页由本地切片完成。
func (client *jinguoAPIClient) catalogRows(ctx context.Context) ([]jinguoDrama, error) {
	client.mu.Lock()
	cached := client.catalog
	client.mu.Unlock()
	if len(cached.rows) > 0 && time.Now().Before(cached.expires) {
		return cached.rows, nil
	}
	body, err := client.request(ctx, http.MethodGet, jinguoAPIPrefix+"/dramas?displayArea=HOME_FEED", nil, "", false)
	if err != nil {
		return nil, err
	}
	rows := decodeJinguoRows(body)
	if len(rows) == 0 || len(rows) > jinguoMaxRows {
		return nil, errors.New("禁果目录数据格式无效")
	}
	client.mu.Lock()
	client.catalog = jinguoCatalogEntry{rows: rows, expires: time.Now().Add(jinguoCatalogTTL)}
	client.mu.Unlock()
	return rows, nil
}

func decodeJinguoRows(body []byte) []jinguoDrama {
	var rows []jinguoDrama
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&rows); err != nil {
		return nil
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil
	}
	return rows
}

func jinguoNumericID(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > jinguoMaxID {
		return false
	}
	number, err := strconv.ParseInt(value, 10, 64)
	return err == nil && number > 0
}

func jinguoCover(value string) string {
	return providerCoverAddress(value, jinguoSiteBaseURL+"/")
}

func jinguoDramaFromRow(row jinguoDrama) Drama {
	id := strconv.FormatInt(row.ID, 10)
	category := ""
	if len(row.Tags) > 0 {
		category = row.Tags[0]
	}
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
	desc := strings.TrimSpace(row.Subtitle)
	return Drama{
		ID:           sourceJinguo + ":" + id,
		Source:       sourceJinguo,
		SourceID:     id,
		Title:        strings.TrimSpace(row.Title),
		Desc:         desc,
		Cover:        jinguoCover(row.CoverURL),
		EpisodeCount: row.EpisodeCount,
		Category:     category,
		Tags:         tags,
		Heat:         strconv.Itoa(row.Heat),
		ChannelName:  "禁果",
	}
}

func (d *Downloader) fetchJinguoCatalogPage(ctx context.Context, page int, category, query string) ([]Drama, bool, error) {
	if page < 1 || page > 10000 {
		return nil, false, errors.New("禁果目录页码无效")
	}
	query = strings.TrimSpace(query)
	if len([]rune(query)) > jinguoMaxQuery {
		return nil, false, errors.New("禁果搜索关键词过长")
	}
	client := d.jinguoClient()
	var rows []jinguoDrama
	if query != "" {
		values := url.Values{"sort": {"latest"}, "q": {query}}
		body, err := client.request(ctx, http.MethodGet, jinguoAPIPrefix+"/dramas?"+values.Encode(), nil, "", false)
		if err != nil {
			return nil, false, err
		}
		rows = decodeJinguoRows(body)
		if len(rows) > jinguoMaxRows {
			return nil, false, errors.New("禁果搜索结果过大")
		}
	} else {
		var err error
		rows, err = client.catalogRows(ctx)
		if err != nil {
			return nil, false, err
		}
	}
	start := (page - 1) * jinguoPageSize
	if start >= len(rows) {
		return nil, false, nil
	}
	end := start + jinguoPageSize
	if end > len(rows) {
		end = len(rows)
	}
	items := make([]Drama, 0, end-start)
	for _, row := range rows[start:end] {
		if row.ID <= 0 || strings.TrimSpace(row.Title) == "" {
			continue
		}
		items = append(items, jinguoDramaFromRow(row))
	}
	return items, end < len(rows), nil
}

func (d *Downloader) fetchJinguoDetail(ctx context.Context, sourceID string) (Drama, []Chapter, error) {
	if !jinguoNumericID(sourceID) {
		return Drama{}, nil, errors.New("禁果剧集 ID 无效")
	}
	client := d.jinguoClient()
	body, err := client.request(ctx, http.MethodGet, jinguoAPIPrefix+"/dramas/"+url.PathEscape(sourceID), nil, "", false)
	if err != nil {
		return Drama{}, nil, err
	}
	var payload jinguoDetailPayload
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&payload); err != nil {
		return Drama{}, nil, errors.New("禁果详情数据格式无效")
	}
	if payload.Drama.ID <= 0 || strconv.FormatInt(payload.Drama.ID, 10) != sourceID {
		return Drama{}, nil, errors.New("禁果详情与请求剧集不符")
	}
	drama := jinguoDramaFromRow(payload.Drama)
	drama.Desc = strings.TrimSpace(payload.Description)
	if drama.Desc == "" {
		drama.Desc = strings.TrimSpace(payload.Drama.Subtitle)
	}
	if len(payload.Episodes) == 0 || len(payload.Episodes) > 10000 {
		return Drama{}, nil, errors.New("禁果分集目录格式无效")
	}
	chapters := make([]Chapter, 0, len(payload.Episodes))
	seen := map[int64]bool{}
	for _, episode := range payload.Episodes {
		if episode.ID <= 0 || seen[episode.ID] {
			continue
		}
		seen[episode.ID] = true
		number := episode.Number
		if number <= 0 {
			number = len(chapters) + 1
		}
		title := strings.TrimSpace(episode.Title)
		if title == "" {
			title = fmt.Sprintf("第%d集", number)
		}
		chapters = append(chapters, Chapter{
			ID:             strconv.FormatInt(episode.ID, 10),
			Source:         sourceJinguo,
			Title:          title,
			VideoURL:       "jinguo-play://" + strconv.FormatInt(episode.ID, 10),
			CurrentEpisode: json.RawMessage(strconv.Itoa(number)),
			Referer:        client.site + "/",
		})
	}
	if len(chapters) == 0 {
		return Drama{}, nil, errors.New("禁果未返回可用分集")
	}
	return drama, chapters, nil
}

func (d *Downloader) resolveJinguoPlayback(ctx context.Context, task Task) (providerMedia, error) {
	episodeID := strings.TrimPrefix(strings.TrimSpace(task.Chapter.VideoURL), "jinguo-play://")
	if !jinguoNumericID(episodeID) {
		return providerMedia{}, errors.New("禁果分集 ID 无效")
	}
	client := d.jinguoClient()
	token, err := client.ensureToken(ctx)
	if err != nil {
		return providerMedia{}, err
	}
	body, err := client.request(ctx, http.MethodGet, jinguoAPIPrefix+"/episodes/"+url.PathEscape(episodeID)+"/play", nil, token, true)
	if err != nil {
		return providerMedia{}, err
	}
	var payload jinguoPlayPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return providerMedia{}, errors.New("禁果取流数据格式无效")
	}
	address := strings.TrimSpace(payload.VideoURL)
	if address == "" || !isProviderHTTPMediaURL(address) {
		return providerMedia{}, errors.New("该分集暂无可用播放地址")
	}
	return providerMedia{URL: address, Referer: client.site + "/"}, nil
}
