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

// 91短剧 / 热浪短剧真网实测。默认跳过，PLAYLET_LIVE_TEST=1 时才跑：
// 两站各走 目录第一页 → 搜索 → 首条详情 → 中段集取流 →
// 播放列表可达（不下载分片）。
func TestPlayletLiveCatalogDetailPlayback(t *testing.T) {
	if os.Getenv("PLAYLET_LIVE_TEST") != "1" {
		t.Skip("set PLAYLET_LIVE_TEST=1 to test the live playlet catalogs and playback")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatalf("初始化原生引擎失败: %v", err)
	}
	d := engine.downloader
	d.proxyRouter = &proxyRouter{}
	d.client = &http.Client{Transport: http.DefaultTransport, Timeout: 30 * time.Second}

	for _, source := range []string{source91DJ, sourceRelang} {
		items, more, err := d.fetchPlayletCatalogPage(ctx, source, 1, "", "")
		if err != nil || len(items) == 0 {
			t.Fatalf("%s 目录失败: items=%d more=%v err=%v", source, len(items), more, err)
		}
		t.Logf("%s 目录第一页 %d 条 more=%v", source, len(items), more)

		found, _, err := d.fetchPlayletCatalogPage(ctx, source, 1, "", items[0].Title)
		if err != nil || len(found) == 0 {
			t.Fatalf("%s 搜索失败: found=%d err=%v", source, len(found), err)
		}
		t.Logf("%s 搜索命中 %d 条", source, len(found))

		_, chapters, err := d.fetchPlayletDetail(ctx, source, items[0].SourceID)
		if err != nil {
			t.Fatalf("%s 详情失败: %v", source, err)
		}
		if len(chapters) == 0 {
			t.Fatalf("%s 样本剧没有分集", source)
		}
		index := len(chapters) / 2
		t.Logf("%s 样本剧共 %d 集，取第 %d 集", source, len(chapters), index+1)

		media, err := d.resolvePlayletPlayback(ctx, Task{
			DramaID: items[0].ID, Chapter: chapters[index], Index: index, Total: len(chapters),
		})
		if err != nil {
			t.Fatalf("%s 取流失败: %v", source, err)
		}
		request, _ := http.NewRequestWithContext(ctx, http.MethodGet, media.URL, nil)
		request.Header.Set("Referer", media.Referer)
		response, err := d.client.Do(request)
		if err != nil {
			t.Fatalf("%s m3u8 请求失败: %v", source, err)
		}
		body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		response.Body.Close()
		if response.StatusCode != http.StatusOK || !strings.Contains(string(body), "#EXTM3U") {
			t.Fatalf("%s m3u8 不可用: HTTP=%d", source, response.StatusCode)
		}
		t.Logf("%s 中段集 m3u8 %dB，可用", source, len(body))
	}
}
