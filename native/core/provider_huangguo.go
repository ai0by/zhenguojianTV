package core

import (
	"context"

	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"

	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	sourceHuangguoAI    = "huangguoai"
	sourceHuangguoVideo = "huangguo-video"
	sourceHuangdou      = "huangdou"
	sourceHongguo       = "hongguo"
	sourceHuangju       = "huangju"
	sourceCloudFront    = "cloudfront"
	sourceEZDMW         = "ezdmw"
	// 青空次元（番剧 / 剧场动画 / 特摄），0.8.15 接入。
	sourceSorani = "sorani"
	// 河马剧场，0.8.17 接入。
	sourceHema = "hema"

	providerMaxBodyBytes = 20 * 1024 * 1024
	providerTimeout      = 12 * time.Second
)

var (
	huangguoAIBaseURL = "https://huangguoai.com"
	// 黄果AI 镜像池与 config/source_mirrors.json 的 huangguoai 段保持一致。
	// 官方 huangguoai.com 在国内被 DNS 污染（解析到 face:b00c 之类），实际能用的是
	// 运营方那套 `<大学前缀>.<随机>.cc` 生成域名 + CloudFront 高速线路。
	//
	// 2026-12-17 实测（国内网络直连，不走代理）：旧一代 dfyywnzli.cc / ediayikma.cc /
	// agdkczeyx.cc 已经全部直连超时（只能走代理）；新一代线路池换成官方发布页
	// huangguo88.pages.dev/publish.js 与 huangguoai.io/go-home/ 公布的
	// gcnvuvpqf.cc / ebjztzjm.cc 泛解析（18 个前缀，实测全部直连 200）以及两条
	// CloudFront 高速线路 d2f1636icqru0f / d2prlw64zv3q3a.cloudfront.net。
	// 详情页、播放接口、m3u8 均可在无代理环境直接跑通，旧域名只保留在
	// providerSourceForURL 的识别列表里兼容旧缓存，不再放进候选池浪费首包时间。
	huangguoAIBaseMirrors = []string{
		"https://91e8b.ynnaguvm.cc",
		"https://228ae.ywvqegjre.cc",
		"https://f17d8.gcnvuvpqf.cc",
		"https://thu.ebjztzjm.cc",
		"https://d2f1636icqru0f.cloudfront.net",
		"https://pku.ebjztzjm.cc",
		"https://fdu.ebjztzjm.cc",
		"https://nju.ebjztzjm.cc",
		"https://zju.ebjztzjm.cc",
		"https://xmu.ebjztzjm.cc",
		"https://d2prlw64zv3q3a.cloudfront.net",
		"https://fdu.gcnvuvpqf.cc",
		"https://thu.gcnvuvpqf.cc",
		"https://46a98.tzxlhplk.cc",
		"https://huangguoai.io",
		"https://huangguodrama.io",
		"https://nju.spvozikpe.cc",
		"https://huangguoai.com",
	}
	huangguoVideoBaseURL = "https://huangguo.video"
	// 黄果剧场线路池。官方发布页 https://huangguo-publish.com/ 只登记两条：
	// huangguoai.world（标「国内直连线路 / 推荐」）与 huangguo.video（标「主站 /
	// 海外、需代理」）。实测同一部剧在两条线路上返回的 master.m3u8 路径、分片
	// 字节数完全一致，是同一套后端，所以只当镜像用、不做内容适配。
	// 顺序沿用发布页的主次，靠 fetchProviderText 的多候选竞速自动挑能通的那条；
	// 海外出口打 huangguo.video 更快，国内出口打 huangguoai.world 才通。
	//
	// 0.8.45：补上 huangguoai.fit。2026-12-14 在海外 runner 上实测三条线路
	// 都返回同一套页面（`<title>黄果剧场 · 一个角色，无数剧情`，.fit 与 .world
	// 的首页字节数完全一致 169464），是同一后端的不同入口。国内网络对
	// huangguo.video / huangguoai.world 是 TLS 阶段 RST，多一条 .fit 就多一次
	// 命中机会；顺序放在两条官方线路之后，不影响原来的快路径。
	// 2027-01-01：发布页新增登记 huangguoai.store（国内备用），证书同族备用
	// huangguoai01.space（301 跳 .world）与 en.huangguoai.world 用户大陆实测
	// 可打开，服务器验证播放页/master.m3u8/子列表/key 均 200 且路径一致；
	// 大陆线在前，huangguo.video/.fit 尾部兜底。huangguo01.online 根路径
	// 404 非站点入口，未入池。
	huangguoVideoBaseMirrors = []string{
		"https://huangguoai.world",
		"https://huangguoai.store",
		"https://huangguoai01.space",
		"https://en.huangguoai.world",
		"https://huangguo.video",
		"https://huangguoai.fit",
	}

	// 黄豆镜像池与 config/source_mirrors.json 的 huangdou 段保持一致。
	// 远程配置拉取失败时靠这份内置列表兜底，媒体代理也用它识别 Referer。
	//
	// 2026-12-17 直连 + 代理双测清理：tideember.cc / ahievheved.cc /
	// momodrift.top / zuzuspot.top / zuzucast.top / glowcanvas.cc 已经连 DNS
	// 记录都没有（NXDOMAIN / 无 A 记录，阿里与腾讯 DoH 复核一致），直连与代理
	// 全失败，已从池子里删掉；剩下的按「直连+代理都能通」优先排前面。
	// 2026-12-29/30 同步远程配置：纳入 jalnblps.cc / mxxjvcbh.cc / sgnvprls.cc /
	// vu8ps5tv8r.cc 新族，iwgsqufx.cc 仍作默认兜底基址。
	huangdouBaseMirrors = []string{
		"https://jalnblps.cc",
		"https://mxxjvcbh.cc",
		"https://sgnvprls.cc",
		"https://iwgsqufx.cc",
		"https://lzlukvca.cc",
		"https://eyeonneb.cc",
	}

	huangguoAISlugs     = []string{"recommend", "newest", "ai-duanju", "ai-manju", "ai-huanlian", "ai-mogai", "ranks/hot"}
	huangguoAITypeNames = map[string]string{"recommend": "精选推荐", "newest": "最近上新", "ai-duanju": "AI成人短剧", "ai-manju": "AI成人漫剧", "ai-huanlian": "AI换脸", "ai-mogai": "AI魔改", "ranks/hot": "排行榜"}

	reDetailHref     = regexp.MustCompile(`(?is)<a\b[^>]*href=["']([^"']*/detail/([^"'/?#]+)[^"']*)["'][^>]*>.*?</a>`)
	reDramaCardStart = regexp.MustCompile(`(?is)<div\b[^>]*class=["'][^"']*\bhg-drama-card\b[^"']*["'][^>]*>`)
	reVideoCard      = regexp.MustCompile(`(?is)<article\b[^>]*class=["'][^"']*\bvideo-card\b[^"']*["'][^>]*>.*?</article>`)
	reAnyArticle     = regexp.MustCompile(`(?is)<article\b[^>]*>.*?</article>`)
	reHuangguoLink   = regexp.MustCompile(`(?is)<a\b[^>]*href=["']([^"']*/(?:series|video)/([^"'/?#]+)[^"']*)["'][^>]*>.*?</a>`)
	reAIEpisodeLink  = regexp.MustCompile(`(?is)<a\b[^>]*href=["']([^"']*/video/[^"']+)["'][^>]*>.*?</a>`)
	reTitleTag       = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	reH1Tag          = regexp.MustCompile(`(?is)<h1[^>]*>(.*?)</h1>`)
	reDescMeta       = regexp.MustCompile(`(?is)<meta\b[^>]*(?:name|property)=["'](?:description|og:description)["'][^>]*content=["']([^"']+)["'][^>]*>`)
	// 0.8.11：补 `ep-2` / `ep_2` 这种 URL 里的集号写法。
	// 黄果详情页的选集链接是 `/video/<id>/ep-<n>/`，原来只认 `ep 2`，
	// 从链接推出来的集号全部落空，只能按 DOM 顺序编号。
	reEpisodeNumber   = regexp.MustCompile(`(?i)(?:第\s*0*(\d+)\s*(?:集|话|期)|(?:更新至|共|全)\s*0*(\d+)\s*(?:集|话|期)|(?:episode|ep)\s*[-_#]?\s*0*(\d+))`)
	reResolution      = regexp.MustCompile(`(?i)RESOLUTION\s*=\s*(\d+)x(\d+)`)
	reBandwidth       = regexp.MustCompile(`(?i)(?:AVERAGE-)?BANDWIDTH\s*=\s*(\d+)`)
	reDataHLS         = regexp.MustCompile(`(?is)data-hls=["']([^"']+)["']`)
	reDataPlaySrc     = regexp.MustCompile(`(?is)data-play-src=["']([^"']+)["']`)
	reMediaFieldValue = regexp.MustCompile(`(?is)["']?(?:videoSrc|videoUrl|playUrl|src|url)["']?\s*[:=]\s*["']([^"']+\.(?:m3u8|mp4)(?:[^"']*)?)["']`)
	reDateText        = regexp.MustCompile(`\d{4}-\d{1,2}-\d{1,2}`)
	reViewsText       = regexp.MustCompile(`(?i)[0-9]+(?:\.[0-9]+)?\s*[w万]?\s*次播放`)
	reScoreText       = regexp.MustCompile(`[0-9]+(?:\.[0-9]+)?\s*分`)
	// 黄果剧场卡片徽标：`更新至第5集` / `全24集` / `共 12 集`。
	reHuangguoCardEpisode = regexp.MustCompile(`(?i)(?:更新至|已更新|完结|全|共)?\s*第?\s*0*(\d+)\s*集`)
)

type providerEpisode struct {
	Key   string
	Title string
	URL   string
	Index int
	HLS   string
	// Locked 表示该集需要会员/金币，HLS 可能为空或是试看片段。
	Locked bool
}

// huangguoVideoMirrorHost 判断主机是否属于黄果剧场线路池（含历史域名）。
//
// 不能只比对 huangguoVideoBaseURL：详情页可能在 huangguoai.world 上取到，
// 里面的 m3u8 / key 也是同一主机的相对地址，而基址常量仍是 huangguo.video。
// 少了这一条，/api/hls_key/ 的播放凭证分支就认不出请求属于黄果剧场。
func huangguoVideoMirrorHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	host = strings.TrimPrefix(host, "www.")
	if host == "huangguoai.fit" {
		return true
	}
	for _, mirror := range huangguoVideoBaseMirrors {
		parsed, err := url.Parse(mirror)
		if err == nil && strings.EqualFold(parsed.Hostname(), host) {
			return true
		}
	}
	return false
}

// normalizeProviderSourceID 把站点给的剧集标识收敛成唯一写法。
//
// 这是 id 唯一性的第一道地基，**必须所有站源共用**：同一个剧集在列表页 /
// 详情页 / 推荐位 / 搜索结果里，写法经常差一点点 —— 尾斜杠、`?` 后面的追踪
// 参数、`#` 锚点、HTML 属性里带出来的引号。只要有一处没归一，同一部剧就会
// 算出两个 id，合并时变成两条，按 id 去重也救不回来（id 真的不一样）。
//
// 只做"写法归一"，不改语义：
//   - 保留内部的 `/`：黄果剧场的 id 本身就是 `video/<code>` / `series/<code>`；
//   - 不做大小写折叠：黄果 / 黄豆的 id 是 base62 / hex，大小写敏感。
func normalizeProviderSourceID(raw string) string {
	id := strings.TrimSpace(html.UnescapeString(raw))
	id = strings.Trim(id, " \t\r\n\"'")
	if cut := strings.IndexAny(id, "?#"); cut >= 0 {
		id = strings.TrimRight(id[:cut], " \t/")
	}
	return strings.Trim(id, "/")
}

// providerDramaID 生成剧集的全局唯一标识：`<规范站源>:<归一化 sourceID>`。
//
// 两条硬规矩：
//  1. **站源必须走 canonicalProviderSource**。`huangguo` 是 `huangguoai` 的别名，
//     如果哪天某个调用点传了别名，同一部剧就会变成 `huangguo:123` 和
//     `huangguoai:123` 两套 id —— 桶是同一个，去重却挡不住。
//  2. **sourceID 必须归一化**，见 normalizeProviderSourceID。
func providerDramaID(source, sourceID string) string {
	return canonicalProviderSource(source) + ":" + normalizeProviderSourceID(sourceID)
}

func providerChapterID(source, sourceID, chapterKey string) string {
	return canonicalProviderSource(source) + ":" + normalizeProviderSourceID(sourceID) + ":" + normalizeProviderSourceID(chapterKey)
}

func splitProviderDramaID(id string) (source, sourceID string, ok bool) {
	source, sourceID, ok = strings.Cut(strings.TrimSpace(id), ":")
	source = canonicalProviderSource(source)
	if !ok || strings.TrimSpace(sourceID) == "" || !isHuangguoProviderSource(source) {
		return "", "", false
	}
	return source, strings.TrimSpace(sourceID), true
}

func isHuangguoProviderSource(source string) bool {
	switch canonicalProviderSource(source) {
	case sourceHuangguoAI, sourceHuangguoVideo, sourceHuangdou, sourceHongguo, sourceHuangju, sourceDuanju51, sourceYeguo, sourceXiangjiao, sourceCloudFront, sourceEZDMW,
		sourceHuaguo, sourceWangguo, sourceFaguo, sourceWuguo, sourceSorani, sourceHema,
		sourceJinguo, sourceMxdm, sourceJcydm, sourceAI2048, source91DJ, sourceRelang, sourceSenlin, source155, sourceNaixx, sourceChangzhang, sourceHeitao, sourceModu, sourceModuR18, sourceTaohua, source91MD, sourceShayu, sourceGiri, sourceXigua:
		return true
	default:
		return false
	}
}

func canonicalProviderSource(source string) string {
	trimmed := strings.ToLower(strings.TrimSpace(source))
	// Giri动漫所有子域（ani/m3u8 接口、akua/ana 媒体、jpg 封面）都归同一个源；
	// 子域较多，按后缀统一识别，避免漏掉媒体/封面主机。
	if strings.HasSuffix(trimmed, ".cxkdumxca.cc") {
		return sourceXigua
	}
	if strings.HasSuffix(trimmed, ".girigirilove.com") || strings.HasSuffix(trimmed, ".girigirilove.net") {
		return sourceGiri
	}
	switch trimmed {
	case "huangguo", "huangguoai", "huangguoai.com":
		return sourceHuangguoAI
	case "huangguo-video", "huangguo.video", "huangguoai.world", "www.huangguoai.world", "en.huangguoai.world", "huangguoai.store", "www.huangguoai.store", "huangguoai01.space", "huangguoai.fit":
		return sourceHuangguoVideo
	case "huangdou":
		return sourceHuangdou
	case "hongguo", "hongguoduanju.com":
		return sourceHongguo
	case "huangju", "huangju.net", "api.huangju.net", "huangju-api", "video.huangju.net",
		huangjuAPICloudFrontHost, huangjuMediaCloudFrontHost:
		return sourceHuangju
	case "51duanju", "51短剧", "51dj", "blue.xdrgcewe.cc", "dq8n1stgzdrm7.cloudfront.net",
		"6d65.wuhhzagg.cc", "aa.wuhhzagg.cc", "271.kdmfsywgq.cc", "51.jlvjggjtg.cc",
		"51djapp.com", "51dj44.com", "civrcshe.cc", "qhcywnvu.cc":
		return sourceDuanju51
	case "yeguo", "野果", "野果短剧",
		"22e8d4.zkhypxsi.cc", "api.zkhypxsi.cc", "as.zkhypxsi.cc", "blue.zkhypxsi.cc", "www.zkhypxsi.cc",
		"ygdj41.com", "www.ygdj41.com",
		"api.bqjduioa.cc", "22e8d4.bqjduioa.cc", "as.bqjduioa.cc", "blue.bqjduioa.cc", "www.bqjduioa.cc",
		"22e8d4.nmaebrfd.cc", "as.nmaebrfd.cc", "blue.nmaebrfd.cc", "www.nmaebrfd.cc", "api.nmaebrfd.cc",
		"ygdj40.com", "www.ygdj40.com", "yeguodj.com", "www.yeguodj.com",
		"blue.ekzhadks.cc", "api.ekzhadks.cc",
		"22e8d4.hcyhkokt.cc", "as.hcyhkokt.cc", "api.hcyhkokt.cc",
		"22e8d4.jihhwozu.cc", "as.jihhwozu.cc", "api.jihhwozu.cc":
		return sourceYeguo
	case "xiangjiao", "香蕉", "香蕉短剧", "xiangjiaoai.ai", "xiangjiao01.com":
		return sourceXiangjiao
	case "ezdmw", "e站", "e站动漫", "ezdmw.org", "m.ezdmw.org", "www.ezdmw.org":
		return sourceEZDMW
	// 0.8.15：青空次元（番剧）。名字 / 域名都收进来，局域网同步与旧存档里的
	// `sorani:123` 才能正确回落到这个站源。
	case "xigua", "西瓜", "西瓜短剧", "xiguaai.net", "xiguadj.net":
		return sourceXigua
	case "sorani", "青空", "青空次元", "青空动漫", "www.sorani.net", "sorani.net", "api.sorani.cc":
		return sourceSorani
	// 0.8.17：河马剧场。名字 / 域名都收进来，局域网同步与旧存档里的
	// `hema:41000115794` 才能正确回落到这个站源。
	case "hema", "河马", "河马剧场", "河马短剧", "www.kuaikaw.cn", "kuaikaw.cn":
		return sourceHema
	// 禁果（2026-12）：名字 / 域名都收进来，局域网同步与旧存档里的
	// `jinguo:123` 才能正确回落到这个站源。
	case "jinguo", "禁果", "禁果短剧", "jinguoduanju.app", "www.jinguoduanju.app":
		return sourceJinguo
	// 2048AI（2026-12）：成人向 AI 短剧，黑洞站源。名字 / 域名都收进来，
	// 局域网同步与旧存档里的 `2048ai:123` 才能正确回落到这个站源。
	case "2048ai", "2048AI", "2048ai.vip", "www.2048ai.vip":
		return sourceAI2048
	// 91短剧 / 热浪短剧（2026-12）：成人向，黑洞站源。名字 / 域名都收进来，
	// 局域网同步与旧存档里的 `91dj:123` / `relang:123` 才能正确回落。
	case "91dj", "91短剧", "91dj1.com", "www.91dj1.com":
		return source91DJ
	case "relang", "热浪", "热浪短剧", "relang66.com", "www.relang66.com":
		return sourceRelang
	case "senlin", "森林", "森林资源", "senlinzy.com", "www.senlinzy.com", "slapibf.com", "beiyong.slapibf.com":
		return sourceSenlin
	case "zy155", "155", "155资源", "155api.com", "www.155api.com", "155zy.com", "www.155zy.com",
		"155zy1.com", "155zy2.com", "155zy3.com", "155zy4.com", "155zy5.com",
		"155zy6.com", "155zy7.com", "155zy8.com", "155zy10.com", "v155p.com":
		return source155
	case "naixx", "奶香香", "naixxzy.com", "www.naixxzy.com", "naixxzy.cc",
		"vostrely.com", "guzwiayz.com":
		return sourceNaixx
	case "changzhang", "厂长", "厂长资源", "changzhang.tv", "www.changzhang.tv", "api.changzhang.tv",
		"changzhang.one", "www.changzhang.one":
		return sourceChangzhang
	case "heitao", "黑桃", "黑桃短剧", "heitaodj.com", "www.heitaodj.com", "zy.heitaodj.com", "ys.heitaodj.com",
		"heitaodj1.com", "heitaodj2.com", "heitaodj3.com", "heitaodj4.com", "heitaodj5.com",
		"heitaodj6.com", "heitaodj7.com", "heitaodj8.com", "heitaodj9.com", "heitaodj10.com",
		"djqiepian.app", "zy.djqiepian.app", "play.djqiepian.app", "vod.djqiepian.app":
		return sourceHeitao
	case "modu", "魔都", "魔都动漫", "caiji.moduapi.cc", "moduapi.cc", "mdzyapi.com", "www.mdzyapi.com":
		return sourceModu
	case "modu-r18", "魔都里番":
		return sourceModuR18
	case "taohua", "桃花", "桃花资源", "thzy.me", "thzy1.me", "thm3u8.co", "thm3u8.org", "thm3u8.com", "thm3u8.vip", "thts4.top":
		return sourceTaohua
	case "91md", "91麻豆", "91md.me", "www.91md.me", "9191md.me", "www.9191md.me",
		"91cg.pw", "www.91cg.pw", "36717.info", "www.36717.info", "bt4.cc", "www.bt4.cc":
		return source91MD
	case "shayu", "鲨鱼", "鲨鱼资源", "shayuapi.com", "www.shayuapi.com",
		"shayuzy.com", "www.shayuzy.com", "shayuzy1.com", "www.shayuzy1.com",
		"shayuzy2.com", "www.shayuzy2.com":
		return sourceShayu
	case "giri", "girigiri", "girigirilove", "giri动漫", "ani.girigirilove.com", "m3u8.girigirilove.com":
		return sourceGiri
	// 0.8.11：苹果CMS 采集站。名字 / 域名都收进来，局域网同步与旧存档里的
	// `huaguo:123` 才能正确回落到对应站源。
	case "huaguo", "花果", "花生", "www.zywest263.com", "zywest263.com":
		return sourceHuaguo
	case "wangguo", "网果", "短剧网", "www.duanju2.com", "duanju2.com":
		return sourceWangguo
	case "faguo", "发果", "168影院", "www.xzyx168.com", "xzyx168.com":
		return sourceFaguo
	case "wuguo", "伍果", "五五", "www.duanju55.com", "duanju55.com":
		return sourceWuguo
	// 0.8.25：两个动漫番剧站。名字 / 域名都收进来，局域网同步与旧存档里的
	// `mxdm:20162` / `jcydm:7040` 才能正确回落到对应站源。
	case "mxdm", "mx", "mxdm.com", "mx动漫", "www.dcc3.com", "dcc3.com":
		return sourceMxdm
	case "jcydm", "jm", "囧次元", "囧漫", "囧次元动漫", "www.jcydm1.com", "jcydm1.com":
		return sourceJcydm
	case "cloudfront":
		return sourceCloudFront
	default:
		if huangdouMirrorHost(trimmed) {
			return sourceHuangdou
		}
		return strings.TrimSpace(source)
	}
}

func mergeDramaMetadata(base, extra Drama) Drama {
	if base.VIP == nil && extra.VIP != nil {
		value := *extra.VIP
		base.VIP = &value
	}
	if extra.SortMetadata != nil && (base.SortMetadata == nil || extra.SortMetadata.CheckedAt.After(base.SortMetadata.CheckedAt)) {
		base.SortMetadata = extra.SortMetadata
	}
	if strings.TrimSpace(base.ID) == "" {
		base.ID = extra.ID
	}
	if strings.TrimSpace(base.Source) == "" {
		base.Source = extra.Source
	}
	if strings.TrimSpace(base.SourceID) == "" {
		base.SourceID = extra.SourceID
	}
	if strings.TrimSpace(base.Title) == "" {
		base.Title = extra.Title
	}
	if strings.TrimSpace(base.Name) == "" {
		base.Name = extra.Name
	}
	if strings.TrimSpace(base.Desc) == "" {
		base.Desc = extra.Desc
	}
	if strings.TrimSpace(base.Intro) == "" {
		base.Intro = extra.Intro
	}
	if coverPathFromAny(base.Cover) == "" {
		base.Cover = extra.Cover
	}
	if coverPathFromAny(base.CoverURL) == "" {
		base.CoverURL = extra.CoverURL
	}
	if valueEmpty(base.TotalEpisode) {
		base.TotalEpisode = extra.TotalEpisode
	}
	if valueEmpty(base.EpisodeCount) {
		base.EpisodeCount = extra.EpisodeCount
	}
	if strings.TrimSpace(base.ChannelName) == "" {
		base.ChannelName = extra.ChannelName
	}
	if strings.TrimSpace(base.CategoryName) == "" || (base.CategoryName == "首页" && extra.CategoryName != "") {
		base.CategoryName = extra.CategoryName
	}
	if strings.TrimSpace(base.Remark) == "" || base.Remark == "在线观看" {
		base.Remark = extra.Remark
	}
	if strings.TrimSpace(base.Score) == "" {
		base.Score = extra.Score
	}
	if strings.TrimSpace(base.Views) == "" {
		base.Views = extra.Views
	}
	if strings.TrimSpace(base.Heat) == "" {
		base.Heat = extra.Heat
	}
	if strings.TrimSpace(base.OnlineDate) == "" {
		base.OnlineDate = extra.OnlineDate
	}
	if len(base.Tags) == 0 {
		base.Tags = extra.Tags
	}
	if base.ReleaseStatus == "" || base.ReleaseStatus == "unknown" {
		base.ReleaseStatus = extra.ReleaseStatus
	}
	if dramaProvider(base) == sourceHuangguoAI && base.ID == extra.ID {
		_, sourceID, _ := splitProviderDramaID(base.ID)
		if title := firstHuangguoTitle(sourceID, base.Title, base.Name, extra.Title, extra.Name); title != "" {
			base.Title, base.Name = title, title
		}
	}
	return base
}

func valueEmpty(v any) bool {
	if v == nil {
		return true
	}
	s := strings.TrimSpace(fmt.Sprint(v))
	return s == "" || s == "0" || s == "<nil>"
}

func (d *Downloader) GetHuangguoChapters(ctx context.Context, source, sourceID string) (string, []Chapter, error) {
	switch canonicalProviderSource(source) {
	case sourceHuangguoAI:
		return d.fetchHuangguoAIChapters(ctx, sourceID)
	case sourceXigua:
		drama, chapters, err := d.fetchXiguaDetail(ctx, sourceID)
		return drama.DisplayTitle(), chapters, err
	case sourceHuangguoVideo:
		return d.fetchHuangguoVideoChapters(ctx, sourceID)
	case sourceHuangdou:
		return d.fetchHuangdouChapters(ctx, sourceID)
	case sourceHongguo:
		return d.fetchHongguoChapters(ctx, sourceID)
	case sourceHuangju:
		drama, chapters, err := d.fetchHuangjuDetail(ctx, sourceID)
		return drama.DisplayTitle(), chapters, err
	case sourceCloudFront:
		return d.fetchLegacyChapters(ctx, sourceID)
	case sourceEZDMW:
		return d.fetchEZDMWChapters(ctx, sourceID)
	case sourceHuaguo, sourceWangguo, sourceFaguo, sourceWuguo, sourceMxdm, sourceJcydm:
		return d.fetchMaccmsChapters(ctx, canonicalProviderSource(source), sourceID)
	default:
		return "", nil, fmt.Errorf("unsupported provider source: %s", source)
	}
}

func (d *Downloader) fetchHuangguoAIChapters(ctx context.Context, sourceID string) (string, []Chapter, error) {
	drama, chapters, err := d.fetchHuangguoAIDetail(ctx, sourceID)
	return drama.DisplayTitle(), chapters, err
}

func (d *Downloader) fetchHuangguoAIDetail(ctx context.Context, sourceID string) (Drama, []Chapter, error) {
	sourceID = strings.Trim(strings.TrimSpace(sourceID), "/")
	sourceID = strings.TrimPrefix(sourceID, "detail/")
	if sourceID == "" {
		return Drama{}, nil, fmt.Errorf("empty huangguoai sourceID")
	}
	detailURL := strings.TrimRight(huangguoAIBaseURL, "/") + "/video/" + url.PathEscape(sourceID) + "/"
	// 详情页要经镜像域名访问，候选很多；用竞速方式避免串行等待。
	body, err := d.fetchProviderTextRacing(ctx, detailURL, huangguoAIBaseURL+"/")
	if err != nil {
		return Drama{}, nil, err
	}
	drama := huangguoDetailMetadata(body, detailURL, sourceHuangguoAI, sourceID)
	title := drama.DisplayTitle()
	// 0.8.11 修复（用户反馈"外面显示 42 集，进内容页只有 2 集"）：
	//
	// 原来优先用 `videoInitialData.epPlaySrcs`，**有数据就不再扫 HTML**。
	// 但站点改版后这个字段只下发部分集的直链（按需签发，实测有的剧只剩 2 条），
	// 于是分集列表被截断成 2 集，而列表卡片的总集数来自 `data-ep-base`，
	// 两边对不上。
	//
	// 现在反过来：**页面里的选集链接是权威的全量列表**（服务端渲染，
	// 形如 `/video/<id>/ep-<n>/`），先扫它；`epPlaySrcs` 只作为
	// "已经知道播放地址"的补充，按集号灌进对应分集。
	htmlEpisodes := parseHuangguoAIEpisodes(body, detailURL, sourceID)
	initialEpisodes := parseAIVideoInitialEpisodes(body, detailURL)
	episodes := mergeHuangguoAIEpisodes(htmlEpisodes, initialEpisodes)
	// 最后一层兜底：页面选集区抓漏时，按「更新至 N 集」补齐，保证内页集数
	// 和列表卡片一致（见 padHuangguoAIEpisodes 的注释）。
	episodes = padHuangguoAIEpisodes(episodes, detailURL, sourceID, nativeEpisodeCount(drama.TotalEpisode))
	if len(episodes) == 0 {
		if media := parseAIVideoURL(body, detailURL); media != "" {
			episodes = []providerEpisode{{Key: "1", Title: title, URL: detailURL, Index: 1, HLS: media}}
		}
	}
	if len(episodes) == 0 {
		return drama, nil, nil
	}
	var chapters []Chapter
	for _, ep := range episodes {
		mediaURL := ep.HLS
		idx := ep.Index
		if idx <= 0 {
			idx = len(chapters) + 1
		}
		chapterTitle := strings.TrimSpace(ep.Title)
		if chapterTitle == "" {
			chapterTitle = fmt.Sprintf("第%d集", idx)
		}
		key := ep.Key
		if key == "" {
			key = strconv.Itoa(idx)
		}
		chapters = append(chapters, Chapter{ID: providerChapterID(sourceHuangguoAI, sourceID, key), Source: sourceHuangguoAI, Title: chapterTitle, VideoURL: mediaURL, PageURL: ep.URL, CurrentEpisode: rawEpisode(idx)})
	}
	sortProviderChapters(chapters)
	return drama, uniqueChapters(chapters), nil
}

// huangguoVideoLineError 把黄果剧场「两条官方线路整体不可达」翻译成用户能照做的提示。
//
// 官方发布页 https://huangguo-publish.com/ 只登记两条线：huangguo.video（主站，
// 海外/需代理）与 huangguoai.world（国内推荐）。2026-12 实测国内多数出口对前者
// 是 12 秒超时、对后者是 TLS Client Hello 阶段就被 RST；同一时间海外 runner 上
// 同一部剧 detail → resolve → master → key → ts 全部 200，说明站源数据和取流
// 实现都没坏，坏的是「这台设备到这两条线的网络」。
//
// 这种情况下把裸的 `dial tcp ...: connection reset by peer` 抛给用户，只会让人
// 以为是剧或 App 坏了，所以统一补一句可执行的出口：配代理。
type huangguoVideoLineError struct{ cause error }

func (failure *huangguoVideoLineError) Error() string {
	return failure.cause.Error() + "（黄果剧场线路在当前网络不可达，可在「资源设置 → 网络代理」配置代理后重试）"
}

func (failure *huangguoVideoLineError) Unwrap() error { return failure.cause }

// wrapHuangguoVideoLineError 只处理黄果剧场，且只处理「网络层根本连不上」这一类
// 错误。站点正常回 404 / 会员限制之类不能套这句话，否则会误导用户去折腾代理。
func wrapHuangguoVideoLineError(source string, err error) error {
	if err == nil || canonicalProviderSource(source) != sourceHuangguoVideo {
		return err
	}
	var wrapped *huangguoVideoLineError
	if errors.As(err, &wrapped) {
		return err
	}
	if !isProviderUnreachableError(err) {
		return err
	}
	return &huangguoVideoLineError{cause: err}
}

func isProviderUnreachableError(err error) bool {
	if err == nil {
		return false
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return true
	}
	text := strings.ToLower(err.Error())
	for _, marker := range []string{
		"connection reset",
		"connection refused",
		"i/o timeout",
		"no such host",
		"tls handshake",
		"network is unreachable",
		"unexpected eof",
	} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func (d *Downloader) fetchHuangguoVideoChapters(ctx context.Context, sourceID string) (string, []Chapter, error) {
	drama, chapters, err := d.fetchHuangguoVideoDetail(ctx, sourceID)
	return drama.DisplayTitle(), chapters, err
}

func (d *Downloader) fetchHuangguoVideoDetail(ctx context.Context, sourceID string) (Drama, []Chapter, error) {
	sourceID = strings.Trim(strings.TrimSpace(sourceID), "/")
	if sourceID == "" {
		return Drama{}, nil, fmt.Errorf("empty huangguo-video sourceID")
	}
	detailPath := sourceID
	if !strings.HasPrefix(detailPath, "series/") && !strings.HasPrefix(detailPath, "video/") {
		detailPath = "series/" + detailPath
	}
	// 与 AI 详情一致：走 providerBaseURL，让远程镜像配置对黄果旧站同样生效。
	baseURL := d.providerBaseURL(sourceHuangguoVideo)
	detailURL := strings.TrimRight(baseURL, "/") + "/" + detailPath
	// 多镜像候选时并行竞速，避免串行等待。
	body, err := d.fetchProviderTextRacing(ctx, detailURL, baseURL+"/")
	if err != nil {
		return Drama{}, nil, wrapHuangguoVideoLineError(sourceHuangguoVideo, err)
	}
	drama := huangguoDetailMetadata(body, detailURL, sourceHuangguoVideo, sourceID)
	title := drama.DisplayTitle()
	var episodes []providerEpisode
	if strings.HasPrefix(detailPath, "video/") {
		if hls := parseDataHLS(body, detailURL); hls != "" {
			episodes = []providerEpisode{{Key: "1", Title: title, URL: detailURL, Index: 1, HLS: hls}}
		}
	} else {
		episodes = parseHuangguoVideoEpisodes(body, detailURL)
	}
	if len(episodes) == 0 {
		if hls := parseDataHLS(body, detailURL); hls != "" {
			episodes = []providerEpisode{{Key: "1", Title: title, URL: detailURL, Index: 1, HLS: hls}}
		}
	}
	var chapters []Chapter
	for _, ep := range episodes {
		hlsURL := ep.HLS
		idx := ep.Index
		if idx <= 0 {
			idx = len(chapters) + 1
		}
		chapterTitle := strings.TrimSpace(ep.Title)
		if chapterTitle == "" {
			chapterTitle = fmt.Sprintf("第%d集", idx)
		}
		key := ep.Key
		if key == "" {
			key = strconv.Itoa(idx)
		}
		chapters = append(chapters, Chapter{ID: providerChapterID(sourceHuangguoVideo, sourceID, key), Source: sourceHuangguoVideo, Title: chapterTitle, VideoURL: hlsURL, PageURL: ep.URL, CurrentEpisode: rawEpisode(idx)})
	}
	sortProviderChapters(chapters)
	return drama, uniqueChapters(chapters), nil
}

func (d *Downloader) fetchProviderText(ctx context.Context, rawURL, referer string) (string, error) {
	retries := d.cfg.Retries
	if retries <= 0 {
		retries = 3
	}
	if referer == "" {
		referer = rawURL
	}
	candidates := d.providerURLCandidatesDynamic(ctx, rawURL)
	if len(candidates) > 1 {
		// 多镜像域名（目前只有黄果AI）时通时不通：串行逐个等 5 秒既慢，
		// 又容易在"这一次刚好都不通"时整源判失败。改为并行竞速，任一可用即成功。
		return d.fetchProviderTextRacing(ctx, rawURL, referer)
	}
	var lastErr error
	tried := 0
	for _, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		attempts := retries
		if len(candidates) > 1 {
			attempts = 1
		}
		for attempt := 1; attempt <= attempts; attempt++ {
			tried++
			if attempt > 1 {
				select {
				case <-time.After(providerRetryDelay(attempt - 1)):
				case <-ctx.Done():
					return "", ctx.Err()
				}
			}
			timeout := providerTimeout
			if len(candidates) > 1 {
				timeout = 5 * time.Second
			} else if parsed, parseErr := url.Parse(candidate); parseErr == nil && huangguoVideoMirrorHost(parsed.Hostname()) {
				// 黄果剧场（Cloudflare）详情页直连常需 15~25 秒，默认 12 秒会误判超时。
				timeout = 30 * time.Second
			} else if providerSourceForURL(rawURL) == sourceDuanju51 {
				// 51 短剧改版后的 SSR 页面偶发 12~20 秒才回包（搜索页尤其明显），
				// 默认 12 秒会把可用站源误判成超时；实测留到 25 秒能稳定拿到 200。
				timeout = 25 * time.Second
			}
			req, err := http.NewRequestWithContext(withoutProxyFallback(ctx), http.MethodGet, candidate, nil)
			if err != nil {
				return "", err
			}
			req.Header.Set("User-Agent", userAgent)
			if providerSourceForURL(rawURL) != "" {
				req.Header.Set("Referer", providerRefererForURL(candidate, referer))
			} else {
				req.Header.Set("Referer", referer)
			}
			req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
			resp, err := d.doCatalogRequestWithTimeout(req, timeout)
			if err != nil {
				lastErr = err
				var backoff *requestBackoff
				if errors.As(err, &backoff) {
					break
				}
				continue
			}
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, providerMaxBodyBytes+1))
			closeErr := resp.Body.Close()
			if readErr != nil {
				lastErr = readErr
				continue
			}
			if closeErr != nil {
				lastErr = closeErr
				continue
			}
			if len(body) > providerMaxBodyBytes {
				lastErr = fmt.Errorf("response exceeds %d bytes", providerMaxBodyBytes)
				continue
			}
			if resp.StatusCode < 200 || resp.StatusCode >= 300 || catalogResponseBlockReason(resp, body) != "" {
				lastErr = d.catalogResponseError(req, resp, body)
				if catalogResponseBlockReason(resp, body) != "" || resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != 408 {
					break
				}
				continue
			}
			if source := providerSourceForURL(rawURL); source != "" {
				effectiveURL := req.URL
				if resp.Request != nil {
					effectiveURL = resp.Request.URL
				}
				if !isProxyPoolHost(effectiveURL.Host) {
					d.providerMu.Lock()
					d.providerHosts[source] = effectiveURL.Scheme + "://" + effectiveURL.Host
					d.providerMu.Unlock()
				}
			}
			rememberPlaybackResponseURL(ctx, rawURL, resp)
			return string(body), nil
		}
	}
	// 直连轮询全失败：黑洞源且开关开启时逐个套代理池重试原地址。
	if body, err := d.fetchProviderTextViaProxy(ctx, rawURL, referer); err == nil {
		return body, nil
	}
	if len(candidates) > 1 && lastErr != nil {
		return "", fmt.Errorf("黄果来源请求失败：已尝试 %d 个域名，最后错误：%w", tried, lastErr)
	}
	return "", lastErr
}

// fetchProviderTextViaProxy 代理阶段：逐个模板套原地址抓取。
func (d *Downloader) fetchProviderTextViaProxy(ctx context.Context, rawURL, referer string) (string, error) {
	source := providerSourceForURL(rawURL)
	if !proxyFallbackAllowed(source) || ctx.Err() != nil {
		return "", errProxyFallbackUnavailable
	}
	var lastErr error
	for _, template := range d.orderedProxyPool(ctx) {
		body, err := d.fetchProviderTextTimeout(
			withoutProxyFallback(ctx), rawURL,
			expandProxyTemplate(template, rawURL), referer, providerTimeout)
		if err == nil && body != "" {
			d.rememberPreferredProxyTemplate(template)
			return body, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	if lastErr == nil {
		lastErr = errProxyFallbackUnavailable
	}
	return "", lastErr
}

// fetchProviderTextRacing 并行探测多个候选域名，返回最先成功的响应。
//
// 背景：黄果详情/播放要经镜像域名访问，候选可能多达十来个。
// 原先是**串行**尝试、每个候选 5 秒超时，一旦前面的域名不通，
// 总耗时就是「候选数 × 5 秒」，这正表现为用户说的
// “点进去一直转圈要转很久”。这里改成并行竞速：
// 所有候选同时发起，谁先返回有效内容就用谁，最坏耗时约等于单次超时。
var errProviderAllNotFound = errors.New("全部线路均返回 HTTP 404")

func providerRacePolicy(source string) (timeout time.Duration, waves int) {
	if canonicalProviderSource(source) == sourceDuanju51 {
		return 15 * time.Second, 2
	}
	if canonicalProviderSource(source) == sourceYeguo {
		// 野果详情 payload 约 32KB，服务器约 2 秒；用户大陆网络慢时
		// 5 秒单波会把可用镜像误判超时，详情打不开。放宽到 12 秒 2 波，
		// 与 fetchYeguoPayload 单次竞速配合仍在 60 秒 dispatch 预算内。
		return 12 * time.Second, 2
	}
	return 5 * time.Second, 3
}

func (d *Downloader) fetchProviderTextRacing(ctx context.Context, rawURL, referer string) (string, error) {
	candidates := d.providerURLCandidatesDynamic(ctx, rawURL)
	if len(candidates) <= 1 {
		return d.fetchProviderText(ctx, rawURL, referer)
	}
	// 镜像站本身时通时不通，单波竞速仍可能恰好全失败，因此失败后并行重试。
	// 51 的 SSR 页面偶发 12~20 秒才回包，单波超时给 15 秒、跑 2 波；
	// 其余站源保持 5 秒 3 波。全线路一致 404 是内容已下架，不再重试。
	_, waves := providerRacePolicy(providerSourceForURL(rawURL))
	var lastErr error
	for wave := 0; wave < waves; wave++ {
		if wave > 0 {
			select {
			case <-time.After(300 * time.Millisecond):
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		body, err := d.raceProviderCandidates(ctx, rawURL, referer, candidates)
		if err == nil {
			return body, nil
		}
		if errors.Is(err, errProviderAllNotFound) {
			return "", err
		}
		lastErr = err
	}
	if body, err := d.fetchProviderTextViaProxy(ctx, rawURL, referer); err == nil {
		return body, nil
	}
	return "", lastErr
}

func (d *Downloader) raceProviderCandidates(ctx context.Context, rawURL, referer string, candidates []string) (string, error) {
	const copies = 2
	// 0.8.45：先让「首选域名」单独跑，晚 400ms 才放其余候选。
	//
	// `candidates` 的顺序不是随机的：providerBaseCandidates 把**本机上次
	// 成功过的域名**排在最前面（providerHosts），后面才是远程配置与内置列表。
	// 以前这里所有候选同时开打，等于每次请求都白白多打好几发；网络好的时候
	// 首选域名本来就能直接命中。现在改成"对冲"：首选先跑，400ms 还没回来
	// 再放其余域名 —— 首选可用时省流量省电，首选被墙时退化和原来一样快。
	const hedgeDelay = 400 * time.Millisecond
	type raceResult struct {
		body string
		err  error
	}
	// 0.8.47：配置了代理时，每个候选域名同时铺「走代理」和「强制直连」两路。
	//
	// 以前这里无条件 forceDirect：镜像域名在海外代理出口下大多不通，直连更快。
	// 但国内网络 + 系统代理（Clash 等）下恰好相反 —— 直连被墙、走代理才通，
	// 结果首页靠剧库缓存还能看，点开详情/播放一解析就全失败。现在两路对冲：
	// 代理可用时代理路径先发，直连路径晚 400ms 补位；没配代理时两发都是直连，
	// 与旧行为一致。
	proxyActive := d.proxyRouter != nil && d.proxyRouter.proxyConfigured()
	// 2026-12-17：黄果AI 换成新一代线路（gcnvuvpqf.cc / ebjztzjm.cc / CloudFront）
	// 后是「国内直连可用、走代理反而超时」，与黄果剧场的旧线路正好相反。
	// 配了代理时也先发直连、代理那路 400ms 后补位，省掉每次详情/取流 400ms 的
	// 空等；海外出口直连不通时仍由补位的代理路径兜住。
	directFirst := providerSourceForURL(rawURL) == sourceHuangguoAI
	total := len(candidates) * copies
	raceCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan raceResult, total)
	launch := func(target string, direct bool) {
		go func() {
			targetCtx := withoutProxyFallback(context.WithValue(raceCtx, skipCatalogGateKey{}, true))
			if direct {
				targetCtx = context.WithValue(targetCtx, forceDirectKey{}, true)
			}
			timeout, _ := providerRacePolicy(providerSourceForURL(rawURL))
			body, err := d.fetchProviderTextTimeout(targetCtx, rawURL, target, referer, timeout)
			results <- raceResult{body: body, err: err}
		}()
	}
	for index, candidate := range candidates {
		for copyIndex := 0; copyIndex < copies; copyIndex++ {
			// 有代理：一路走代理（遵循用户设置），一路强制直连兜底。
			// 无代理：两发都直连（和以前完全一样）。
			direct := copyIndex == 1 || !proxyActive
			if directFirst && proxyActive {
				direct = copyIndex == 0
			}
			if index == 0 && copyIndex == 0 {
				launch(candidate, direct)
				continue
			}
			// 同一域名的第二发也算"补刀"，一起延后。
			go func(target string, direct bool) {
				select {
				case <-raceCtx.Done():
					results <- raceResult{err: raceCtx.Err()}
					return
				case <-time.After(hedgeDelay):
				}
				launch(target, direct)
			}(candidate, direct)
		}
	}
	var lastErr error
	notFound := 0
	for index := 0; index < total; index++ {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case result := <-results:
			if result.err == nil && result.body != "" {
				// 率先成功：取消其余候选，避免无谓流量。
				cancel()
				return result.body, nil
			}
			if isProviderHTTPStatus(result.err, http.StatusNotFound) {
				notFound++
			}
			if result.err != nil && !errors.Is(result.err, context.Canceled) {
				lastErr = result.err
			}
		}
	}
	if notFound == total {
		return "", errProviderAllNotFound
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("黄果来源请求失败：%d 个候选域名均未返回内容", len(candidates))
	}
	return "", lastErr
}

// fetchProviderTextTimeout 对**单个已确定的 URL** 发起一次带超时的请求。
// 供竞速探测使用，避免重复计算候选列表。
func (d *Downloader) fetchProviderTextTimeout(ctx context.Context, rawURL, candidate, referer string, timeout time.Duration) (string, error) {
	if referer == "" {
		referer = rawURL
	}
	req, err := http.NewRequestWithContext(withoutProxyFallback(ctx), http.MethodGet, candidate, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	if providerSourceForURL(rawURL) != "" {
		req.Header.Set("Referer", providerRefererForURL(candidate, referer))
	} else {
		req.Header.Set("Referer", referer)
	}
	resp, err := d.doCatalogRequestWithTimeout(req, timeout)
	if err != nil {
		return "", err
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, providerMaxBodyBytes+1))
	closeErr := resp.Body.Close()
	if readErr != nil {
		return "", readErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	if len(body) > providerMaxBodyBytes {
		return "", fmt.Errorf("response exceeds %d bytes", providerMaxBodyBytes)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || catalogResponseBlockReason(resp, body) != "" {
		return "", d.catalogResponseError(req, resp, body)
	}
	if source := providerSourceForURL(rawURL); source != "" {
		effectiveURL := req.URL
		if resp.Request != nil {
			effectiveURL = resp.Request.URL
		}
		d.providerMu.Lock()
		d.providerHosts[source] = effectiveURL.Scheme + "://" + effectiveURL.Host
		d.providerMu.Unlock()
	}
	rememberPlaybackResponseURL(ctx, rawURL, resp)
	return string(body), nil
}

func providerURLCandidates(rawURL string) []string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" || providerSourceForURL(rawURL) != sourceHuangguoAI {
		return []string{rawURL}
	}
	out := make([]string, 0, len(huangguoAIBaseMirrors))
	seen := map[string]bool{}
	add := func(candidate string) {
		if candidate == "" || seen[candidate] {
			return
		}
		seen[candidate] = true
		out = append(out, candidate)
	}
	for _, mirror := range huangguoAIBaseMirrors {
		add(rehostProviderURL(u, mirror))
	}
	// 以前这里还会拼 `<sha256 前 6 位>.ediayikma.cc` 之类的"生成镜像"兜底。
	// 2026-12 实测 ediayikma.cc 整段已下线（8 个已知子域全部连不通），而且新一
	// 代线路（gcnvuvpqf.cc / ebjztzjm.cc）是固定前缀的泛解析，哈希拼出来的子域名
	// 一样不存在 —— 留着只会每次请求多白等两路，直接去掉。
	if len(out) == 0 {
		return []string{rawURL}
	}
	return out
}

func rehostProviderURL(u *url.URL, mirror string) string {
	mu, err := url.Parse(mirror)
	if err != nil || mu.Host == "" {
		return ""
	}
	copyURL := *u
	copyURL.Scheme = mu.Scheme
	copyURL.Host = mu.Host
	return copyURL.String()
}

func providerRefererForURL(candidate, fallback string) string {
	target, err := url.Parse(candidate)
	previous, previousErr := url.Parse(fallback)
	if err != nil || target.Host == "" || previousErr != nil || previous.Host == "" {
		return fallback
	}
	if source := providerSourceForURL(fallback); source != "" && (source == providerSourceForURL(candidate) || providerSourceForURL(candidate) == "") {
		previous.Scheme, previous.Host = target.Scheme, target.Host
	}
	previous.Fragment = ""
	return previous.String()
}

func parseHuangguoAIDramaCards(rawHTML, pageURL, category string) []Drama {
	positions := map[string]int{}
	var out []Drama
	add := func(dr Drama) {
		if dr.ID == "" || dr.SourceID == "" {
			return
		}
		if position, found := positions[dr.SourceID]; found {
			out[position] = mergeDramaMetadata(out[position], dr)
			return
		}
		positions[dr.SourceID] = len(out)
		out = append(out, dr)
	}
	markup := huangguoNonContent.ReplaceAllString(rawHTML, "")
	for _, block := range splitHuangguoAICardBlocks(markup) {
		sourceID := cleanID(firstNonEmpty(extractAttr(block, "data-track-id"), detailIDFromString(extractAttr(block, "href"))))
		if sourceID == "" {
			if m := reDetailHref.FindStringSubmatch(block); len(m) > 2 {
				sourceID = cleanID(m[2])
			}
		}
		if sourceID == "" {
			continue
		}
		title := huangguoCardTitle(block, sourceID)
		cover := resolveProviderURL(pageURL, firstNonEmpty(extractAttr(block, "data-src"), extractAttr(block, "data-original"), extractAttr(block, "src")))
		desc := firstNonEmpty(extractByClassText(block, "hg-drama-card__desc"), extractDescription(block))
		score := firstNonEmpty(extractByClassText(block, "hg-drama-card__score"), firstMatchText(reScoreText, block))
		episodeBlock := huangguoClassBlock(block, "hg-drama-card__episode")
		episode := firstNonEmpty(extractAttr(episodeBlock, "data-ep-base"), cleanText(episodeBlock))
		badge := extractByClassText(block, "hg-drama-card__badge")
		remark := strings.TrimSpace(strings.Join(nonEmptyStrings(badge, episode), " "))
		if remark == "" {
			remark = "在线观看"
		}
		views := normalizeViews(firstNonEmpty(firstMatchText(reViewsText, block), extractByClassText(block, "hg-drama-card__views"), extractByClassText(block, "hg-drama-card__play")))
		online := normalizeDate(firstMatchText(reDateText, block))
		tags := extractTags(block)
		typeName := firstNonEmpty(extractAttr(block, "data-track-type-name"), category)
		if title == "" {
			title = sourceID
		}
		dr := Drama{ID: providerDramaID(sourceHuangguoAI, sourceID), Source: sourceHuangguoAI, SourceID: sourceID, Title: title, Name: title, Desc: desc, Intro: desc, Cover: cover, CoverURL: cover, CategoryName: typeName, ChannelName: "huangguoai.com", Remark: remark, Score: score, Views: views, OnlineDate: online, Tags: tags}
		if n := episodeIndex(episode, 0); n > 0 {
			dr.TotalEpisode = n
			dr.EpisodeCount = n
		}
		add(dr)
	}
	for _, m := range reDetailHref.FindAllStringSubmatchIndex(markup, -1) {
		if len(m) < 6 || m[4] < 0 || m[5] < 0 {
			continue
		}
		sourceID := cleanID(markup[m[4]:m[5]])
		block := markup[m[0]:m[1]]
		title := firstHuangguoTitle(sourceID, huangguoCardTitle(block, sourceID), cleanText(block))
		if title == "" {
			continue
		}
		cover := resolveProviderURL(pageURL, extractAttr(block, "data-src", "data-original", "src"))
		add(Drama{ID: providerDramaID(sourceHuangguoAI, sourceID), Source: sourceHuangguoAI, SourceID: sourceID, Title: title, Name: title, Cover: cover, CoverURL: cover, CategoryName: category, ChannelName: "huangguoai.com"})
	}
	for _, dr := range parseHuangguoAIJSONLDDramas(rawHTML, category) {
		add(dr)
	}
	return out
}

func splitHuangguoAICardBlocks(raw string) []string {
	starts := reDramaCardStart.FindAllStringIndex(raw, -1)
	blocks := make([]string, 0, len(starts))
	for i, m := range starts {
		end := len(raw)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		blocks = append(blocks, huangguoElementBlock(raw[:end], m[0], m[1], "div"))
	}
	return blocks
}

func parseHuangguoAIJSONLDDramas(raw, category string) []Drama {
	var out []Drama
	seen := map[string]bool{}
	for _, block := range regexp.MustCompile(`(?is)<script[^>]*type=["']application/ld\+json["'][^>]*>(.*?)</script>`).FindAllStringSubmatch(raw, -1) {
		if len(block) < 2 {
			continue
		}
		var value any
		if json.Unmarshal([]byte(html.UnescapeString(block[1])), &value) != nil {
			continue
		}
		var walk func(any)
		walk = func(v any) {
			switch x := v.(type) {
			case []any:
				for _, item := range x {
					walk(item)
				}
			case map[string]any:
				name, _ := x["name"].(string)
				itemURL, _ := x["url"].(string)
				id := detailIDFromString(itemURL)
				if id != "" && !huangguoTitleNeedsRepair(name, id) && !seen[id] {
					seen[id] = true
					title := cleanText(name)
					out = append(out, Drama{ID: providerDramaID(sourceHuangguoAI, id), Source: sourceHuangguoAI, SourceID: id, Title: title, Name: title, CategoryName: category, ChannelName: "huangguoai.com"})
				}
				for _, child := range x {
					walk(child)
				}
			}
		}
		walk(value)
	}
	return out
}

func parseHuangguoAIJSONCards(raw []byte, pageURL, category string) []Drama {
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []Drama
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case []any:
			for _, item := range x {
				walk(item)
			}
		case map[string]any:
			if dr, ok := dramaFromAIMap(x, pageURL, category); ok {
				if !seen[dr.SourceID] {
					seen[dr.SourceID] = true
					out = append(out, dr)
				}
				return
			}
			for _, child := range x {
				walk(child)
			}
		}
	}
	walk(decoded)
	return out
}

func dramaFromAIMap(m map[string]any, pageURL, category string) (Drama, bool) {
	sourceID := firstNonEmpty(mapString(m, "id"), mapString(m, "videoId"), mapString(m, "video_id"), mapString(m, "vid"), mapString(m, "slug"))
	if sourceID == "" {
		for _, v := range m {
			if s, ok := v.(string); ok {
				if id := detailIDFromString(s); id != "" {
					sourceID = id
					break
				}
			}
		}
	}
	if detailID := detailIDFromString(sourceID); detailID != "" {
		sourceID = detailID
	}
	sourceID = cleanID(sourceID)
	if sourceID == "" {
		return Drama{}, false
	}
	title := firstNonEmpty(mapString(m, "title"), mapString(m, "name"), mapString(m, "videoTitle"), mapString(m, "video_title"), mapString(m, "videoName"), mapString(m, "video_name"))
	if huangguoTitleNeedsRepair(title, sourceID) {
		return Drama{}, false
	}
	cover := resolveProviderURL(pageURL, firstNonEmpty(mapString(m, "cover"), mapString(m, "coverUrl"), mapString(m, "cover_url"), mapString(m, "coverImage"), mapString(m, "cover_image"), mapString(m, "image"), mapString(m, "imageUrl"), mapString(m, "thumbnail"), mapString(m, "poster"), mapString(m, "posterUrl")))
	desc := firstNonEmpty(mapString(m, "desc"), mapString(m, "description"), mapString(m, "intro"), mapString(m, "summary"))
	eps := huangguoMapEpisodes(m)
	remark := firstNonEmpty(mapString(m, "vod_remarks"), mapString(m, "remark"), mapString(m, "remarks"))
	if remark == "" && eps != "" {
		if strings.EqualFold(mapString(m, "is_finished"), "true") || mapString(m, "is_finished") == "1" {
			remark = "全" + eps + "集"
		} else {
			remark = "更新至 " + eps + " 集"
		}
	}
	score := firstNonEmpty(mapString(m, "score"), mapString(m, "rating"))
	if score != "" && !strings.Contains(score, "分") {
		score += "分"
	}
	views := normalizeViews(firstNonEmpty(mapString(m, "views"), mapString(m, "view_count"), mapString(m, "viewCount"), mapString(m, "view_num"), mapString(m, "viewNum"), mapString(m, "views_text"), mapString(m, "view_count_text"), mapString(m, "play_count"), mapString(m, "playCount"), mapString(m, "play_num"), mapString(m, "playNum"), mapString(m, "play_count_text"), mapString(m, "hits"), mapString(m, "hit_count"), mapString(m, "plays"), mapString(m, "play")))
	online := providerReleaseDate(firstNonEmpty(mapString(m, "onlineDate"), mapString(m, "online_date"), mapString(m, "online_time"), mapString(m, "onlineTime"), mapString(m, "publish_date"), mapString(m, "publishDate"), mapString(m, "publish_time"), mapString(m, "publishTime"), mapString(m, "release_date"), mapString(m, "releaseDate")))
	tags := mapStringSlice(m, "tags", "tag", "categories", "category")
	return Drama{ID: providerDramaID(sourceHuangguoAI, sourceID), Source: sourceHuangguoAI, SourceID: sourceID, Title: title, Name: title, Desc: desc, Intro: desc, Cover: cover, CoverURL: cover, TotalEpisode: eps, EpisodeCount: eps, CategoryName: category, ChannelName: "huangguoai.com", Remark: remark, Score: score, Views: views, OnlineDate: online, Tags: tags}, true
}

func parseHuangguoVideoCards(rawHTML, pageURL string) []Drama {
	blocks := reVideoCard.FindAllString(rawHTML, -1)
	if len(blocks) == 0 {
		for _, block := range reAnyArticle.FindAllString(rawHTML, -1) {
			if strings.Contains(strings.ToLower(block), "video-card") {
				blocks = append(blocks, block)
			}
		}
	}
	seen := map[string]bool{}
	var out []Drama
	for _, block := range blocks {
		link := reHuangguoLink.FindStringSubmatch(block)
		if len(link) < 3 {
			continue
		}
		path, sourceID := huangguoVideoSourceID(link[1])
		if sourceID == "" || seen[sourceID] {
			continue
		}
		seen[sourceID] = true
		title := firstNonEmpty(extractClosestAttr(block, 0, len(block), "title", "alt", "aria-label"), cleanText(block))
		cover := resolveProviderURL(pageURL, extractClosestAttr(block, 0, len(block), "data-src", "data-original", "src"))
		category := "video"
		if strings.HasPrefix(path, "series/") {
			category = "series"
		}
		desc := firstNonEmpty(extractClosestAttr(block, 0, len(block), "data-description", "description"), extractDescription(block))
		// 卡片右上角那枚徽标就是集数：`更新至第5集` / `全24集`。
		// 0.8.43 之前这里只把徽标原文塞进 Remark，`TotalEpisode` 一直是空，
		// 于是黄果剧场整站 2481 条在快照里 `episodes=0`，列表一个集数都不显示。
		remark := firstNonEmpty(extractByClassText(block, "bg-black/55"), extractByClassText(block, "text-gold-dim"))
		episodes := huangguoCardEpisodes(remark)
		release := knownReleaseStatus(remark)
		out = append(out, Drama{ID: providerDramaID(sourceHuangguoVideo, sourceID), Source: sourceHuangguoVideo, SourceID: sourceID, Title: title, Name: title, Desc: desc, Intro: desc, Cover: cover, CoverURL: cover, TotalEpisode: episodes, EpisodeCount: episodes, CategoryName: category, ChannelName: "黄果剧场", Remark: remark, ReleaseStatus: release})
	}
	return out
}

// huangguoAIEpisodeHref 判断链接是不是当前这部剧的分集链接。
//
// 0.8.47：站点在选集区上方加了语言切换（`/video/<id>/` = 简体中文、
// `/en/video/<id>/` = English），它们也匹配「/video/ 链接」的正则，
// 会被当成分集抓进来（标题变成"简体中文"/"English"，第 1 集被顶掉）。
// 这里只认 `/video/<sourceID>/` 与 `/video/<sourceID>/ep-<n>/`，
// 顺便把推荐位里其它剧的链接也挡掉。
func huangguoAIEpisodeHref(sourceID, href string) bool {
	if sourceID == "" {
		return false
	}
	raw := html.UnescapeString(href)
	path := raw
	if parsed, err := url.Parse(raw); err == nil {
		path = parsed.Path
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 2 || parts[0] != "video" || parts[1] != sourceID {
		return false
	}
	return len(parts) == 2 || strings.HasPrefix(parts[2], "ep-")
}

func huangguoAIDigitsOnly(text string) bool {
	if text == "" {
		return false
	}
	for _, r := range text {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func parseHuangguoAIEpisodes(rawHTML, pageURL, sourceID string) []providerEpisode {
	matches := reAIEpisodeLink.FindAllStringSubmatchIndex(rawHTML, -1)
	seen := map[string]bool{}
	var episodes []providerEpisode
	usedIndex := map[int]bool{}
	for _, m := range matches {
		if len(m) < 4 || m[2] < 0 || m[3] < 0 {
			continue
		}
		// 跳过热搜榜 / 猜你喜欢 / 卡片推荐等区块：那里的链接是**别的剧**，
		// 抓进来会造成"不同剧名内容一样"。
		if huangguoInNonEpisodeBlock(rawHTML, m[0]) {
			continue
		}
		linkHTML := rawHTML[m[0]:m[1]]
		// 语言切换也是 <a href="/video/<id>/">，不是分集。
		if strings.Contains(linkHTML, "hg-language-switch") {
			continue
		}
		href := rawHTML[m[2]:m[3]]
		if !huangguoAIEpisodeHref(sourceID, href) {
			continue
		}
		fullURL := resolveProviderURL(pageURL, href)
		title := firstNonEmpty(extractAttr(linkHTML, "title", "aria-label"), cleanText(linkHTML))
		key := aiEpisodeKey(href, sourceID)
		idx := 0
		// 新版选集按钮带 data-ep-id（`<a class="hg-web-play__ep" data-ep-id="2">`），
		// 直接以它为准；老模板没有这个属性，继续从链接 / 文案里推。
		if epID := strings.TrimSpace(extractAttr(linkHTML, "data-ep-id")); epID != "" {
			if n, err := strconv.Atoi(epID); err == nil && n > 0 {
				key = fmt.Sprintf("ep-%d", n)
				idx = n
			}
		}
		if key == "" {
			key = fmt.Sprintf("auto-%d", len(episodes)+1)
		}
		if seen[key] || seen[fullURL] {
			continue
		}
		seen[key] = true
		seen[fullURL] = true
		if idx <= 0 {
			idx = episodeIndex(key, 0)
		}
		if idx <= 0 {
			// 链接里没带集号（第 1 集就是 `/video/<id>/`），退回按钮文字。
			idx = episodeIndex(title, 0)
		}
		if idx <= 0 {
			idx = len(episodes) + 1
		}
		idx = nextUnusedEpisodeIndex(idx, usedIndex)
		usedIndex[idx] = true
		if title == "" || huangguoAIDigitsOnly(title) {
			title = fmt.Sprintf("第%d集", idx)
		}
		episodes = append(episodes, providerEpisode{Key: key, Title: title, URL: fullURL, Index: idx})
	}
	sortProviderEpisodes(episodes)
	return episodes
}

func parseHuangguoVideoEpisodes(rawHTML, pageURL string) []providerEpisode {
	blocks := reVideoCard.FindAllString(rawHTML, -1)
	if len(blocks) == 0 {
		blocks = reHuangguoLink.FindAllString(rawHTML, -1)
	}
	positions := map[string]int{}
	var episodes []providerEpisode
	numbered := false
	for _, block := range blocks {
		link := reHuangguoLink.FindStringSubmatch(block)
		if len(link) < 2 {
			continue
		}
		// 跳过热搜榜 / 猜你喜欢 / 卡片推荐等区块：那里是**别的剧**，
		// 抓进来会造成"不同剧名内容一样"。
		if huangguoInNonEpisodeBlock(rawHTML, strings.Index(rawHTML, block)) {
			continue
		}
		path, key := huangguoVideoSourceID(link[1])
		if key == "" || !strings.HasPrefix(path, "video/") {
			continue
		}
		fullURL := resolveProviderURL(pageURL, link[1])
		title := firstNonEmpty(extractAttr(block, "title"), extractAttr(block, "alt"), cleanText(block))
		index := episodeIndex(cleanText(block), episodeIndex(title, 0))
		numbered = numbered || index > 0
		episode := providerEpisode{Key: key, Title: title, URL: fullURL, Index: index, HLS: parseDataHLS(block, pageURL)}
		if position, found := positions[fullURL]; found {
			if episodes[position].Index <= 0 && index > 0 {
				episodes[position] = episode
			}
		} else {
			positions[fullURL] = len(episodes)
			episodes = append(episodes, episode)
		}
	}
	var result []providerEpisode
	used := map[int]bool{}
	for _, episode := range episodes {
		if numbered && episode.Index <= 0 {
			continue
		}
		episode.Index = nextUnusedEpisodeIndex(episode.Index, used)
		used[episode.Index] = true
		result = append(result, episode)
	}
	sortProviderEpisodes(result)
	return result
}

func parseAIVideoURL(rawHTML, pageURL string) string {
	if media := parseAIVideoInitialData(rawHTML, pageURL); media != "" {
		return media
	}
	if m := reDataPlaySrc.FindStringSubmatch(rawHTML); len(m) > 1 {
		if media := normalizeProviderMediaURL(pageURL, m[1]); media != "" {
			return media
		}
	}
	for _, m := range reMediaFieldValue.FindAllStringSubmatch(rawHTML, -1) {
		if len(m) > 1 {
			if media := normalizeProviderMediaURL(pageURL, m[1]); media != "" {
				return media
			}
		}
	}
	return ""
}

func parseAIVideoInitialData(rawHTML, pageURL string) string {
	re := regexp.MustCompile(`(?is)<script\b[^>]*id=["']videoInitialData["'][^>]*>(.*?)</script>`)
	m := re.FindStringSubmatch(rawHTML)
	if len(m) < 2 {
		return ""
	}
	var data map[string]any
	if err := json.Unmarshal([]byte(html.UnescapeString(m[1])), &data); err != nil {
		return ""
	}
	if media := normalizeProviderMediaURL(pageURL, mapString(data, "videoSrc", "videoUrl", "playUrl")); media != "" {
		return media
	}
	eps, _ := data["epPlaySrcs"].(map[string]any)
	if len(eps) == 0 {
		return ""
	}
	preferred := firstNonEmpty(mapString(data, "ep", "episode"))
	if m := regexp.MustCompile(`/ep-(\d+)(?:/|$)`).FindStringSubmatch(pageURL); len(m) > 1 {
		preferred = m[1]
	}
	if preferred != "" {
		if media := normalizeProviderMediaURL(pageURL, fmt.Sprint(eps[preferred])); media != "" {
			return media
		}
	}
	keys := make([]string, 0, len(eps))
	for key := range eps {
		keys = append(keys, key)
	}
	sort.SliceStable(keys, func(i, j int) bool { return episodeIndex(keys[i], i+1) < episodeIndex(keys[j], j+1) })
	for _, key := range keys {
		if media := normalizeProviderMediaURL(pageURL, fmt.Sprint(eps[key])); media != "" {
			return media
		}
	}
	return ""
}

func parseDataHLS(rawHTML, pageURL string) string {
	if m := reDataHLS.FindStringSubmatch(rawHTML); len(m) > 1 {
		return normalizeProviderMediaURL(pageURL, m[1])
	}
	return ""
}

// 推荐位 / 热搜榜等非分集区域的 class 标记。
//
// 这些区块的链接指向**别的剧**，如果被当成分集抓下来，就会出现
// "不同剧名内容一样"的问题（热搜榜是全站统一的）。
// 详情页里它们一定在这些容器内，而真正的分集不在。
var huangguoNonEpisodeMarkers = []string{
	"hg-search-suggest", // 热搜榜 + 猜你喜欢
	"hg-drama-card",     // 剧集卡片（推荐位）
	"vd-comment",        // 评论区
	"vd-address",        // 播放地址区块（含其它线路）
	"hg-web-recommend",  // 推荐位
}

// 检查位置是否落在推荐位区块内。
//
// 做法：从该位置向前找最近的区块起始标签，看是否命中非分集标记。
// 只做"排除"，不改变正常分集的抓取；判断不出来时一律保留（宁多勿少）。
func huangguoInNonEpisodeBlock(rawHTML string, position int) bool {
	if position <= 0 || position > len(rawHTML) {
		return false
	}
	start := strings.LastIndex(rawHTML[:position], "<div")
	if start < 0 {
		start = strings.LastIndex(rawHTML[:position], "<section")
	}
	if start < 0 || position-start > 4000 {
		return false
	}
	head := rawHTML[start:position]
	for _, marker := range huangguoNonEpisodeMarkers {
		if strings.Contains(head, marker) {
			return true
		}
	}
	return false
}

// 从 videoInitialData 解析**全部分集**。
//
// 这是站点的权威分集数据：epPlaySrcs 是 "集数 -> 播放地址" 的映射，
// 比在 HTML 里扫链接可靠得多（HTML 里混有热搜榜、猜你喜欢等推荐位）。
func parseAIVideoInitialEpisodes(rawHTML, pageURL string) []providerEpisode {
	re := regexp.MustCompile(`(?is)<script\b[^>]*id=["']videoInitialData["'][^>]*>(.*?)</script>`)
	m := re.FindStringSubmatch(rawHTML)
	if len(m) < 2 {
		return nil
	}
	var data map[string]any
	if err := json.Unmarshal([]byte(html.UnescapeString(m[1])), &data); err != nil {
		return nil
	}
	episodes := make([]providerEpisode, 0, 8)
	// epPlaySrcs: {"1": "https://...m3u8", "2": "..."}
	if rows, ok := data["epPlaySrcs"].(map[string]any); ok {
		keys := make([]string, 0, len(rows))
		for key := range rows {
			keys = append(keys, key)
		}
		sort.SliceStable(keys, func(i, j int) bool {
			return episodeIndex(keys[i], i+1) < episodeIndex(keys[j], j+1)
		})
		for _, key := range keys {
			media := normalizeProviderMediaURL(pageURL, fmt.Sprint(rows[key]))
			if media == "" {
				continue
			}
			index := episodeIndex(key, len(episodes)+1)
			if index <= 0 {
				index = len(episodes) + 1
			}
			episodes = append(episodes, providerEpisode{
				Key:   key,
				Title: fmt.Sprintf("第%d集", index),
				URL:   pageURL,
				Index: index,
				HLS:   media,
			})
		}
	}
	// 单集视频：videoSrc / videoUrl / playUrl。
	if len(episodes) == 0 {
		if media := normalizeProviderMediaURL(pageURL, mapString(data, "videoSrc", "videoUrl", "playUrl")); media != "" {
			index := 1
			if value := episodeIndex(mapString(data, "ep", "episode"), 1); value > 0 {
				index = value
			}
			episodes = append(episodes, providerEpisode{
				Key:   strconv.Itoa(index),
				Title: fmt.Sprintf("第%d集", index),
				URL:   pageURL,
				Index: index,
				HLS:   media,
			})
		}
	}
	if len(episodes) == 0 {
		return nil
	}
	// 去重 + 重排集号，避免 epPlaySrcs 里出现 0 或重号。
	used := map[int]bool{}
	for i := range episodes {
		episodes[i].Index = nextUnusedEpisodeIndex(episodes[i].Index, used)
		used[episodes[i].Index] = true
		episodes[i].Key = strconv.Itoa(episodes[i].Index)
		episodes[i].Title = fmt.Sprintf("第%d集", episodes[i].Index)
	}
	sortProviderEpisodes(episodes)
	return episodes
}

// 合并"页面选集链接"与"epPlaySrcs 直链"两份分集数据。
//
// [paged] 来自 HTML 里的选集区，是**全量**但通常不含播放地址；
// [initial] 来自 videoInitialData，含播放地址但**可能只有部分集**。
//
// 规则：以 [paged] 为骨架（集数、顺序、页面链接都取自它），
// 按集号把 [initial] 的直链灌进去；[paged] 没覆盖到的集再用 [initial] 补。
// 只有 [paged] 为空时才整份退回 [initial]。
func mergeHuangguoAIEpisodes(paged, initial []providerEpisode) []providerEpisode {
	if len(paged) == 0 {
		return initial
	}
	if len(initial) == 0 {
		return paged
	}
	media := make(map[int]string, len(initial))
	for _, ep := range initial {
		if ep.HLS == "" || ep.Index <= 0 {
			continue
		}
		if _, exists := media[ep.Index]; !exists {
			media[ep.Index] = ep.HLS
		}
	}
	merged := make([]providerEpisode, 0, len(paged)+len(initial))
	covered := make(map[int]bool, len(paged))
	for _, ep := range paged {
		if ep.Index > 0 {
			covered[ep.Index] = true
			if ep.HLS == "" {
				ep.HLS = media[ep.Index]
			}
		}
		merged = append(merged, ep)
	}
	for _, ep := range initial {
		if ep.Index <= 0 || covered[ep.Index] {
			continue
		}
		covered[ep.Index] = true
		merged = append(merged, ep)
	}
	sortProviderEpisodes(merged)
	return merged
}

// 按详情页的总集数把分集列表补全。
//
// 站点的选集区会随改版变化（折叠、懒加载、换 class），抓漏几集是常态；
// 而「更新至 42 集」这种文案一直都在。列表卡片上的集数本来就来自这个数字，
// 内页必须和它对齐，否则用户看到的就是"外面 42 集、进去 2 集"。
//
// 补出来的分集只带页面地址（`/video/<id>/ep-<n>/`），播放地址留空 ——
// `resolveProviderMedia` 对黄果本来就是按 PageURL 现场取流的，
// 所以补齐的集点进去照样能播，不会变成死链。
func padHuangguoAIEpisodes(episodes []providerEpisode, detailURL, sourceID string, total int) []providerEpisode {
	if total <= 0 || len(episodes) >= total {
		return episodes
	}
	parsed, err := url.Parse(detailURL)
	if err != nil || parsed.Host == "" {
		return episodes
	}
	seen := make(map[int]bool, len(episodes))
	for _, ep := range episodes {
		if ep.Index > 0 {
			seen[ep.Index] = true
		}
	}
	origin := parsed.Scheme + "://" + parsed.Host
	escaped := url.PathEscape(sourceID)
	for i := 1; i <= total; i++ {
		if seen[i] {
			continue
		}
		link := fmt.Sprintf("%s/video/%s/ep-%d/", origin, escaped, i)
		if i == 1 {
			link = fmt.Sprintf("%s/video/%s/", origin, escaped)
		}
		episodes = append(episodes, providerEpisode{
			Key:   fmt.Sprintf("ep-%d", i),
			Title: fmt.Sprintf("第%d集", i),
			URL:   link,
			Index: i,
		})
	}
	sortProviderEpisodes(episodes)
	return episodes
}

func sortProviderEpisodes(episodes []providerEpisode) {
	sort.SliceStable(episodes, func(i, j int) bool {
		if episodes[i].Index != episodes[j].Index {
			return episodes[i].Index < episodes[j].Index
		}
		return episodes[i].Key < episodes[j].Key
	})
}

func sortProviderChapters(chapters []Chapter) {
	sort.SliceStable(chapters, func(i, j int) bool {
		ei := chapterEpisodeNumber(chapters[i], i+1)
		ej := chapterEpisodeNumber(chapters[j], j+1)
		if ei != ej {
			return ei < ej
		}
		return chapters[i].ID < chapters[j].ID
	})
}

func chapterEpisodeNumber(ch Chapter, fallback int) int {
	if len(ch.CurrentEpisode) > 0 && string(ch.CurrentEpisode) != "null" {
		var n int
		if err := json.Unmarshal(ch.CurrentEpisode, &n); err == nil && n > 0 {
			return n
		}
		var s string
		if err := json.Unmarshal(ch.CurrentEpisode, &s); err == nil {
			return episodeIndex(s, fallback)
		}
	}
	return episodeIndex(ch.Title, fallback)
}

func rawEpisode(n int) json.RawMessage {
	if n <= 0 {
		n = 1
	}
	return json.RawMessage(strconv.Itoa(n))
}

func episodeIndex(s string, fallback int) int {
	if m := reEpisodeNumber.FindStringSubmatch(s); len(m) > 1 {
		for _, group := range m[1:] {
			if group == "" {
				continue
			}
			if n, err := strconv.Atoi(group); err == nil && n > 0 {
				return n
			}
		}
	}
	return fallback
}

func nextUnusedEpisodeIndex(preferred int, used map[int]bool) int {
	if preferred <= 0 {
		preferred = 1
	}
	if !used[preferred] {
		return preferred
	}
	for i := 1; ; i++ {
		if !used[i] {
			return i
		}
	}
}

func aiEpisodeKey(href, sourceID string) string {
	u, err := url.Parse(html.UnescapeString(href))
	path := href
	if err == nil {
		path = u.Path
	}
	path = strings.Trim(strings.TrimPrefix(path, "/video/"), "/")
	parts := strings.Split(path, "/")
	if len(parts) > 1 && parts[0] == sourceID {
		return cleanID(parts[len(parts)-1])
	}
	if len(parts) == 1 && parts[0] == sourceID {
		return ""
	}
	return cleanID(strings.Join(parts, "-"))
}

func huangguoVideoSourceID(href string) (path, sourceID string) {
	u, err := url.Parse(html.UnescapeString(href))
	if err == nil {
		path = strings.Trim(u.Path, "/")
	} else {
		path = strings.Trim(href, "/")
	}
	parts := strings.Split(path, "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "series" || parts[i] == "video" {
			code := cleanID(parts[i+1])
			if code == "" {
				return "", ""
			}
			return parts[i] + "/" + code, parts[i] + "/" + code
		}
	}
	return "", ""
}

func detailIDFromString(s string) string {
	u, err := url.Parse(html.UnescapeString(s))
	path := s
	if err == nil {
		path = u.Path
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "detail" {
			return cleanID(parts[i+1])
		}
	}
	return ""
}

func cleanID(s string) string {
	s = strings.TrimSpace(html.UnescapeString(s))
	s = strings.Trim(s, " /\t\r\n\"'")
	if q := strings.IndexAny(s, "?#"); q >= 0 {
		s = s[:q]
	}
	return s
}

func extractPageTitle(rawHTML string) string {
	if m := reH1Tag.FindStringSubmatch(rawHTML); len(m) > 1 {
		if t := cleanText(m[1]); t != "" {
			return t
		}
	}
	if m := regexp.MustCompile(`(?is)<meta\b[^>]*property=["']og:title["'][^>]*content=["']([^"']+)["'][^>]*>`).FindStringSubmatch(rawHTML); len(m) > 1 {
		if t := strings.TrimSpace(html.UnescapeString(m[1])); t != "" {
			return t
		}
	}
	if m := reTitleTag.FindStringSubmatch(rawHTML); len(m) > 1 {
		return cleanText(m[1])
	}
	return ""
}

func extractDescription(rawHTML string) string {
	if m := reDescMeta.FindStringSubmatch(rawHTML); len(m) > 1 {
		return strings.TrimSpace(html.UnescapeString(m[1]))
	}
	return ""
}

func extractAttr(block string, names ...string) string {
	for _, name := range names {
		re := regexp.MustCompile(`(?is)\b` + regexp.QuoteMeta(name) + `\s*=\s*["']([^"']+)["']`)
		if m := re.FindStringSubmatch(block); len(m) > 1 {
			return strings.TrimSpace(html.UnescapeString(m[1]))
		}
	}
	return ""
}

// huangguoCardEpisodes 从卡片徽标里取集数：`更新至第5集` / `全24集` / `共 12 集`。
//
// 只认「数字 + 集」，不认「第 3 天更新」这类时间文案，避免把日期当集数。
func huangguoCardEpisodes(remark string) string {
	if match := reHuangguoCardEpisode.FindStringSubmatch(remark); len(match) == 2 {
		return match[1]
	}
	return ""
}

func extractByClassText(raw, className string) string {
	if className == "" {
		return ""
	}
	re := regexp.MustCompile(`(?is)<[^>]+class=["'][^"']*` + regexp.QuoteMeta(className) + `[^"']*["'][^>]*>(.*?)</[^>]+>`)
	if m := re.FindStringSubmatch(raw); len(m) > 1 {
		return cleanText(m[1])
	}
	return ""
}

func firstMatchText(re *regexp.Regexp, raw string) string {
	if m := re.FindString(raw); m != "" {
		return strings.TrimSpace(m)
	}
	return ""
}

func extractTags(raw string) []string {
	re := regexp.MustCompile(`(?is)<[^>]+class=["'][^"']*hg-tag[^"']*["'][^>]*>(.*?)</[^>]+>`)
	seen := map[string]bool{}
	var out []string
	for _, m := range re.FindAllStringSubmatch(raw, -1) {
		if len(m) < 2 {
			continue
		}
		v := cleanText(m[1])
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func normalizeDate(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	matches := reDateText.FindAllString(s, -1)
	for _, m := range matches {
		parts := strings.Split(m, "-")
		if len(parts) != 3 {
			continue
		}
		y, yErr := strconv.Atoi(parts[0])
		mo, moErr := strconv.Atoi(parts[1])
		d, dErr := strconv.Atoi(parts[2])
		if yErr == nil && moErr == nil && dErr == nil && y >= 2000 && y <= 2100 && mo >= 1 && mo <= 12 && d >= 1 && d <= 31 {
			return fmt.Sprintf("%04d-%02d-%02d", y, mo, d)
		}
	}
	return ""
}

func normalizeViews(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "次播放") {
		return s
	}
	if strings.ContainsAny(strings.ToLower(s), "w万") {
		return s + "次播放"
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil || n <= 0 {
		return s
	}
	return strconv.FormatFloat(n, 'f', -1, 64) + "次播放"
}

func cleanText(s string) string {
	s = regexp.MustCompile(`(?is)<script\b.*?</script>`).ReplaceAllString(s, " ")
	s = regexp.MustCompile(`(?is)<style\b.*?</style>`).ReplaceAllString(s, " ")
	s = regexp.MustCompile(`(?is)<[^>]+>`).ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	s = spaceChars.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

func contextBlock(s string, start, end, padding int) string {
	if start < 0 {
		start = 0
	}
	if end < start {
		end = start
	}
	lo := start - padding
	if lo < 0 {
		lo = 0
	}
	hi := end + padding
	if hi > len(s) {
		hi = len(s)
	}
	return s[lo:hi]
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func nonEmptyStrings(values ...string) []string {
	var out []string
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			out = append(out, strings.TrimSpace(v))
		}
	}
	return out
}

func mapString(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if v, ok := m[key]; ok {
			switch x := v.(type) {
			case string:
				if text := strings.TrimSpace(x); text != "" {
					return text
				}
			case bool:
				return strconv.FormatBool(x)
			case float64:
				if x == float64(int64(x)) {
					return strconv.FormatInt(int64(x), 10)
				}
				return strconv.FormatFloat(x, 'f', -1, 64)
			case int:
				return strconv.Itoa(x)
			case json.Number:
				return x.String()
			}
		}
	}
	return ""
}

func mapStringSlice(m map[string]any, keys ...string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, key := range keys {
		v, ok := m[key]
		if !ok {
			continue
		}
		switch x := v.(type) {
		case string:
			for _, part := range strings.FieldsFunc(x, func(r rune) bool { return r == ',' || r == '/' || r == '，' || r == '、' }) {
				add(part)
			}
		case []any:
			for _, item := range x {
				add(fmt.Sprint(item))
			}
		}
	}
	return out
}

func extractClosestAttr(raw string, start, end int, names ...string) string {
	if start < 0 {
		start = 0
	}
	if end < start {
		end = start
	}
	if end > len(raw) {
		end = len(raw)
	}
	for _, value := range []string{raw[start:end], contextBlock(raw, start, end, 600)} {
		if value == "" {
			continue
		}
		if attr := extractAttr(value, names...); attr != "" {
			return attr
		}
	}
	return ""
}

func titleNearDetail(raw, sourceID string) string {
	needle := "/detail/" + sourceID
	idx := strings.Index(raw, needle)
	if idx < 0 {
		return ""
	}
	return extractByClassText(contextBlock(raw, idx, idx+len(needle), 1800), "hg-drama-card__title")
}

func resolveProviderURL(baseURL, ref string) string {
	ref = strings.TrimSpace(html.UnescapeString(ref))
	if ref == "" {
		return ""
	}
	ref = strings.ReplaceAll(ref, `\/`, `/`)
	if strings.HasPrefix(ref, "//") {
		return "https:" + ref
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	if u.IsAbs() {
		if u.Scheme == "http" {
			u.Scheme = "https"
		}
		return u.String()
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return ref
	}
	resolved := base.ResolveReference(u)
	if resolved.Scheme == "http" {
		resolved.Scheme = "https"
	}
	return resolved.String()
}

func normalizeProviderMediaURL(pageURL, raw string) string {
	raw = strings.TrimSpace(html.UnescapeString(raw))
	raw = strings.Trim(raw, " \t\r\n\"'")
	if raw == "" {
		return ""
	}
	if unquoted, err := strconv.Unquote("\"" + strings.ReplaceAll(raw, "\"", "\\\"") + "\""); err == nil {
		raw = unquoted
	}
	raw = strings.ReplaceAll(raw, `\/`, `/`)
	resolved := resolveProviderURL(pageURL, raw)
	if !strings.Contains(strings.ToLower(resolved), ".m3u8") && !strings.Contains(strings.ToLower(resolved), ".mp4") {
		return ""
	}
	return resolved
}

func isProviderHTTPMediaURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Hostname() != "" && parsed.User == nil
}
