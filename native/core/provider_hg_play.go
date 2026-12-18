package core

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// 「51 短剧 / 黄果AI」共用的按集取流接口。
//
// 2026-11 起这两个站点（同一套 hg-* 模板）把播放地址从 SSR 挪到了运行时：
// 播放页 <script id="videoInitialData"> 里的 `epPlaySrcs` / `videoSrc` 恒为空串，
// 地址改成前端在播放器就绪后按集请求。站上有两代接口，两代都要试：
//
//	① GET  /api/videos/<id>/play?ep=<集号>&playback_shell=1&page_texts=0
//	   → data.video_url（51 现役，2026-12-07 实测可出片）
//	② POST /api/videos/<id>/episodes/<集号>/playback   body {}
//	   → data.streams.main / data.streams.hevc（黄果AI 现役；51 侧回 404）
//
// 症状就是「能进详情、点播放一直转圈/报未返回播放地址」——因为页面里根本没地址了。
//
// 来源：Yswag/xptv-extensions 的 js/huangguo.js，2026-11-11 提交
// 「Fix huangguo playback: use /api/videos/:id/episodes/:ep/playback」
// 明确写了「The detail page no longer embeds epPlaySrcs/videoSrc in
// videoInitialData, so playinfo now POSTs the playback API and reads
// data.streams.main (hevc fallback)」。该脚本另有一条加密兜底
// （POST /api/playback/request，dx150-edge-v1：ECDH P-256 + HKDF-SHA256 +
// AES-256-GCM），作者注明「plaintext 仍可用，加密只在明文失败时兜底」，
// 所以这里不实现——真被封了再说，别提前把复杂度堆进来。
//
// 第二代响应里还有个 `data.cdn = {m3u8Enabled, authKey:"x-cdn-auth", authValue:"…"}`
// 的字段，看着像 CDN 鉴权头。2026-12-07 实测**不需要**：m3u8 与 ts 分片带不带
// `x-cdn-auth` 都是 200 / 206，字节数一致。鉴权全在 m3u8 里 `crypt.key?auth_key=…`
// 这个查询参数上（格式 <签发unix秒>-<uid>-<序号>-<md5>，有效期 10800s），
// 所以播放侧只带 Referer 就够，别给 providerMedia 加请求头透传。
const hgPlayAPIPath = "/api/videos/%s/play?ep=%d&playback_shell=1&page_texts=0"

// hgPlaybackAPIPath 是第二代按集取流接口（POST，空 JSON body）。
const hgPlaybackAPIPath = "/api/videos/%s/episodes/%d/playback"

// hgPlayAPIURL 拼第一代（GET）按集取流接口地址；参数不合法返回空串。
func hgPlayAPIURL(base, sourceID string, episode int) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	sourceID = strings.Trim(strings.TrimSpace(sourceID), "/")
	if base == "" || sourceID == "" || episode <= 0 {
		return ""
	}
	return base + fmt.Sprintf(hgPlayAPIPath, url.PathEscape(sourceID), episode)
}

// hgPlaybackAPIURL 拼第二代（POST）按集取流接口地址；参数不合法返回空串。
func hgPlaybackAPIURL(base, sourceID string, episode int) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	sourceID = strings.Trim(strings.TrimSpace(sourceID), "/")
	if base == "" || sourceID == "" || episode <= 0 {
		return ""
	}
	return base + fmt.Sprintf(hgPlaybackAPIPath, url.PathEscape(sourceID), episode)
}

// hgPlayAPIResponse 只取用得到的字段（第一代 GET 的响应）。
//
// `video_api` / `video_key` / `video_iv` 是站点的「加密取流」新档：目前两个站
// 都恒为空串（2026-12-07 实测），真出现时说明上游又换了一档协议，届时需要按
// video_api 再取一次密文并用 key/iv 解密，不能再指望 video_url。
type hgPlayAPIResponse struct {
	Status int    `json:"status"`
	Msg    string `json:"msg"`
	Data   struct {
		ID        json.Number `json:"id"`
		EpNum     json.Number `json:"ep_num"`
		Duration  json.Number `json:"duration"`
		VideoURL  string      `json:"video_url"`
		VideoHEVC string      `json:"video_url_hevc"`
		VideoAPI  string      `json:"video_api"`
		VideoKey  string      `json:"video_key"`
		VideoIV   string      `json:"video_iv"`
	} `json:"data"`
}

// hgPlaybackAPIResponse 是第二代（POST）的响应形态。
type hgPlaybackAPIResponse struct {
	Status int    `json:"status"`
	Msg    string `json:"msg"`
	Data   struct {
		Streams struct {
			Main string `json:"main"`
			HEVC string `json:"hevc"`
		} `json:"streams"`
	} `json:"data"`
}

// fetchHgPlayURL 请求第一代（GET）取流接口，返回可直接播放的地址（拿不到返回空串）。
//
// 失败一律返回空串而不是 error：调用方都有页面解析兜底，这里只当"更快更准的
// 首选路径"，不该因为它挂了就让整条播放链失败。
//
// 整条请求（含黄果AI 的多镜像竞速）用 8 秒硬预算：接口不可用时不能把
// "先探接口、再抓页面"叠成十几秒，用户看到的会是长时间转圈。
func (d *Downloader) fetchHgPlayURL(ctx context.Context, base, sourceID string, episode int, referer string) string {
	endpoint := hgPlayAPIURL(base, sourceID, episode)
	if endpoint == "" {
		return ""
	}
	apiCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	body, err := d.fetchProviderText(apiCtx, endpoint, firstNonEmpty(referer, base+"/"))
	if err != nil {
		return ""
	}
	return parseHgPlayURL(body, endpoint)
}

// fetchHgPlaybackStreams 请求第二代（POST）取流接口。
//
// 只打当前基址、不铺镜像竞速：这是个 POST，竞速要重放请求体，收益不值；
// 基址已经是配置/镜像缓存挑出来的那个。失败照样返回空串，交给上层兜底。
func (d *Downloader) fetchHgPlaybackStreams(ctx context.Context, base, sourceID string, episode int, referer string) string {
	endpoint := hgPlaybackAPIURL(base, sourceID, episode)
	if endpoint == "" {
		return ""
	}
	apiCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	body, err := d.postProviderJSON(apiCtx, endpoint, firstNonEmpty(referer, base+"/"), "{}")
	if err != nil {
		return ""
	}
	return parseHgPlaybackStreams(body, endpoint)
}

// fetchHgPlayMedia 两代接口依次尝试，返回可直接播放的地址（都拿不到返回空串）。
//
// 顺序是「先 GET 后 POST」：51 只认 GET（POST 回 404，一次空请求代价很小），
// 黄果AI 的 GET 会回一个 video_url 为空的壳，真正的地址在 POST 里。
func (d *Downloader) fetchHgPlayMedia(ctx context.Context, base, sourceID string, episode int, referer string) string {
	if media := d.fetchHgPlayURL(ctx, base, sourceID, episode, referer); media != "" {
		return media
	}
	return d.fetchHgPlaybackStreams(ctx, base, sourceID, episode, referer)
}

// huangguoAIPlayBases 返回黄果AI 按集取流接口要依次尝试的基址。
//
// 取流接口（fetchHgPlayMedia）是单地址请求、不走多候选竞速，基址错了就是
// 「详情能打开、点播放取不到地址」。顺序：
//  1. 当前基址（providerBaseURL：本进程竞速成功域名 → 远程配置 → 内置首条）；
//  2. 内置线路池第一条（远程配置缓存还停留在旧域名时兜住，比如刚换代、配置
//     还没刷新的那一小时）。
//
// 去重并只保留合法 origin；基址不可用时该级直接跳过。
func (d *Downloader) huangguoAIPlayBases() []string {
	var bases []string
	seen := map[string]bool{}
	add := func(raw string) {
		origin := validProviderMirrorOrigin(raw)
		if origin == "" || seen[origin] {
			return
		}
		seen[origin] = true
		bases = append(bases, origin)
	}
	add(d.providerBaseURL(sourceHuangguoAI))
	if len(huangguoAIBaseMirrors) > 0 {
		add(huangguoAIBaseMirrors[0])
	}
	return bases
}

// parseHgPlayURL 解析第一代（GET）取流接口的响应。
func parseHgPlayURL(body, endpoint string) string {
	body = strings.TrimSpace(body)
	if body == "" || !strings.HasPrefix(body, "{") {
		return ""
	}
	var payload hgPlayAPIResponse
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		return ""
	}
	if payload.Status != 0 && payload.Status != 1 {
		return ""
	}
	if media := normalizeProviderMediaURL(endpoint, strings.TrimSpace(payload.Data.VideoURL)); media != "" {
		return media
	}
	// HEVC 单独一档时优先用它（码率更低、兼容 hvc1）；两个都空就是真的没有。
	return normalizeProviderMediaURL(endpoint, strings.TrimSpace(payload.Data.VideoHEVC))
}

// parseHgPlaybackStreams 解析第二代（POST）取流接口的响应。
func parseHgPlaybackStreams(body, endpoint string) string {
	body = strings.TrimSpace(body)
	if body == "" || !strings.HasPrefix(body, "{") {
		return ""
	}
	var payload hgPlaybackAPIResponse
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		return ""
	}
	if payload.Status != 0 && payload.Status != 1 {
		return ""
	}
	if media := normalizeProviderMediaURL(endpoint, strings.TrimSpace(payload.Data.Streams.Main)); media != "" {
		return media
	}
	return normalizeProviderMediaURL(endpoint, strings.TrimSpace(payload.Data.Streams.HEVC))
}

// postProviderJSON 向站源发一次 POST（JSON body），返回响应正文。
//
// 站点把第二代取流接口做成了 POST，而现有的 fetchProviderText 只发 GET，
// 所以这里补一条最小实现：只做一次请求、只认 2xx，其余一律返回 error。
func (d *Downloader) postProviderJSON(ctx context.Context, endpoint, referer, payload string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9")
	if parsed, parseErr := url.Parse(endpoint); parseErr == nil && parsed.Host != "" {
		req.Header.Set("Origin", parsed.Scheme+"://"+parsed.Host)
	}
	req.Header.Set("Referer", referer)
	resp, err := d.doCatalogRequestWithTimeout(req, 8*time.Second)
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
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return string(body), nil
}

// hgPlayEpisodeNumber 把章节里的集号归一成接口要的 1 基集号。
func hgPlayEpisodeNumber(chapter Chapter, fallback int) int {
	if raw := strings.TrimSpace(chapter.EpisodeString(fallback)); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	if fallback > 0 {
		return fallback
	}
	return 1
}
