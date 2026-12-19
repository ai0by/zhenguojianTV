package core

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// 2048AI 真网实测。默认跳过，AI2048_LIVE_TEST=1 时才跑：
// 目录第一页 → 首条详情 → 第一集取流 → 播放列表可达（不下载分片）。
func TestAI2048LiveCatalogDetailPlayback(t *testing.T) {
	if os.Getenv("AI2048_LIVE_TEST") != "1" {
		t.Skip("set AI2048_LIVE_TEST=1 to test the live 2048AI catalog and playback")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatalf("初始化原生引擎失败: %v", err)
	}
	d := engine.downloader
	d.proxyRouter = &proxyRouter{}
	d.client = &http.Client{Transport: http.DefaultTransport, Timeout: 30 * time.Second}

	items, more, err := d.fetchAI2048CatalogPage(ctx, 1, "", "")
	if err != nil || len(items) == 0 || !more {
		t.Fatalf("目录失败: items=%d more=%v err=%v", len(items), more, err)
	}
	t.Logf("目录第一页 %d 条", len(items))

	_, chapters, err := d.fetchAI2048Detail(ctx, items[0].SourceID)
	if err != nil {
		t.Fatalf("详情失败: %v", err)
	}
	if len(chapters) == 0 {
		t.Fatal("样本剧没有分集")
	}
	t.Logf("样本剧共 %d 集", len(chapters))

	media, err := d.resolveAI2048Playback(ctx, Task{
		DramaID: items[0].ID, Chapter: chapters[0], Index: 0, Total: len(chapters),
	})
	if err != nil {
		t.Fatalf("取流失败: %v", err)
	}
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, media.URL, nil)
	request.Header.Set("Referer", media.Referer)
	response, err := d.client.Do(request)
	if err != nil {
		t.Fatalf("m3u8 请求失败: %v", err)
	}
	body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	response.Body.Close()
	manifest := string(body)
	if response.StatusCode != http.StatusOK || !strings.Contains(manifest, "#EXTM3U") {
		t.Fatalf("m3u8 不可用: HTTP=%d", response.StatusCode)
	}
	if !strings.Contains(manifest, "#EXT-X-KEY") {
		t.Fatal("m3u8 缺少 key 行")
	}
	t.Logf("第一集 m3u8 %dB，可用", len(body))

	videoCount := 0
	for _, item := range items {
		if strings.HasPrefix(item.SourceID, "v") {
			videoCount++
		}
	}
	if videoCount == 0 {
		t.Fatal("全部目录第一页没有视频条目")
	}
	for _, category := range []string{"drama", "v:27", "v:1", "v:2"} {
		categoryItems, _, err := d.fetchAI2048CatalogPage(ctx, 1, category, "")
		if err != nil || len(categoryItems) == 0 {
			t.Fatalf("分类 %s 目录失败: items=%d err=%v", category, len(categoryItems), err)
		}
		_, categoryChapters, err := d.fetchAI2048Detail(ctx, categoryItems[0].SourceID)
		if err != nil || len(categoryChapters) == 0 {
			t.Fatalf("分类 %s 详情失败: err=%v", category, err)
		}
		categoryMedia, err := d.resolveAI2048Playback(ctx, Task{
			DramaID: categoryItems[0].ID, Chapter: categoryChapters[0], Index: 0, Total: len(categoryChapters),
		})
		if err != nil {
			t.Fatalf("分类 %s 取流失败: %v", category, err)
		}
		manifestRequest, _ := http.NewRequestWithContext(ctx, http.MethodGet, categoryMedia.URL, nil)
		manifestRequest.Header.Set("Referer", categoryMedia.Referer)
		manifestResponse, err := d.client.Do(manifestRequest)
		if err != nil {
			t.Fatalf("分类 %s m3u8 请求失败: %v", category, err)
		}
		manifestBody, _ := io.ReadAll(io.LimitReader(manifestResponse.Body, 1<<20))
		manifestResponse.Body.Close()
		if manifestResponse.StatusCode != http.StatusOK || !strings.Contains(string(manifestBody), "#EXTM3U") {
			t.Fatalf("分类 %s m3u8 不可用: HTTP=%d", category, manifestResponse.StatusCode)
		}
		t.Logf("分类 %s 目录 %d 条，样本播放列表 %dB", category, len(categoryItems), len(manifestBody))
	}
	searchItems, _, err := d.fetchAI2048CatalogPage(ctx, 1, "", "夏")
	if err != nil || len(searchItems) == 0 {
		t.Fatalf("搜索失败: items=%d err=%v", len(searchItems), err)
	}
	searchVideo := false
	for _, item := range searchItems {
		if strings.HasPrefix(item.SourceID, "v") {
			searchVideo = true
		}
	}
	if !searchVideo {
		t.Fatal("搜索结果没有视频条目")
	}
	t.Logf("搜索命中 %d 条（含视频）", len(searchItems))
}
