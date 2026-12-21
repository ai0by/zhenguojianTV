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
	// storeEpisodeURLs：目录行带全部分集播放地址存进 PlayURL（黑桃）。
	// 黑桃接口域名用户网络不可达、播放域名可达，快照必须带分集地址，
	// 详情在线失败时才能本地兜底起播；只给分集少、快照量小的站开，
	// 厂长那种 80+ 集的存全量会把目录缓存撑爆。
	storeEpisodeURLs bool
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
		// 官方帮助页只公布主/备两条采集接口（大陆探针 apex 5/5 在前）；
		// 站点镜像 155zy/1-8/10（含 www）首页与帮助页存活、API 当前
		// 503 closed，放池尾作轮换兜底：站方若把采集开到镜像域名，
		// 竞速自动接上，不必发版。logo 为站内相对路径，无独立域名。
		builtins: []string{
			"https://155api.com", "https://www.155api.com", "https://155zy.com",
			"https://155zy1.com", "https://155zy2.com", "https://155zy3.com",
			"https://155zy4.com", "https://155zy5.com", "https://155zy6.com",
			"https://155zy7.com", "https://155zy8.com", "https://155zy10.com",
			"https://www.155zy.com", "https://www.155zy1.com", "https://www.155zy2.com",
			"https://www.155zy3.com", "https://www.155zy4.com", "https://www.155zy5.com",
			"https://www.155zy6.com", "https://www.155zy7.com", "https://www.155zy8.com",
			"https://www.155zy10.com",
		},
		categories:   zy155Categories,
		titleDeny:    adultTitleDeny,
		searchNoType: true, timeFilter: true,
	},
	sourceNaixx: {
		source: sourceNaixx, name: "奶香香", siteBase: "https://naixxzy.com",
		apiPath: "/api.php/provide/vod/",
		// 官方公布 naixxzy.com/1-30 + 演示站 .cc，实测可用 31 个主机名
		// （含 www，6/15 已失效剔除）全进内置池与远程镜像；同后端大陆
		// 探针全部 TLS 重置，在线目录大陆可能不可用靠有界缓存兜底。
		// 地址发布页 nxxzyuan.cc/.vip 只列旧子集且 API 404，不进池。
		builtins: []string{
			"https://naixxzy.com", "https://www.naixxzy.com", "https://naixxzy1.com",
			"https://naixxzy.cc", "https://naixxzy2.com", "https://naixxzy3.com",
			"https://naixxzy4.com", "https://naixxzy5.com", "https://naixxzy7.com",
			"https://naixxzy8.com", "https://naixxzy9.com", "https://naixxzy10.com",
			"https://naixxzy11.com", "https://naixxzy12.com", "https://naixxzy13.com",
			"https://naixxzy14.com", "https://naixxzy16.com", "https://naixxzy17.com",
			"https://naixxzy18.com", "https://naixxzy19.com", "https://naixxzy20.com",
			"https://naixxzy21.com", "https://naixxzy22.com", "https://naixxzy23.com",
			"https://naixxzy24.com", "https://naixxzy25.com", "https://naixxzy26.com",
			"https://naixxzy27.com", "https://naixxzy28.com", "https://naixxzy29.com",
			"https://naixxzy30.com",
		},
		categories: naixxCategories, detailCatalog: true,
		titleDeny: adultTitleDeny, searchSuggest: true, timeFilter: true,
	},
	sourceChangzhang: {
		source: sourceChangzhang, name: "厂长资源", siteBase: "https://www.changzhang.tv",
		apiPath: "/api.php/provide/vod/",
		// 官方 api_url=api.changzhang.tv、public_url=changzhang.tv，
		// 三主机名同 Cloudflare 源站、接口实测全 200，www 探针最稳在前；
		// 分片在大陆 CDN。changzhang.one 疑早期镜像（访问验证挡住、
		// 同源未证）放池尾兜底。老观看站 czzy 集群发布页 cz01.vip
		// 只指向 WAF 观看站、无采集接口，不入池。
		builtins: []string{
			"https://www.changzhang.tv", "https://api.changzhang.tv", "https://changzhang.tv",
			"https://www.changzhang.one", "https://changzhang.one",
		},
		categories: changzhangCategories, defaultTypeID: "5", detailCatalog: true,
	},
	sourceHeitao: {
		source:   sourceHeitao,
		name:     "黑桃短剧",
		siteBase: "https://heitaodj.com",
		apiPath:  "/api.php/provide/vod/",
		// 采集接口官方只公布 zy 一条；官网/ys 当前 API 404，官方永久
		// 域名 heitaodj1-10.com 跳随机发布页（App 入口非采集接口），
		// 全放池尾作域名轮换兜底。heitaodj.cloud 是无关仿站，已剔除。
		builtins: []string{
			"https://zy.heitaodj.com", "https://heitaodj.com", "https://www.heitaodj.com",
			"https://ys.heitaodj.com", "https://heitaodj1.com", "https://heitaodj2.com",
			"https://heitaodj3.com", "https://heitaodj4.com", "https://heitaodj5.com",
			"https://heitaodj6.com", "https://heitaodj7.com", "https://heitaodj8.com",
			"https://heitaodj9.com", "https://heitaodj10.com",
		},
		categories: heitaoCategories,
		// 目录走 ac=detail 才能拿到 vod_play_url 进快照（ac=list 不带）；
		// 分集地址随快照下发，详情不依赖接口域名可达。
		detailCatalog: true, storeEpisodeURLs: true,
	},
}

func maccmsAPIProfileFor(source string) (maccmsAPIProfile, bool) {
	profile, found := maccmsAPIProfiles[canonicalProviderSource(source)]
	return profile, found
}

// maccmsFlexInt 兼容数字与字符串两种 JSON 写法：厂长 page/limit
// 返回字符串（"1"/"20"），其余站返回数字；写死 int 会让厂长整站
// 解析失败、目录恒为空（rc.12 真机实测）。
type maccmsFlexInt int64

func (value *maccmsFlexInt) UnmarshalJSON(data []byte) error {
	text := strings.Trim(strings.TrimSpace(string(data)), `"`)
	if text == "" || text == "null" {
		*value = 0
		return nil
	}
	number, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		if float, floatErr := strconv.ParseFloat(text, 64); floatErr == nil {
			*value = maccmsFlexInt(float)
			return nil
		}
		return err
	}
	*value = maccmsFlexInt(number)
	return nil
}

type maccmsAPIRow struct {
	ID       maccmsFlexInt `json:"vod_id"`
	Name     string        `json:"vod_name"`
	TypeID   maccmsFlexInt `json:"type_id"`
	TypeName string        `json:"type_name"`
	Pic      string        `json:"vod_pic"`
	Remarks  string        `json:"vod_remarks"`
	Content  string        `json:"vod_content"`
	PlayFrom string        `json:"vod_play_from"`
	PlayURL  string        `json:"vod_play_url"`
	Time     string        `json:"vod_time"`
	Year     string        `json:"vod_year"`
	Score    string        `json:"vod_score"`
	Class    string        `json:"vod_class"`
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
	Code      maccmsFlexInt  `json:"code"`
	Msg       string         `json:"msg"`
	Page      maccmsFlexInt  `json:"page"`
	PageCount maccmsFlexInt  `json:"pagecount"`
	Limit     maccmsFlexInt  `json:"limit"`
	Total     maccmsFlexInt  `json:"total"`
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

// maccmsAPIHedgeDelay 是线路竞速的对冲间隔：首条线路 3 秒没回就
// 并行试下一条。串行换线时首条域名被墙/挂死要等满 15 秒超时，
// 用户看到的就是「没数据」；155 只有两个接口域名、黑桃主接口
// 用户网络不可达，都靠竞速把可用线路顶上来。
const maccmsAPIHedgeDelay = 3 * time.Second

func (d *Downloader) maccmsAPIRequest(ctx context.Context, profile maccmsAPIProfile, values url.Values) (maccmsAPIPage, error) {
	bases := maccmsAPICandidateBases(d, ctx, profile)
	if len(bases) == 0 {
		return maccmsAPIPage{}, errors.New(profile.name + " 接口地址无效")
	}
	type outcome struct {
		base string
		page maccmsAPIPage
		err  error
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan outcome, len(bases))
	started := 0
	start := func() {
		base := bases[started]
		attemptCtx := ctx
		if started > 0 {
			// 对冲线路跳过同站源串行门，否则会被首条挂死的请求堵住。
			attemptCtx = context.WithValue(ctx, skipCatalogGateKey{}, true)
		}
		started++
		go func() {
			page, err := d.maccmsAPIRequestOnce(attemptCtx, profile, base, values)
			results <- outcome{base: base, page: page, err: err}
		}()
	}
	start()
	var lastErr error
	finished := 0
	for finished < len(bases) {
		var timer <-chan time.Time
		if started < len(bases) && started-finished < 4 {
			timer = time.After(maccmsAPIHedgeDelay)
		}
		select {
		case <-timer:
			start()
		case result := <-results:
			finished++
			if result.err == nil {
				if parsed, parseErr := url.Parse(result.base); parseErr == nil && parsed.Host != "" {
					d.rememberProviderHost(profile.source, parsed.Scheme+"://"+parsed.Host)
				}
				return result.page, nil
			}
			lastErr = result.err
			if ctx.Err() != nil {
				return maccmsAPIPage{}, ctx.Err()
			}
			// 一条线路明确失败就立刻顶上下一条，不等对冲间隔。
			if started < len(bases) && finished == started {
				start()
			}
		case <-ctx.Done():
			return maccmsAPIPage{}, ctx.Err()
		}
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
	id := strconv.FormatInt(int64(row.ID), 10)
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
	episodeCount := 1
	if chapters := parseMaccmsAPIPlayURL(row.PlayURL); len(chapters) == 1 {
		playURL = chapters[0].VideoURL
	} else if len(chapters) > 1 && p.storeEpisodeURLs {
		// 黑桃：全部分集地址原样存入（名称$地址#名称$地址），
		// 快照/缓存条目详情失败时 parseMaccmsAPIPlayURL 还原分集。
		playURL = strings.TrimSpace(row.PlayURL)
		episodeCount = len(chapters)
	}
	return Drama{
		PlayURL:      playURL,
		ID:           p.source + ":" + id,
		Source:       p.source,
		SourceID:     id,
		Title:        strings.TrimSpace(row.Name),
		Desc:         strings.TrimSpace(row.Content),
		Cover:        providerCoverAddress(row.Pic, p.siteBase+"/"),
		EpisodeCount: episodeCount,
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
	seen := map[maccmsFlexInt]bool{}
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
		before := len(items)
		for _, row := range payload.List {
			if row.ID <= 0 || seen[row.ID] || strings.TrimSpace(row.Name) == "" {
				continue
			}
			if !profile.allowedCategory(int(row.TypeID)) || !profile.titleAllowed(row.Name) {
				continue
			}
			if query != "" && profile.searchNoType && category != "" && hours == "" &&
				strconv.Itoa(int(row.TypeID)) != strings.Split(category, "+")[0] {
				continue
			}
			seen[row.ID] = true
			items = append(items, profile.dramaFromRow(row))
		}
		hasMore = int(payload.PageCount) > current
		// 「全部」过滤后一页可能只剩个位数（155 首屏实测 7 条），
		// 继续向后翻补到一屏，避免看起来像没数据；分类页通常一页满。
		if len(items) >= 20 || !hasMore || attempt > 0 && len(items) == before {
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
		if strconv.FormatInt(int64(row.ID), 10) != sourceID {
			continue
		}
		if !profile.allowedCategory(int(row.TypeID)) || !profile.titleAllowed(row.Name) {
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
			if profile.allowedCategory(int(row.TypeID)) && profile.titleAllowed(row.Name) {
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
