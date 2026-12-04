package core

// 临时探针（2026-12-04）：验证 x-medusa field21 状态字对取流的影响。
// openhongguo v0.4.1（11-24）称 11-23 起 377 被拒、真机 369 才通过；
// 我们默认档是 312。这里对同一集分别用 312 / 369 取流做 A/B。
// 跑完即删，不进入版本库。

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"duanjuapp/native/core/hgv5"
)

func tmpSetMedusa(t *testing.T, value int64) {
	t.Helper()
	profile := *hgv5.ActiveSigningProfile()
	profile.Medusa21 = value
	if err := hgv5.ApplySigningProfile(profile); err != nil {
		t.Fatalf("应用签名档失败：%v", err)
	}
	t.Logf("[签名] 当前 medusa21=%d", hgv5.ActiveSigningProfile().Medusa21)
}

func tmpDetail(t *testing.T, d *Downloader, ctx context.Context, seriesID string) (hongguoDetailEntry, error) {
	t.Helper()
	entry, err := d.hongguoAppDetail(ctx, seriesID)
	if err == nil && len(entry.Chapters) > 0 {
		return entry, nil
	}
	if resetErr := d.resetHongguoDevice(ctx); resetErr != nil {
		t.Logf("[详情] 换设备失败：%v", resetErr)
		return entry, err
	}
	return d.hongguoAppDetail(ctx, seriesID)
}

func TestHongguoLiveProbeMedusaTmp(t *testing.T) {
	requireProbe(t)
	d := probeDownloader(t)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
	defer cancel()
	if err := d.ensureHongguoDevice(ctx); err != nil {
		t.Fatalf("设备注册失败：%v", err)
	}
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
	var rows []any
	for attempt := 0; attempt < 3 && len(rows) == 0; attempt++ {
		result, err := d.hongguoAppRequest(ctx, http.MethodPost, "/reading/distribution/category/landpage/v/", nil, payload)
		if err != nil {
			time.Sleep(time.Second)
			continue
		}
		rows, _ = nestedMap(result, "data")["video_data"].([]any)
	}
	if len(rows) == 0 {
		t.Fatal("目录接口拿不到任何剧集")
	}

	var videoID string
	for _, row := range rows {
		drama := hongguoDramaFromAny(row, "short_play")
		if drama.ID == "" {
			continue
		}
		_, seriesID, _ := splitProviderDramaID(drama.ID)
		if seriesID == "" {
			continue
		}
		entry, err := tmpDetail(t, d, ctx, seriesID)
		if err != nil || len(entry.Chapters) == 0 {
			continue
		}
		videoID = strings.TrimPrefix(entry.Chapters[0].VideoURL, "hongguo-cenc://")
		t.Logf("[样本] series=%s 剧名=%q 集数=%d video=%s", seriesID, entry.Drama.Title, len(entry.Chapters), videoID)
		break
	}
	if videoID == "" {
		t.Fatal("拿不到任何可用的详情/首集")
	}

	for _, status := range []int64{312, 369} {
		tmpSetMedusa(t, status)
		start := time.Now()
		media, err := d.hongguoV5PlaybackModel(ctx, videoID)
		if err != nil {
			t.Logf("[取流] medusa21=%d 失败(%s)：%v", status, time.Since(start).Round(time.Millisecond), err)
			continue
		}
		picked, selErr := selectHongguoAppVideoList(media)
		if selErr != nil {
			t.Logf("[取流] medusa21=%d 有 model 但解析失败：%v", status, selErr)
			continue
		}
		t.Logf("[取流] medusa21=%d 成功(%s) URL=%s CENCKey=%x", status, time.Since(start).Round(time.Millisecond), picked.URL, picked.CENCKey)
	}
}
