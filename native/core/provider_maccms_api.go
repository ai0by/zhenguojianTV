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
// 参数化站源 id / 名称 / 接口候选，厂长、ikun 等同类采集站后续只需加一份 profile。
// 除魔都动漫/魔都里番保留静态分类白名单外，分类菜单直接取接口 class 全量
// （含父子分类），目录/搜索/详情不做分类或标题过滤。
//
// 森林资源（senlin）：纯成人向，黑洞默认不展示；总量约 26.9 万条，
// 与桃花/鲨鱼同为大库快照源，采集走 pagesize=100 + ac=detail
// （目录行带分集地址与简介进快照，见 profile 的 catalogPageSize）。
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
	source   string
	name     string
	siteBase string
	apiPath  string
	builtins []string
	// categories：分类白名单（仅魔都动漫/魔都里番保留）。魔都双源共用
	// 同一采集接口，魔都动漫只接普通动漫五类、魔都里番只接 t=6，
	// 避免全站分类（里番/伦理等）在目录、搜索、详情、快照采集里互串。
	// 其他站源留空表示不过滤分类。
	categories []nativeCategory
	// mergeAllCategories：「全部」不带 t 会混入未收录大类（魔都全站含
	// 电影/连续剧/伦理/里番），改为逐个允许分类同页查询后按更新时间合并。
	// 仅魔都动漫使用。
	mergeAllCategories bool
	// defaultTypeID：目录/搜索未选分类时向站方查询的父分类；留空表示
	// 全部类型（厂长 2026-12 起 43 个分类全接，不再钉死短剧 t=5）。
	defaultTypeID string
	// detailCatalog：ac=list 不带封面的站（厂长/奶香香）目录走 ac=detail。
	detailCatalog bool
	// listCatalog：ac=list 带封面的站，首屏目录走 ac=list 轻量行
	// （无简介/分集，详情再补）；搜索与采集仍走 ac=detail。
	// ac=list 无封面的站不开，否则首屏白卡。
	listCatalog bool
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

// allowedCategory 判断 type_id 是否在分类白名单内。未配置白名单的站源
// 不做分类过滤，直接放行。
func (p maccmsAPIProfile) allowedCategory(id int) bool {
	return p.allowedCategoryID(strconv.Itoa(id))
}

func (p maccmsAPIProfile) allowedCategoryID(text string) bool {
	if len(p.categories) == 0 || strings.TrimSpace(text) == "" {
		return true
	}
	for _, entry := range p.categories {
		if entry.ID == text {
			return true
		}
	}
	return false
}

// categoryNameAllowed 按分类名判断白名单（本地剧库条目只存分类名，
// 没有 type_id 可用）；未配置白名单的站源直接放行。
func (p maccmsAPIProfile) categoryNameAllowed(name string) bool {
	if len(p.categories) == 0 {
		return true
	}
	name = strings.TrimSpace(name)
	for _, entry := range p.categories {
		if entry.Name == name {
			return true
		}
	}
	return false
}

// rewriteMaccmsAPIMediaHost 走通用域名改写表（provider_domain_rewrites.go，
// 远程 config/domain_rewrites.json 可热更新）：播放与封面规则都试一遍，
// 旧快照/收藏/缓存里的旧域名地址同样救活。
func rewriteMaccmsAPIMediaHost(source, raw string) string {
	raw = applyDomainRewrite(source, domainRewritePlay, raw)
	return applyDomainRewrite(source, domainRewriteCover, raw)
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
		// 鲨鱼封面 https 实测读不完、http 完整；旧别名 sycdn 已死换 un 域。
		// 规则在通用改写表（cover 类，带 schemeTo=http）。
		return applyDomainRewrite(canonical, domainRewriteCover, raw)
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
// taohuaCoverFallbackHosts：桃花封面 thjpg25.cyou 当前在用（2026-12-26
// 主站公告，24 及更早已被移动屏蔽）；thjpg17-26.cyou 同路径实测
// 全出图（26 预置），25 首位、其后新号优先回退。
var taohuaCoverFallbackHosts = []string{
	"thjpg25.cyou", "thjpg26.cyou", "thjpg24.cyou", "thjpg23.cyou",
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
			addresses := []string{httpCandidate.String()}
			// 封面不走代理（代理只套接口 JSON），https 该域名无有效 TLS，放最后。
			httpsCandidate := *parsed
			httpsCandidate.Scheme = "https"
			httpsCandidate.Host = "un.shayu260522.top"
			return append(addresses, httpsCandidate.String())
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
		// https/http 交错：移动屏蔽多按 SNI 重置 https，明文同域名
		// 常可通；交错保证链预算内先试到在用域名的两种协议。
		addresses := make([]string, 0, len(taohuaCoverFallbackHosts)*2)
		for _, host := range taohuaCoverFallbackHosts {
			for _, scheme := range []string{"https", "http"} {
				candidate := *parsed
				candidate.Scheme = scheme
				candidate.Host = host
				addresses = append(addresses, candidate.String())
			}
		}
		return addresses
	}
	if canonicalProviderSource(source) == sourceChangzhang {
		parsed, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || parsed.Host == "" || parsed.Scheme != "https" {
			return []string{raw}
		}
		// 厂长封面 p1.czzyplay.com 单域名无别名，https 被重置时
		// 明文同域名兜底，避免单候选失败即整张不加载。
		httpCandidate := *parsed
		httpCandidate.Scheme = "http"
		return []string{raw, httpCandidate.String()}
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
	// 封面不走代理（代理只套接口 JSON）。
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

// errContentExcluded 内容被分类白名单明确拒绝（非网络失败，仅魔都双源会触发）：
// 本地 PlayURL 兜底与缓存回落必须识别它，不能放行。
var errContentExcluded = errors.New("该内容不在本站源收录范围内")

// 2026-12-26 用户大陆实测：https 三主机 SNI 连接重置，http 明文
// www.mdzyapi.com 直连可通、封面/播放直连可通、反代详情可通。
// http 直连排前、https 其次、反代兜底；与远程池保持一致。
var moduBuiltins = []string{
	"http://www.mdzyapi.com",
	"http://caiji.moduapi.cc",
	"https://www.mdzyapi.com",
	"https://caiji.moduapi.cc",
	"https://mdzyapi.com",
}

// moduCategories 是魔都动漫保留的分类过滤：只接普通动漫五类，里番 t=6、
// 伦理 t=39 等全站大类不进目录/搜索/详情/快照采集。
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
			"https://slapibf.com",
			"https://beiyong.slapibf.com",
		},
		timeFilter: true, yearFilter: true,
		searchNoType: true,
		// 进大库快照：ac=detail 目录行带 vod_play_url/vod_content，
		// pagesize=100 把全量采集压到约 2700 页（主排序口径）。
		detailCatalog: true, listCatalog: true, storeEpisodeURLs: true, catalogPageSize: 100,
	},
	source155: {
		source: source155, name: "155资源", siteBase: "https://155zy.com",
		apiPath: "/api.php/provide/vod/",
		// 2026-12-26 用户大陆实测：155api 直连已恢复可通，反代也可通；
		// 直连排前、公共反代模板 `{url}` 第三兜底，155zy 系镜像接口
		// 仍 closed 降池尾。与 config/source_mirrors.json 远程池保持一致。
		builtins: []string{
			"https://www.155api.com", "https://155api.com",
			"https://155zy.com",
			"https://155zy1.com", "https://155zy2.com", "https://155zy3.com",
			"https://155zy4.com", "https://155zy5.com", "https://155zy6.com",
			"https://155zy7.com", "https://155zy8.com", "https://155zy10.com",
			"https://www.155zy.com", "https://www.155zy1.com", "https://www.155zy2.com",
			"https://www.155zy3.com", "https://www.155zy4.com", "https://www.155zy5.com",
			"https://www.155zy6.com", "https://www.155zy7.com", "https://www.155zy8.com",
			"https://www.155zy10.com",
		},
		searchNoType: true, timeFilter: true, yearFilter: true,
		// 进大库分片快照：ac=detail 目录行带分集地址与简介，
		// pagesize=100 压全量采集页数（同森林/桃花/鲨鱼形态）。
		detailCatalog: true, listCatalog: true, storeEpisodeURLs: true, catalogPageSize: 100,
	},
	sourceNaixx: {
		source: sourceNaixx, name: "奶香香", siteBase: "https://naixxzy.com",
		apiPath: "/api.php/provide/vod/",
		// 官方公布 naixxzy.com/1-30 + 演示站 .cc（6/15 已失效剔除）。
		// 2026-12-26 用户大陆实测：直连域名全灭、只有公共反代可通，
		// 探针间歇活的 20/2 号次之，其余降池尾；与远程池保持一致。
		// 地址发布页 nxxzyuan.cc/.vip 只列旧子集且 API 404，不进池。
		builtins: []string{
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
		detailCatalog: true,
		searchSuggest: true, timeFilter: true, yearFilter: true,
		// 进大库分片快照：目录行带分集地址与简介，pagesize=100。
		storeEpisodeURLs: true, catalogPageSize: 100,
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
		detailCatalog: true,
		timeFilter:    true, yearFilter: true, isendFilter: true,
	},
	sourceHeitao: {
		source:   sourceHeitao,
		name:     "黑桃短剧",
		siteBase: "https://heitaodj.com",
		apiPath:  "/api.php/provide/vod/",
		// 采集接口官方只公布 zy 一条；官网/ys 当前 API 404，官方永久
		// 域名 heitaodj1-10.com 跳随机发布页（App 入口非采集接口），
		// 2026-12-28 起按官方换址去掉编号域名，只留当前可用线路。
		// heitaodj.cloud 是无关仿站，已剔除。
		// 2026-12 实测换域：zy.djqiepian.app 直连 200（1483 条 / 75 页），
		// 旧 zy.heitaodj.com 保留在后作兜底。
		builtins: []string{
			"https://zy.djqiepian.app",
			"https://zy.heitaodj.com", "https://heitaodj.com", "https://www.heitaodj.com",
			"https://ys.heitaodj.com",
		},
		// 目录走 ac=detail 才能拿到 vod_play_url 进快照（ac=list 不带）；
		// 分集地址随快照下发，详情不依赖接口域名可达。
		detailCatalog: true, storeEpisodeURLs: true,
		timeFilter: true,
	},
	sourceModu: {
		source: sourceModu, name: "魔都动漫", siteBase: "https://www.mdzyapi.com",
		apiPath: "/api.php/provide/vod/",
		// 2026-12 实测三主机同后端、接口全 200（日韩 total=4533 一致）；
		// ac=list 不带封面，目录走 ac=detail；h 时间参数实测有效。
		// 保留过滤（其他站源已全部去掉分类/标题过滤）：只接普通动漫
		// 五类，里番 t=6 与伦理 t=39 等全站大类靠白名单在目录/搜索/
		// 详情/快照采集全挡，「全部」逐类合并避免混入。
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
		// 「全部」钉死 t=6；保留魔都系过滤，只接里番分类。
		builtins: moduBuiltins, categories: moduR18Categories,
		detailCatalog: true, timeFilter: true, yearFilter: true, isendFilter: true,
		defaultTypeID:    "6",
		storeEpisodeURLs: true,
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
		// 可用；「全部」单次请求，不再逐类合并，分类不设白名单。
		builtins: []string{
			"https://thzy.me", "https://thjpg25.cyou", "https://thjpg26.cyou",
			"https://thjpg16.vip", "https://thzy1.me", "https://thjpg24.cyou",
			"https://thjpg17.cyou", "https://thjpg23.cyou", "https://thjpg18.cyou",
			"https://thjpg19.cyou", "https://thjpg20.cyou", "https://thjpg21.cyou",
			"https://thjpg22.cyou", "https://thjpg13.vip", "https://thjpg14.vip",
			"https://thjpg15.vip", "http://thzy.me", "http://thjpg25.cyou",
			"http://thjpg26.cyou", "http://thjpg16.vip", "http://thzy1.me",
		},
		detailCatalog: true,
		timeFilter:    true, yearFilter: true, isendFilter: true,
		storeEpisodeURLs: true, catalogPageSize: 100,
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
		// 「全部」直查补翻页，不逐类合并；分类/标题均不过滤。
		// hits/day/week/month 单调为站方口径热度；score 合成不展示；
		// remarks 为时长 mm:ss。单集直链无拼接广告。进远端快照
		// （约 2 万条估算约 10MB，未超单文件上限）。
		// 2026-12-26 用户大陆实测：仅 www.9191md.me 通且网页/播放
		// 很快。复核机制：网页与 API 同 host 同 http 明文（首页
		// 1.4s、详情 API 0.64s 服务器口径），https 本身坏（连接
		// 中断无响应）；App 慢是池里 14 条死线（https/bt4 超时/
		// 91cg/36717 重置）竞速拖累+记住死线路。池瘦身为实测活线
		// 优先、反代第二、裸域与 91cg 垫底，bt4/https 全删。
		builtins: []string{
			"http://www.9191md.me",
			"http://9191md.me", "http://www.91cg.pw", "http://91md.me",
		},
		detailCatalog: true,
		timeFilter:    true, hideScore: true,
		// pagesize=100 实测支持（171KB/0.81s 服务器口径）：默认 30/页
		// 首屏要连翻 3 页才凑满，慢线下直接超时。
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
			"http://shayuzy1.com", "http://www.shayuzy2.com",
			"http://shayuapi.com", "http://www.shayuzy.com",
		},
		timeFilter: true,
		hideScore:  true, hideHits: true,
		searchNoType: true, searchNoTime: true,
		detailCatalog: true, listCatalog: true, storeEpisodeURLs: true, catalogPageSize: 100,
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

type maccmsAPIClass struct {
	TypeID   maccmsFlexInt `json:"type_id"`
	TypePID  maccmsFlexInt `json:"type_pid"`
	TypeName string        `json:"type_name"`
}

type maccmsAPIPage struct {
	Code      maccmsFlexInt    `json:"code"`
	Msg       string           `json:"msg"`
	Page      maccmsFlexInt    `json:"page"`
	PageCount maccmsFlexInt    `json:"pagecount"`
	Limit     maccmsFlexInt    `json:"limit"`
	Total     maccmsFlexInt    `json:"total"`
	List      []maccmsAPIRow   `json:"list"`
	Class     []maccmsAPIClass `json:"class"`
}

// parseMaccmsAPIClasses 解析接口 class 字段为分类菜单（父/子都保留，
// ParentID 记录 type_pid）。defaultTypeID 源（魔都里番 t=6）菜单只给
// 该单类：全站 42 类菜单会让首页舞台改走分类卡路径且更脆，单类时
// 恢复轮播舞台。
func parseMaccmsAPIClasses(profile maccmsAPIProfile, classes []maccmsAPIClass) []nativeCategory {
	categories := make([]nativeCategory, 0, len(classes))
	seen := map[string]bool{}
	for _, entry := range classes {
		if entry.TypeID <= 0 {
			continue
		}
		id := strconv.FormatInt(int64(entry.TypeID), 10)
		if profile.defaultTypeID != "" && id != profile.defaultTypeID {
			continue
		}
		name := strings.TrimSpace(entry.TypeName)
		if name == "" || seen[id] {
			continue
		}
		seen[id] = true
		parent := ""
		if entry.TypePID > 0 {
			parent = strconv.FormatInt(int64(entry.TypePID), 10)
		}
		categories = append(categories, nativeCategory{ID: id, Name: name, ParentID: parent})
	}
	return categories
}

// stashMaccmsClasses / cachedMaccmsClasses：目录/搜索响应自带 class，
// 成功请求顺手缓存，分类菜单直接复用，不再单独竞速一遍线路。
func (d *Downloader) stashMaccmsClasses(profile maccmsAPIProfile, classes []maccmsAPIClass) {
	parsed := parseMaccmsAPIClasses(profile, classes)
	if len(parsed) == 0 {
		return
	}
	d.maccmsClassMu.Lock()
	if d.maccmsClasses == nil {
		d.maccmsClasses = map[string][]nativeCategory{}
	}
	d.maccmsClasses[profile.source] = parsed
	d.maccmsClassMu.Unlock()
}

func (d *Downloader) cachedMaccmsClasses(source string) []nativeCategory {
	d.maccmsClassMu.Lock()
	defer d.maccmsClassMu.Unlock()
	return append([]nativeCategory{}, d.maccmsClasses[source]...)
}

// maccmsCategoryMaxBases：分类菜单只试记住线路 + 池首几条。菜单是
// 首页前置条件，整池死线竞速会把舞台拖到超时；拉不到有缓存/本地
// 分类兜底，不值得撞满整池。
const maccmsCategoryMaxBases = 4

// fetchMaccmsAPICategories 从接口 ac=list 的 class 字段动态取分类。
// 优先复用目录请求已缓存的 class（零请求）；没有才限线路拉取。
func (d *Downloader) fetchMaccmsAPICategories(ctx context.Context, profile maccmsAPIProfile) ([]nativeCategory, error) {
	return d.fetchMaccmsAPICategoriesForce(ctx, profile, false)
}

// fetchMaccmsAPICategoriesForce：force 时绕过目录 class 缓存真拉接口。
func (d *Downloader) fetchMaccmsAPICategoriesForce(ctx context.Context, profile maccmsAPIProfile, force bool) ([]nativeCategory, error) {
	if !force {
		if cached := d.cachedMaccmsClasses(profile.source); len(cached) > 0 {
			return cached, nil
		}
	}
	payload, err := d.maccmsAPIRequestLimited(ctx, profile,
		url.Values{"ac": {"list"}, "pg": {"1"}}, maccmsCategoryMaxBases)
	if err != nil {
		return nil, err
	}
	categories := parseMaccmsAPIClasses(profile, payload.Class)
	if len(categories) == 0 {
		return nil, errors.New(profile.name + "暂未返回内容分类，请稍后重试")
	}
	return categories, nil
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
	return d.maccmsAPIRequestLimited(ctx, profile, values, 0)
}

// maccmsAPIRequestLimited 同 maccmsAPIRequest，但只试候选池首 maxBases
// 条（记住线路排最前）；maxBases<=0 不限。
func (d *Downloader) maccmsAPIRequestLimited(ctx context.Context, profile maccmsAPIProfile, values url.Values, maxBases int) (maccmsAPIPage, error) {
	bases := maccmsAPICandidateBases(d, ctx, profile)
	if maxBases > 0 && len(bases) > maxBases {
		bases = bases[:maxBases]
	}
	return d.maccmsAPIRequestWithBases(ctx, profile, values, bases)
}

// selectMaccmsFirstScreenBases 首屏竞速瘦身：记住的胜出线 + 1 条反代
// 模板 + 2 条直连，去重保序。整池死线一波波顶上是首屏慢的主因；
// 瘦身全失败时调用方扩回全池保可用性。
func selectMaccmsFirstScreenBases(bases []string, remembered, apiPath string) []string {
	selected := []string{}
	seen := map[string]bool{}
	add := func(base string) {
		if base != "" && !seen[base] {
			seen[base] = true
			selected = append(selected, base)
		}
	}
	if remembered != "" {
		for _, base := range bases {
			if base == remembered || base == strings.TrimRight(remembered, "/")+apiPath {
				add(base)
				break
			}
		}
	}
	for _, base := range bases {
		if isMaccmsAPIProxyTemplate(base) {
			add(base)
			break
		}
	}
	direct := 0
	for _, base := range bases {
		if direct >= 2 {
			break
		}
		if !isMaccmsAPIProxyTemplate(base) && !seen[base] {
			add(base)
			direct++
		}
	}
	if len(selected) == 0 {
		return bases
	}
	return selected
}

func (d *Downloader) rememberedProviderHost(source string) string {
	d.providerMu.Lock()
	defer d.providerMu.Unlock()
	return d.providerHosts[source]
}

// maccmsAPIFirstScreenRequest 首屏目录请求：瘦身池竞速，全失败扩全池。
func (d *Downloader) maccmsAPIFirstScreenRequest(ctx context.Context, profile maccmsAPIProfile, values url.Values) (maccmsAPIPage, error) {
	bases := maccmsAPICandidateBases(d, ctx, profile)
	slim := selectMaccmsFirstScreenBases(bases, d.rememberedProviderHost(profile.source), profile.apiPath)
	page, err := d.maccmsAPIRequestWithBasesProxy(ctx, profile, values, slim, false)
	if err == nil || len(slim) >= len(bases) || ctx.Err() != nil {
		return page, err
	}
	rest := make([]string, 0, len(bases))
	inSlim := map[string]bool{}
	for _, base := range slim {
		inSlim[base] = true
	}
	for _, base := range bases {
		if !inSlim[base] {
			rest = append(rest, base)
		}
	}
	return d.maccmsAPIRequestWithBasesProxy(ctx, profile, values, rest, true)
}

// maccmsAPIRequestWithBases 在给定线路顺序上对冲竞速（首条优先），
// 直连全失败后进入代理阶段（黑洞源且开关开启时）。
func (d *Downloader) maccmsAPIRequestWithBases(ctx context.Context, profile maccmsAPIProfile, values url.Values, bases []string) (maccmsAPIPage, error) {
	return d.maccmsAPIRequestWithBasesProxy(ctx, profile, values, bases, true)
}

func (d *Downloader) maccmsAPIRequestWithBasesProxy(ctx context.Context, profile maccmsAPIProfile, values url.Values, bases []string, allowProxy bool) (maccmsAPIPage, error) {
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
			page, err := d.maccmsAPIRequestOnce(withoutProxyFallback(attemptCtx), profile, base, targetOrigin, values)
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
				// 胜出线路记住排首（含反代模板原文）：下次首屏直接打
				// 上次通的线。模板只在 maccms 候选构造里原样保留，
				// 媒体 rehost 读取点已加模板守卫，不会拼成无效地址。
				if parsed, parseErr := url.Parse(result.base); parseErr == nil && parsed.Host != "" && !isMaccmsAPIProxyTemplate(result.base) {
					d.rememberProviderHost(profile.source, parsed.Scheme+"://"+parsed.Host)
				}
				d.stashMaccmsClasses(profile, result.page.Class)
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
	// 直连轮询全失败：黑洞源且开关开启时逐个套代理池重试原接口地址。
	if allowProxy && proxyFallbackAllowed(profile.source) && ctx.Err() == nil {
		for _, template := range d.proxyPool(ctx) {
			page, err := d.maccmsAPIRequestOnce(withoutProxyFallback(ctx), profile, template, targetOrigin, values)
			if err == nil {
				d.stashMaccmsClasses(profile, page.Class)
				return page, nil
			}
			lastErr = err
			if ctx.Err() != nil {
				break
			}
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
	if isMaccmsAPIProxyTemplate(base) {
		site = targetOrigin
	} else if parsed, parseErr := url.Parse(base); parseErr == nil && parsed.Host != "" {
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
	if !valid || !profile.filterAllowed(filter) || !profile.allowedCategoryID(filter.typeID) {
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
	// 魔都双源保留分类白名单过滤；其他站源已去掉分类/标题过滤，
	// 选中分类或搜索只按请求参数/本地匹配过滤。
	var items []Drama
	seen := map[maccmsFlexInt]bool{}
	hasMore := false
	for attempt := 0; attempt < 5; attempt++ {
		current := page + attempt
		// 首屏轻量：ac=list 带封面的站首屏走 ac=list（无简介/分集，
		// 体积约 detail 的 1/3，详情再补）；ac=list 无封面的站保留
		// ac=detail 保封面。搜索与采集恒 ac=detail。
		firstScreen := page == 1 && query == "" && !catalogDumpNoDiskWrite()
		ac := "list"
		if profile.detailCatalog && !(firstScreen && profile.listCatalog) {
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
		var payload maccmsAPIPage
		var err error
		if firstScreen {
			payload, err = d.maccmsAPIFirstScreenRequest(ctx, profile, values)
		} else {
			payload, err = d.maccmsAPIRequest(ctx, profile, values)
		}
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
			if !profile.allowedCategory(int(row.TypeID)) {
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
		// 按分类/时间/关键词筛选后一页可能只剩个位数（155 首屏实测 7 条），
		// 继续向后翻补到一屏，避免看起来像没数据；分类页通常一页满。
		if len(items) >= 20 || !hasMore || attempt > 0 && len(items) == before {
			break
		}
	}
	return items, hasMore, nil
}

// fetchMaccmsAPIMergedAllPage 魔都动漫「全部」：逐个允许分类同页并行查询，
// 合并去重后按 vod_time 倒序。任一分类失败不拖垮整页，全部失败才报错。
// 保留过滤：魔都接口全站分类含里番/伦理，直接查「全部」会混入未收录大类，
// 因此只查白名单五类（采集快照同样走这里，只产出普通动漫）。
func (d *Downloader) fetchMaccmsAPIMergedAllPage(ctx context.Context, profile maccmsAPIProfile, page int, filter maccmsCategoryFilter) ([]Drama, bool, error) {
	type outcome struct {
		payload maccmsAPIPage
		err     error
	}
	firstScreen := page == 1 && !catalogDumpNoDiskWrite()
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
			var (
				payload maccmsAPIPage
				err     error
			)
			if firstScreen {
				payload, err = d.maccmsAPIFirstScreenRequest(ctx, profile, values)
			} else {
				payload, err = d.maccmsAPIRequest(ctx, profile, values)
			}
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
			if !profile.allowedCategory(int(row.TypeID)) {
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
		// 魔都双源保留分类过滤：非白名单分类（里番/伦理等）拒绝详情，
		// 避免旧缓存或跨源 ID 混入；其他站源未配置白名单，恒放行。
		if !profile.allowedCategory(int(row.TypeID)) {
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
// suggest 接口固定前 20 条且混入各类内容，须批量 detail 后返回。多线对冲竞速（含反代模板）：首线 2 秒没回并行顶下一线、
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
			ids, err := d.maccmsSuggestOnce(withoutProxyFallback(attemptCtx), profile, base, targetOrigin, query)
			results <- outcome{base: base, ids: ids, err: err}
		}()
	}
	start()
	var ids []string
	winningBase := ""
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
				winningBase = result.base
				if parsed, parseErr := url.Parse(result.base); parseErr == nil && parsed.Host != "" && !isMaccmsAPIProxyTemplate(result.base) {
					d.rememberProviderHost(profile.source, parsed.Scheme+"://"+parsed.Host)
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
	if ids == nil && !sawEmpty && proxyFallbackAllowed(profile.source) && ctx.Err() == nil {
		// 直连竞速全失败：逐个套代理池重试 suggest。
		for _, template := range d.proxyPool(ctx) {
			proxyIDs, err := d.maccmsSuggestOnce(withoutProxyFallback(ctx), profile, template, targetOrigin, query)
			if err == nil && len(proxyIDs) > 0 {
				ids = proxyIDs
				winningBase = template
				break
			}
			if err != nil {
				lastErr = err
			}
			if ctx.Err() != nil {
				break
			}
		}
	}
	if ids == nil {
		if sawEmpty {
			return nil, false, nil
		}
		if lastErr != nil {
			return nil, false, lastErr
		}
		return nil, false, errors.New(profile.name + "搜索失败")
	}
	// 详情复用 suggest 胜出线路排首位（反代模板胜出时尤其关键：记住
	// 线路记不了反代，重新竞速又要撞一遍死线），其余候选垫后兜底。
	detailBases := make([]string, 0, len(bases))
	if winningBase != "" {
		detailBases = append(detailBases, winningBase)
	}
	for _, base := range bases {
		if base != winningBase {
			detailBases = append(detailBases, base)
		}
	}
	detail, err := d.maccmsAPIRequestWithBases(ctx, profile, url.Values{
		"ac": {"detail"}, "ids": {strings.Join(ids, ",")},
	}, detailBases)
	if err != nil {
		return nil, false, err
	}
	var items []Drama
	for _, row := range detail.List {
		if !profile.allowedCategory(int(row.TypeID)) {
			continue
		}
		// suggest 接口不认 year/isend 参数：年份按详情行 vod_year
		// 本地后过滤；isend 未开（profile.isendFilter=false，编码层
		// 已拒绝 e 段），这里不处理。
		if filter.year != "" && strings.TrimSpace(row.Year) != filter.year {
			continue
		}
		// 分类内搜索：suggest 不认 t 参数，按详情行 type_id 本地过滤，
		// 否则分类内结果混入全站各类。
		if filter.typeID != "" && strconv.Itoa(int(row.TypeID)) != filter.typeID {
			continue
		}
		items = append(items, profile.dramaFromRow(row))
	}
	return items, false, nil
}
