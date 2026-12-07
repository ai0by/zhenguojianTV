package core

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// 禁果（jinguo）真网实测。
//
// fixture 单测只保证"我们的解析逻辑对"，这个用例回答"上游还活着吗、
// 末集还能不能出片"。默认跳过，JINGUO_LIVE_TEST=1 时才跑。
func TestJinguoLiveCatalogDetailPlayback(t *testing.T) {
	if os.Getenv("JINGUO_LIVE_TEST") != "1" {
		t.Skip("set JINGUO_LIVE_TEST=1 to test the live 禁果 catalog and playback")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatalf("初始化原生引擎失败: %v", err)
	}
	d := engine.downloader
	// 运行这个用例的机器上可能开了系统代理，而代理节点到国内站源经常超时。
	// 真网验证只看上游协议是否还成立，强制走直连，避免代理干扰结论。
	d.proxyRouter = &proxyRouter{}
	d.client = &http.Client{Transport: http.DefaultTransport, Timeout: 30 * time.Second}
	// 设备注册有 IP 频率限制；连续跑多轮时可用 JINGUO_TEST_TOKEN 复用已拿到的
	// token，避免被 429 打断。正常 CI 里不发这个变量，就会走真实注册流程。
	if token := strings.TrimSpace(os.Getenv("JINGUO_TEST_TOKEN")); token != "" {
		d.jinguoClient().rememberToken(token)
	}

	items, more, err := d.fetchJinguoCatalogPage(ctx, 1, "", "")
	if err != nil || len(items) == 0 || !more {
		t.Fatalf("目录失败: items=%d more=%v err=%v", len(items), more, err)
	}
	t.Logf("目录 %d 条，首页 %d 条", len(items)+jinguoPageSize, len(items))

	drama, chapters, err := d.fetchJinguoDetail(ctx, "1153")
	if err != nil {
		t.Fatalf("详情失败: %v", err)
	}
	if len(chapters) < 2 {
		t.Fatalf("样本剧分集数异常: %d", len(chapters))
	}
	t.Logf("%q 共 %d 集", drama.DisplayTitle(), len(chapters))

	// 媒体 CDN 走引擎自己的 Transport（带 IPv4 回退与浏览器指纹），
	// 和上面的 API 直连客户端分开：两者到不同主机，表现并不一致。
	client := engine.downloader.client
	for _, chapter := range []Chapter{chapters[0], chapters[len(chapters)-1]} {
		media, err := d.resolveJinguoPlayback(ctx, Task{
			DramaID: "jinguo:1153", Chapter: chapter, Index: 1, Total: len(chapters),
		})
		if err != nil {
			t.Fatalf("第 %s 集取流失败: %v", chapter.EpisodeString(0), err)
		}
		request, _ := http.NewRequestWithContext(ctx, http.MethodGet, media.URL, nil)
		request.Header.Set("Referer", media.Referer)
		response, err := client.Do(request)
		if err != nil {
			t.Fatalf("m3u8 请求失败: %v", err)
		}
		body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		response.Body.Close()
		manifest := string(body)
		if response.StatusCode != http.StatusOK || !strings.Contains(manifest, "#EXTM3U") {
			t.Fatalf("m3u8 不可用: HTTP=%d 前120字=%q", response.StatusCode, truncate(manifest, 120))
		}
		segment := ""
		for _, line := range strings.Split(manifest, "\n") {
			line = strings.TrimSpace(line)
			if line != "" && !strings.HasPrefix(line, "#") {
				segment = line
				break
			}
		}
		if segment == "" {
			t.Fatal("m3u8 没有分片")
		}
		absolute, err := url.Parse(media.URL)
		if err != nil {
			t.Fatal(err)
		}
		reference, err := url.Parse(segment)
		if err != nil {
			t.Fatal(err)
		}
		segmentURL := absolute.ResolveReference(reference).String()
		request, _ = http.NewRequestWithContext(ctx, http.MethodGet, segmentURL, nil)
		response, err = client.Do(request)
		if err != nil {
			t.Fatalf("分片请求失败: %v", err)
		}
		segmentBody, _ := io.ReadAll(io.LimitReader(response.Body, 256<<10))
		response.Body.Close()
		if response.StatusCode != http.StatusOK || len(segmentBody) < 64<<10 {
			t.Fatalf("分片不可用: HTTP=%d size=%d type=%s", response.StatusCode, len(segmentBody), response.Header.Get("Content-Type"))
		}
		t.Logf("第 %s 集 m3u8 %dB，分片 %dB，均可用", chapter.EpisodeString(0), len(body), len(segmentBody))
	}
}
