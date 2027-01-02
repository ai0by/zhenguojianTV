package core

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type providerMedia struct {
	credentials *providerMediaCredentials
	URL         string
	Referer     string
	Duration    time.Duration
	Playlist    string
	HLSKey      []byte
	CENCKey     []byte
	Quality     int
	Variants    []providerMedia
	// Source 是站源 id，供流代理按站源选播放策略（森林长视频）。
	Source string
	// SourceKind 标记取流通道（仅红果使用）："app" = App 接口（可能 CENC 加密），
	// "web" = 官网网页播放器公开片源（明文 H.264 360P）。空值表示非红果或旧路径。
	// 前端据此区分来源，与画质无关（同一集可以同时有 app 与 web 两条线路）。
	SourceKind string
	// unverified 标记这份片源没能通过时长探测（0.9.4）。
	//
	// 探测失败（CDN 403/404、超时、返回的不是媒体）时仍允许交给播放器试播，
	// 但绝不能写进 10 分钟进程内短缓存：它可能正是打不开的那一条，缓存住
	// 会让这一集在 10 分钟内怎么重试都拿到同一份坏地址，只能重启 App。
	unverified bool
}

const (
	hongguoSourceApp = "app"
	hongguoSourceWeb = "web"
)

func (d *Downloader) providerBaseURL(source string) string {
	source = canonicalProviderSource(source)
	// 黄果旧版新站（2026-12-31）：远程镜像配置里还留着旧线路，且该源的
	// base 只用于封面 Referer，统一用前端域名。
	if source == sourceCloudFront {
		return legacyFrontendURL
	}
	var configured, fallback string
	switch source {
	case sourceXigua:
		fallback = xiguaBaseMirrors[0]
	case sourceHuangguoAI:
		// 兜底用线路池第一条而不是官方域名：huangguoai.com 在国内被 DNS 污染，
		// 远程镜像配置拉不到时（jsDelivr 被墙）退回它等于整个站源不可用。
		// 播放入口（fetchHgPlayMedia）是单地址请求、不参与多候选竞速，最吃这个值。
		configured, fallback = d.cfg.HuangguoAIURL, huangguoAIBaseMirrors[0]
	case sourceHuangguoVideo:
		configured, fallback = d.cfg.HuangguoVideoURL, huangguoVideoBaseURL
	case sourceHuangdou:
		configured, fallback = d.cfg.HuangdouURL, huangdouBaseURL
	case sourceHongguo:
		configured, fallback = d.cfg.HongguoURL, hongguoBaseURL
	case sourceHuangju:
		configured, fallback = d.cfg.HuangjuURL, huangjuBaseURL
	case sourceDuanju51:
		fallback = duanju51PreferredOrigin()
	case sourceYeguo:
		fallback = yeguoBaseURL
	case sourceXiangjiao:
		fallback = xiangjiaoBaseURL
	case sourceEZDMW:
		fallback = ezdmwBaseURL
	case sourceSorani:
		fallback = soraniSiteBaseURL
	case sourceHema:
		fallback = hemaSiteBaseURL
	case sourceJinguo:
		fallback = jinguoSiteBaseURL
	case sourceAI2048:
		fallback = ai2048SiteBaseURL
	case source91DJ, sourceRelang:
		fallback = playletSiteBases[source]
	case sourceSenlin, source155, sourceNaixx, sourceChangzhang, sourceHeitao, sourceModu, sourceModuR18, sourceTaohua, source91MD, sourceShayu:
		fallback = maccmsAPIProfiles[source].siteBase
	case sourceGiri:
		fallback = giriSiteBaseURL
	case sourceHuaguo:
		fallback = huaguoBaseURL
	case sourceWangguo:
		fallback = wangguoBaseURL
	case sourceFaguo:
		fallback = faguoBaseURL
	case sourceWuguo:
		fallback = wuguoBaseURL
	case sourceMxdm:
		fallback = mxdmBaseURL
	case sourceJcydm:
		fallback = jcydmBaseURL
	case sourceCloudFront:
		fallback = legacyFrontendURL
	default:
		fallback = defaultAPIBase
	}
	if configured != "" {
		return strings.TrimRight(configured, "/")
	}
	// 0.8.48：优先用本进程最近一次竞速成功的域名。详情页走多候选竞速，
	// 播放接口（fetchHgPlayMedia）却是单地址请求；以前只看远程配置第一条，
	// 远程配置还没刷新（缓存 1 小时）或第一条已失效时，会出现「详情能打开、
	// 点播放取不到地址」。竞速成功时 providerHosts 已经记住了能通的那台。
	d.providerMu.Lock()
	preferred := d.providerHosts[source]
	d.providerMu.Unlock()
	// 反代模板不是媒体基址，跳过走远程/内置。
	if origin := validProviderMirrorOrigin(preferred); origin != "" && !isMaccmsAPIProxyTemplate(origin) {
		return origin
	}
	// 远程镜像优先于编译进 APK 的内置地址；这里只读缓存，绝不发起网络请求，
	// 因为 providerBaseURL 会在构造每个地址时被同步调用。
	if origin := cachedProviderMirrorOrigin(source); origin != "" {
		return strings.TrimRight(origin, "/")
	}
	return strings.TrimRight(fallback, "/")
}

func providerSourceForURL(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	host := strings.ToLower(parsed.Hostname())
	switch {
	case strings.HasSuffix(host, ".cxkdumxca.cc") || host == "xiguaai.net" || host == "xiguadj.net":
		return sourceXigua
	case host == "huangguoai.com" || host == "huangguoai.io" || host == "huangguodrama.io" ||
		host == "d2f1636icqru0f.cloudfront.net" || host == "d2prlw64zv3q3a.cloudfront.net" ||
		strings.HasSuffix(host, ".ebjztzjm.cc") || strings.HasSuffix(host, ".gcnvuvpqf.cc") ||
		strings.HasSuffix(host, ".spvozikpe.cc") || strings.HasSuffix(host, ".tzxlhplk.cc") ||
		strings.HasSuffix(host, ".yvpasnlo.cc") ||
		// 旧一代线路（2026-12 之前）已不能直连，保留识别以兼容旧缓存里的 URL。
		strings.HasSuffix(host, ".dfyywnzli.cc") || strings.HasSuffix(host, ".ediayikma.cc") ||
		strings.HasSuffix(host, ".agdkczeyx.cc"):
		return sourceHuangguoAI
	case host == "huangguo.video" || host == "huangguoai.fit" || huangguoVideoMirrorHost(host):
		return sourceHuangguoVideo
	case huangdouMirrorHost(host):
		return sourceHuangdou
	case host == "hongguoduanju.com" || host == "www.hongguoduanju.com":
		return sourceHongguo
	case host == "huangju.net" || host == "www.huangju.net" || host == "api.huangju.net" ||
		host == "video.huangju.net" || host == huangjuAPICloudFrontHost || host == huangjuMediaCloudFrontHost:
		return sourceHuangju
	case duanju51MirrorHost(host):
		return sourceDuanju51
	case yeguoMirrorHost(host) || host == "api.ekzhadks.cc" ||
		strings.HasSuffix(host, ".zkhypxsi.cc") || strings.HasSuffix(host, ".bqjduioa.cc") ||
		host == "ygdj41.com" || host == "www.ygdj41.com" ||
		strings.HasSuffix(host, ".jihhwozu.cc") || strings.HasSuffix(host, ".hcyhkokt.cc") ||
		strings.HasSuffix(host, ".nmaebrfd.cc") || host == "ygdj40.com" || host == "www.ygdj40.com" ||
		host == "yeguodj.com" || host == "www.yeguodj.com":
		return sourceYeguo
	case xiangjiaoMirrorHost(host):
		return sourceXiangjiao
	case ezdmwMirrorHost(host):
		return sourceEZDMW
	case host == "sorani.net" || host == "www.sorani.net" || host == "api.sorani.cc":
		return sourceSorani
	case host == "kuaikaw.cn" || host == "www.kuaikaw.cn":
		return sourceHema
	case host == "jinguoduanju.app" || host == "www.jinguoduanju.app":
		return sourceJinguo
	case host == "2048ai.vip" || host == "www.2048ai.vip" ||
		// 2048AI 接口域名（硬编码，不在镜像池里，必须登记否则中央代理兜底认不出）。
		host == "mdaiapi.2346dv1m.work" || strings.HasSuffix(host, ".2346dv1m.work"):
		return sourceAI2048
	case host == "91dj1.com" || host == "www.91dj1.com" ||
		strings.HasSuffix(host, ".cpcusxhw.cc") || strings.HasSuffix(host, ".qsutaxxc.cc"):
		return source91DJ
	case host == "senlinzy.com" || host == "www.senlinzy.com" ||
		host == "slapibf.com" || host == "beiyong.slapibf.com":
		return sourceSenlin
	case host == "155api.com" || host == "www.155api.com" || host == "155zy.com" ||
		strings.HasPrefix(host, "155zy") && strings.HasSuffix(host, ".com") ||
		// 155 播放 CDN（2026-12 实测直连 200）：*.v155p.com，封面改写后也走这里。
		host == "v155p.com" || strings.HasSuffix(host, ".v155p.com"):
		return source155
	case strings.HasPrefix(host, "naixxzy") && (strings.HasSuffix(host, ".com") || strings.HasSuffix(host, ".cc")) ||
		// 奶香香媒体域名（2026-12 实测直连可用）：播放 vostrely.com、封面 guzwiayz.com。
		host == "vostrely.com" || strings.HasSuffix(host, ".vostrely.com") ||
		host == "guzwiayz.com" || strings.HasSuffix(host, ".guzwiayz.com"):
		return sourceNaixx
	case host == "changzhang.tv" || host == "www.changzhang.tv" || host == "api.changzhang.tv" ||
		host == "changzhang.one" || host == "www.changzhang.one":
		return sourceChangzhang
	case host == "heitaodj.com" || host == "www.heitaodj.com" || host == "zy.heitaodj.com" ||
		host == "ys.heitaodj.com" ||
		(strings.HasPrefix(host, "heitaodj") && strings.HasSuffix(host, ".com")) ||
		// 黑桃换域（2026-12）：接口 zy.djqiepian.app、媒体 play.djqiepian.app。
		host == "djqiepian.app" || strings.HasSuffix(host, ".djqiepian.app"):
		return sourceHeitao
	case host == "caiji.moduapi.cc" || host == "moduapi.cc" || host == "mdzyapi.com" ||
		host == "www.mdzyapi.com" || strings.HasSuffix(host, ".modujx17.com") ||
		host == "mdzypic.com" || strings.HasSuffix(host, ".mdzypic.com"):
		return sourceModu
	case host == "thzy.me" || host == "thzy1.me" || host == "thm3u8.co" ||
		host == "thm3u8.org" || host == "thm3u8.com" || host == "thm3u8.vip" ||
		host == "thts4.top" || host == "tjm3u8.cc" || strings.HasSuffix(host, ".tjm3u8.cc") || isTaohuaCoverHost(host):
		return sourceTaohua
	case host == "91md.me" || host == "www.91md.me" || host == "9191md.me" ||
		host == "www.9191md.me" || host == "91cg.pw" || host == "www.91cg.pw" ||
		host == "36717.info" || host == "www.36717.info" ||
		host == "bt4.cc" || host == "www.bt4.cc" ||
		strings.HasSuffix(host, ".cdn2020.com"):
		return source91MD
	case host == "shayuapi.com" || host == "www.shayuapi.com" ||
		host == "shayuzy.com" || host == "www.shayuzy.com" ||
		host == "shayuzy1.com" || host == "www.shayuzy1.com" ||
		host == "shayuzy2.com" || host == "www.shayuzy2.com" ||
		strings.HasSuffix(host, ".shayuv261209.com") ||
		host == "un.shayu260522.top" || strings.HasSuffix(host, ".sysl2026.com") ||
		strings.HasSuffix(host, ".3sybf.com") || strings.HasSuffix(host, ".sysybf.com"):
		return sourceShayu
	case strings.HasSuffix(host, ".icllwvus.cc"):
		return sourceDuanju51
	case strings.HasSuffix(host, ".tzzuuqaj.cc"):
		return sourceYeguo
	case strings.HasSuffix(host, ".fyvixrxs.cc"):
		return sourceRelang
	case strings.HasSuffix(host, ".girigirilove.com") || strings.HasSuffix(host, ".girigirilove.net"):
		return sourceGiri
	case host == "relang66.com" || host == "www.relang66.com" ||
		strings.HasSuffix(host, ".bcumrxvb.cc") || strings.HasSuffix(host, ".hukznunz.cc") ||
		strings.HasSuffix(host, ".scxsezhs.cc") || strings.HasSuffix(host, ".lseijffl.cc"):
		return sourceRelang
	case maccmsMirrorHost(host):
		// 苹果CMS 采集站（花果 / 网果 / 发果 / 伍果），域名都登记在
		// maccmsProfiles 里，加站只需要改那一张表。
		return maccmsSourceForHost(host)
	default:
		// 远程镜像配置里登记的备用域名（红果、黄剧等站源经常换域名）。
		return providerSourceForHost(host)
	}
}

func (d *Downloader) providerURLCandidates(raw string) []string {
	source := providerSourceForURL(raw)
	if source == "" {
		return []string{raw}
	}
	parsed, _ := url.Parse(raw)
	d.providerMu.Lock()
	preferred := d.providerHosts[source]
	d.providerMu.Unlock()
	var candidates []string
	seen := map[string]bool{}
	add := func(candidate string) {
		if candidate != "" && !seen[candidate] {
			seen[candidate] = true
			candidates = append(candidates, candidate)
		}
	}
	if !isMaccmsAPIProxyTemplate(preferred) {
		add(rehostProviderURL(parsed, preferred))
	}
	configured := d.providerBaseURL(source)
	add(rehostProviderURL(parsed, configured))
	var mirrors []string
	switch source {
	case sourceXigua:
		mirrors = xiguaBaseMirrors
	case sourceHuangguoAI:
		mirrors = huangguoAIBaseMirrors
	case sourceHuangguoVideo:
		mirrors = huangguoVideoBaseMirrors
	case sourceHuangdou:
		mirrors = huangdouBaseMirrors
	case sourceDuanju51:
		mirrors = duanju51BaseMirrors
	case sourceYeguo:
		mirrors = yeguoBaseMirrors
	case sourceXiangjiao:
		mirrors = xiangjiaoBaseMirrors
	case sourceEZDMW:
		mirrors = ezdmwBaseMirrors
	}
	for _, origin := range mirrors {
		add(rehostProviderURL(parsed, origin))
	}
	return candidates
}

// providerPageURL 把章节里保存的页面地址对齐到当前站源基址。
// 旧任务存的 PageURL 可能是上一代域名，而站源已经换到新镜像；主机不对齐的话
// 请求会打到已下线/被拦的地址。路径与查询保持不变。
func (d *Downloader) providerPageURL(raw, source string) string {
	raw = strings.TrimSpace(raw)
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return raw
	}
	base, err := url.Parse(d.providerBaseURL(source))
	if err != nil || base.Host == "" || strings.EqualFold(base.Host, parsed.Host) {
		return raw
	}
	if rehosted := rehostProviderURL(parsed, base.Scheme+"://"+base.Host); rehosted != "" {
		return rehosted
	}
	return raw
}

func (d *Downloader) resolveProviderMedia(ctx context.Context, task Task) (providerMedia, error) {
	chapter := task.Chapter
	chapter.Source = canonicalProviderSource(chapter.Source)
	if chapter.Source == "" {
		chapter.Source = sourceFromDramaID(task.DramaID)
	}
	if chapter.Source == sourceCloudFront {
		return d.resolveLegacyMedia(ctx, task)
	}
	if chapter.Source == sourceHuangju {
		return d.resolveHuangjuMedia(ctx, task)
	}
	if strings.HasPrefix(chapter.VideoURL, "hongguo-cenc://") {
		return d.resolveHongguoMedia(ctx, task)
	}
	if chapter.PageURL == "" && (chapter.Source == sourceHuangguoAI || chapter.Source == sourceHuangguoVideo) {
		if source, sourceID, valid := splitProviderDramaID(task.DramaID); valid {
			_, chapters, err := d.GetHuangguoChapters(ctx, source, sourceID)
			if err != nil {
				return providerMedia{}, fmt.Errorf("刷新旧任务播放地址失败: %w", err)
			}
			matched := false
			for _, fresh := range chapters {
				if fresh.ID == chapter.ID {
					chapter = fresh
					matched = true
					break
				}
			}
			if !matched {
				return providerMedia{}, fmt.Errorf("原章节已变化，请更新该合集后重新下载")
			}
		}
	}
	media := providerMedia{URL: chapter.VideoURL, Referer: firstNonEmpty(chapter.Referer, d.providerBaseURL(chapter.Source)+"/")}
	// 黑桃等站方返回的媒体域名不可直连、同源另一子域可达（vod→play），
	// 起播前统一改写主机；旧任务/旧缓存里存的地址也一并纠正。
	if _, found := maccmsAPIProfiles[chapter.Source]; found {
		media.URL = rewriteMaccmsAPIMediaHost(chapter.Source, media.URL)
	}
	if chapter.Source == sourceXigua && strings.HasPrefix(chapter.VideoURL, "xigua-play://") {
		var err error
		media, err = d.resolveXiguaPlayback(ctx, task)
		if err != nil {
			return providerMedia{}, err
		}
	}
	if chapter.Source == sourceYeguo && strings.HasPrefix(chapter.VideoURL, "yeguo-play://") {
		var err error
		media, err = d.resolveYeguoPlayback(ctx, task)
		if err != nil {
			return providerMedia{}, err
		}
	}
	if chapter.Source == sourceXiangjiao && strings.HasPrefix(chapter.VideoURL, "xiangjiao-play://") {
		var err error
		media, err = d.resolveXiangjiaoPlayback(ctx, task)
		if err != nil {
			return providerMedia{}, err
		}
	}
	if chapter.Source == sourceEZDMW && strings.HasPrefix(chapter.VideoURL, "ezdmw-play://") {
		var err error
		media, err = d.resolveEZDMWPlayback(ctx, task)
		if err != nil {
			return providerMedia{}, err
		}
	}
	// 51短剧（0.8.30）：改版后每集的 m3u8 都带有时效 auth_key，详情里只存
	// 51duanju-play:// 占位，播放时按集抓页面换新鲜地址。老版本保存下来的
	// 裸 m3u8 同样会过期，也一并走按需解析。
	if chapter.Source == sourceDuanju51 &&
		(strings.HasPrefix(chapter.VideoURL, "51duanju-play://") ||
			(isProviderHTTPMediaURL(chapter.VideoURL) && strings.Contains(chapter.VideoURL, "auth_key="))) {
		var err error
		media, err = d.resolveDuanju51Playback(ctx, task)
		if err != nil {
			return providerMedia{}, err
		}
	}
	// 青空次元（0.8.15）：详情只给 episodeId，真实 m3u8 要再请求一次 play 接口。
	if chapter.Source == sourceSorani && strings.HasPrefix(chapter.VideoURL, "sorani-play://") {
		var err error
		media, err = d.resolveSoraniMedia(ctx, task)
		if err != nil {
			return providerMedia{}, err
		}
	}
	// 河马剧场（0.8.17）：网页只放出前 5 集，付费集要按 chapterId 走 App 门户接口。
	if chapter.Source == sourceHema && strings.HasPrefix(chapter.VideoURL, "hema-play://") {
		var err error
		media, err = d.resolveHemaMedia(ctx, task)
		if err != nil {
			return providerMedia{}, err
		}
	}
	// 禁果（2026-12）：详情只给 episodeId，按集取 m3u8 必须带设备 token。
	// 详情里存 jinguo-play:// 占位，避免把有时效的直链写进缓存。
	if chapter.Source == sourceJinguo && strings.HasPrefix(chapter.VideoURL, "jinguo-play://") {
		var err error
		media, err = d.resolveJinguoPlayback(ctx, task)
		if err != nil {
			return providerMedia{}, err
		}
	}
	// 2048AI（2026-12）：详情里存 2048ai-play://<集号> 占位，播放时
	// 重新拉详情换新鲜的 m3u8 路径再经解码代理改写。
	if chapter.Source == sourceAI2048 && (strings.HasPrefix(chapter.VideoURL, "2048ai-play://") || strings.HasPrefix(chapter.VideoURL, "2048ai-vplay://")) {
		var err error
		media, err = d.resolveAI2048Playback(ctx, task)
		if err != nil {
			return providerMedia{}, err
		}
	}
	// 91短剧 / 热浪短剧（2026-12）：详情里存 playlet-play://<episode_id>
	// 占位，播放时调 /api/playlet/play 换新鲜 m3u8。
	if (chapter.Source == source91DJ || chapter.Source == sourceRelang) &&
		strings.HasPrefix(chapter.VideoURL, "playlet-play://") {
		var err error
		media, err = d.resolvePlayletPlayback(ctx, task)
		if err != nil {
			return providerMedia{}, err
		}
	}
	// 苹果CMS 采集站：详情页只给出"播放页地址"，真正的 m3u8 要再抓一次播放页
	// 才拿得到，所以分集里存的是 maccms-play:// 标记，这里按需解析。
	if strings.HasPrefix(chapter.VideoURL, "maccms-play://") {
		if _, found := maccmsProfileFor(chapter.Source); found {
			var err error
			media, err = d.resolveMaccmsPlayback(ctx, task)
			if err != nil {
				return providerMedia{}, err
			}
		}
	}
	if chapter.Source == sourceHuangdou {
		_, sourceID, valid := splitProviderDramaID(task.DramaID)
		if valid {
			sequence, err := strconv.Atoi(chapter.EpisodeString(task.Index))
			if err != nil || sequence < 1 {
				return providerMedia{}, fmt.Errorf("黄豆集数无效")
			}
			client := newHuangdouAPIClient(d)
			media, err = d.resolveHuangdouPlayback(ctx, client, sourceID, sequence)
			if err != nil {
				return providerMedia{}, err
			}
			media.Referer = client.host + "/home"
		}
	}
	if chapter.PageURL != "" && (chapter.Source == sourceHuangguoAI || chapter.Source == sourceHuangguoVideo) {
		pageURL := d.providerPageURL(chapter.PageURL, chapter.Source)
		// 首选：按集取流接口（2026-11 改版后播放页 SSR 里 epPlaySrcs/videoSrc 恒为空，
		// 地址改由前端运行时按集请求）。黄果AI 现役的是第二代 POST
		// /api/videos/<id>/episodes/<ep>/playback → data.streams.main；
		// 第一代 GET 在它这边只回一个 video_url 为空的壳，两代依次试。
		// 黄果旧站没有这套接口，只对黄果AI 试。
		if chapter.Source == sourceHuangguoAI {
			if _, sourceID, valid := splitProviderDramaID(task.DramaID); valid {
				episode := hgPlayEpisodeNumber(chapter, task.Index)
				// 取流接口是单地址请求，基址不可用就直接失败；按「当前基址 →
				// 内置线路池首条 → 第三方 API 反代」逐级兜底，避免刚换代/远程
				// 配置缓存过期时「详情能开、点播放取不到地址」。
				for _, base := range d.huangguoAIPlayBases() {
					if address := d.fetchHgPlayMedia(ctx, base, sourceID, episode, pageURL); address != "" {
						media.URL = address
						media.Referer = pageURL
						chapter.PageURL = ""
						break
					}
				}
			}
		}
		if chapter.PageURL != "" {
			responses := &playbackResponseURLs{}
			pageContext := context.WithValue(ctx, playbackResponseURLsKey{}, responses)
			// 存量任务里保存的 PageURL 可能指向已经失效或被 WAF 拦下的旧域名
			// （黄果旧站 huangguo.video 现在直接 404，黄果 AI 又频繁换镜像）。
			// 先按当前站源基址重新拼接主机，失败再退回原地址，否则换域名之后
			// 这些老任务会一直播放失败。
			body, err := d.fetchProviderText(pageContext, pageURL, media.Referer)
			if err != nil && pageURL != chapter.PageURL {
				pageURL = chapter.PageURL
				body, err = d.fetchProviderText(pageContext, pageURL, media.Referer)
			}
			if err != nil {
				return providerMedia{}, wrapHuangguoVideoLineError(chapter.Source, err)
			}
			if actual, ok := responses.values.Load(pageURL); ok {
				pageURL = actual.(string)
			}
			if chapter.Source == sourceHuangguoAI {
				media.URL = parseAIVideoURL(body, pageURL)
			} else {
				media.URL = parseDataHLS(body, pageURL)
			}
			media.Referer = pageURL
		}
	}
	media.Source = chapter.Source
	if !isProviderHTTPMediaURL(media.URL) {
		return providerMedia{}, fmt.Errorf("%s 未返回有效播放地址，请刷新章节或确认站点访问权限", chapter.Source)
	}
	parsed, _ := url.Parse(media.URL)
	if strings.HasSuffix(strings.ToLower(parsed.Path), ".m3u8") || (chapter.Source == sourceEZDMW && ezdmwPlaylistURL(media.URL)) {
		playlist, finalURL, err := d.fetchMediaPlaylist(ctx, media.URL, media.Referer)
		if err != nil {
			return providerMedia{}, fmt.Errorf("获取播放列表失败: %w", err)
		}
		if !strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(playlist, "\ufeff")), "#EXTM3U") {
			return providerMedia{}, fmt.Errorf("站点未返回有效 M3U8，可能需要登录或链接已失效")
		}
		if duration := m3u8Duration(playlist); duration > 0 {
			media.Duration = duration
		}
		media.Playlist = playlist
		media.URL = finalURL
	}
	return media, nil
}
