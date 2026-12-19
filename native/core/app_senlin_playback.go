package core

import (
	"context"
	"strings"
	"sync"
)

// 森林资源长视频播放策略（站源级试行）。
//
// 森林是单集长视频（可达 3 小时、1.5~3.4Mbps 单码率），与短剧的
// 「预缓存下一集」模型完全不匹配：当前集不落盘、缓冲只有 2MB、
// seek 后串行重下分片，实测手机上几乎放不了，而网页 hls.js
// 向前缓冲约 30 秒就很流畅。这里只对 senlin 生效三件事：
//  1. 剥离头尾拼接的异源分片（路径含 9622kb，约 27 秒高码率），
//     起播少下约 10MB，时长与进度映射也更准；
//  2. 当前集窗口预取：播放/seek 到哪，就并行预取其后约 16 个
//     分片（约 48 秒）落盘，隐藏 CDN 每片的高 TTFB；
//  3. 播放时下载过的分片顺手落盘（见 app_stream.go），拖回去
//     命中磁盘缓存。总量由分片缓存的 LRU 上限封顶淘汰。
const (
	senlinSpliceMarker      = "9622kb"
	senlinWindowSegments    = 16
	senlinPrefetchParallel  = 3
	senlinWindowRefillSlack = 8
)

// stripSenlinSpliceSegments 剔除播放列表里拼接的异源分片。
//
// 只删分片行与其 EXTINF / PROGRAM-DATE-TIME；EXT-X-KEY、
// EXT-X-MAP、DISCONTINUITY 保留——密钥状态必须延续到后续正片，
// 多一个 discontinuity 对播放器无害。删完若一条正片都不剩，
// 返回原列表，避免把能播的流改成空列表。
func stripSenlinSpliceSegments(body string) string {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	var output []string
	var pending []string
	kept, dropped := 0, 0
	flushPending := func(keepSegment bool) {
		for _, line := range pending {
			text := strings.TrimSpace(line)
			if !keepSegment &&
				(strings.HasPrefix(text, "#EXTINF:") ||
					strings.HasPrefix(text, "#EXT-X-PROGRAM-DATE-TIME:")) {
				continue
			}
			output = append(output, line)
		}
		pending = nil
	}
	for _, line := range lines {
		text := strings.TrimSpace(line)
		if text == "" || strings.HasPrefix(text, "#") {
			// 头部标签（EXTM3U / TARGETDURATION / PLAYLIST-TYPE 等）
			// 在第一个分片前直接输出；分片前的标签先攒着，
			// 等看到分片行再决定去留。
			if kept == 0 && dropped == 0 && len(pending) == 0 &&
				!strings.HasPrefix(text, "#EXTINF:") &&
				!strings.HasPrefix(text, "#EXT-X-KEY:") &&
				!strings.HasPrefix(text, "#EXT-X-MAP:") &&
				!strings.HasPrefix(text, "#EXT-X-DISCONTINUITY") {
				output = append(output, line)
				continue
			}
			pending = append(pending, line)
			continue
		}
		if strings.Contains(text, senlinSpliceMarker) {
			dropped++
			flushPending(false)
			continue
		}
		kept++
		flushPending(true)
		output = append(output, line)
	}
	// 尾部标签（ENDLIST 等）照常输出。
	output = append(output, pending...)
	if dropped == 0 || kept == 0 {
		return body
	}
	return strings.Join(output, "\n")
}

// senlinPrefetchWindow 并行预取 start 之后一个窗口的分片落盘。
//
// 播放器请求到第 i 片时调用（i 为当前片，预取 i+1 起）；
// 播放列表刚下发时以 start=-1 调用，预取开头窗口。
// 窗口还够用（距窗口尾 > slack）时直接返回，避免每片都触发；
// seek 到远处时 start 超出旧窗口，自然开新窗口。
// 在途分片去重，已落盘的跳过；会话释放（离开播放页）即停。
func (stream *nativeStreamServer) senlinPrefetchWindow(session *nativeStreamSession, start int) {
	if stream == nil || session == nil || session.source != sourceSenlin {
		return
	}
	session.mu.Lock()
	if start+senlinWindowRefillSlack < session.windowEnd {
		session.mu.Unlock()
		return
	}
	end := start + 1 + senlinWindowSegments
	if end > len(session.segments) {
		end = len(session.segments)
	}
	if end > session.windowEnd {
		session.windowEnd = end
	}
	var targets []string
	for index := start + 1; index < end; index++ {
		if index < 0 {
			continue
		}
		address := session.segments[index]
		if session.prefetching[address] {
			continue
		}
		session.prefetching[address] = true
		targets = append(targets, address)
	}
	session.mu.Unlock()
	if len(targets) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithCancel(session.ctx)
		defer cancel()
		jobs := make(chan string)
		var workers sync.WaitGroup
		for range senlinPrefetchParallel {
			workers.Add(1)
			go func() {
				defer workers.Done()
				for address := range jobs {
					func() {
						defer func() {
							session.mu.Lock()
							delete(session.prefetching, address)
							session.mu.Unlock()
						}()
						if stream.media.has(address) {
							return
						}
						asset, _, ok := stream.nativeFetchFull(ctx, session, nativeStreamAsset{address: address})
						if !ok {
							return
						}
						asset.source = sourceSenlin
						stream.media.store(asset)
					}()
				}
			}()
		}
		for _, address := range targets {
			select {
			case jobs <- address:
			case <-ctx.Done():
				close(jobs)
				workers.Wait()
				return
			}
		}
		close(jobs)
		workers.Wait()
	}()
}
