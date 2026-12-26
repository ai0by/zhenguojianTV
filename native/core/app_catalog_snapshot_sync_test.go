package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"path"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func catalogSnapshotMultiIndexForTest(t *testing.T, generatedAt string, payloads map[string][]byte) []byte {
	t.Helper()
	sources := map[string]any{}
	for source, payload := range payloads {
		sum := sha256.Sum256(payload)
		sources[source] = map[string]any{
			"file":   "sources/" + source + ".json.enc",
			"shard":  "catalog-s1",
			"sha256": hex.EncodeToString(sum[:]),
			"count":  1,
		}
	}
	index, err := json.Marshal(map[string]any{
		"version": 1, "generatedAt": generatedAt, "algorithm": "aes-256-gcm", "sources": sources,
	})
	if err != nil {
		t.Fatal(err)
	}
	return index
}

// 整轮同步：站源并发下载、只落盘一次、进度可查询、重复同步被拒。
func TestCatalogSnapshotSyncConcurrentSingleWriteAndProgress(t *testing.T) {
	previous := buildAllSources
	buildAllSources = "true"
	defer func() { buildAllSources = previous }()

	sources := []string{sourceHongguo, sourceHuangdou, sourceHuangju, sourceYeguo}
	payloads := map[string][]byte{}
	files := map[string][]byte{}
	for _, source := range sources {
		payload := catalogSnapshotPayloadForSourceForTest(t, source, []nativeDrama{
			{ID: source + ":a", Source: source, Title: source + " 快照剧"},
		})
		payloads[source] = payload
		files[source+".json.enc"] = payload
	}
	files["index.json"] = catalogSnapshotMultiIndexForTest(t, "2026-12-08T04:06:01Z", payloads)

	release := make(chan struct{})
	var inFlight, maxInFlight atomic.Int64
	transport := sourceFixtureTransport(func(request *http.Request) (*http.Response, error) {
		name := path.Base(request.URL.Path)
		body, ok := files[name]
		if !ok {
			return sourceFixtureResponse(request, http.StatusNotFound, "missing"), nil
		}
		if name != "index.json" {
			current := inFlight.Add(1)
			for {
				seen := maxInFlight.Load()
				if current <= seen || maxInFlight.CompareAndSwap(seen, current) {
					break
				}
			}
			select {
			case <-release:
			case <-request.Context().Done():
				inFlight.Add(-1)
				return nil, request.Context().Err()
			}
			inFlight.Add(-1)
		}
		return sourceFixtureResponse(request, http.StatusOK, string(body)), nil
	})
	engine := reopenCatalogEngine(t, t.TempDir(), transport)
	writesBefore := engine.catalogDiskWrites.Load()

	type outcome struct {
		result nativeCatalogSnapshotSyncResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := engine.syncCatalogSnapshot(context.Background(), nil, false)
		done <- outcome{result, err}
	}()
	// 同步进行中：进度可查（running + total），重复同步被拒。
	deadline := time.Now().Add(5 * time.Second)
	for {
		progress := engine.catalogSnapshotProgress()
		if progress.Running && progress.Total == len(sources) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("进度未进入运行态：%+v", progress)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := engine.syncCatalogSnapshot(context.Background(), nil, false); err == nil ||
		!strings.Contains(err.Error(), "正在同步") {
		t.Fatalf("重复同步应被拒：%v", err)
	}
	close(release)
	got := <-done
	if got.err != nil {
		t.Fatalf("同步失败：%v (%+v)", got.err, got.result)
	}
	if !got.result.Changed || len(got.result.Updated) != len(sources) || len(got.result.Failed) != 0 {
		t.Fatalf("四站源应全部灌入：%+v", got.result)
	}
	if maxInFlight.Load() < 2 {
		t.Fatalf("站源应并发下载，最大并发只有 %d", maxInFlight.Load())
	}
	if writes := engine.catalogDiskWrites.Load() - writesBefore; writes != 1 {
		t.Fatalf("整轮同步应只落盘一次，实际 %d 次", writes)
	}
	progress := engine.catalogSnapshotProgress()
	if progress.Running || progress.Done != len(sources) || progress.Total != len(sources) ||
		progress.Updated != len(sources) || progress.Bytes == 0 || progress.TotalBytes < progress.Bytes {
		t.Fatalf("最终进度不对：%+v", progress)
	}
	for _, source := range sources {
		if len(engine.catalogs[source]) != 1 {
			t.Fatalf("站源 %s 未灌入：%+v", source, engine.catalogs[source])
		}
	}
}

// 最新版分片全线路拿不到（跨版）时，用次新版 index 的 asset 回退配对。
func TestCatalogSnapshotSyncFallsBackToSecondNewestIndex(t *testing.T) {
	newPayload := catalogSnapshotPayloadForTest(t, []nativeDrama{
		{ID: sourceHongguo + ":new", Source: sourceHongguo, Title: "最新版剧"},
	})
	oldPayload := catalogSnapshotPayloadForTest(t, []nativeDrama{
		{ID: sourceHongguo + ":old", Source: sourceHongguo, Title: "次新版剧"},
	})
	indexFor := func(generatedAt, shard string, payload []byte) []byte {
		sum := sha256.Sum256(payload)
		index, err := json.Marshal(map[string]any{
			"version": 1, "generatedAt": generatedAt, "algorithm": "aes-256-gcm",
			"sources": map[string]any{sourceHongguo: map[string]any{
				"file": "sources/" + sourceHongguo + ".json.enc", "shard": shard,
				"sha256": hex.EncodeToString(sum[:]), "count": 1,
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return index
	}
	newestIndex := indexFor("2026-12-08T04:06:01Z", "catalog-s9", newPayload)
	secondIndex := indexFor("2026-12-07T04:06:01Z", "catalog-s1", oldPayload)
	transport := sourceFixtureTransport(func(request *http.Request) (*http.Response, error) {
		if path.Base(request.URL.Path) == "index.json" {
			// jsDelivr 还缓存着次新版，gh-proxy 已是最新版。
			if strings.Contains(request.URL.Host, "jsdelivr") {
				return sourceFixtureResponse(request, http.StatusOK, string(secondIndex)), nil
			}
			return sourceFixtureResponse(request, http.StatusOK, string(newestIndex)), nil
		}
		// 最新版分片分支在所有线路上都还没同步过来；次新版分片可达。
		if strings.Contains(request.URL.Path, "catalog-s9") {
			return sourceFixtureResponse(request, http.StatusNotFound, "missing"), nil
		}
		return sourceFixtureResponse(request, http.StatusOK, string(oldPayload)), nil
	})
	engine := reopenCatalogEngine(t, t.TempDir(), transport)
	result, err := engine.syncCatalogSnapshot(context.Background(), nil, false)
	if err != nil {
		t.Fatalf("次新版回退应同步成功：%v (%+v)", err, result)
	}
	if !result.Changed || len(result.Fallback) != 1 || result.Fallback[0] != sourceHongguo {
		t.Fatalf("应记录次新版回退站源：%+v", result)
	}
	items := engine.catalogs[sourceHongguo]
	if len(items) != 1 || items[0].Title != "次新版剧" {
		t.Fatalf("应灌入次新版分片：%+v", items)
	}
	sum := sha256.Sum256(oldPayload)
	if state := engine.loadCatalogSnapshotState(); state.Assets[sourceHongguo] != hex.EncodeToString(sum[:]) {
		t.Fatalf("状态应记录实际灌入的次新版 sha，下轮再追最新版：%+v", state)
	}
}

// 失败逐站源汇总首因：两个站源以不同原因失败，汇总里一个都不能少。
func TestCatalogSnapshotSyncFailureSummaryKeepsEveryCause(t *testing.T) {
	previous := buildAllSources
	buildAllSources = "true"
	defer func() { buildAllSources = previous }()

	payload := catalogSnapshotPayloadForSourceForTest(t, sourceHuangdou, []nativeDrama{
		{ID: sourceHuangdou + ":a", Source: sourceHuangdou, Title: "黄豆剧"},
	})
	index, err := json.Marshal(map[string]any{
		"version": 1, "generatedAt": "2026-12-08T04:06:01Z", "algorithm": "aes-256-gcm",
		"sources": map[string]any{
			sourceHongguo: map[string]any{
				"file": "sources/" + sourceHongguo + ".json.enc", "shard": "catalog-s1",
				"sha256": strings.Repeat("0", 64), "count": 1,
			},
			sourceHuangdou: map[string]any{
				"file": "sources/" + sourceHuangdou + ".json.enc", "shard": "catalog-s1",
				// 故意写错 sha：校验失败。
				"sha256": strings.Repeat("1", 64), "count": 1,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	transport := sourceFixtureTransport(func(request *http.Request) (*http.Response, error) {
		switch path.Base(request.URL.Path) {
		case "index.json":
			return sourceFixtureResponse(request, http.StatusOK, string(index)), nil
		case sourceHuangdou + ".json.enc":
			return sourceFixtureResponse(request, http.StatusOK, string(payload)), nil
		default:
			return sourceFixtureResponse(request, http.StatusNotFound, "missing"), nil
		}
	})
	engine := reopenCatalogEngine(t, t.TempDir(), transport)
	result, err := engine.syncCatalogSnapshot(context.Background(), nil, false)
	if err == nil {
		t.Fatalf("全部失败应报错：%+v", result)
	}
	if len(result.Failed) != 2 || len(result.Failures) != 2 {
		t.Fatalf("两个失败站源都应记录：%+v", result)
	}
	if !strings.Contains(result.Failure, sourceHongguo) || !strings.Contains(result.Failure, sourceHuangdou) {
		t.Fatalf("失败汇总应含每个站源：%q", result.Failure)
	}
	if !strings.Contains(result.Failures[sourceHuangdou], "校验失败") {
		t.Fatalf("黄豆首因应是校验失败：%q", result.Failures[sourceHuangdou])
	}
	if progress := engine.catalogSnapshotProgress(); progress.Done != 2 || progress.Failed != 2 {
		t.Fatalf("进度应记录 2 个失败：%+v", progress)
	}
}

// 总预算超时不能吞首因：分片挂死被 ctx 掐断时，失败汇总含超时原因。
func TestCatalogSnapshotSyncTimeoutKeepsCause(t *testing.T) {
	payload := catalogSnapshotPayloadForTest(t, []nativeDrama{
		{ID: sourceHongguo + ":a", Source: sourceHongguo, Title: "快照剧"},
	})
	index := catalogSnapshotIndexForTest(t, payload)
	transport := sourceFixtureTransport(func(request *http.Request) (*http.Response, error) {
		if path.Base(request.URL.Path) == "index.json" {
			return sourceFixtureResponse(request, http.StatusOK, string(index)), nil
		}
		<-request.Context().Done()
		return nil, request.Context().Err()
	})
	engine := reopenCatalogEngine(t, t.TempDir(), transport)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	result, err := engine.syncCatalogSnapshot(ctx, nil, false)
	if err == nil {
		t.Fatalf("超时应报错：%+v", result)
	}
	if len(result.Failed) != 1 || result.Failure == "" ||
		!strings.Contains(result.Failure, "deadline") && !strings.Contains(result.Failure, "超时") {
		t.Fatalf("超时首因不能被吞：result=%+v err=%v", result, err)
	}
}

func TestNativeDispatchDurationSyncCatalogSnapshot(t *testing.T) {
	if got := nativeDispatchDuration("syncCatalogSnapshot"); got != 1260*time.Second {
		t.Fatalf("syncCatalogSnapshot dispatch 时长应为 1260s，实际 %s", got)
	}
	if got := nativeDispatchDuration("catalogSnapshotProgress"); got != 60*time.Second {
		t.Fatalf("进度查询走默认时长即可：%s", got)
	}
	if nativeDispatchDuration("syncCatalogSnapshot") <= catalogSnapshotTotalTimeout {
		t.Fatal("dispatch 时长必须大于快照整轮预算")
	}
}
