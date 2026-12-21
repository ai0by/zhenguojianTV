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

// 通用 MacCMS JSON 采集 provider（2026-12）：走标准
// api.php/provide/vod 接口（ac=list/detail、t 分类、pg 分页、
// wd 搜索、ids 详情），与 provider_maccms.go 抓前端 HTML 是两条路。
// 参数化站源 id / 名称 / 接口候选 / 允许分类集，厂长、ikun 等
// 同类采集站后续只需加一份 profile。
//
// 森林资源（senlin）：纯成人向，黑洞默认不展示，只做在线目录、
// 不进目录快照（总量约 26.9 万条，远超快照分片量级）。
// 名称暗示未成年 / 非自愿的分类在 profile 层明确排除：不出现在
// 筛选面板，目录与搜索结果按分类 id 后过滤，详情也拒绝。
const (
	sourceSenlin     = "senlin"
	source155        = "zy155"
	sourceNaixx      = "naixx"
	sourceChangzhang = "changzhang"
	sourceHeitao     = "heitao"

	maccmsAPIRequestTTL = 15 * time.Second
	maccmsAPIMaxRows    = 500
	maccmsAPIMaxQuery   = 128
)

type maccmsAPIProfile struct {
	source     string
	name       string
	siteBase   string
	apiPath    string
	builtins   []string
	categories []nativeCategory
	// defaultTypeID：目录/搜索未选分类时向站方查询的父分类
	// （厂长只接短剧 t=5，含未分子类的 5,431 条）。
	defaultTypeID string
	// detailCatalog：ac=list 不带封面的站（厂长/奶香香）目录走 ac=detail。
	detailCatalog bool
	// titleDeny：保留分类内仍混入的违规标题词，目录/搜索/详情全挡。
	titleDeny []string
	// searchSuggest：wd 搜索被站方禁用（奶香香），改走 suggest 接口。
	searchSuggest bool
	// searchNoType：wd+t 返回空（155），分类内搜索只能全局搜后本地过滤。
	searchNoType bool
	// timeFilter：h 参数实测有效才给时间筛选菜单（森林/155/奶香香）。
	timeFilter bool
}

func (p maccmsAPIProfile) titleAllowed(title string) bool {
	for _, word := range p.titleDeny {
		if word != "" && strings.Contains(title, word) {
			return false
		}
	}
	return true
}

func (p maccmsAPIProfile) allowedCategory(id int) bool {
	for _, entry := range p.categories {
		if entry.ID == strconv.Itoa(id) {
			return true
		}
	}
	return false
}

var senlinCategories = []nativeCategory{
	{ID: "20", Name: "精品推荐"},
	{ID: "22", Name: "国产色情"},
	{ID: "23", Name: "主播直播"},
	{ID: "24", Name: "亚洲无码"},
	{ID: "25", Name: "亚洲有码"},
	{ID: "26", Name: "中文字幕"},
	{ID: "27", Name: "巨乳美乳"},
	{ID: "28", Name: "人妻熟女"},
	{ID: "30", Name: "欧美精品"},
	{ID: "32", Name: "伦理三级"},
	{ID: "33", Name: "成人动漫"},
	{ID: "35", Name: "制服丝袜"},
	{ID: "36", Name: "口交颜射"},
	{ID: "37", Name: "日本精品"},
	{ID: "38", Name: "Cosplay"},
	{ID: "39", Name: "素人自拍"},
	{ID: "40", Name: "台湾辣妹"},
	{ID: "41", Name: "韩国御姐"},
	{ID: "42", Name: "唯美港姐"},
	{ID: "43", Name: "东南亚AV"},
	{ID: "45", Name: "剧情介绍"},
	{ID: "46", Name: "多人多P"},
	{ID: "47", Name: "91探花"},
	{ID: "49", Name: "野外露出"},
	{ID: "50", Name: "古装扮演"},
	{ID: "51", Name: "女优系列"},
	{ID: "53", Name: "风情旗袍"},
	{ID: "54", Name: "兽耳系列"},
	{ID: "55", Name: "瑜伽裤"},
	{ID: "56", Name: "闷骚护士"},
	{ID: "57", Name: "过膝袜"},
	{ID: "59", Name: "传媒出品"},
	{ID: "60", Name: "女同性恋"},
	{ID: "61", Name: "男同性恋"},
	{ID: "63", Name: "恋腿狂魔"},
}

var zy155Categories = []nativeCategory{
	{ID: "38", Name: "女优明星"}, {ID: "6", Name: "中文字幕"},
	{ID: "1", Name: "无码专区"}, {ID: "15", Name: "美乳巨乳"},
	{ID: "8", Name: "欧美系列"}, {ID: "3", Name: "制服诱惑"},
	{ID: "11", Name: "熟女人妻"}, {ID: "14", Name: "多人群交"},
	{ID: "2", Name: "麻豆传媒"}, {ID: "13", Name: "女同性爱"},
	{ID: "40", Name: "AV解说"}, {ID: "39", Name: "SM调教"},
	{ID: "4", Name: "三级伦理"}, {ID: "37", Name: "欧美无码"},
}

var naixxCategories = []nativeCategory{
	{ID: "29", Name: "中文字幕"}, {ID: "28", Name: "日韩无码"},
	{ID: "33", Name: "女优明星"}, {ID: "30", Name: "AV解说"},
	{ID: "26", Name: "传媒剧情"}, {ID: "25", Name: "抖阴短片"},
	{ID: "20", Name: "国产自拍"}, {ID: "21", Name: "主播诱惑"},
	{ID: "27", Name: "日韩主播"}, {ID: "40", Name: "VR视角"},
	{ID: "39", Name: "女同性恋"}, {ID: "34", Name: "欧美激情"},
	{ID: "36", Name: "三级伦理"},
}

var changzhangCategories = []nativeCategory{
	{ID: "501", Name: "都市脑洞"}, {ID: "502", Name: "古装仙侠"},
	{ID: "503", Name: "反转爽文"}, {ID: "504", Name: "重生民国"},
	{ID: "505", Name: "穿越年代"}, {ID: "506", Name: "现代言情"},
	{ID: "507", Name: "闪婚离婚"}, {ID: "508", Name: "女恋总裁"},
	{ID: "5", Name: "未分类短剧"},
}

var adultTitleDeny = []string{"萝莉", "未成年", "幼女", "学生", "校园", "校服", "JK", "强奸", "迷奸", "下药", "偷拍", "偷窥", "流出", "黑料", "换脸", "乱伦", "母子", "父女", "网曝", "网爆"}

var heitaoCategories = []nativeCategory{
	{ID: "11", Name: "情感爱恋"},
	{ID: "12", Name: "职场权色"},
	{ID: "13", Name: "家庭纠葛"},
	{ID: "14", Name: "逆袭打脸"},
	{ID: "15", Name: "群芳后宫"},
	{ID: "16", Name: "年代风月"},
	{ID: "17", Name: "都市其他"},
	{ID: "21", Name: "宫廷权谋"},
	{ID: "22", Name: "武侠江湖"},
	{ID: "23", Name: "古装言情"},
	{ID: "24", Name: "后宫争宠"},
	{ID: "25", Name: "古装其他"},
	{ID: "31", Name: "宗门情仇"},
	{ID: "32", Name: "双修升级"},
	{ID: "33", Name: "系统逆袭"},
	{ID: "34", Name: "仙侠其他"},
	{ID: "41", Name: "未来科幻"},
	{ID: "42", Name: "游戏副本"},
	{ID: "43", Name: "异能超能"},
	{ID: "44", Name: "身体奇谭"},
	{ID: "45", Name: "末世求生"},
	{ID: "46", Name: "科幻其他"},
	{ID: "51", Name: "都市怪谈"},
	{ID: "52", Name: "鬼艳志怪"},
	{ID: "53", Name: "悬疑反转"},
	{ID: "54", Name: "灵异其他"},
	{ID: "61", Name: "综合脑洞"},
	{ID: "62", Name: "未分类型"},
	{ID: "65", Name: "耽美"},
}

var maccmsAPIProfiles = map[string]maccmsAPIProfile{
	sourceSenlin: {
		source:   sourceSenlin,
		name:     "森林资源",
		siteBase: "https://senlinzy.com",
		apiPath:  "/api.php/provide/vod/",
		builtins: []string{
			"https://slapibf.com",
			"https://beiyong.slapibf.com",
		},
		categories: senlinCategories, timeFilter: true,
	},
	source155: {
		source: source155, name: "155资源", siteBase: "https://155zy.com",
		apiPath: "/api.php/provide/vod/",
		// 大陆探针 apex 5/5、www 2/5，apex 在前；站点镜像 zy1-6 的
		// API 路径被关闭（503 closed），不能进池。
		builtins:     []string{"https://155api.com", "https://www.155api.com"},
		categories:   zy155Categories,
		titleDeny:    adultTitleDeny,
		searchNoType: true, timeFilter: true,
	},
	sourceNaixx: {
		source: sourceNaixx, name: "奶香香", siteBase: "https://naixxzy.com",
		apiPath: "/api.php/provide/vod/",
		// 30 个备用域名同后端，大陆探针全部 TLS 重置（同 CDN），
		// 在线目录大陆可能不可用靠有界缓存兜底；池内顺序供轮换，6/15 已失效剔除。
		builtins: []string{
			"https://naixxzy.com", "https://naixxzy1.com", "https://naixxzy.cc",
			"https://naixxzy2.com", "https://naixxzy3.com", "https://naixxzy4.com",
			"https://naixxzy5.com", "https://naixxzy7.com", "https://naixxzy8.com",
			"https://naixxzy9.com", "https://naixxzy10.com",
		},
		categories: naixxCategories, detailCatalog: true,
		titleDeny: adultTitleDeny, searchSuggest: true, timeFilter: true,
	},
	sourceChangzhang: {
		source: sourceChangzhang, name: "厂长资源", siteBase: "https://www.changzhang.tv",
		apiPath: "/api.php/provide/vod/",
		// 三域名同 Cloudflare 海外边缘，探针中位 www 最稳、api 曾失效；
		// 分片在大陆 CDN。旧 czzy 系列 WAF 403 且同库未证，不入池。
		builtins: []string{
			"https://www.changzhang.tv", "https://api.changzhang.tv", "https://changzhang.tv",
		},
		categories: changzhangCategories, defaultTypeID: "5", detailCatalog: true,
	},
	sourceHeitao: {
		source:   sourceHeitao,
		name:     "黑桃短剧",
		siteBase: "https://heitaodj.com",
		apiPath:  "/api.php/provide/vod/",
		builtins: []string{
			"https://zy.heitaodj.com",
			"https://heitaodj.com",
			"https://www.heitaodj.com",
			"https://heitaodj.cloud",
			"https://www.heitaodj.cloud",
		},
		categories: heitaoCategories,
	},
}

func maccmsAPIProfileFor(source string) (maccmsAPIProfile, bool) {
	profile, found := maccmsAPIProfiles[canonicalProviderSource(source)]
	return profile, found
}

type maccmsAPIRow struct {
	ID       int64  `json:"vod_id"`
	Name     string `json:"vod_name"`
	TypeID   int    `json:"type_id"`
	TypeName string `json:"type_name"`
	Pic      string `json:"vod_pic"`
	Remarks  string `json:"vod_remarks"`
	Content  string `json:"vod_content"`
	PlayFrom string `json:"vod_play_from"`
	PlayURL  string `json:"vod_play_url"`
	Time     string `json:"vod_time"`
	Year     string `json:"vod_year"`
	Score    string `json:"vod_score"`
	Class    string `json:"vod_class"`
}

// parseSenlinCategory 解析在线筛选编码：`<分类id>`、`<分类id>+h:<小时>`、
// `h:<小时>`（全部 + 近 N 小时）。筛选一律走接口参数 t/h 向站方查询，
// 不在本地缓存里过滤冒充在线结果。小时数只允许固定档位。
func parseSenlinCategory(category string) (typeID, hours string, ok bool) {
	category = strings.TrimSpace(category)
	if category == "" {
		return "", "", true
	}
	parts := strings.Split(category, "+")
	if len(parts) > 2 {
		return "", "", false
	}
	for _, part := range parts {
		if strings.HasPrefix(part, "h:") {
			hours = strings.TrimPrefix(part, "h:")
			switch hours {
			case "24", "168", "720":
			default:
				return "", "", false
			}
			continue
		}
		if typeID != "" || !ai2048NumericID(part) {
			return "", "", false
		}
		typeID = part
	}
	return typeID, hours, true
}

var senlinTimeCategories = []nativeCategory{
	{ID: "h:24", Name: "近24小时"},
	{ID: "h:168", Name: "近7天"},
	{ID: "h:720", Name: "近30天"},
}

type maccmsAPIPage struct {
	Code      int            `json:"code"`
	Msg       string         `json:"msg"`
	Page      int            `json:"page"`
	PageCount int            `json:"pagecount"`
	Limit     int            `json:"limit"`
	Total     int            `json:"total"`
	List      []maccmsAPIRow `json:"list"`
}

// maccmsAPICandidateBases 是单测覆盖点：记住的成功线路 → 远程镜像
// （source_mirrors.json）→ 内置主备接口域名。
var maccmsAPICandidateBases = func(d *Downloader, ctx context.Context, profile maccmsAPIProfile) []string {
	origins := d.providerBaseCandidates(ctx, profile.source, profile.builtins)
	bases := make([]string, 0, len(origins))
	seen := map[string]bool{}
	for _, origin := range origins {
		base := strings.TrimRight(origin, "/") + profile.apiPath
		if !seen[base] {
			seen[base] = true
			bases = append(bases, base)
		}
	}
	return bases
}

func (d *Downloader) maccmsAPIRequest(ctx context.Context, profile maccmsAPIProfile, values url.Values) (maccmsAPIPage, error) {
	bases := maccmsAPICandidateBases(d, ctx, profile)
	if len(bases) == 0 {
		return maccmsAPIPage{}, errors.New(profile.name + " 接口地址无效")
	}
	var lastErr error
	for _, base := range bases {
		if err := ctx.Err(); err != nil {
			return maccmsAPIPage{}, err
		}
		page, err := d.maccmsAPIRequestOnce(ctx, profile, base, values)
		if err == nil {
			if parsed, parseErr := url.Parse(base); parseErr == nil && parsed.Host != "" {
				d.rememberProviderHost(profile.source, parsed.Scheme+"://"+parsed.Host)
			}
			return page, nil
		}
		lastErr = err
	}
	return maccmsAPIPage{}, lastErr
}

func (d *Downloader) maccmsAPIRequestOnce(ctx context.Context, profile maccmsAPIProfile, base string, values url.Values) (maccmsAPIPage, error) {
	if !isProviderHTTPMediaURL(base) {
		return maccmsAPIPage{}, errors.New(profile.name + " 接口地址无效")
	}
	address := base + "?" + values.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return maccmsAPIPage{}, errors.New("无法创建" + profile.name + "请求")
	}
	site := base
	if parsed, parseErr := url.Parse(base); parseErr == nil && parsed.Host != "" {
		site = parsed.Scheme + "://" + parsed.Host
	}
	request.Header.Set("Accept", "application/json, text/plain, */*")
	request.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	request.Header.Set("User-Agent", soraniUserAgent)
	request.Header.Set("Origin", site)
	request.Header.Set("Referer", site+"/")
	response, err := d.doCatalogRequestWithTimeout(request, maccmsAPIRequestTTL)
	if err != nil {
		return maccmsAPIPage{}, fmt.Errorf("%s连接失败：%w", profile.name, publicError(err))
	}
	body, readErr := io.ReadAll(io.LimitReader(response.Body, providerMaxBodyBytes+1))
	response.Body.Close()
	observeSourceResponse(ctx, response)
	if readErr != nil || int64(len(body)) > providerMaxBodyBytes {
		return maccmsAPIPage{}, errors.New(profile.name + "返回的数据过大或读取失败")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return maccmsAPIPage{}, d.catalogResponseError(request, response, body)
	}
	var page maccmsAPIPage
	if err := json.Unmarshal(body, &page); err != nil {
		return maccmsAPIPage{}, fmt.Errorf("%s数据格式无效: %w", profile.name, err)
	}
	if page.Code != 1 {
		if detail := strings.TrimSpace(page.Msg); detail != "" {
			return maccmsAPIPage{}, errors.New(profile.name + "接口错误：" + truncate(detail, 120))
		}
		return maccmsAPIPage{}, fmt.Errorf("%s接口错误（code=%d）", profile.name, page.Code)
	}
	if len(page.List) > maccmsAPIMaxRows {
		return maccmsAPIPage{}, errors.New(profile.name + "目录结果过大")
	}
	return page, nil
}

func (p maccmsAPIProfile) dramaFromRow(row maccmsAPIRow) Drama {
	id := strconv.FormatInt(row.ID, 10)
	online := strings.TrimSpace(row.Time)
	if len(online) > 10 {
		online = online[:10]
	}
	if online == "" {
		online = strings.TrimSpace(row.Year)
	}
	var tags []string
	for _, tag := range strings.Split(row.Class, ",") {
		if tag = strings.TrimSpace(tag); tag != "" && len(tags) < 8 {
			tags = append(tags, tag)
		}
	}
	playURL := ""
	if chapters := parseMaccmsAPIPlayURL(row.PlayURL); len(chapters) == 1 {
		playURL = chapters[0].VideoURL
	}
	return Drama{
		PlayURL:      playURL,
		ID:           p.source + ":" + id,
		Source:       p.source,
		SourceID:     id,
		Title:        strings.TrimSpace(row.Name),
		Desc:         strings.TrimSpace(row.Content),
		Cover:        providerCoverAddress(row.Pic, p.siteBase+"/"),
		EpisodeCount: 1,
		Category:     strings.TrimSpace(row.TypeName),
		Tags:         tags,
		Heat:         strings.TrimSpace(row.Score),
		OnlineDate:   online,
		ChannelName:  p.name,
	}
}

func (d *Downloader) fetchMaccmsAPICatalogPage(ctx context.Context, source string, page int, category, query string) ([]Drama, bool, error) {
	profile, found := maccmsAPIProfileFor(source)
	if !found {
		return nil, false, errors.New("请选择有效站源")
	}
	if page < 1 || page > 100000 {
		return nil, false, errors.New(profile.name + "目录页码无效")
	}
	query = strings.TrimSpace(query)
	if len([]rune(query)) > maccmsAPIMaxQuery {
		return nil, false, errors.New(profile.name + "搜索关键词过长")
	}
	typeID, hours, valid := parseSenlinCategory(category)
	if !valid || (typeID != "" && !profile.allowedCategory(mustAtoi(typeID))) {
		return nil, false, errors.New(profile.name + "分类无效")
	}
	if query != "" && profile.searchSuggest {
		return d.fetchMaccmsAPISuggest(ctx, profile, query)
	}
	if typeID == "" && profile.defaultTypeID != "" {
		typeID = profile.defaultTypeID
	}
	// 「全部」与搜索会混入被排除分类，过滤后可能整页为空；
	// 向后多翻几页补齐，避免用户看到空列表误以为没数据。
	var items []Drama
	seen := map[int64]bool{}
	hasMore := false
	for attempt := 0; attempt < 5; attempt++ {
		current := page + attempt
		// 目录/搜索用 ac=list：不带 vod_play_url 与简介，单页体积
		// 约为 ac=detail 的 1/3（2026-12 实测 13KB vs 38KB），
		// 详情才用 ac=detail+ids。筛选参数 t/h/wd 都向站方查询。
		ac := "list"
		if profile.detailCatalog {
			ac = "detail"
		}
		values := url.Values{"ac": {ac}, "pg": {strconv.Itoa(current)}}
		if query != "" {
			// 155 搜索 pagesize<20 时 total 是假数，固定 100。
			values.Set("pagesize", "100")
		}
		if typeID != "" && !(query != "" && profile.searchNoType) {
			values.Set("t", typeID)
		}
		if hours != "" {
			values.Set("h", hours)
		}
		if query != "" {
			values.Set("wd", query)
		}
		payload, err := d.maccmsAPIRequest(ctx, profile, values)
		if err != nil {
			if len(items) > 0 {
				break
			}
			return nil, false, err
		}
		for _, row := range payload.List {
			if row.ID <= 0 || seen[row.ID] || strings.TrimSpace(row.Name) == "" {
				continue
			}
			if !profile.allowedCategory(row.TypeID) || !profile.titleAllowed(row.Name) {
				continue
			}
			if query != "" && profile.searchNoType && category != "" && hours == "" &&
				strconv.Itoa(row.TypeID) != strings.Split(category, "+")[0] {
				continue
			}
			seen[row.ID] = true
			items = append(items, profile.dramaFromRow(row))
		}
		hasMore = payload.PageCount > current
		if len(items) > 0 || !hasMore || typeID != "" {
			break
		}
	}
	return items, hasMore, nil
}

func mustAtoi(value string) int {
	number, _ := strconv.Atoi(strings.TrimSpace(value))
	return number
}

// parseMaccmsAPIPlayURL 解析 vod_play_url：线路间 $$$ 分隔，
// 集间 # 分隔，每集「名称$地址」。只取 http(s) 地址，
// 优先含 m3u8 的线路。
func parseMaccmsAPIPlayURL(raw string) []Chapter {
	type episode struct{ title, address string }
	var best []episode
	for _, group := range strings.Split(raw, "$$$") {
		var episodes []episode
		for _, part := range strings.Split(group, "#") {
			name, address, found := strings.Cut(part, "$")
			if !found {
				name, address = "", part
			}
			address = strings.TrimSpace(address)
			if !isProviderHTTPMediaURL(address) {
				continue
			}
			episodes = append(episodes, episode{strings.TrimSpace(name), address})
		}
		if len(episodes) == 0 {
			continue
		}
		if len(best) == 0 {
			best = episodes
			continue
		}
		bestM3U8 := strings.Contains(strings.ToLower(best[0].address), ".m3u8")
		thisM3U8 := strings.Contains(strings.ToLower(episodes[0].address), ".m3u8")
		if thisM3U8 && !bestM3U8 {
			best = episodes
		}
	}
	chapters := make([]Chapter, 0, len(best))
	for index, item := range best {
		title := item.title
		if title == "" {
			title = fmt.Sprintf("第%d集", index+1)
		}
		chapters = append(chapters, Chapter{
			ID:             strconv.Itoa(index + 1),
			Title:          title,
			VideoURL:       item.address,
			CurrentEpisode: json.RawMessage(strconv.Itoa(index + 1)),
		})
	}
	return chapters
}

func (d *Downloader) fetchMaccmsAPIDetail(ctx context.Context, source, sourceID string) (Drama, []Chapter, error) {
	profile, found := maccmsAPIProfileFor(source)
	if !found {
		return Drama{}, nil, errors.New("请选择有效站源")
	}
	if !ai2048NumericID(sourceID) {
		return Drama{}, nil, errors.New(profile.name + "剧集 ID 无效")
	}
	payload, err := d.maccmsAPIRequest(ctx, profile, url.Values{
		"ac":  {"detail"},
		"ids": {sourceID},
	})
	if err != nil {
		return Drama{}, nil, err
	}
	for _, row := range payload.List {
		if strconv.FormatInt(row.ID, 10) != sourceID {
			continue
		}
		if !profile.allowedCategory(row.TypeID) || !profile.titleAllowed(row.Name) {
			return Drama{}, nil, errors.New("该内容不在本站源收录范围内")
		}
		chapters := parseMaccmsAPIPlayURL(row.PlayURL)
		if len(chapters) == 0 {
			return Drama{}, nil, errors.New(profile.name + "未返回可用播放地址")
		}
		for index := range chapters {
			chapters[index].Source = profile.source
			chapters[index].Referer = profile.siteBase + "/"
		}
		drama := profile.dramaFromRow(row)
		drama.EpisodeCount = len(chapters)
		return drama, chapters, nil
	}
	return Drama{}, nil, errors.New(profile.name + "详情未返回该剧集，可能已下架")
}

// fetchMaccmsAPISuggest：奶香香 wd 搜索被站方禁用（返回 err not serarch），
// suggest 接口固定前 20 条且混入排除类，须批量 detail 后按白名单+
// 标题词过滤。大陆接口域名全灭时由上层回落有界本地缓存搜索。
func (d *Downloader) fetchMaccmsAPISuggest(ctx context.Context, profile maccmsAPIProfile, query string) ([]Drama, bool, error) {
	bases := maccmsAPICandidateBases(d, ctx, profile)
	var lastErr error
	for _, base := range bases {
		origin := strings.TrimSuffix(base, profile.apiPath)
		address := origin + "/index.php/ajax/suggest?mid=1&wd=" + url.QueryEscape(query)
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			continue
		}
		request.Header.Set("Accept", "application/json, text/plain, */*")
		request.Header.Set("User-Agent", soraniUserAgent)
		request.Header.Set("Referer", origin+"/")
		response, err := d.doCatalogRequestWithTimeout(request, maccmsAPIRequestTTL)
		if err != nil {
			lastErr = err
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(response.Body, providerMaxBodyBytes))
		response.Body.Close()
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			lastErr = errors.New(profile.name + "搜索失败")
			continue
		}
		var payload struct {
			List []struct {
				ID int64 `json:"id"`
			} `json:"list"`
		}
		if json.Unmarshal(body, &payload) != nil || len(payload.List) == 0 {
			return nil, false, nil
		}
		ids := make([]string, 0, len(payload.List))
		for _, entry := range payload.List {
			if entry.ID > 0 {
				ids = append(ids, strconv.FormatInt(entry.ID, 10))
			}
		}
		detail, err := d.maccmsAPIRequest(ctx, profile, url.Values{
			"ac": {"detail"}, "ids": {strings.Join(ids, ",")},
		})
		if err != nil {
			return nil, false, err
		}
		var items []Drama
		for _, row := range detail.List {
			if profile.allowedCategory(row.TypeID) && profile.titleAllowed(row.Name) {
				items = append(items, profile.dramaFromRow(row))
			}
		}
		return items, false, nil
	}
	if lastErr != nil {
		return nil, false, lastErr
	}
	return nil, false, errors.New(profile.name + "搜索失败")
}
