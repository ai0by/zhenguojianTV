package core

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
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

// 91短剧（91dj）与热浪短剧（relang）—— 成人向短剧站源，2026-12 接入。
// 默认隐藏在黑洞站源里（lib/models.dart 的 blackholeIds）。
//
// 两站是同一套 Nuxt SSR 前端 + 同一后端体系（播放 CDN 同为
// op.orwebn.cn，接口路径与加密参数完全一致），共用本文件实现，
// 只是接口基址与站点域名不同。上游接口（前端 JS 实测）：
//
//	POST /api.php/api/theater/exploreList  目录（page / limit）
//	POST /api.php/api/search/result        搜索（keyword / page）
//	POST /api.php/api/playlet/detail       详情（id，含 episodes[]）
//	POST /api.php/api/playlet/play         播放（video_id + episode_id）
//
// 请求为 application/x-www-form-urlencoded，带前端固定字段
// （bundleId / version / oauth_type / language / via）。响应信封
// {errcode,timestamp,data,sign}，data 是 AES-128-CBC 加密的
// base64 串，密钥与 IV 写在前端公开 JS 里（两站相同），解密后是
// {data,status,msg}。未登录即可目录 / 搜索 / 详情 / 全集播放。
//
// 域名与大陆访问（2026-12-18 核查、修正）：
//   - 91短剧：91dj1.com 是站方标注的「永久海外入口」；国内
//     入口页（91dj21.com 等编号域名）公布三条线路：两条随机
//     子域名 .cc 线路 + 一条 CloudFront 线路。
//   - 热浪短剧：relang66.com 是永久地址，站方 FAQ 明说大陆需
//     代理、国内免翻入口是 relang10.com；入口页公布泛域名
//     线路（*.bcumrxvb.cc 等随机子域名）。
//   - 前端写死的接口域名（www.91dj1.com / relang66.com）在
//     大陆直连 TLS 握手被 reset，但上面每条镜像线路的
//     /api.php 接口直连可达、返回正常加密信封（用户大陆网络
//     实测）。所以接口请求走镜像线路池：providerBaseCandidates
//     给出远程镜像（source_mirrors.json，国内线路在前）+ 内置
//     线路，逐个试 origin + "/api.php"，成功线路记进
//     rememberProviderHost；写死的海外接口域名只作最后兜底。
//
// 播放：详情只存 playlet-play://<episode_id> 占位，播放时调
// /api/playlet/play 换新鲜 video_url（m3u8 直链），避免缓存失效。
const (
	source91DJ   = "91dj"
	sourceRelang = "relang"

	playletPageSize   = 24
	playletRequestTTL = 15 * time.Second
	playletMaxRows    = 5000
	playletMaxID      = 32
	playletMaxQuery   = 128
)

// playletBuiltinOrigins 是内置线路池（与 source_mirrors.json
// 两组一致，国内线路在前、永久海外域名在后），远程镜像配置
// 拉不到时靠它保证接口仍走国内线路。
var playletBuiltinOrigins = map[string][]string{
	source91DJ: {
		"https://7fe6cda7.ajeetzwj.cc",
		"https://9920b1bf.ajeetzwj.cc",
		"https://7fe6cda7.cpcusxhw.cc",
		"https://9920b1bf.qsutaxxc.cc",
		"https://d10prclcyt9oi4.cloudfront.net",
		"https://91dj1.com",
	},
	sourceRelang: {
		"https://wie0w.aqagsgcs.cc",
		"https://gyvq9.aqagsgcs.cc",
		"https://4668.bcumrxvb.cc",
		"https://ceo.bcumrxvb.cc",
		"https://relang66.com",
	},
}

// playletAPIBases 是前端写死的海外接口基址，只作线路池全部
// 失败后的最后兜底（大陆直连会被 reset，海外网络可用）。
var playletAPIBases = map[string]string{
	source91DJ:   "https://www.91dj1.com/api.php",
	sourceRelang: "https://relang66.com/api.php",
}

// playletSiteBases 是两站站点地址（Referer / 封面来源）兜底值；
// 远程镜像配置（source_mirrors.json 对应段）优先于它，国内线路
// 排在前面。
var playletSiteBases = map[string]string{
	source91DJ:   "https://91dj1.com",
	sourceRelang: "https://relang66.com",
}

var playletChannelNames = map[string]string{
	source91DJ:   "91短剧",
	sourceRelang: "热浪短剧",
}

// 前端公开 JS 里的接口加解密参数，两站相同。
var (
	playletAESKey = []byte("2acf7e91e9864673")
	playletAESIV  = []byte("1c29882d3ddfcfd6")
)

type playletRow struct {
	VideoID       int64    `json:"video_id"`
	ID            int64    `json:"id"`
	Title         string   `json:"title"`
	Cover         string   `json:"cover"`
	Tags          []string `json:"tags"`
	Description   string   `json:"description"`
	Episodes      int      `json:"episodes"`
	EpisodeCount  int      `json:"episode_count"`
	PlayCount     int64    `json:"play_count"`
	SerializeText string   `json:"serialize_status_text"`
}

type playletEpisode struct {
	ID       int64 `json:"id"`
	Sort     int   `json:"sort"`
	Duration int   `json:"duration"`
	Access   struct {
		State   string `json:"state"`
		CanPlay bool   `json:"can_play"`
		IsTrial bool   `json:"is_trial"`
	} `json:"access"`
}

type playletDetail struct {
	playletRow
	Episodes []playletEpisode `json:"episodes"`
}

type playletPage struct {
	Total int          `json:"total"`
	Page  int          `json:"page"`
	Limit int          `json:"limit"`
	List  []playletRow `json:"list"`
}

// playletDecrypt 解开接口信封的 data 字段（AES-128-CBC + PKCS7，
// base64 传输，空格按前端规则还原为 +）。
func playletDecrypt(encoded string) ([]byte, error) {
	ciphertext, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(encoded, " ", "+"))
	if err != nil || len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return nil, errors.New("接口数据格式无效")
	}
	block, err := aes.NewCipher(playletAESKey)
	if err != nil {
		return nil, err
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, playletAESIV).CryptBlocks(plain, ciphertext)
	pad := int(plain[len(plain)-1])
	if pad < 1 || pad > aes.BlockSize || pad > len(plain) {
		return nil, errors.New("接口数据格式无效")
	}
	for _, value := range plain[len(plain)-pad:] {
		if int(value) != pad {
			return nil, errors.New("接口数据格式无效")
		}
	}
	return plain[:len(plain)-pad], nil
}

// playletDefaultCandidateBases 给出接口基址候选，顺序：
// 本进程记住的成功线路 → 远程镜像 → 内置线路（国内在前）→
// 写死的海外接口域名兜底。
func playletDefaultCandidateBases(d *Downloader, ctx context.Context, source string) []string {
	origins := d.providerBaseCandidates(ctx, source, playletBuiltinOrigins[source])
	bases := make([]string, 0, len(origins)+1)
	seen := map[string]bool{}
	for _, origin := range origins {
		base := origin + "/api.php"
		if !seen[base] {
			seen[base] = true
			bases = append(bases, base)
		}
	}
	if fallback := strings.TrimRight(playletAPIBases[source], "/"); fallback != "" && !seen[fallback] {
		bases = append(bases, fallback)
	}
	return bases
}

// playletCandidateBases 是单测覆盖点。
var playletCandidateBases = playletDefaultCandidateBases

func (d *Downloader) playletRequest(ctx context.Context, source, route string, values url.Values) (json.RawMessage, error) {
	bases := playletCandidateBases(d, ctx, source)
	if len(bases) == 0 {
		return nil, errors.New("站源接口地址无效")
	}
	var lastErr error
	for _, base := range bases {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data, err := d.playletRequestOnce(withoutProxyFallback(ctx), base, route, values)
		if err == nil {
			if parsed, parseErr := url.Parse(base); parseErr == nil && parsed.Host != "" {
				d.rememberProviderHost(source, parsed.Scheme+"://"+parsed.Host)
			}
			return data, nil
		}
		lastErr = err
	}
	// 直连轮询全失败：黑洞源且开关开启时逐个套代理池重试原接口地址。
	if proxyFallbackAllowed(source) && ctx.Err() == nil {
		for _, template := range d.orderedProxyPool(ctx) {
			for _, base := range bases {
				data, err := d.playletRequestAddress(withoutProxyFallback(ctx),
					expandProxyTemplate(template, strings.TrimRight(base, "/")+route),
					base, route, values)
				if err == nil {
					d.rememberPreferredProxyTemplate(template)
					return data, nil
				}
				lastErr = err
			}
			if ctx.Err() != nil {
				break
			}
		}
	}
	return nil, lastErr
}

func (d *Downloader) playletRequestOnce(ctx context.Context, base, route string, values url.Values) (json.RawMessage, error) {
	return d.playletRequestAddress(ctx, strings.TrimRight(base, "/")+route, base, route, values)
}

// playletRequestAddress 对完整地址发一次请求；base 只用于 Origin/Referer
// （代理阶段传原直连 base，地址是套了模板的代理地址）。
func (d *Downloader) playletRequestAddress(ctx context.Context, address, base, route string, values url.Values) (json.RawMessage, error) {
	base = strings.TrimRight(base, "/")
	if base == "" || address == "" {
		return nil, errors.New("站源接口地址无效")
	}
	form := url.Values{
		"bundleId":   {"com.pwa.mater"},
		"version":    {"1.3.2"},
		"oauth_type": {"web"},
		"language":   {"zh"},
		"via":        {"pwa"},
	}
	for key, list := range values {
		for _, value := range list {
			form.Add(key, value)
		}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address,
		strings.NewReader(form.Encode()))
	if err != nil {
		return nil, errors.New("无法创建站源请求")
	}
	site := base
	if parsed, parseErr := url.Parse(base); parseErr == nil && parsed.Host != "" {
		site = parsed.Scheme + "://" + parsed.Host
	}
	request.Header.Set("Accept", "application/json, text/plain, */*")
	request.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("User-Agent", soraniUserAgent)
	request.Header.Set("Origin", site)
	request.Header.Set("Referer", site+"/")
	response, err := d.doCatalogRequestWithTimeout(request, playletRequestTTL)
	if err != nil {
		return nil, fmt.Errorf("站源连接失败：%w", publicError(err))
	}
	body, readErr := io.ReadAll(io.LimitReader(response.Body, providerMaxBodyBytes+1))
	response.Body.Close()
	observeSourceResponse(ctx, response)
	if readErr != nil || int64(len(body)) > providerMaxBodyBytes {
		return nil, errors.New("站源返回的数据过大或读取失败")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, d.catalogResponseError(request, response, body)
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&envelope); err != nil || len(envelope.Data) == 0 {
		return nil, errors.New("站源数据格式无效")
	}
	plain := []byte(envelope.Data)
	var encoded string
	if err := json.Unmarshal(envelope.Data, &encoded); err == nil {
		plain, err = playletDecrypt(encoded)
		if err != nil {
			return nil, errors.New("站源数据格式无效")
		}
	}
	var inner struct {
		Data   json.RawMessage `json:"data"`
		Status int             `json:"status"`
		Msg    string          `json:"msg"`
	}
	if err := json.Unmarshal(plain, &inner); err != nil {
		return nil, errors.New("站源数据格式无效")
	}
	if inner.Status != 1 {
		if detail := strings.TrimSpace(inner.Msg); detail != "" {
			return nil, errors.New("站源接口错误：" + truncate(detail, 120))
		}
		return nil, fmt.Errorf("站源接口错误（status=%d）", inner.Status)
	}
	return inner.Data, nil
}

func playletNumericID(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > playletMaxID {
		return false
	}
	number, err := strconv.ParseInt(value, 10, 64)
	return err == nil && number > 0
}

func playletDramaFromRow(source string, row playletRow) Drama {
	id := row.VideoID
	if id <= 0 {
		id = row.ID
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
	category := ""
	if len(tags) > 0 {
		category = tags[0]
	}
	episodes := row.EpisodeCount
	if episodes <= 0 {
		episodes = row.Episodes
	}
	return Drama{
		ID:           source + ":" + strconv.FormatInt(id, 10),
		Source:       source,
		SourceID:     strconv.FormatInt(id, 10),
		Title:        strings.TrimSpace(row.Title),
		Desc:         strings.TrimSpace(row.Description),
		Cover:        providerCoverAddress(row.Cover, playletSiteBases[source]+"/"),
		EpisodeCount: episodes,
		Category:     category,
		Tags:         tags,
		Heat:         strconv.FormatInt(row.PlayCount, 10),
		ChannelName:  playletChannelNames[source],
	}
}

func (d *Downloader) fetchPlayletCatalogPage(ctx context.Context, source string, page int, category, query string) ([]Drama, bool, error) {
	return d.fetchPlayletCatalogPageSort(ctx, source, page, category, query, "")
}

// fetchPlayletCatalogPageSort：目录 heat->recommend=2、date->1，
// 空 sort 不带参保持站方默认；搜索不带排序参数。
func (d *Downloader) fetchPlayletCatalogPageSort(ctx context.Context, source string, page int, category, query, sort string) ([]Drama, bool, error) {
	if page < 1 || page > 10000 {
		return nil, false, errors.New("站源目录页码无效")
	}
	query = strings.TrimSpace(query)
	if len([]rune(query)) > playletMaxQuery {
		return nil, false, errors.New("站源搜索关键词过长")
	}
	values := url.Values{
		"page":  {strconv.Itoa(page)},
		"limit": {strconv.Itoa(playletPageSize)},
	}
	route := "/api/theater/exploreList"
	if query != "" {
		route = "/api/search/result"
		values.Set("keyword", query)
	} else {
		switch normalizeCatalogSort(sort) {
		case "heat":
			values.Set("recommend", "2")
		case "date":
			values.Set("recommend", "1")
		}
	}
	data, err := d.playletRequest(ctx, source, route, values)
	if err != nil {
		return nil, false, err
	}
	var payload playletPage
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, false, errors.New("站源目录数据格式无效")
	}
	if len(payload.List) > playletMaxRows {
		return nil, false, errors.New("站源目录结果过大")
	}
	items := make([]Drama, 0, len(payload.List))
	seen := map[int64]bool{}
	for _, row := range payload.List {
		id := row.VideoID
		if id <= 0 {
			id = row.ID
		}
		if id <= 0 || seen[id] || strings.TrimSpace(row.Title) == "" {
			continue
		}
		seen[id] = true
		items = append(items, playletDramaFromRow(source, row))
	}
	hasMore := len(payload.List) >= playletPageSize
	if payload.Total > 0 {
		hasMore = page*playletPageSize < payload.Total
	}
	return items, hasMore, nil
}

func (d *Downloader) fetchPlayletDetail(ctx context.Context, source, sourceID string) (Drama, []Chapter, error) {
	if !playletNumericID(sourceID) {
		return Drama{}, nil, errors.New("站源剧集 ID 无效")
	}
	data, err := d.playletRequest(ctx, source, "/api/playlet/detail", url.Values{"id": {sourceID}})
	if err != nil {
		return Drama{}, nil, err
	}
	var payload playletDetail
	if err := json.Unmarshal(data, &payload); err != nil {
		return Drama{}, nil, errors.New("站源详情数据格式无效")
	}
	id := payload.VideoID
	if id <= 0 {
		id = payload.ID
	}
	if id <= 0 || strconv.FormatInt(id, 10) != sourceID {
		return Drama{}, nil, errors.New("站源详情与请求剧集不符")
	}
	if len(payload.Episodes) == 0 || len(payload.Episodes) > 10000 {
		return Drama{}, nil, errors.New("站源分集目录格式无效")
	}
	drama := playletDramaFromRow(source, payload.playletRow)
	drama.EpisodeCount = len(payload.Episodes)
	site := strings.TrimRight(d.providerBaseURL(source), "/")
	chapters := make([]Chapter, 0, len(payload.Episodes))
	seen := map[int]bool{}
	for index, episode := range payload.Episodes {
		number := episode.Sort
		if number <= 0 {
			number = index + 1
		}
		if episode.ID <= 0 || seen[number] {
			continue
		}
		seen[number] = true
		chapters = append(chapters, Chapter{
			ID:             strconv.Itoa(number),
			Source:         source,
			Title:          fmt.Sprintf("第%d集", number),
			VideoURL:       "playlet-play://" + strconv.FormatInt(episode.ID, 10),
			CurrentEpisode: json.RawMessage(strconv.Itoa(number)),
			Referer:        site + "/",
		})
	}
	if len(chapters) == 0 {
		return Drama{}, nil, errors.New("站源未返回可用分集")
	}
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

func (d *Downloader) resolvePlayletPlayback(ctx context.Context, task Task) (providerMedia, error) {
	episodeText := strings.TrimPrefix(strings.TrimSpace(task.Chapter.VideoURL), "playlet-play://")
	if !playletNumericID(episodeText) {
		return providerMedia{}, errors.New("站源分集无效")
	}
	source, sourceID, valid := splitProviderDramaID(task.DramaID)
	if !valid || (source != source91DJ && source != sourceRelang) || !playletNumericID(sourceID) {
		return providerMedia{}, errors.New("站源剧集信息无效，请刷新剧库")
	}
	data, err := d.playletRequest(ctx, source, "/api/playlet/play", url.Values{
		"video_id":   {sourceID},
		"episode_id": {episodeText},
	})
	if err != nil {
		return providerMedia{}, err
	}
	var payload struct {
		VideoURL     string `json:"video_url"`
		VideoURLH265 string `json:"video_url_h265"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return providerMedia{}, errors.New("站源播放数据格式无效")
	}
	for _, candidate := range []string{payload.VideoURL, payload.VideoURLH265} {
		address := strings.TrimSpace(candidate)
		if address != "" && isProviderHTTPMediaURL(address) {
			site := strings.TrimRight(d.providerBaseURL(source), "/")
			return providerMedia{URL: address, Referer: site + "/"}, nil
		}
	}
	return providerMedia{}, errors.New("该分集暂无可用播放地址")
}
