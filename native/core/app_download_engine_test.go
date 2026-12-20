package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type downloadTransportFunc func(*http.Request) (*http.Response, error)

func (fn downloadTransportFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return fn(request)
}

func downloadResponse(request *http.Request, status int, body io.Reader, length int64) *http.Response {
	return &http.Response{
		StatusCode:    status,
		Status:        fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header:        http.Header{},
		Body:          io.NopCloser(body),
		ContentLength: length,
		Request:       request,
	}
}

// rangeResponse 按请求 Range 回 206 切片（探针与分块共用）。
func rangeResponse(request *http.Request, data []byte) (*http.Response, error) {
	rangeHeader := request.Header.Get("Range")
	var start, end int64
	if _, err := fmt.Sscanf(rangeHeader, "bytes=%d-%d", &start, &end); err != nil {
		return downloadResponse(request, http.StatusOK, bytes.NewReader(data), int64(len(data))), nil
	}
	if end >= int64(len(data)) || end < start {
		end = int64(len(data)) - 1
	}
	response := downloadResponse(request, http.StatusPartialContent,
		bytes.NewReader(data[start:end+1]), end-start+1)
	response.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
	response.Header.Set("ETag", `"v1"`)
	return response, nil
}

func parseRangeStart(request *http.Request) int64 {
	var start, end int64
	if _, err := fmt.Sscanf(request.Header.Get("Range"), "bytes=%d-%d", &start, &end); err != nil {
		return -1
	}
	return start
}

func TestDownloadEngineRacesRoutes(t *testing.T) {
	data := []byte(strings.Repeat("fast-route-data ", 1024))
	transport := downloadTransportFunc(func(request *http.Request) (*http.Response, error) {
		if strings.Contains(request.URL.Host, "slow") {
			select {
			case <-request.Context().Done():
				return nil, request.Context().Err()
			case <-time.After(5 * time.Second):
				return downloadResponse(request, http.StatusOK, bytes.NewReader(data), int64(len(data))), nil
			}
		}
		return downloadResponse(request, http.StatusOK, bytes.NewReader(data), int64(len(data))), nil
	})
	engine := newDownloadEngine()
	started := time.Now()
	result, err := engine.download(context.Background(), &http.Client{Transport: transport},
		[]downloadRoute{{Name: "slow", URL: "https://slow.invalid/file"}, {Name: "fast", URL: "https://fast.invalid/file"}},
		downloadOptions{HedgeDelay: 50 * time.Millisecond, ProbeSize: 4096})
	if err != nil {
		t.Fatalf("竞速下载失败：%v", err)
	}
	if result.Route != "fast" || !bytes.Equal(result.Data, data) {
		t.Fatalf("应由快线路胜出：route=%s len=%d", result.Route, len(result.Data))
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("竞速不应等慢线路：%s", elapsed)
	}
}

func TestDownloadEngineChunkedWorkStealing(t *testing.T) {
	data := make([]byte, 4<<20)
	for index := range data {
		data[index] = byte(index % 251)
	}
	var mu sync.Mutex
	startedAt := map[int64]time.Time{}
	chunkZeroDone := make(chan time.Time, 1)
	transport := downloadTransportFunc(func(request *http.Request) (*http.Response, error) {
		start := parseRangeStart(request)
		mu.Lock()
		if _, seen := startedAt[start]; !seen {
			startedAt[start] = time.Now()
		}
		mu.Unlock()
		// 第一块（探针之后的续传请求）故意慢：另一个 worker 应窃取
		// 后面的块先行，而不是陪着一起等。
		if start == 64<<10 {
			time.Sleep(500 * time.Millisecond)
			chunkZeroDone <- time.Now()
		}
		return rangeResponse(request, data)
	})
	var progressMu sync.Mutex
	var progress []int64
	engine := newDownloadEngine()
	result, err := engine.download(context.Background(), &http.Client{Transport: transport},
		[]downloadRoute{{Name: "only", URL: "https://only.invalid/file"}},
		downloadOptions{
			Workers: 2, ChunkSize: 1 << 20, ProbeSize: 64 << 10,
			OnProgress: func(downloaded, total int64) {
				progressMu.Lock()
				progress = append(progress, downloaded)
				progressMu.Unlock()
			},
		})
	if err != nil {
		t.Fatalf("分块下载失败：%v", err)
	}
	if !bytes.Equal(result.Data, data) {
		t.Fatal("分块拼接数据不一致")
	}
	doneAt := <-chunkZeroDone
	mu.Lock()
	defer mu.Unlock()
	for _, chunkStart := range []int64{2 << 20, 3 << 20} {
		at, ok := startedAt[chunkStart]
		if !ok {
			t.Fatalf("分块 %d 没有被请求：%v", chunkStart, startedAt)
		}
		if !at.Before(doneAt) {
			t.Fatalf("工作窃取未发生：分块 %d 在慢块完成后才启动", chunkStart)
		}
	}
	progressMu.Lock()
	defer progressMu.Unlock()
	if len(progress) == 0 || progress[len(progress)-1] != int64(len(data)) {
		t.Fatalf("进度应以总字节收尾：%v", progress)
	}
	for index := 1; index < len(progress); index++ {
		if progress[index] < progress[index-1] {
			t.Fatalf("进度不应倒退：%v", progress)
		}
	}
}

type failingReader struct {
	data []byte
	err  error
}

func (reader *failingReader) Read(buffer []byte) (int, error) {
	if len(reader.data) == 0 {
		return 0, reader.err
	}
	n := copy(buffer, reader.data)
	reader.data = reader.data[n:]
	return n, nil
}

func TestDownloadEngineChunkResume(t *testing.T) {
	data := make([]byte, 2<<20)
	for index := range data {
		data[index] = byte(index % 241)
	}
	var mu sync.Mutex
	var ranges []string
	failedOnce := false
	transport := downloadTransportFunc(func(request *http.Request) (*http.Response, error) {
		mu.Lock()
		ranges = append(ranges, request.Header.Get("Range"))
		shouldFail := !failedOnce && parseRangeStart(request) == 64<<10
		if shouldFail {
			failedOnce = true
		}
		mu.Unlock()
		if shouldFail {
			// 第一块先给 100KB 再断：续传必须从 64K+100K 处接上。
			start := int64(64 << 10)
			end := int64(1<<20) - 1
			response := downloadResponse(request, http.StatusPartialContent,
				&failingReader{data: data[start : start+100<<10], err: errors.New("connection reset")}, end-start+1)
			response.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
			response.Header.Set("ETag", `"v1"`)
			return response, nil
		}
		return rangeResponse(request, data)
	})
	engine := newDownloadEngine()
	result, err := engine.download(context.Background(), &http.Client{Transport: transport},
		[]downloadRoute{{Name: "only", URL: "https://only.invalid/file"}},
		downloadOptions{Workers: 1, ChunkSize: 1 << 20, ProbeSize: 64 << 10})
	if err != nil {
		t.Fatalf("续传下载失败：%v", err)
	}
	if !bytes.Equal(result.Data, data) {
		t.Fatal("续传后数据不一致")
	}
	wantResume := fmt.Sprintf("bytes=%d-%d", (64<<10)+(100<<10), (1<<20)-1)
	mu.Lock()
	defer mu.Unlock()
	found := false
	for _, value := range ranges {
		if value == wantResume {
			found = true
		}
	}
	if !found {
		t.Fatalf("没有从已下偏移续传，期望 %s，实际 %v", wantResume, ranges)
	}
}

func TestDownloadEngineStallKillsDeadRoute(t *testing.T) {
	transport := downloadTransportFunc(func(request *http.Request) (*http.Response, error) {
		body := &blockingReader{ctx: request.Context()}
		return downloadResponse(request, http.StatusOK, body, 1<<20), nil
	})
	engine := newDownloadEngine()
	started := time.Now()
	_, err := engine.download(context.Background(), &http.Client{Transport: transport},
		[]downloadRoute{{Name: "dead", URL: "https://dead.invalid/file"}},
		downloadOptions{ProbeSize: 4096, StallTimeout: 150 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "无数据进展") {
		t.Fatalf("stall 应判死并给出首因：%v", err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("stall 判死太慢：%s", elapsed)
	}
}

type blockingReader struct {
	ctx context.Context
}

func (reader *blockingReader) Read([]byte) (int, error) {
	<-reader.ctx.Done()
	return 0, reader.ctx.Err()
}

type dribbleReader struct {
	chunks int
	delay  time.Duration
}

func (reader *dribbleReader) Read(buffer []byte) (int, error) {
	if reader.chunks == 0 {
		return 0, io.EOF
	}
	reader.chunks--
	time.Sleep(reader.delay)
	buffer[0] = 'x'
	return 1, nil
}

// 慢但持续出字节的下载不能被整请求硬超时掐断：底层 client.Timeout
// 只有 50ms，总耗时 300ms 仍应成功（引擎克隆 client 去掉 Timeout，
// 只用 stall 判死）。
func TestDownloadEngineSlowProgressNotHardTimedOut(t *testing.T) {
	transport := downloadTransportFunc(func(request *http.Request) (*http.Response, error) {
		return downloadResponse(request, http.StatusOK, &dribbleReader{chunks: 10, delay: 30 * time.Millisecond}, 10), nil
	})
	engine := newDownloadEngine()
	result, err := engine.download(context.Background(),
		&http.Client{Transport: transport, Timeout: 50 * time.Millisecond},
		[]downloadRoute{{Name: "slow", URL: "https://slow.invalid/file"}},
		downloadOptions{ProbeSize: 4, StallTimeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("持续出字节的慢下载不应被掐断：%v", err)
	}
	if len(result.Data) != 10 {
		t.Fatalf("数据不完整：%d", len(result.Data))
	}
}

func TestDownloadEngineBreakerSkipsFailingRoute(t *testing.T) {
	data := []byte("payload")
	var badHits atomic.Int64
	transport := downloadTransportFunc(func(request *http.Request) (*http.Response, error) {
		if strings.Contains(request.URL.Host, "bad") {
			badHits.Add(1)
			return downloadResponse(request, http.StatusInternalServerError, strings.NewReader("boom"), 4), nil
		}
		return downloadResponse(request, http.StatusOK, bytes.NewReader(data), int64(len(data))), nil
	})
	engine := newDownloadEngine()
	routes := []downloadRoute{
		{Name: "bad", URL: "https://bad.invalid/file"},
		{Name: "good", URL: "https://good.invalid/file"},
	}
	for round := 0; round < 3; round++ {
		result, err := engine.download(context.Background(), &http.Client{Transport: transport}, routes,
			downloadOptions{HedgeDelay: time.Hour})
		if err != nil || result.Route != "good" {
			t.Fatalf("第 %d 轮应换线成功：%v %+v", round, err, result)
		}
	}
	if hits := badHits.Load(); hits != 3 {
		t.Fatalf("坏线路应被试 3 次：%d", hits)
	}
	// 连续失败 3 次触发熔断：下一轮直接走好线路，不再碰坏线路。
	result, err := engine.download(context.Background(), &http.Client{Transport: transport}, routes,
		downloadOptions{HedgeDelay: time.Hour})
	if err != nil || result.Route != "good" {
		t.Fatalf("熔断后应直接走好线路：%v %+v", err, result)
	}
	if hits := badHits.Load(); hits != 3 {
		t.Fatalf("熔断期间不应再请求坏线路：%d", hits)
	}
}

func TestDownloadEngineOrderByThroughputAndCooldown(t *testing.T) {
	engine := newDownloadEngine()
	now := time.Now()
	engine.now = func() time.Time { return now }
	engine.recordSuccess("slow", 100)
	engine.recordSuccess("fast", 1000)
	routes := []downloadRoute{
		{Name: "prefer", URL: "https://prefer.invalid/f"},
		{Name: "slow", URL: "https://slow.invalid/f"},
		{Name: "fast", URL: "https://fast.invalid/f"},
	}
	ordered := engine.orderCandidates(routes, nil)
	if ordered[0].Name != "prefer" || ordered[1].Name != "fast" || ordered[2].Name != "slow" {
		t.Fatalf("排序应为首选钉住、其余按吞吐：%v", ordered)
	}
	// 首选被熔断后不再钉住，沉到最后；冷却到期后恢复。
	for range downloadBreakerThreshold {
		engine.recordFailure("prefer")
	}
	ordered = engine.orderCandidates(routes, nil)
	if ordered[len(ordered)-1].Name != "prefer" {
		t.Fatalf("熔断线路应沉底：%v", ordered)
	}
	now = now.Add(downloadBreakerCooldown + time.Second)
	ordered = engine.orderCandidates(routes, nil)
	if ordered[0].Name != "prefer" {
		t.Fatalf("冷却到期后首选应恢复：%v", ordered)
	}
}

func TestDownloadEngineChecksumFailoverWholeFile(t *testing.T) {
	good := []byte(strings.Repeat("good", 4096))
	bad := []byte(strings.Repeat("bad!", 4096))
	sum := sha256.Sum256(good)
	transport := downloadTransportFunc(func(request *http.Request) (*http.Response, error) {
		if strings.Contains(request.URL.Host, "bad") {
			return downloadResponse(request, http.StatusOK, bytes.NewReader(bad), int64(len(bad))), nil
		}
		return downloadResponse(request, http.StatusOK, bytes.NewReader(good), int64(len(good))), nil
	})
	engine := newDownloadEngine()
	result, err := engine.download(context.Background(), &http.Client{Transport: transport},
		[]downloadRoute{{Name: "bad", URL: "https://bad.invalid/f"}, {Name: "good", URL: "https://good.invalid/f"}},
		downloadOptions{ExpectedSHA256: hex.EncodeToString(sum[:]), HedgeDelay: time.Hour})
	if err != nil {
		t.Fatalf("校验失败应整文件换线：%v", err)
	}
	if result.Route != "good" || !bytes.Equal(result.Data, good) {
		t.Fatalf("应拿到好线路的完整文件：%s", result.Route)
	}
	// 全部线路校验失败：错误汇总含每条线路与校验首因。
	_, err = engine.download(context.Background(), &http.Client{Transport: transport},
		[]downloadRoute{{Name: "bad", URL: "https://bad.invalid/f"}},
		downloadOptions{ExpectedSHA256: hex.EncodeToString(sum[:])})
	if err == nil || !strings.Contains(err.Error(), "校验失败") || !strings.Contains(err.Error(), "bad") {
		t.Fatalf("失败汇总应含线路与首因：%v", err)
	}
}

func TestDynamicChunkSize(t *testing.T) {
	cases := []struct {
		total   int64
		workers int
		want    int64
	}{
		{0, 4, 1 << 20},
		{3 << 20, 4, 1 << 20},
		{11 << 20, 4, 1 << 20},
		{24 << 20, 4, 24 << 20 / 16},
		{1 << 30, 4, 2 << 20},
	}
	for _, tc := range cases {
		if got := dynamicChunkSize(tc.total, tc.workers); got != tc.want {
			t.Fatalf("dynamicChunkSize(%d,%d)=%d，期望 %d", tc.total, tc.workers, got, tc.want)
		}
		if got := dynamicChunkSize(tc.total, tc.workers); got < downloadMinChunkSize || got > downloadMaxChunkSize {
			t.Fatalf("块大小必须钳制在 1-2MB：%d", got)
		}
	}
}
