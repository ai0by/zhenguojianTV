package core

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"
)

type nativeStreamAsset struct {
	address     string
	alternates  []string
	data        []byte
	contentType string
	total       int64
	etag        string
	modified    string
	// source 是这条分片所属站源，写进磁盘缓存的 meta。
	// 0.8.36 起「清除该站源本机数据」靠它精确删文件；只有预缓存写入，
	// 播放时临时预热的分片不落盘，所以不需要在每条播放路径上传播。
	source string
}

type nativeStreamSession struct {
	credentials *providerMediaCredentials
	mu          sync.Mutex
	assets      map[string]nativeStreamAsset
	referer     string
	key         []byte
	ctx         context.Context
	cancel      context.CancelFunc
	lastUsed    time.Time
	// serves 是播放器来拉过的请求次数（0.8.13）；inflightServes 是此刻仍在
	// 传输中的请求数（0.9.4）。
	//
	// 只用来区分"会话建好了但没人用"与"正在播"：`lastUsed` 在创建时就等于
	// `now`，光看它没法判断一个刚建的会话是不是马上要播；
	// 而 `serves == 0` 说明播放器一次都没来取过，可以放心回收。
	//
	// inflightServes 必须单独算：长视频（整集 MP4）一次 Range 请求可能持续
	// 几分钟，`lastUsed` 只在请求开始时刷新，超过 2 分钟后这个正在播的会话
	// 就不再算"热"，后台预缓存一挤就被 `cancel()` 掐断，表现正是"看着看着
	// 突然卡住"。
	serves         int64
	inflightServes int
	// pinnedAt 是预载钉住时刻（切集死集修复）：预载的下一集会话播放器
	// 还没来拉过（serves==0），旧淘汰规则恰好优先淘汰它，后台预缓存
	// 一挤就把下一集准备结果作废，Dart 却仍拿旧 plan 切过去打到 410，
	// 表现为有弹幕/时长就是不播，滑回仍命中坏 plan，重启才好。
	// 钉住后 5 分钟内（与 Dart 预载槽有效期一致）视为热会话不淘汰。
	pinnedAt time.Time
	// source 是站源 id；森林（senlin）走长视频策略，见 app_senlin_playback.go。
	source string
	// segments 是媒体播放列表的分片上游地址顺序表（仅 senlin 记录），
	// segmentIndex 反查当前请求的是第几片，windowStart/windowEnd 是
	// 当前预取窗口，inflight 是在途下载表（singleflight 去重，
	// 预取与播放器请求共享同一份下载，见 app_senlin_playback.go），
	// serveActive 是播放器在途分片请求数，预取据此让路。
	segments     []string
	segmentIndex map[string]int
	windowStart  int
	windowEnd    int
	inflight     map[string]*senlinInflight
	serveActive  int
	// senlinWaiters 是正在等 singleflight 共享结果的播放器请求数，
	// 不计入预取让路（否则等待方会挡住自己等的那份预取）。
	senlinWaiters int
	senlinStats   senlinPlaybackStats
}

// nativeHot 判断某个 stream 会话是不是"正在被播放器使用"。
//
// 判定条件：播放器至少来拉过一次分片，且最近 [window] 内还有请求。
// 这类会话**不能**被上限回收 —— `cancel()` 会当场掐断它的上游请求，
// 播放器随后请求分片会拿到 410「播放已结束」，表现就是"看着看着卡住，
// 退出再进才好"。
func (stream *nativeStreamServer) nativeHot(token string, window time.Duration) bool {
	if stream == nil || token == "" {
		return false
	}
	stream.mu.Lock()
	defer stream.mu.Unlock()
	session := stream.sessions[token]
	if session == nil {
		return false
	}
	if !session.pinnedAt.IsZero() && time.Since(session.pinnedAt) < nativePreloadPinWindow {
		return true
	}
	if session.inflightServes > 0 {
		return true
	}
	return session.serves > 0 && time.Since(session.lastUsed) < window
}

// nativePreloadPinWindow 是预载会话的防淘汰窗口，与 Dart 预载槽 5 分钟
// 有效期一致；过期后恢复普通淘汰，避免死会话长期占池。
const nativePreloadPinWindow = 5 * time.Minute

// nativePin 把预载会话钉住：下一集已准备好就不能被后台会话挤掉。
func (stream *nativeStreamServer) nativePin(token string) {
	if stream == nil || token == "" {
		return
	}
	stream.mu.Lock()
	if session := stream.sessions[token]; session != nil {
		session.pinnedAt = time.Now()
		session.lastUsed = time.Now()
	}
	stream.mu.Unlock()
}

type nativeStreamServer struct {
	mu         sync.Mutex
	downloader *Downloader
	address    string
	sessions   map[string]*nativeStreamSession
	server     *http.Server
	// 分片级磁盘缓存（0.8.12），跨播放会话共享，见 `app_media_cache.go`。
	media *nativeMediaCache
}

func (stream *nativeStreamServer) nativeRequest(request *http.Request) (*http.Response, error) {
	client := *stream.downloader.client
	client.Timeout = 0
	return stream.downloader.doMediaRequestWithClient(request, &client)
}

// nativeFetchAsset 按域名覆盖数组逐个试：首选失败（网络错误或非
// 200/206）换下一个域名同路径重试，全部失败返回最后一个 HTTP 响应
// （无响应时返回错误）。播放、预载、预缓存共用。
func (stream *nativeStreamServer) nativeFetchAsset(ctx context.Context, session *nativeStreamSession, asset nativeStreamAsset, method string, headers map[string]string) (*http.Response, error) {
	addresses := append([]string{asset.address}, asset.alternates...)
	var lastResponse *http.Response
	var lastErr error
	for _, address := range addresses {
		if ctx.Err() != nil {
			break
		}
		upstream, err := http.NewRequestWithContext(ctx, method, address, nil)
		if err != nil {
			lastErr = err
			continue
		}
		upstream.Header.Set("User-Agent", userAgent)
		if session != nil && session.referer != "" {
			upstream.Header.Set("Referer", session.referer)
		}
		for name, value := range headers {
			upstream.Header.Set(name, value)
		}
		response, err := stream.nativeRequest(upstream)
		if err != nil {
			lastErr = err
			continue
		}
		if response.StatusCode == http.StatusOK || response.StatusCode == http.StatusPartialContent {
			if lastResponse != nil {
				lastResponse.Body.Close()
			}
			return response, nil
		}
		if lastResponse != nil {
			lastResponse.Body.Close()
		}
		lastResponse = response
	}
	if lastResponse != nil {
		return lastResponse, nil
	}
	if lastErr == nil {
		lastErr = errors.New("媒体地址无效")
	}
	return nil, lastErr
}

var nativePlaylistURI = regexp.MustCompile(`URI="([^"]+)"`)

// newNativeStreamServer 起一个本机流代理。
//
// `caches` 可选：传引擎级的分片缓存（0.8.12），让预缓存与播放共用同一份
// 磁盘索引。不传时按 `d.cfg.dataDir` 自建一份（单测路径）。
func newNativeStreamServer(d *Downloader, caches ...*nativeMediaCache) (*nativeStreamServer, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, errors.New("无法初始化本机播放器")
	}
	stream := &nativeStreamServer{downloader: d, address: "http://" + listener.Addr().String(), sessions: map[string]*nativeStreamSession{}}
	for _, cache := range caches {
		if cache != nil {
			stream.media = cache
		}
	}
	if stream.media == nil && d != nil {
		stream.media = newNativeMediaCache(d.cfg.dataDir)
	}
	server := &http.Server{Handler: http.HandlerFunc(stream.nativeServe), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16384}
	stream.server = server
	go func() { _ = server.Serve(listener) }()
	return stream, nil
}

func (stream *nativeStreamServer) nativeOpen(media providerMedia) (string, string) {
	tokenBytes := make([]byte, 24)
	if _, err := rand.Read(tokenBytes); err != nil {
		panic(err)
	}
	token := hex.EncodeToString(tokenBytes)
	ctx, cancel := context.WithCancel(providerMediaContext(context.Background(), media.credentials))
	source := canonicalProviderSource(media.Source)
	if source == "" {
		source = providerSourceForURL(media.Referer)
	}
	session := &nativeStreamSession{assets: map[string]nativeStreamAsset{}, referer: media.Referer, key: media.HLSKey, ctx: ctx, cancel: cancel, lastUsed: time.Now(), credentials: media.credentials, source: source, segmentIndex: map[string]int{}, inflight: map[string]*senlinInflight{}}
	stream.mu.Lock()
	for id, old := range stream.sessions {
		if old.inflightServes > 0 {
			continue
		}
		if time.Since(old.lastUsed) > 10*time.Minute {
			old.cancel()
			delete(stream.sessions, id)
		}
	}
	// 会话上限只是"防止无限增长"的兜底，**不能淘汰正在播的那一路**。
	//
	// 0.8.12 首版按 `lastUsed` 挑最老的淘汰，但没排除"仍在使用"的会话：
	// 预缓存会额外开会话，很容易把数量顶到上限，一旦被淘汰的是用户正在看的
	// 那一路，`session.cancel()` 会当场掐断它的上游请求，播放器随后请求分片
	// 拿到 410「播放已结束」→ 卡住，退出再进才好。
	//
	// 现在只淘汰"播放器一次都没来拉过、或已闲置 2 分钟"的会话
	// （判定口径见 `nativeHot`）；全都在用就允许临时超一点。
	if len(stream.sessions) >= 12 {
		victim := ""
		for id, old := range stream.sessions {
			if old.inflightServes > 0 {
				continue
			}
			if !old.pinnedAt.IsZero() && time.Since(old.pinnedAt) < nativePreloadPinWindow {
				continue
			}
			if old.serves > 0 && time.Since(old.lastUsed) < 2*time.Minute {
				continue
			}
			if victim == "" || old.lastUsed.Before(stream.sessions[victim].lastUsed) {
				victim = id
			}
		}
		if victim != "" {
			stream.sessions[victim].cancel()
			delete(stream.sessions, victim)
		}
	}
	stream.sessions[token] = session
	stream.mu.Unlock()
	candidates := domainOverrideURLs(source, domainRewritePlay, media.URL)
	entry := nativeStreamAsset{address: candidates[0], alternates: candidates[1:], contentType: "video/mp4"}
	if parsed, err := url.Parse(media.URL); err == nil && strings.HasSuffix(strings.ToLower(parsed.Path), ".m3u8") {
		entry.contentType = "application/vnd.apple.mpegurl"
	}
	if media.Playlist != "" {
		entry.data = []byte(media.Playlist)
		entry.contentType = "application/vnd.apple.mpegurl"
	}
	return stream.nativeAsset(token, session, entry), token
}

func (stream *nativeStreamServer) nativeRelease(token string) {
	stream.mu.Lock()
	if session := stream.sessions[token]; session != nil {
		session.cancel()
		delete(stream.sessions, token)
	}
	stream.mu.Unlock()
}

func (stream *nativeStreamServer) nativeAsset(token string, session *nativeStreamSession, asset nativeStreamAsset) string {
	digest := sha256.Sum256([]byte(asset.address + "\x00" + asset.contentType))
	extension := ".ts"
	if parsed, err := url.Parse(asset.address); err == nil {
		switch candidate := strings.ToLower(path.Ext(parsed.Path)); candidate {
		case ".m3u8", ".ts", ".m4s", ".mp4", ".aac", ".m4a", ".mp3", ".vtt", ".webvtt", ".key":
			extension = candidate
		}
	}
	switch asset.contentType {
	case "application/vnd.apple.mpegurl":
		extension = ".m3u8"
	case "application/octet-stream":
		extension = ".key"
	case "video/mp4":
		extension = ".mp4"
	}
	id := hex.EncodeToString(digest[:12]) + extension
	session.mu.Lock()
	if previous, found := session.assets[id]; !found || len(previous.data) == 0 || len(asset.data) > 0 {
		session.assets[id] = asset
	}
	session.mu.Unlock()
	return stream.address + "/" + token + "/" + id
}

func (stream *nativeStreamServer) nativeRewrite(token string, session *nativeStreamSession, body, base string) (string, error) {
	if isLongVideoSource(session.source) {
		body = stripSenlinSpliceSegments(body)
	}
	isMediaPlaylist := strings.Contains(body, "#EXTINF:")
	var segments []string
	var output []string
	nextPlaylist := false
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		text := strings.TrimSpace(line)
		rewrite := func(reference string, key bool, contentType string) string {
			if strings.HasPrefix(reference, "data:") {
				return reference
			}
			parsed, err := url.Parse(base)
			if err != nil {
				return ""
			}
			relative, err := url.Parse(reference)
			if err != nil {
				return ""
			}
			address := parsed.ResolveReference(relative).String()
			candidates := domainOverrideURLs(session.source, domainRewritePlay, address)
			if !isProviderHTTPMediaURL(candidates[0]) {
				return ""
			}
			asset := nativeStreamAsset{address: candidates[0], alternates: candidates[1:], contentType: contentType}
			if key && len(session.key) == 16 {
				asset.data = append([]byte{}, session.key...)
				asset.contentType = "application/octet-stream"
			}
			return stream.nativeAsset(token, session, asset)
		}
		if text != "" && !strings.HasPrefix(text, "#") {
			contentType := ""
			if nextPlaylist {
				contentType = "application/vnd.apple.mpegurl"
			}
			if isLongVideoSource(session.source) && isMediaPlaylist && !nextPlaylist {
				if parsedBase, err := url.Parse(base); err == nil {
					if relative, err := url.Parse(text); err == nil {
						segments = append(segments, parsedBase.ResolveReference(relative).String())
					}
				}
			}
			line = rewrite(text, false, contentType)
			nextPlaylist = false
			if line == "" {
				return "", errors.New("播放列表中的媒体地址无效")
			}
		} else if strings.Contains(text, "URI=") {
			invalid := false
			line = nativePlaylistURI.ReplaceAllStringFunc(line, func(match string) string {
				reference := nativePlaylistURI.FindStringSubmatch(match)[1]
				key := strings.HasPrefix(text, "#EXT-X-KEY:") || strings.HasPrefix(text, "#EXT-X-SESSION-KEY:")
				contentType := ""
				switch {
				case key:
					contentType = "application/octet-stream"
				case strings.HasPrefix(text, "#EXT-X-MAP:"):
					contentType = "video/mp4"
				case strings.HasPrefix(text, "#EXT-X-MEDIA:"), strings.HasPrefix(text, "#EXT-X-I-FRAME-STREAM-INF:"), strings.HasPrefix(text, "#EXT-X-RENDITION-REPORT:"):
					contentType = "application/vnd.apple.mpegurl"
				}
				updated := rewrite(reference, key, contentType)
				if updated == "" {
					invalid = true
				}
				return "URI=\"" + updated + "\""
			})
			if invalid {
				return "", errors.New("播放列表中的附属地址无效")
			}
		}
		if strings.HasPrefix(text, "#EXT-X-STREAM-INF:") {
			nextPlaylist = true
		}
		output = append(output, line)
	}
	if len(segments) > 0 {
		session.mu.Lock()
		if len(session.segments) != len(segments) ||
			session.segments[0] != segments[0] ||
			session.segments[len(session.segments)-1] != segments[len(segments)-1] {
			session.segments = segments
			session.segmentIndex = make(map[string]int, len(segments))
			for index, address := range segments {
				if _, exists := session.segmentIndex[address]; !exists {
					session.segmentIndex[address] = index
				}
			}
			session.windowStart = 0
			session.windowEnd = 0
		}
		session.mu.Unlock()
	}
	return strings.Join(output, "\n"), nil
}

// looksLikePlaylist 只看正文开头的 #EXTM3U 标记，用来补 Content-Type 判不出来的
// m3u8。传入的可以是完整正文，也可以只是预读到的前若干字节。
func looksLikePlaylist(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	text := strings.TrimSpace(strings.TrimPrefix(string(data), "\ufeff"))
	return strings.HasPrefix(text, "#EXTM3U")
}

// nativeServeCached 直接把磁盘缓存的分片回给播放器。
//
// 用 `http.ServeContent` 是因为它已经处理好 Range / HEAD / Content-Length
// —— 播放器切集时会先发 Range 探测，自己手写容易漏。
func (stream *nativeStreamServer) nativeServeCached(writer http.ResponseWriter, request *http.Request, asset nativeStreamAsset) {
	writer.Header().Set("Content-Type", asset.contentType)
	if asset.etag != "" {
		writer.Header().Set("ETag", asset.etag)
	}
	http.ServeContent(writer, request, "", time.Time{}, bytes.NewReader(asset.data))
}

func (stream *nativeStreamServer) nativeServe(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet && request.Method != http.MethodHead {
		writer.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	parts := strings.Split(strings.Trim(request.URL.Path, "/"), "/")
	if len(parts) != 2 {
		http.NotFound(writer, request)
		return
	}
	stream.mu.Lock()
	session := stream.sessions[parts[0]]
	if session != nil {
		session.lastUsed = time.Now()
		session.serves++
		session.inflightServes++
	}
	stream.mu.Unlock()
	if session == nil {
		http.Error(writer, "播放已结束", http.StatusGone)
		return
	}
	// 0.9.4：请求结束前都算"在播"，并且结束也刷新 lastUsed —— 长视频单次
	// Range 请求可能持续数分钟，旧逻辑只按请求开始时间算热度，过了 2 分钟
	// 就会被后台预缓存顶掉（session.cancel 当场掐断上游流）。
	defer func() {
		stream.mu.Lock()
		if session.inflightServes > 0 {
			session.inflightServes--
		}
		session.lastUsed = time.Now()
		stream.mu.Unlock()
	}()
	session.mu.Lock()
	asset, found := session.assets[parts[1]]
	session.mu.Unlock()
	if !found {
		http.NotFound(writer, request)
		return
	}
	senlinSegmentIndex := -1
	if isLongVideoSource(session.source) && request.Method == http.MethodGet {
		session.mu.Lock()
		index, isSegment := session.segmentIndex[asset.address]
		if isSegment {
			senlinSegmentIndex = index
			session.serveActive++
		}
		session.mu.Unlock()
		if isSegment {
			defer func() {
				session.mu.Lock()
				session.serveActive--
				session.mu.Unlock()
			}()
			stream.senlinPrefetchWindow(session, index)
		}
	}
	ctx, cancel := context.WithCancel(providerMediaContext(request.Context(), session.credentials))
	defer cancel()
	stop := context.AfterFunc(session.ctx, cancel)
	defer stop()
	writer.Header().Set("Cache-Control", "no-store")
	// 0.8.12：预缓存过的分片直接走磁盘，不再等上游。
	//
	// 只在这一处读缓存、**不在播放路径上写缓存** —— 写缓存全部由
	// `precache` / `prefetch` 后台完成，播放热路径保持原样，风险最小。
	//
	// 命中后**不回填 `session.assets`**：那样一整集的分片会常驻内存
	// （30 段 × 2MB = 60MB/会话），电视盒子上很容易被系统回收。
	//
	// 0.8.13：条件从"内存里没有正文"放宽到"内存里没有**完整**正文"。
	// `preload` 预热进来的是前 4MB 前缀（`total > len(data)`），
	// 旧条件会把它当成"已有数据"、跳过磁盘缓存，于是开头几段明明已经
	// 预缓存好了，播放时仍要走 `nativeServePrefix` 去上游续读。
	if len(asset.data) == 0 || asset.total > int64(len(asset.data)) {
		if cached, ok := stream.media.load(asset.address); ok {
			stream.nativeServeCached(writer, request, cached)
			return
		}
	}
	if len(asset.data) > 0 && asset.total > int64(len(asset.data)) {
		if stream.nativeServePrefix(ctx, writer, request, session, asset) {
			return
		}
		asset.data = nil
	}
	if len(asset.data) > 0 {
		if strings.Contains(asset.contentType, "mpegurl") || looksLikePlaylist(asset.data) {
			body, err := stream.nativeRewrite(parts[0], session, string(asset.data), asset.address)
			if err != nil {
				http.Error(writer, err.Error(), http.StatusBadGateway)
				return
			}
			writer.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			if request.Method == http.MethodGet {
				_, _ = io.WriteString(writer, body)
			}
		} else {
			writer.Header().Set("Content-Type", asset.contentType)
			if asset.etag != "" {
				writer.Header().Set("ETag", asset.etag)
			}
			http.ServeContent(writer, request, parts[1], time.Time{}, bytes.NewReader(asset.data))
		}
		return
	}
	// 森林 singleflight：播放器请求的分片若正在被预取（或另一路
	// 播放器请求）下载，共享同一份结果，不再重复拉上游——rc.3
	// 两套向前下载无去重、重复下载抢带宽是实测更慢的主因。
	// 自己成为 leader 时注册在途表，预取遇到会跳过/等待；
	// leader 结果经 defer 回填，失败时等待方回落自行下载。
	var senlinLeader *senlinInflight
	var senlinLeaderAsset nativeStreamAsset
	senlinLeaderOK := false
	if senlinSegmentIndex >= 0 {
		for attempt := 0; attempt < 2 && senlinLeader == nil; attempt++ {
			call, leader := session.senlinBeginFetch(asset.address, senlinSegmentIndex, false)
			if leader {
				senlinLeader = call
				defer func() {
					session.senlinFinishFetch(asset.address, senlinLeader, senlinLeaderAsset, senlinLeaderOK)
				}()
				break
			}
			session.mu.Lock()
			session.senlinWaiters++
			session.mu.Unlock()
			select {
			case <-call.done:
			case <-ctx.Done():
				session.mu.Lock()
				session.senlinWaiters--
				session.mu.Unlock()
				return
			}
			session.mu.Lock()
			session.senlinWaiters--
			session.mu.Unlock()
			if call.ok && len(call.asset.data) > 0 {
				session.mu.Lock()
				session.senlinStats.dedupHits++
				session.senlinStats.dedupBytesAvoided += int64(len(call.asset.data))
				hits, avoided := session.senlinStats.dedupHits, session.senlinStats.dedupBytesAvoided
				session.mu.Unlock()
				log.Printf("senlin singleflight hit index=%d bytes=%d totalHits=%d totalAvoided=%d",
					senlinSegmentIndex, len(call.asset.data), hits, avoided)
				stream.nativeServeCached(writer, request, call.asset)
				return
			}
			// leader 失败/被 seek 取消：下一轮尝试自己当 leader。
		}
	}
	headers := map[string]string{}
	for _, name := range []string{"Range", "If-Range"} {
		if value := request.Header.Get(name); value != "" {
			headers[name] = value
		}
	}
	response, err := stream.nativeFetchAsset(ctx, session, asset, request.Method, headers)
	if err != nil {
		http.Error(writer, "读取媒体失败，请重试", http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusPartialContent {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
		err := stream.downloader.catalogResponseError(response.Request, response, body)
		http.Error(writer, err.Error(), response.StatusCode)
		return
	}
	contentType := strings.ToLower(response.Header.Get("Content-Type"))
	finalURL, _ := url.Parse(asset.address)
	if response.Request != nil && response.Request.URL != nil {
		finalURL = response.Request.URL
	}
	playlistHint := strings.Contains(asset.contentType, "mpegurl") || strings.Contains(contentType, "mpegurl") || strings.HasSuffix(strings.ToLower(finalURL.Path), ".m3u8")
	// 上游镜像常把 m3u8 以 application/octet-stream 返回、地址也不带扩展名，
	// 只靠 Content-Type / 后缀会漏判。漏判后相对分片地址不会被改写成代理地址，
	// 播放会直接断，所以这里再嗅探正文开头的 #EXTM3U 标记。
	var buffered *bufio.Reader
	if request.Method == http.MethodGet {
		buffered = bufio.NewReaderSize(response.Body, 64<<10)
		if head, _ := buffered.Peek(64); looksLikePlaylist(head) {
			playlistHint = true
		}
	}
	if playlistHint && request.Method == http.MethodHead {
		writer.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		writer.WriteHeader(http.StatusOK)
		return
	}
	if playlistHint && request.Method == http.MethodGet {
		body, err := io.ReadAll(io.LimitReader(buffered, 4<<20+1))
		if err != nil || len(body) > 4<<20 {
			http.Error(writer, "播放列表过大或读取失败", http.StatusBadGateway)
			return
		}
		text := strings.TrimSpace(strings.TrimPrefix(string(body), "\ufeff"))
		if !strings.HasPrefix(text, "#EXTM3U") {
			http.Error(writer, "播放列表无效", http.StatusBadGateway)
			return
		}
		rewritten, err := stream.nativeRewrite(parts[0], session, text, finalURL.String())
		if err != nil {
			http.Error(writer, err.Error(), http.StatusBadGateway)
			return
		}
		writer.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		_, _ = io.WriteString(writer, rewritten)
		return
	}
	for _, name := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified"} {
		if value := response.Header.Get(name); value != "" {
			writer.Header().Set(name, value)
		}
	}
	writer.WriteHeader(response.StatusCode)
	if request.Method == http.MethodGet {
		// buffered 已预读过开头，必须从它继续读，否则会丢字节。
		body := io.Reader(response.Body)
		if buffered != nil {
			body = buffered
		}
		// 森林长视频：播放时下载的完整分片顺手落盘，拖回去命中缓存。
		// 只收 200 全量响应（Range 片段不存），超上限放弃捕获不影响播放。
		if isLongVideoSource(session.source) &&
			response.StatusCode == http.StatusOK &&
			request.Header.Get("Range") == "" {
			capture := &senlinCaptureWriter{limit: nativeMediaAssetMaxBytes}
			_, copyErr := io.Copy(io.MultiWriter(writer, capture), body)
			if copyErr == nil && !capture.overflow && len(capture.data) > 0 {
				stored := asset
				stored.data = capture.data
				stored.total = int64(len(capture.data))
				stored.source = session.source
				if stored.contentType == "" {
					stored.contentType = contentType
				}
				if stored.contentType == "" {
					stored.contentType = "video/mp2t"
				}
				senlinLeaderAsset = stored
				senlinLeaderOK = true
				go stream.media.store(stored)
			}
			return
		}
		_, _ = io.Copy(writer, body)
	}
}

// senlinCaptureWriter 在流式回传的同时留一份分片副本用于落盘，超限即放弃。
type senlinCaptureWriter struct {
	data     []byte
	limit    int
	overflow bool
}

func (capture *senlinCaptureWriter) Write(chunk []byte) (int, error) {
	if !capture.overflow {
		if len(capture.data)+len(chunk) > capture.limit {
			capture.overflow = true
			capture.data = nil
		} else {
			capture.data = append(capture.data, chunk...)
		}
	}
	return len(chunk), nil
}
