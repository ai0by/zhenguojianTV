package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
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
// 森林资源（senlin）：纯成人向，黑洞默认不展示；总量约 26.9 万条，
// 与桃花/鲨鱼同为大库快照源，采集走 pagesize=100 + ac=detail
// （目录行带分集地址与简介进快照，见 profile 的 catalogPageSize）。
// 名称暗示未成年 / 非自愿的分类在 profile 层明确排除：不出现在
// 筛选面板，目录与搜索结果按分类 id 后过滤，详情也拒绝。
const (
	sourceSenlin     = "senlin"
	source155        = "zy155"
	sourceNaixx      = "naixx"
	sourceChangzhang = "changzhang"
	sourceHeitao     = "heitao"
	sourceModu       = "modu"
	sourceModuR18    = "modu-r18"
	sourceTaohua     = "taohua"
	source91MD       = "91md"
	sourceShayu      = "shayu"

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
	// defaultTypeID：目录/搜索未选分类时向站方查询的父分类；留空表示
	// 全部类型（厂长 2026-12 起 43 个分类全接，不再钉死短剧 t=5）。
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
	// yearFilter / isendFilter：year（年份）/ isend（1 完结 0 连载）
	// 参数实测有效的站才开。档位不进分类菜单，由 Dart 筛选面板按
	// 能力声明构造复合编码，native 只按 flag 门控并下发参数。
	yearFilter  bool
	isendFilter bool
	// mergeAllCategories：「全部」不带 t 会混入未收录大类（魔都全站含
	// 电影/连续剧/伦理/里番），改为逐个允许分类同页查询后按更新时间合并。
	mergeAllCategories bool
	// hideScore / hideHits：站方字段是合成/随机假值时不下发，避免
	// 界面把假评分/假播放量当真数据展示（91麻豆评分近均匀整数、
	// 鲨鱼 hits/score 均为 1-1000 种子随机，2026-12-26 实测）。
	hideScore bool
	hideHits  bool
	// searchNoTime：wd+h 叠加是假的（鲨鱼 total 不变、逐页后过滤），
	// 搜索时不下发 h，改按 vod_time 本地过滤。
	searchNoTime bool
	// storeEpisodeURLs：目录行带全部分集播放地址存进 PlayURL（黑桃/魔都）。
	// 接口域名不可达、播放域名可达时，快照必须带分集地址，详情在线
	// 失败时才能本地兜底起播。长番（魔都国产均 75 集）靠
	// encodeMaccmsAPIPlayURL 紧凑编码控制体积；厂长那种大库仍不开。
	// 森林/桃花/鲨鱼进大库快照后同开（单集为主，多集走紧凑编码），
	// 且必须配 detailCatalog：ac=list 行不带 vod_play_url/vod_content，
	// 只开本 flag 等于没开。
	storeEpisodeURLs bool
	// catalogPageSize：目录/搜索请求固定 pagesize（森林/桃花/鲨鱼=100，
	// 2026-12-26 鲨鱼实测支持；大库全量采集页数从 ~1.5 万降到 ~3000）。
	// 0 表示不带参数走站方默认（其余站不变：部分站 pagesize 过大异常；
	// 搜索原有固定 100 的行为保留，见 fetchMaccmsAPICatalogPage）。
	catalogPageSize int
}

func (p maccmsAPIProfile) titleAllowed(title string) bool {
	lower := strings.ToLower(title)
	for _, word := range p.titleDeny {
		if word != "" && strings.Contains(lower, strings.ToLower(word)) {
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

// 厂长资源（2026-12 实测 ac=list 返回全部 43 个分类：6 个父类 +
// 37 个子类）。父类 t= 直接可筛且总量大（电影 5.2 万、连续剧 2.5 万、
// 短剧 3.4 万…），原先只登记短剧 8 个子类，导致首页只剩短剧。
var changzhangCategories = []nativeCategory{
	{ID: "1", Name: "电影片"},
	{ID: "101", Name: "动作片"}, {ID: "102", Name: "喜剧片"}, {ID: "103", Name: "科幻片"},
	{ID: "104", Name: "恐怖片"}, {ID: "105", Name: "爱情片"}, {ID: "106", Name: "剧情片"},
	{ID: "107", Name: "战争片"}, {ID: "6", Name: "纪录片"}, {ID: "108", Name: "动画片"},
	{ID: "109", Name: "伦理片"},
	{ID: "2", Name: "连续剧"},
	{ID: "201", Name: "国产剧"}, {ID: "202", Name: "欧美剧"}, {ID: "203", Name: "香港剧"},
	{ID: "204", Name: "韩国剧"}, {ID: "205", Name: "台湾剧"}, {ID: "206", Name: "日本剧"},
	{ID: "207", Name: "海外剧"}, {ID: "208", Name: "泰国剧"},
	{ID: "4", Name: "动漫片"},
	{ID: "401", Name: "国产动漫"}, {ID: "402", Name: "日韩动漫"}, {ID: "403", Name: "欧美动漫"},
	{ID: "404", Name: "港台动漫"}, {ID: "405", Name: "海外动漫"},
	{ID: "3", Name: "综艺片"},
	{ID: "301", Name: "大陆综艺"}, {ID: "302", Name: "港台综艺"}, {ID: "303", Name: "日韩综艺"},
	{ID: "304", Name: "欧美综艺"},
	{ID: "8", Name: "体育"},
	{ID: "801", Name: "足球"}, {ID: "802", Name: "篮球"},
	{ID: "5", Name: "短剧"},
	{ID: "501", Name: "都市脑洞"}, {ID: "502", Name: "古装仙侠"}, {ID: "503", Name: "反转爽文"},
	{ID: "504", Name: "重生民国"}, {ID: "505", Name: "穿越年代"}, {ID: "506", Name: "现代言情"},
	{ID: "507", Name: "闪婚离婚"}, {ID: "508", Name: "女恋总裁"},
}

// changzhangParentTypes：厂长父分类 → 子分类集合（2026-12 ac=list 实测）。
// 按父类 t= 筛选时站方返回的条目 Category 仍是子分类名（type_name），
// 本地缓存兜底匹配需要知道归属；不能按 id 前缀猜——纪录片 id 是 6 而不是 106。
var changzhangParentTypes = map[string]map[string]bool{
	"1": {"101": true, "102": true, "103": true, "104": true, "105": true, "106": true, "107": true, "6": true, "108": true, "109": true},
	"2": {"201": true, "202": true, "203": true, "204": true, "205": true, "206": true, "207": true, "208": true},
	"4": {"401": true, "402": true, "403": true, "404": true, "405": true},
	"3": {"301": true, "302": true, "303": true, "304": true},
	"8": {"801": true, "802": true},
	"5": {"501": true, "502": true, "503": true, "504": true, "505": true, "506": true, "507": true, "508": true},
}

// maccmsAPIMediaHostRewrites：站方返回的媒体域名不可直连时，按同路径
// 换到实测可达的同源域名（路径、查询不变）。
//
// 黑桃（2026-12 实测）：采集接口 zy.djqiepian.app 直连 200，但 vod_pic 与
// vod_play_url 指向 vod.djqiepian.app（大陆直连 TLS 被重置 ec=35）；同路径
// 换成 play.djqiepian.app 后封面与 m3u8 都直连 200，播放不需要代理。
var maccmsAPIMediaHostRewrites = map[string]map[string]string{
	sourceHeitao: {"vod.djqiepian.app": "play.djqiepian.app"},
	// 森林（2026-12-26 用户大陆家宽实测）：封面域 1028/1111.slp*.top
	// 直连全被连接重置，五条 API 线返回的 vod_pic 逐字相同、远程镜像池
	// 救不了；同路径别名 2604/2605.senlin2026.com 大陆正常（2603 404）。
	// 目录行先改写到 2604，封面加载时再走 2604→2605→反代回退链
	// （coverDownloadAddresses），本地缓存/收藏里的旧死域名地址同样生效。
	sourceSenlin: {
		"1028.slp261028.top": "2604.senlin2026.com",
		"1111.slp261111.top": "2604.senlin2026.com",
	},
}

// rewriteShayuPlayHost 按鲨鱼 macrep 替换助手公告（2026-12-26 抓
// www.shayuzy1.com/index.php/macrep.html，58 条）迁移旧播放域名：
// 2603.sysl2026.com→2603.shayuv261209.com、cdn2.shayubf3.com→
// cdn2.shayuv261209.com；2609.sysl2026.com 按路径日期月迁
// 202610→2610、202611→2611。站方库已迁移，新行不带旧域；
// 本地缓存/收藏/快照里的旧播放地址靠这里救活。巡检可抓 macrep
// 页解析「旧→新」公告自动发现后续迁移（见 state 巡检说明）。
func rewriteShayuPlayHost(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" {
		return raw
	}
	switch strings.ToLower(parsed.Hostname()) {
	case "2603.sysl2026.com":
		parsed.Host = "2603.shayuv261209.com"
	case "cdn2.shayubf3.com":
		parsed.Host = "cdn2.shayuv261209.com"
	case "2609.sysl2026.com":
		switch {
		case strings.HasPrefix(parsed.Path, "/202611"):
			parsed.Host = "2611.sysl2026.com"
		case strings.HasPrefix(parsed.Path, "/202610"):
			parsed.Host = "2610.sysl2026.com"
		default:
			return raw
		}
	default:
		return raw
	}
	return parsed.String()
}

func rewriteMaccmsAPIMediaHost(source, raw string) string {
	if canonicalProviderSource(source) == sourceShayu {
		raw = rewriteShayuPlayHost(raw)
	}
	rewrites := maccmsAPIMediaHostRewrites[canonicalProviderSource(source)]
	if len(rewrites) == 0 || strings.TrimSpace(raw) == "" {
		return raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return raw
	}
	target, ok := rewrites[strings.ToLower(parsed.Hostname())]
	if !ok {
		return raw
	}
	parsed.Host = target
	return parsed.String()
}

// v155FallbackPlayHost：155 封面改写的默认播放 CDN 节点。实测 2612 节点对
// 全站样本封面（与分集同路径的 1.jpg）都直连 200，分集里拿不到主机时兜底。
const v155FallbackPlayHost = "2612.v155p.com"

// rewriteMaccmsAPICoverHost 处理「封面域名不可直连、但同路径在别的域名可直连」
// 的站源：
//   - 黑桃：静态映射（vod→play），与媒体地址同一套规则；
//   - 155：封面域 155pNNNNNN.com 在大陆被 RST，实测同路径放到该条目的播放
//     CDN 子域（*.v155p.com）可直接取到，优先用分集地址里的播放主机，
//     没有分集就退回 v155FallbackPlayHost。
func rewriteMaccmsAPICoverHost(source, raw, playURL string) string {
	canonical := canonicalProviderSource(source)
	if canonical == sourceShayu {
		// 鲨鱼封面 https 实测读不完、http 完整（2026-12-26）；
		// 旧别名 sycdn.kd-pic6669.com 已死，官方公告换 un 域。
		parsed, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || parsed.Host == "" {
			return raw
		}
		switch strings.ToLower(parsed.Hostname()) {
		case "un.shayu260522.top", "sycdn.kd-pic6669.com":
			parsed.Scheme = "http"
			parsed.Host = "un.shayu260522.top"
			return parsed.String()
		}
		return raw
	}
	if canonical == source91MD {
		// 91麻豆封面 95% 是裸 IP:8443；/video/m3u8/.../vod.jpg
		// 形态同路径在该行播放 CDN host 可达，换域名避开裸 IP。
		// /images/... 形态无别名，原样保留走回退链兜底。
		parsed, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || parsed.Host == "" ||
			!strings.HasPrefix(parsed.Path, "/video/m3u8/") {
			return raw
		}
		if playParsed, playErr := url.Parse(strings.TrimSpace(playURL)); playErr == nil &&
			strings.HasSuffix(strings.ToLower(playParsed.Hostname()), ".cdn2020.com") {
			parsed.Scheme = "https"
			parsed.Host = playParsed.Host
			return parsed.String()
		}
		return raw
	}
	if canonical != source155 {
		return rewriteMaccmsAPIMediaHost(canonical, raw)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return raw
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return raw
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "v155p.com" || strings.HasSuffix(host, ".v155p.com") {
		return raw
	}
	if !strings.HasPrefix(host, "155p") {
		return raw
	}
	target := v155FallbackPlayHost
	if playParsed, playErr := url.Parse(strings.TrimSpace(playURL)); playErr == nil && playParsed.Host != "" {
		playHost := strings.ToLower(playParsed.Hostname())
		if strings.HasSuffix(playHost, ".v155p.com") {
			target = playParsed.Host
		}
	}
	parsed.Host = target
	return parsed.String()
}

// senlinCoverFallbackHosts：森林封面同路径别名，按大陆实测顺序
// 2604 优先、2605 兜底（2604 偶发 404，后端不一致）。
var senlinCoverFallbackHosts = []string{"2604.senlin2026.com", "2605.senlin2026.com"}

func isSenlinCoverHost(host string) bool {
	switch strings.ToLower(host) {
	case "1028.slp261028.top", "1111.slp261111.top",
		"2604.senlin2026.com", "2605.senlin2026.com":
		return true
	}
	return false
}

// coverDownloadAddresses 给封面加载生成实际下载候选。森林死封面域
// （含本地缓存/收藏里存的旧地址、目录行已改写的 2604 地址）走
// 2604→2605→镜像池反代模板回退链；其余站源/地址原样单候选。
// 反代目标用原始死域名地址（用户大陆实测套反代可看）。
// taohuaCoverFallbackHosts：桃花封面 thjpg24.cyou 当前在用，站方公告
// 图片域名已被移动屏蔽轮换至第 24 个；thjpg17-26.cyou 同路径实测
// 全出图（25/26 预置），按新号优先回退。
var taohuaCoverFallbackHosts = []string{
	"thjpg24.cyou", "thjpg25.cyou", "thjpg26.cyou", "thjpg23.cyou",
	"thjpg22.cyou", "thjpg21.cyou", "thjpg20.cyou", "thjpg19.cyou",
	"thjpg18.cyou", "thjpg17.cyou",
}

func isTaohuaCoverHost(host string) bool {
	host = strings.ToLower(host)
	if !strings.HasPrefix(host, "thjpg") || !strings.HasSuffix(host, ".cyou") {
		return false
	}
	number := strings.TrimSuffix(strings.TrimPrefix(host, "thjpg"), ".cyou")
	_, err := strconv.Atoi(number)
	return err == nil && number != ""
}

func coverDownloadAddresses(source, raw string) []string {
	if canonicalProviderSource(source) == sourceShayu {
		parsed, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || parsed.Host == "" {
			return []string{raw}
		}
		switch strings.ToLower(parsed.Hostname()) {
		case "un.shayu260522.top", "sycdn.kd-pic6669.com":
			httpCandidate := *parsed
			httpCandidate.Scheme = "http"
			httpCandidate.Host = "un.shayu260522.top"
			httpsCandidate := *parsed
			httpsCandidate.Scheme = "https"
			httpsCandidate.Host = "un.shayu260522.top"
			return []string{httpCandidate.String(), httpsCandidate.String()}
		}
		return []string{raw}
	}
	if canonicalProviderSource(source) == source91MD {
		parsed, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || parsed.Host == "" ||
			!strings.HasPrefix(parsed.Path, "/video/m3u8/") {
			return []string{raw}
		}
		// 目录行已改写到播放 host 的走 当前→另一 CDN→裸 IP；
		// 存量裸 IP 地址走 t33→t27→裸 IP（错 host 404 快速失败，
		// 回退链总预算封顶，见 app_covers）。
		hosts := []string{"t33.cdn2020.com", "t27.cdn2020.com"}
		if current := strings.ToLower(parsed.Hostname()); strings.HasSuffix(current, ".cdn2020.com") {
			hosts = []string{current}
			for _, host := range []string{"t33.cdn2020.com", "t27.cdn2020.com"} {
				if host != current {
					hosts = append(hosts, host)
				}
			}
		}
		addresses := make([]string, 0, len(hosts)+1)
		for _, host := range hosts {
			candidate := *parsed
			candidate.Scheme = "https"
			candidate.Host = host
			addresses = append(addresses, candidate.String())
		}
		ipCandidate := *parsed
		ipCandidate.Scheme = "https"
		ipCandidate.Host = "23.225.11.173:8443"
		addresses = append(addresses, ipCandidate.String())
		return addresses
	}
	if canonicalProviderSource(source) == sourceTaohua {
		parsed, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || !isTaohuaCoverHost(parsed.Hostname()) {
			return []string{raw}
		}
		addresses := make([]string, 0, len(taohuaCoverFallbackHosts))
		for _, host := range taohuaCoverFallbackHosts {
			candidate := *parsed
			candidate.Host = host
			addresses = append(addresses, candidate.String())
		}
		return addresses
	}
	if canonicalProviderSource(source) != sourceSenlin {
		return []string{raw}
	}
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !isSenlinCoverHost(parsed.Hostname()) {
		return []string{raw}
	}
	addresses := make([]string, 0, len(senlinCoverFallbackHosts)+1)
	for _, host := range senlinCoverFallbackHosts {
		candidate := *parsed
		candidate.Host = host
		addresses = append(addresses, candidate.String())
	}
	if template := proxyTemplateForSource(sourceSenlin); template != "" {
		target := *parsed
		target.Host = "1028.slp261028.top"
		addresses = append(addresses,
			strings.ReplaceAll(template, maccmsAPIProxyPlaceholder, url.QueryEscape(target.String())))
	}
	return addresses
}

// coverCacheKeyAddress：森林封面缓存 key 按原图路径归一，死域名旧地址、
// 改写后 2604 地址、回退 2605 地址共用同一份缓存，不重复下载。
func coverCacheKeyAddress(source, raw string) string {
	if canonical := canonicalProviderSource(source); canonical == sourceShayu || canonical == source91MD {
		parsed, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || parsed.Host == "" {
			return raw
		}
		key := canonical + "-cover:" + parsed.EscapedPath()
		if parsed.RawQuery != "" {
			key += "?" + parsed.RawQuery
		}
		return key
	}
	if canonicalProviderSource(source) == sourceTaohua {
		parsed, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || !isTaohuaCoverHost(parsed.Hostname()) {
			return raw
		}
		key := "taohua-cover:" + parsed.EscapedPath()
		if parsed.RawQuery != "" {
			key += "?" + parsed.RawQuery
		}
		return key
	}
	if canonicalProviderSource(source) != sourceSenlin {
		return raw
	}
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !isSenlinCoverHost(parsed.Hostname()) {
		return raw
	}
	key := "senlin-cover:" + parsed.EscapedPath()
	if parsed.RawQuery != "" {
		key += "?" + parsed.RawQuery
	}
	return key
}

// genericEpisodeTitle 判断集名是不是「第N集」这类可由序号还原的通用名。
// 通用名存进快照纯属重复字节（魔都全库约 36 万集），编码时省略、
// 解析时按序号补回；旧版解析器对裸地址段同样按序号补名，向后兼容。
func genericEpisodeTitle(title string, index int) bool {
	title = strings.TrimSpace(title)
	if title == "" {
		return true
	}
	trimmed := strings.TrimSuffix(strings.TrimPrefix(title, "第"), "集")
	if trimmed == title {
		return false
	}
	number, err := strconv.Atoi(strings.TrimLeft(trimmed, "0"))
	return err == nil && number == index+1
}

// encodeMaccmsAPIPlayURL 把解析后的分集重新拼回「名称$地址#名称$地址」，
// 供快照/缓存保存（详情在线失败时 parseMaccmsAPIPlayURL 还原分集）。
//
// 长列表紧凑编码（魔都长番）：全部分集地址共享同一 scheme+host 前缀时，
// 写成「@<共同前缀>\n<后缀1>#<后缀2>…」，非通用集名用「集名\t后缀」。
// 实测魔都普通源全分集原样约 23MB，加上目录其余字段会超过快照单文件
// 24MB 上限被发布脚本整源跳过；折叠前缀+省略通用集名后约减半。
// 只对长列表启用，短列表（黑桃 3 集/部）保持旧格式，旧客户端可读。
func encodeMaccmsAPIPlayURL(chapters []Chapter) string {
	parts := make([]string, 0, len(chapters))
	for index, chapter := range chapters {
		if genericEpisodeTitle(chapter.Title, index) {
			parts = append(parts, chapter.VideoURL)
		} else {
			parts = append(parts, strings.TrimSpace(chapter.Title)+"$"+chapter.VideoURL)
		}
	}
	plain := strings.Join(parts, "#")
	if len(chapters) < 8 || len(plain) <= 2048 {
		return plain
	}
	prefix := chapters[0].VideoURL
	for _, chapter := range chapters[1:] {
		for !strings.HasPrefix(chapter.VideoURL, prefix) {
			prefix = prefix[:len(prefix)-1]
			if prefix == "" {
				return plain
			}
		}
	}
	// 前缀截到最后一个 '/'，保证后缀是完整路径段、拼回无歧义。
	if slash := strings.LastIndex(prefix, "/"); slash >= 0 {
		prefix = prefix[:slash+1]
	}
	if len(prefix) < 12 {
		return plain
	}
	compact := make([]string, 0, len(chapters))
	for index, chapter := range chapters {
		suffix := strings.TrimPrefix(chapter.VideoURL, prefix)
		if strings.ContainsAny(suffix, "#\t\n") {
			return plain
		}
		if genericEpisodeTitle(chapter.Title, index) {
			compact = append(compact, suffix)
		} else {
			title := strings.TrimSpace(chapter.Title)
			if strings.ContainsAny(title, "#\t\n") {
				return plain
			}
			compact = append(compact, title+"\t"+suffix)
		}
	}
	encoded := "@" + prefix + "\n" + strings.Join(compact, "#")
	if len(encoded) >= len(plain) {
		return plain
	}
	return encoded
}

// EncodeSnapshotPlayURL 给 catalogdump 用：把详情分集（集名+地址）编码成
// 快照条目的 playUrl，与目录行 storeEpisodeURLs 同一格式（Giri 目录行
// 不带播放地址，采集时回查详情补齐）。
func EncodeSnapshotPlayURL(titles, urls []string) string {
	chapters := make([]Chapter, 0, len(urls))
	for index, address := range urls {
		title := ""
		if index < len(titles) {
			title = titles[index]
		}
		chapters = append(chapters, Chapter{Title: title, VideoURL: address})
	}
	return encodeMaccmsAPIPlayURL(chapters)
}

// expandCompactPlayURL 把紧凑编码展开回「名称$地址#…」普通格式；
// 不是紧凑格式原样返回。
func expandCompactPlayURL(raw string) string {
	if !strings.HasPrefix(raw, "@") {
		return raw
	}
	prefix, rest, found := strings.Cut(raw[1:], "\n")
	if !found || !isProviderHTTPMediaURL(prefix+"x") {
		return raw
	}
	parts := strings.Split(rest, "#")
	for index, part := range parts {
		if title, suffix, titled := strings.Cut(part, "\t"); titled {
			parts[index] = title + "$" + prefix + suffix
		} else {
			parts[index] = prefix + part
		}
	}
	return strings.Join(parts, "#")
}

// errContentExcluded 内容被分类/标题规则明确拒绝（非网络失败）：
// 本地 PlayURL 兜底与缓存回落必须识别它，不能放行。
var errContentExcluded = errors.New("该内容不在本站源收录范围内")

var adultTitleDeny = []string{"萝莉", "未成年", "幼女", "学生", "校园", "校服", "JK", "强奸", "迷奸", "下药", "偷拍", "偷窥", "流出", "黑料", "换脸", "乱伦", "母子", "父女", "网曝", "网爆", "探花"}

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

// 桃花资源（2026-12-26 实测总量 159326）：除边界排除类外全接。
// 纳入：国产精品6/华语AV7/欧美9/禁漫10/日本无码25/日本有码26/
// 主播网红27/日本素人28/AI短剧29，合计约 12.97 万。
// 排除：黑料吃瓜8（流出/黑料）、学生22（未成年暗示）、乱伦23、
// 探花24（偷拍性质），目录/搜索/详情/播放兜底全挡+标题过滤。
var taohuaCategories = []nativeCategory{
	{ID: "6", Name: "国产精品"},
	{ID: "27", Name: "主播网红"},
	{ID: "7", Name: "华语AV"},
	{ID: "25", Name: "日本无码"},
	{ID: "26", Name: "日本有码"},
	{ID: "9", Name: "欧美"},
	{ID: "10", Name: "禁漫"},
	{ID: "28", Name: "日本素人"},
	{ID: "29", Name: "AI短剧"},
}

// 91麻豆（2026-12-26 实测总量 42,806）：只接国产传媒厂牌 14 类
// 合计 20,836。排除海角社区8/成人头条9/杏吧原创21/91视频25
// （混杂聚合）、PsychoPorn26（名称暗示极端题材）、萝莉社29
// （未成年暗示）。无效 t 被站方忽略返回全站，目录/搜索/详情
// 必须按行 type_id 白名单硬校验（通用逻辑已覆盖）。
var md91Categories = []nativeCategory{
	{ID: "1", Name: "麻豆视频"},
	{ID: "23", Name: "mini传媒"},
	{ID: "10", Name: "乌鸦传媒"},
	{ID: "27", Name: "糖心Vlog"},
	{ID: "24", Name: "大象传媒"},
	{ID: "6", Name: "星空传媒"},
	{ID: "7", Name: "精东影业"},
	{ID: "4", Name: "蜜桃传媒"},
	{ID: "3", Name: "天美传媒"},
	{ID: "2", Name: "91制片厂"},
	{ID: "30", Name: "性视界"},
	{ID: "5", Name: "皇家华人"},
	{ID: "20", Name: "兔子先生"},
	{ID: "22", Name: "玩偶姐姐"},
}

// 鲨鱼资源（2026-12-26 实测总量 296,403）：分类表无边界排除类名，
// 接非空 15 类合计 296,382；隐藏类 t=6/7 共 21 条不在分类表、
// type_name 为空，靠白名单挡。空的 7 个艺人类不进菜单，日后上量
// 再补。hits/score 为种子随机假值，不展示不排行。
var shayuCategories = []nativeCategory{
	{ID: "1", Name: "国产情色"},
	{ID: "2", Name: "日本无码"},
	{ID: "22", Name: "成人动漫"},
	{ID: "23", Name: "欧美情色"},
	{ID: "26", Name: "邻家人妻"},
	{ID: "3", Name: "AV明星"},
	{ID: "21", Name: "网红主播"},
	{ID: "25", Name: "长腿丝袜"},
	{ID: "20", Name: "中文字幕"},
	{ID: "31", Name: "精品推荐"},
	{ID: "27", Name: "韩国伦理"},
	{ID: "24", Name: "国模私拍"},
	{ID: "28", Name: "香港伦理"},
	{ID: "35", Name: "AV明星1"},
	{ID: "34", Name: "大桥未久"},
}

var moduCategories = []nativeCategory{
	{ID: "1", Name: "国产动漫"},
	{ID: "2", Name: "日韩动漫"},
	{ID: "3", Name: "欧美动漫"},
	{ID: "4", Name: "港台动漫"},
	{ID: "5", Name: "动漫电影"},
}

var moduR18Categories = []nativeCategory{
	{ID: "6", Name: "里番动漫"},
}

// 2026-12-26 用户大陆实测：https 三主机 SNI 连接重置，http 明文
// www.mdzyapi.com 直连可通、封面/播放直连可通、反代详情可通。
// http 直连排前、https 其次、反代兜底；与远程池保持一致。
var moduBuiltins = []string{
	"http://www.mdzyapi.com",
	"http://caiji.moduapi.cc",
	"https://www.mdzyapi.com",
	"https://caiji.moduapi.cc",
	"https://mdzyapi.com",
	"https://pz.v88.qzz.io/?url={url}",
}

var maccmsAPIProfiles = map[string]maccmsAPIProfile{
	sourceSenlin: {
		source:   sourceSenlin,
		name:     "森林资源",
		siteBase: "https://senlinzy.com",
		apiPath:  "/api.php/provide/vod/",
		// 2026-12-26 用户大陆实测：slapibf 同族双线间歇连接重置，
		// 官网防屏蔽域名 senlinzy5 可通、反代可通，排前；原双线降兜底。
		// 与 config/source_mirrors.json 远程池保持一致。
		builtins: []string{
			"https://senlinzy5.com",
			"https://pz.v88.qzz.io/?url={url}",
			"https://slapibf.com",
			"https://beiyong.slapibf.com",
		},
		categories: senlinCategories, timeFilter: true, yearFilter: true,
		searchNoType: true, titleDeny: adultTitleDeny,
		// 进大库快照：ac=detail 目录行带 vod_play_url/vod_content，
		// pagesize=100 把全量采集压到约 2700 页（主排序口径）。
		detailCatalog: true, storeEpisodeURLs: true, catalogPageSize: 100,
	},
	source155: {
		source: source155, name: "155资源", siteBase: "https://155zy.com",
		apiPath: "/api.php/provide/vod/",
		// 2026-12-26 用户大陆实测：155api 直连已恢复可通，反代也可通；
		// 直连排前、公共反代模板 `{url}` 第三兜底，155zy 系镜像接口
		// 仍 closed 降池尾。与 config/source_mirrors.json 远程池保持一致。
		builtins: []string{
			"https://www.155api.com", "https://155api.com",
			"https://pz.v88.qzz.io/?url={url}", "https://155zy.com",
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
		searchNoType: true, timeFilter: true, yearFilter: true,
	},
	sourceNaixx: {
		source: sourceNaixx, name: "奶香香", siteBase: "https://naixxzy.com",
		apiPath: "/api.php/provide/vod/",
		// 官方公布 naixxzy.com/1-30 + 演示站 .cc（6/15 已失效剔除）。
		// 2026-12-26 用户大陆实测：直连域名全灭、只有公共反代可通，
		// 探针间歇活的 20/2 号次之，其余降池尾；与远程池保持一致。
		// 地址发布页 nxxzyuan.cc/.vip 只列旧子集且 API 404，不进池。
		builtins: []string{
			"https://pz.v88.qzz.io/?url={url}",
			"https://naixxzy20.com", "https://naixxzy2.com",
			"https://naixxzy.com", "https://www.naixxzy.com", "https://naixxzy1.com",
			"https://naixxzy.cc", "https://naixxzy3.com",
			"https://naixxzy4.com", "https://naixxzy5.com", "https://naixxzy7.com",
			"https://naixxzy8.com", "https://naixxzy9.com", "https://naixxzy10.com",
			"https://naixxzy11.com", "https://naixxzy12.com", "https://naixxzy13.com",
			"https://naixxzy14.com", "https://naixxzy16.com", "https://naixxzy17.com",
			"https://naixxzy18.com", "https://naixxzy19.com",
			"https://naixxzy21.com", "https://naixxzy22.com", "https://naixxzy23.com",
			"https://naixxzy24.com", "https://naixxzy25.com", "https://naixxzy26.com",
			"https://naixxzy27.com", "https://naixxzy28.com", "https://naixxzy29.com",
			"https://naixxzy30.com",
		},
		categories: naixxCategories, detailCatalog: true,
		titleDeny: adultTitleDeny, searchSuggest: true, timeFilter: true, yearFilter: true,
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
		categories: changzhangCategories, detailCatalog: true,
		timeFilter: true, yearFilter: true, isendFilter: true,
	},
	sourceHeitao: {
		source:   sourceHeitao,
		name:     "黑桃短剧",
		siteBase: "https://heitaodj.com",
		apiPath:  "/api.php/provide/vod/",
		// 采集接口官方只公布 zy 一条；官网/ys 当前 API 404，官方永久
		// 域名 heitaodj1-10.com 跳随机发布页（App 入口非采集接口），
		// 全放池尾作域名轮换兜底。heitaodj.cloud 是无关仿站，已剔除。
		// 2026-12 实测换域：zy.djqiepian.app 直连 200（1483 条 / 75 页），
		// 旧 zy.heitaodj.com 保留在后作兜底。
		builtins: []string{
			"https://zy.djqiepian.app",
			"https://zy.heitaodj.com", "https://heitaodj.com", "https://www.heitaodj.com",
			"https://ys.heitaodj.com", "https://heitaodj1.com", "https://heitaodj2.com",
			"https://heitaodj3.com", "https://heitaodj4.com", "https://heitaodj5.com",
			"https://heitaodj6.com", "https://heitaodj7.com", "https://heitaodj8.com",
			"https://heitaodj9.com", "https://heitaodj10.com",
		},
		categories: heitaoCategories,
		// 目录走 ac=detail 才能拿到 vod_play_url 进快照（ac=list 不带）；
		// 分集地址随快照下发，详情不依赖接口域名可达。
		detailCatalog: true, storeEpisodeURLs: true, titleDeny: adultTitleDeny,
		timeFilter: true,
	},
	sourceModu: {
		source: sourceModu, name: "魔都动漫", siteBase: "https://www.mdzyapi.com",
		apiPath: "/api.php/provide/vod/",
		// 2026-12 实测三主机同后端、接口全 200（日韩 total=4533 一致）；
		// ac=list 不带封面，目录走 ac=detail；h 时间参数实测有效。
		// 只接普通动漫五类，里番 t=6 与伦理 t=39 等全站大类靠
		// 白名单在目录/搜索/详情全挡，「全部」逐类合并避免混入。
		builtins: moduBuiltins, categories: moduCategories,
		detailCatalog: true, timeFilter: true, yearFilter: true, isendFilter: true,
		mergeAllCategories: true,
		// 进远端快照采集：目录行带全部分集地址，详情在线失败时本地兜底。
		// 长番分集多，encodeMaccmsAPIPlayURL 对长列表做紧凑编码防快照超限。
		storeEpisodeURLs: true,
	},
	sourceModuR18: {
		source: sourceModuR18, name: "魔都里番", siteBase: "https://www.mdzyapi.com",
		apiPath: "/api.php/provide/vod/",
		// 与魔都动漫同接口，只接里番 t=6，黑洞默认隐藏；
		// 「全部」钉死 t=6，标题边界词照成人源口径过滤。
		builtins: moduBuiltins, categories: moduR18Categories,
		detailCatalog: true, timeFilter: true, yearFilter: true, isendFilter: true,
		defaultTypeID: "6",
		titleDeny:     adultTitleDeny, storeEpisodeURLs: true,
	},
	sourceTaohua: {
		source: sourceTaohua, name: "桃花资源", siteBase: "https://thzy.me",
		apiPath: "/api.php/provide/vod/",
		// 2026-12-26 实测：官网公告只公布 thzy1.me 一个 json 接口，
		// 但公告列出的图片域名 thjpg17-26.cyou / thjpg13-16.vip
		// 本身也是站点镜像，逐个验详情 API 全通且同后端
		// （ac=list total=159326 一致）；thzy2-10/www/api 子域全断，
		// 无独立地址发布页。池序按大陆机房探针：thzy.me/thjpg25/
		// thjpg26/thjpg16.vip 探针 5/5 在前，https 直连优先、
		// http 防 SNI 重置兜底，不默认加反代。
		// ac=list 不带封面走 ac=detail；h 时间参数实测有效；搜索 wd
		// 可用但会混入排除类，靠白名单过滤；「全部」逐类合并。
		builtins: []string{
			"https://thzy.me", "https://thjpg25.cyou", "https://thjpg26.cyou",
			"https://thjpg16.vip", "https://thzy1.me", "https://thjpg24.cyou",
			"https://thjpg17.cyou", "https://thjpg23.cyou", "https://thjpg18.cyou",
			"https://thjpg19.cyou", "https://thjpg20.cyou", "https://thjpg21.cyou",
			"https://thjpg22.cyou", "https://thjpg13.vip", "https://thjpg14.vip",
			"https://thjpg15.vip", "http://thzy.me", "http://thjpg25.cyou",
			"http://thjpg26.cyou", "http://thjpg16.vip", "http://thzy1.me",
		},
		categories: taohuaCategories, detailCatalog: true,
		timeFilter: true, yearFilter: true, isendFilter: true, mergeAllCategories: true,
		titleDeny: adultTitleDeny, storeEpisodeURLs: true, catalogPageSize: 100,
	},
	source91MD: {
		source: source91MD, name: "91麻豆", siteBase: "http://www.9191md.me",
		apiPath: "/api.php/provide/vod/",
		// 2026-12-26 实测：首页页脚+发布页 7000.me 公布域名中 10 个
		// host 为真镜像（http/https 均直达 JSON 不跳转、total 一致）；
		// 51155.cc 是异站（15.2 万条）、18md.me closed、md44.cc 异站、
		// hsck.la 姐妹站，全不入池。http 明文优先防 SNI 重置、https
		// 兜底、裸域垫底；大陆顺序待用户实测后调整。
		// ac=list 无封面/hits，目录走 ac=detail（30 条/页）；h 真、
		// wd+t/h 真叠加；year 数据假、isend 数据假、by 全假，不声明。
		// 「全部」直查+白名单过滤补翻页（白名单占 48.7%），不逐类合并。
		// hits/day/week/month 单调为站方口径热度；score 合成不展示；
		// remarks 为时长 mm:ss。单集直链无拼接广告。进远端快照
		// （白名单 20,836 条估算约 10MB，未超单文件上限）。
		// 2026-12-26 用户大陆实测：仅 www.9191md.me 通且网页/播放
		// 很快。复核机制：网页与 API 同 host 同 http 明文（首页
		// 1.4s、详情 API 0.64s 服务器口径），https 本身坏（连接
		// 中断无响应）；App 慢是池里 14 条死线（https/bt4 超时/
		// 91cg/36717 重置）竞速拖累+记住死线路。池瘦身为实测活线
		// 优先、反代第二、裸域与 91cg 垫底，bt4/https 全删。
		builtins: []string{
			"http://www.9191md.me",
			"https://pz.v88.qzz.io/?url={url}",
			"http://9191md.me", "http://www.91cg.pw", "http://91md.me",
		},
		categories: md91Categories, detailCatalog: true,
		timeFilter: true, titleDeny: adultTitleDeny, hideScore: true,
		// pagesize=100 实测支持（171KB/0.81s 服务器口径）：「全部」白名单
		// 只占约三成，默认 30/页要连翻 3 页才凑满首屏，慢线下直接超时。
		storeEpisodeURLs: true, catalogPageSize: 100,
	},
	sourceShayu: {
		source: sourceShayu, name: "鲨鱼资源", siteBase: "http://www.shayuzy1.com",
		apiPath: "/api.php/provide/vod/",
		// 2026-12-26 实测：官网帮助页只公布 shayuapi.com 与备用
		// shayuzy.com，8 种组合全答 API 且 http 明文直达不跳转，
		// http 优先、https 兜底；大陆顺序待用户实测。
		// ac=list 带封面，但不带 vod_play_url/vod_content；进大库
		// 快照后目录改走 ac=detail+pagesize=100（实测支持，全量约
		// 2965 页），目录行带分集地址与简介。h 真；year/isend/area/
		// lang 真但覆盖约 2.3% 或语义假，不声明；by/order 全假。
		// wd 搜索 total 封顶 2000 且 wd+t/h 叠加假，搜索走全局
		// wd+本地分类/时间过滤。
		// 2026-12-26 用户大陆实测：仅 www.shayuzy1.com 通（旧池
		// shayuapi/shayuzy 按 SNI 过滤全重置），反代比直连快。
		// 池序：实测活线→反代→zy 编号别名→旧线垫底。
		builtins: []string{
			"http://www.shayuzy1.com",
			"https://pz.v88.qzz.io/?url={url}",
			"http://shayuzy1.com", "http://www.shayuzy2.com",
			"http://shayuapi.com", "http://www.shayuzy.com",
		},
		categories: shayuCategories,
		timeFilter: true, titleDeny: adultTitleDeny,
		hideScore: true, hideHits: true,
		searchNoType: true, searchNoTime: true,
		detailCatalog: true, storeEpisodeURLs: true, catalogPageSize: 100,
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
	Hits     maccmsFlexInt `json:"vod_hits"`
	Class    string        `json:"vod_class"`
}

// maccmsCategoryFilter 是 MacCMS 复合筛选编码的解析结果：
// `<typeID>+h:<24|168|720>+y:<4位年份>+e:<1完结|0连载>`，段序固定、
// 各段可选、重复维度拒绝。筛选一律走接口参数 t/h/year/isend 向站方
// 查询，不在本地缓存里过滤冒充在线结果（suggest 年份后过滤除外）。
type maccmsCategoryFilter struct {
	typeID string
	hours  string
	year   string
	isend  string
}

func parseSenlinCategory(category string) (maccmsCategoryFilter, bool) {
	var filter maccmsCategoryFilter
	category = strings.TrimSpace(category)
	if category == "" {
		return filter, true
	}
	parts := strings.Split(category, "+")
	if len(parts) > 4 {
		return filter, false
	}
	rank := -1
	for _, part := range parts {
		var segmentRank int
		switch {
		case strings.HasPrefix(part, "h:"):
			segmentRank = 1
			filter.hours = strings.TrimPrefix(part, "h:")
			switch filter.hours {
			case "24", "168", "720":
			default:
				return filter, false
			}
		case strings.HasPrefix(part, "y:"):
			segmentRank = 2
			filter.year = strings.TrimPrefix(part, "y:")
			if len(filter.year) != 4 || strings.IndexFunc(filter.year, func(r rune) bool {
				return r < '0' || r > '9'
			}) >= 0 {
				return filter, false
			}
		case strings.HasPrefix(part, "e:"):
			segmentRank = 3
			filter.isend = strings.TrimPrefix(part, "e:")
			if filter.isend != "1" && filter.isend != "0" {
				return filter, false
			}
		default:
			segmentRank = 0
			if !ai2048NumericID(part) {
				return filter, false
			}
			filter.typeID = part
		}
		if segmentRank <= rank {
			return filter, false
		}
		rank = segmentRank
	}
	return filter, true
}

// filterAllowed 按 profile flag 门控 h/y/e 段：站方参数未实测有效的
// 维度不放行，避免 Dart 面板构造出假筛选（参数被站方忽略、结果不变）。
func (p maccmsAPIProfile) filterAllowed(filter maccmsCategoryFilter) bool {
	if filter.hours != "" && !p.timeFilter {
		return false
	}
	if filter.year != "" && !p.yearFilter {
		return false
	}
	if filter.isend != "" && !p.isendFilter {
		return false
	}
	return true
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

// maccmsAPIProxyPlaceholder：镜像地址里的反代模板占位符（`?url={url}`）。
// 带占位符的镜像不拼 apiPath，请求时把真实接口地址（目标源 + apiPath +
// query）整体 URL 编码后替换进去；远程 source_mirrors.json 与内置池通用。
const maccmsAPIProxyPlaceholder = "{url}"

func isMaccmsAPIProxyTemplate(raw string) bool {
	return strings.Contains(raw, maccmsAPIProxyPlaceholder)
}

// maccmsAPITargetOrigin：反代模板要访问的真实接口源。取候选里第一条非模板
// 地址的 origin（记住的成功线路 → 远程镜像 → 内置池），远程换了主接口域名
// 也能跟着走；都没有时退回 profile.siteBase。
func maccmsAPITargetOrigin(profile maccmsAPIProfile, bases []string) string {
	for _, base := range bases {
		if base == "" || isMaccmsAPIProxyTemplate(base) {
			continue
		}
		if strings.HasSuffix(base, profile.apiPath) {
			if origin := strings.TrimSuffix(base, profile.apiPath); origin != "" {
				return origin
			}
		}
		if parsed, err := url.Parse(base); err == nil && parsed.Host != "" {
			return parsed.Scheme + "://" + parsed.Host
		}
	}
	return strings.TrimRight(profile.siteBase, "/")
}

// maccmsAPIRequestAddress：普通镜像走 `<base>?<query>`；反代模板把真实接口
// 地址（targetOrigin + apiPath + ?query）URL 编码后填进 `{url}` 占位符。
func maccmsAPIRequestAddress(base, targetOrigin, apiPath string, values url.Values) string {
	query := values.Encode()
	if !isMaccmsAPIProxyTemplate(base) {
		return base + "?" + query
	}
	target := strings.TrimRight(targetOrigin, "/") + apiPath + "?" + query
	return strings.ReplaceAll(base, maccmsAPIProxyPlaceholder, url.QueryEscape(target))
}

// maccmsAPICandidateBases 是单测覆盖点：记住的成功线路 → 远程镜像
// （source_mirrors.json）→ 内置主备接口域名。反代模板原样作为候选保留。
var maccmsAPICandidateBases = func(d *Downloader, ctx context.Context, profile maccmsAPIProfile) []string {
	origins := d.providerBaseCandidates(ctx, profile.source, profile.builtins)
	bases := make([]string, 0, len(origins))
	seen := map[string]bool{}
	for _, origin := range origins {
		if isMaccmsAPIProxyTemplate(origin) {
			if !seen[origin] {
				seen[origin] = true
				bases = append(bases, origin)
			}
			continue
		}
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
	targetOrigin := maccmsAPITargetOrigin(profile, bases)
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
			page, err := d.maccmsAPIRequestOnce(attemptCtx, profile, base, targetOrigin, values)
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
				// 反代模板的 host 是公共反代域名，不能记成站源线路（记住后会
				// 拼成 `<反代host>/api.php/...` 这种无效地址）。
				if !isMaccmsAPIProxyTemplate(result.base) {
					if parsed, parseErr := url.Parse(result.base); parseErr == nil && parsed.Host != "" {
						d.rememberProviderHost(profile.source, parsed.Scheme+"://"+parsed.Host)
					}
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

func (d *Downloader) maccmsAPIRequestOnce(ctx context.Context, profile maccmsAPIProfile, base, targetOrigin string, values url.Values) (maccmsAPIPage, error) {
	address := maccmsAPIRequestAddress(base, targetOrigin, profile.apiPath, values)
	if !isProviderHTTPMediaURL(address) {
		return maccmsAPIPage{}, errors.New(profile.name + " 接口地址无效")
	}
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
	firstPlay := ""
	chapters := parseMaccmsAPIPlayURL(row.PlayURL)
	for index := range chapters {
		chapters[index].VideoURL = rewriteMaccmsAPIMediaHost(p.source, chapters[index].VideoURL)
	}
	if len(chapters) > 0 {
		firstPlay = chapters[0].VideoURL
		// 目录走 ac=detail 的站（厂长/黑桃/奶香香）列表行自带 vod_play_url，
		// 集数直接按分集数下发，不再等点进详情才从 1 变成真实集数。
		// storeEpisodeURLs 的站同理：PlayURL 存了多集，集数不能还报 1。
		if p.detailCatalog || p.storeEpisodeURLs {
			episodeCount = len(chapters)
		}
		if len(chapters) == 1 {
			playURL = chapters[0].VideoURL
		} else if p.storeEpisodeURLs {
			// 黑桃：全部分集地址原样存入（名称$地址#名称$地址），
			// 快照/缓存条目详情失败时 parseMaccmsAPIPlayURL 还原分集。
			playURL = encodeMaccmsAPIPlayURL(chapters)
		}
	}
	score := normalizedVodScore(row.Score)
	if p.hideScore {
		score = ""
	}
	views := vodHitsText(row.Hits)
	if p.hideHits {
		views = ""
	}
	return Drama{
		PlayURL:       playURL,
		ID:            p.source + ":" + id,
		Source:        p.source,
		SourceID:      id,
		Title:         strings.TrimSpace(row.Name),
		Desc:          strings.TrimSpace(row.Content),
		Cover:         rewriteMaccmsAPICoverHost(p.source, providerCoverAddress(row.Pic, p.siteBase+"/"), firstPlay),
		EpisodeCount:  episodeCount,
		Category:      strings.TrimSpace(row.TypeName),
		Tags:          tags,
		Remark:        strings.TrimSpace(row.Remarks),
		ReleaseStatus: knownReleaseStatus(row.Remarks),
		Score:         score,
		Views:         views,
		OnlineDate:    online,
		ChannelName:   p.name,
	}
}

// maccmsAPIHasMore 分页收尾判定，适配 pagesize=100 的大库源：
// 站方 pagecount 已按实际 limit 重算（鲨鱼 total=296403、
// limit=100 ⇒ pagecount=2965），有 pagecount 就以它为准；
// 个别站 pagecount 缺失/为 0 时退回 total 与 limit 推算
// （current*limit < total），limit 同样是站方回的实际每页条数，
// 不能写死 20，否则 100/页时会多翻四倍空页或提前收尾。
func maccmsAPIHasMore(payload maccmsAPIPage, page int) bool {
	if payload.PageCount > 0 {
		return int(payload.PageCount) > page
	}
	if payload.Total > 0 && payload.Limit > 0 {
		return int64(page)*int64(payload.Limit) < int64(payload.Total)
	}
	return false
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
	filter, valid := parseSenlinCategory(category)
	if !valid || !profile.filterAllowed(filter) ||
		(filter.typeID != "" && !profile.allowedCategory(mustAtoi(filter.typeID))) {
		return nil, false, errors.New(profile.name + "分类无效")
	}
	if query != "" && profile.searchSuggest {
		return d.fetchMaccmsAPISuggest(ctx, profile, query, filter)
	}
	typeID := filter.typeID
	if typeID == "" && profile.defaultTypeID != "" {
		typeID = profile.defaultTypeID
	}
	if typeID == "" && query == "" && profile.mergeAllCategories {
		return d.fetchMaccmsAPIMergedAllPage(ctx, profile, page, filter)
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
		if profile.catalogPageSize > 0 {
			// 森林/桃花/鲨鱼目录与搜索统一 pagesize=100。
			values.Set("pagesize", strconv.Itoa(profile.catalogPageSize))
		} else if query != "" {
			// 其余站目录不带 pagesize（部分站过大异常）；搜索维持原有
			// 固定 100（155 搜索 pagesize<20 时 total 是假数）。
			values.Set("pagesize", "100")
		}
		if typeID != "" && !(query != "" && profile.searchNoType) {
			values.Set("t", typeID)
		}
		if filter.hours != "" && !(query != "" && profile.searchNoTime) {
			values.Set("h", filter.hours)
		}
		if filter.year != "" {
			values.Set("year", filter.year)
		}
		if filter.isend != "" {
			values.Set("isend", filter.isend)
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
			if query != "" && profile.searchNoType && filter.typeID != "" &&
				strconv.Itoa(int(row.TypeID)) != filter.typeID {
				continue
			}
			if query != "" && profile.searchNoTime && filter.hours != "" &&
				!maccmsRowWithinHours(row.Time, filter.hours) {
				continue
			}
			seen[row.ID] = true
			items = append(items, profile.dramaFromRow(row))
		}
		hasMore = maccmsAPIHasMore(payload, current)
		// 「全部」过滤后一页可能只剩个位数（155 首屏实测 7 条），
		// 继续向后翻补到一屏，避免看起来像没数据；分类页通常一页满。
		if len(items) >= 20 || !hasMore || attempt > 0 && len(items) == before {
			break
		}
	}
	return items, hasMore, nil
}

// fetchMaccmsAPIMergedAllPage 魔都「全部」：逐个允许分类同页并行查询，
// 合并去重后按 vod_time 倒序。任一分类失败不拖垮整页，全部失败才报错。
func (d *Downloader) fetchMaccmsAPIMergedAllPage(ctx context.Context, profile maccmsAPIProfile, page int, filter maccmsCategoryFilter) ([]Drama, bool, error) {
	type outcome struct {
		payload maccmsAPIPage
		err     error
	}
	results := make(chan outcome, len(profile.categories))
	for _, category := range profile.categories {
		go func(typeID string) {
			values := url.Values{"ac": {"detail"}, "pg": {strconv.Itoa(page)}, "t": {typeID}}
			if profile.catalogPageSize > 0 {
				values.Set("pagesize", strconv.Itoa(profile.catalogPageSize))
			}
			if filter.hours != "" {
				values.Set("h", filter.hours)
			}
			if filter.year != "" {
				values.Set("year", filter.year)
			}
			if filter.isend != "" {
				values.Set("isend", filter.isend)
			}
			payload, err := d.maccmsAPIRequest(ctx, profile, values)
			results <- outcome{payload: payload, err: err}
		}(category.ID)
	}
	var rows []maccmsAPIRow
	seen := map[maccmsFlexInt]bool{}
	hasMore := false
	var lastErr error
	succeeded := 0
	for range profile.categories {
		result := <-results
		if result.err != nil {
			lastErr = result.err
			continue
		}
		succeeded++
		if maccmsAPIHasMore(result.payload, page) {
			hasMore = true
		}
		for _, row := range result.payload.List {
			if row.ID <= 0 || seen[row.ID] || strings.TrimSpace(row.Name) == "" {
				continue
			}
			if !profile.allowedCategory(int(row.TypeID)) || !profile.titleAllowed(row.Name) {
				continue
			}
			seen[row.ID] = true
			rows = append(rows, row)
		}
	}
	if succeeded == 0 {
		return nil, false, lastErr
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Time > rows[j].Time })
	items := make([]Drama, 0, len(rows))
	for _, row := range rows {
		items = append(items, profile.dramaFromRow(row))
	}
	return items, hasMore, nil
}

// maccmsRowWithinHours 搜索本地时间过滤（鲨鱼 wd+h 叠加假）：
// vod_time 解析不了的行不放行，避免假筛选混入窗口外结果。
func maccmsRowWithinHours(raw, hours string) bool {
	window, err := strconv.Atoi(hours)
	if err != nil || window <= 0 {
		return false
	}
	text := strings.TrimSpace(raw)
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02"} {
		if parsed, parseErr := time.ParseInLocation(layout, text, time.Local); parseErr == nil {
			return time.Since(parsed) <= time.Duration(window)*time.Hour
		}
	}
	return false
}

func mustAtoi(value string) int {
	number, _ := strconv.Atoi(strings.TrimSpace(value))
	return number
}

// parseMaccmsAPIPlayURL 解析 vod_play_url：线路间 $$$ 分隔，
// 集间 # 分隔，每集「名称$地址」。只取 http(s) 地址，
// 优先含 m3u8 的线路。
func parseMaccmsAPIPlayURL(raw string) []Chapter {
	raw = expandCompactPlayURL(strings.TrimSpace(raw))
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
			return Drama{}, nil, errContentExcluded
		}
		chapters := parseMaccmsAPIPlayURL(row.PlayURL)
		if len(chapters) == 0 {
			return Drama{}, nil, errors.New(profile.name + "未返回可用播放地址")
		}
		for index := range chapters {
			chapters[index].Source = profile.source
			chapters[index].Referer = profile.siteBase + "/"
			chapters[index].VideoURL = rewriteMaccmsAPIMediaHost(profile.source, chapters[index].VideoURL)
		}
		drama := profile.dramaFromRow(row)
		drama.EpisodeCount = len(chapters)
		return drama, chapters, nil
	}
	return Drama{}, nil, errors.New(profile.name + "详情未返回该剧集，可能已下架")
}

// maccmsSuggestHedgeDelay / maccmsSuggestMaxBases：suggest 竞速参数。
// 奶香香池里 29 条直连线大陆全灭，只试池首 8 条（反代/20/2 活线在前），
// 无结果时不至于串行撞满整池死线。
var maccmsSuggestHedgeDelay = 2 * time.Second

const maccmsSuggestMaxBases = 8

// maccmsSuggestAddress：suggest 是站点前端接口，路径与采集接口不同；
// 反代模板把完整 suggest 地址编码填进 {url}（2026-12-26 服务器实测通，
// 奶香香大陆只有反代可达，跳过模板等于搜索必挂）。
func maccmsSuggestAddress(base, targetOrigin, query string) (address, referer string) {
	if isMaccmsAPIProxyTemplate(base) {
		target := strings.TrimRight(targetOrigin, "/") +
			"/index.php/ajax/suggest?mid=1&wd=" + url.QueryEscape(query)
		return strings.ReplaceAll(base, maccmsAPIProxyPlaceholder, url.QueryEscape(target)),
			strings.TrimRight(targetOrigin, "/") + "/"
	}
	origin := strings.TrimSuffix(base, "/api.php/provide/vod/")
	return origin + "/index.php/ajax/suggest?mid=1&wd=" + url.QueryEscape(query), origin + "/"
}

func (d *Downloader) maccmsSuggestOnce(ctx context.Context, profile maccmsAPIProfile, base, targetOrigin, query string) ([]string, error) {
	address, referer := maccmsSuggestAddress(base, targetOrigin, query)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json, text/plain, */*")
	request.Header.Set("User-Agent", soraniUserAgent)
	request.Header.Set("Referer", referer)
	response, err := d.doCatalogRequestWithTimeout(request, maccmsAPIRequestTTL)
	if err != nil {
		return nil, err
	}
	body, _ := io.ReadAll(io.LimitReader(response.Body, providerMaxBodyBytes))
	response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, errors.New(profile.name + "搜索失败")
	}
	var payload struct {
		List []struct {
			ID int64 `json:"id"`
		} `json:"list"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return nil, errors.New(profile.name + "搜索数据格式无效")
	}
	ids := make([]string, 0, len(payload.List))
	for _, entry := range payload.List {
		if entry.ID > 0 {
			ids = append(ids, strconv.FormatInt(entry.ID, 10))
		}
	}
	return ids, nil
}

// fetchMaccmsAPISuggest：奶香香 wd 搜索被站方禁用（返回 err not serarch），
// suggest 接口固定前 20 条且混入排除类，须批量 detail 后按白名单+
// 标题词过滤。多线对冲竞速（含反代模板）：首线 2 秒没回并行顶下一线、
// 一线明确失败/空结果立刻顶下一线，最多 4 路并发、只试池首 8 条；
// 全部空结果才返回空，全部失败才报错。
func (d *Downloader) fetchMaccmsAPISuggest(ctx context.Context, profile maccmsAPIProfile, query string, filter maccmsCategoryFilter) ([]Drama, bool, error) {
	bases := maccmsAPICandidateBases(d, ctx, profile)
	if len(bases) > maccmsSuggestMaxBases {
		bases = bases[:maccmsSuggestMaxBases]
	}
	if len(bases) == 0 {
		return nil, false, errors.New(profile.name + "搜索失败")
	}
	targetOrigin := maccmsAPITargetOrigin(profile, bases)
	type outcome struct {
		base string
		ids  []string
		err  error
	}
	raceCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan outcome, len(bases))
	started := 0
	start := func() {
		base := bases[started]
		attemptCtx := raceCtx
		if started > 0 {
			attemptCtx = context.WithValue(raceCtx, skipCatalogGateKey{}, true)
		}
		started++
		go func() {
			ids, err := d.maccmsSuggestOnce(attemptCtx, profile, base, targetOrigin, query)
			results <- outcome{base: base, ids: ids, err: err}
		}()
	}
	start()
	var ids []string
	var lastErr error
	sawEmpty := false
	finished := 0
	for finished < len(bases) && ids == nil {
		var timer <-chan time.Time
		if started < len(bases) && started-finished < 4 {
			timer = time.After(maccmsSuggestHedgeDelay)
		}
		select {
		case <-timer:
			start()
		case result := <-results:
			finished++
			switch {
			case result.err == nil && len(result.ids) > 0:
				ids = result.ids
				if !isMaccmsAPIProxyTemplate(result.base) {
					if parsed, parseErr := url.Parse(result.base); parseErr == nil && parsed.Host != "" {
						d.rememberProviderHost(profile.source, parsed.Scheme+"://"+parsed.Host)
					}
				}
			case result.err == nil:
				sawEmpty = true
			default:
				lastErr = result.err
			}
			if ids == nil && ctx.Err() == nil && started < len(bases) && finished == started {
				start()
			}
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
	cancel()
	if ids == nil {
		if sawEmpty {
			return nil, false, nil
		}
		if lastErr != nil {
			return nil, false, lastErr
		}
		return nil, false, errors.New(profile.name + "搜索失败")
	}
	detail, err := d.maccmsAPIRequest(ctx, profile, url.Values{
		"ac": {"detail"}, "ids": {strings.Join(ids, ",")},
	})
	if err != nil {
		return nil, false, err
	}
	var items []Drama
	for _, row := range detail.List {
		if !profile.allowedCategory(int(row.TypeID)) || !profile.titleAllowed(row.Name) {
			continue
		}
		// suggest 接口不认 year/isend 参数：年份按详情行 vod_year
		// 本地后过滤；isend 未开（profile.isendFilter=false，编码层
		// 已拒绝 e 段），这里不处理。
		if filter.year != "" && strings.TrimSpace(row.Year) != filter.year {
			continue
		}
		items = append(items, profile.dramaFromRow(row))
	}
	return items, false, nil
}
