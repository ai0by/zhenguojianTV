package core

// 临时探针（2026-12-05）：红果「目录 / 集数 / 取流」三段真实可用性复测。
// 跑完即删。

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"duanjuapp/native/core/hgv5"
)

func TestHongguoRoundProbeTmp(t *testing.T) {
	requireProbe(t)
	d := probeDownloader(t)

	t.Logf("[ROUND] 签名档=%s medusa21=%d", hgv5.ActiveSigningProfile().Name, hgv5.MedusaStatus())

	// 生产链路进目录前会先 ensureHongguoDevice，探针必须一致，否则拿到的是
	// 「未注册设备」的空正文预算（3 次），和生产行为不同。
	if err := d.ensureHongguoDevice(context.Background()); err != nil {
		t.Logf("[ROUND] 设备注册失败：%v", err)
	}

	// ---- 1. 目录 ----
	catCtx, catCancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer catCancel()
	payload := map[string]any{
		"req_scene": "default", "offset": 0, "limit": 18,
		"req_type": "only_content", "need_selector_panel": false, "client_req_type": 3,
		"session_id": "", "filter_ids": "",
		"select_items": map[string]any{
			"genre": []string{"short_play"}, "sort": []string{"online_time"}, "gender": []string{},
			"category_dim_theme": []string{}, "category_dim_role": []string{}, "category_dim_epoch": []string{},
			"online_time": []string{}, "creation_status": []string{},
		},
	}
	var result map[string]any
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		result, err = d.hongguoAppRequest(catCtx, http.MethodPost, "/reading/distribution/category/landpage/v/", nil, payload)
		if err == nil {
			break
		}
		t.Logf("[ROUND] 目录第 %d 次失败：%v", attempt+1, err)
		time.Sleep(2 * time.Second)
	}
	if err != nil {
		t.Fatalf("[ROUND] 目录接口失败：%v", err)
	}
	items, _, err := parseHongguoCatalogPage(result, hongguoCatalogCursor{}, "短剧")
	if err != nil {
		t.Fatalf("[ROUND] 目录解析失败：%v", err)
	}
	t.Logf("[ROUND] 目录 OK：%d 部", len(items))
	if len(items) == 0 {
		t.Fatal("[ROUND] 目录为空")
	}

	// ---- 2. 集数（详情） ----
	type okSeries struct {
		id       string
		title    string
		chapters int
		firstVid string
	}
	var okList []okSeries
	limit := len(items)
	if limit > 6 {
		limit = 6
	}
	for i := 0; i < limit; i++ {
		drama := items[i]
		seriesID := strings.TrimPrefix(drama.ID, "hongguo:")
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		entry, derr := d.hongguoAppDetail(ctx, seriesID)
		cancel()
		if derr != nil {
			t.Logf("[ROUND] 集数 FAIL series=%s title=%q err=%v", drama.ID, drama.Title, derr)
			continue
		}
		first := ""
		if len(entry.Chapters) > 0 {
			first = strings.TrimPrefix(entry.Chapters[0].VideoURL, "hongguo-cenc://")
		}
		t.Logf("[ROUND] 集数 OK series=%s title=%q 集数=%d first=%s", seriesID, entry.Drama.Title, len(entry.Chapters), first)
		okList = append(okList, okSeries{id: seriesID, title: entry.Drama.Title, chapters: len(entry.Chapters), firstVid: first})
	}
	t.Logf("[ROUND] 集数小结：%d/%d 成功", len(okList), limit)

	// ---- 3. 取流 ----
	playOK := 0
	for _, s := range okList {
		if s.firstVid == "" {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		start := time.Now()
		media, perr := d.resolveHongguoAppMedia(ctx, s.firstVid)
		cost := time.Since(start)
		cancel()
		if perr != nil {
			t.Logf("[ROUND] 取流 FAIL vid=%s title=%q 耗时=%s err=%v", s.firstVid, s.title, cost.Round(time.Millisecond), perr)
			continue
		}
		if !strings.HasPrefix(media.URL, "http") || len(media.CENCKey) != 16 {
			t.Logf("[ROUND] 取流 WEAK vid=%s url=%q keylen=%d", s.firstVid, media.URL, len(media.CENCKey))
			continue
		}
		playOK++
		t.Logf("[ROUND] 取流 OK vid=%s title=%q 耗时=%s dur=%s keylen=%d", s.firstVid, s.title, cost.Round(time.Millisecond), media.Duration, len(media.CENCKey))
	}
	t.Logf("[ROUND] 取流小结：%d/%d 成功", playOK, len(okList))
}
