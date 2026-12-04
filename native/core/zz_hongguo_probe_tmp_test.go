package core

// 临时探针（2026-12-04）：只用来回答「红果目录 / 集数 / 取流现在还正常吗」，
// 以及「110001 换设备能不能救回来」。跑完即删，不进入版本库。

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func tmpHongguoCategoryRows(t *testing.T, d *Downloader, ctx context.Context) []any {
	t.Helper()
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
			t.Logf("[目录] 第 %d 次失败：%v", attempt+1, err)
			time.Sleep(time.Second)
			continue
		}
		rows, _ = nestedMap(result, "data")["video_data"].([]any)
	}
	return rows
}

// TestHongguoLiveProbeDetailTmp 统计详情成功率，并在 110001 时尝试换设备重试。
func TestHongguoLiveProbeDetailTmp(t *testing.T) {
	requireProbe(t)
	d := probeDownloader(t)
	ctx, cancel := context.WithTimeout(context.Background(), 240*time.Second)
	defer cancel()
	if err := d.ensureHongguoDevice(ctx); err != nil {
		t.Fatalf("设备注册失败：%v", err)
	}
	rows := tmpHongguoCategoryRows(t, d, ctx)
	if len(rows) == 0 {
		t.Fatal("目录接口拿不到任何剧集")
	}
	t.Logf("[目录] 返回 %d 部剧", len(rows))

	type sample struct{ series, title string }
	var samples []sample
	for _, row := range rows {
		drama := hongguoDramaFromAny(row, "short_play")
		if drama.ID == "" {
			continue
		}
		_, seriesID, _ := splitProviderDramaID(drama.ID)
		if seriesID != "" {
			samples = append(samples, sample{seriesID, drama.Title})
		}
		if len(samples) >= 6 {
			break
		}
	}

	direct, rescued, failed := 0, 0, 0
	for _, s := range samples {
		entry, err := d.hongguoAppDetail(ctx, s.series)
		if err == nil && len(entry.Chapters) > 0 {
			direct++
			t.Logf("[详情] 直连成功 series=%s 剧名=%q 集数=%d", s.series, entry.Drama.Title, len(entry.Chapters))
			continue
		}
		firstErr := err
		t.Logf("[详情] 直连失败 series=%s 剧名=%q err=%v -> 换设备重试", s.series, s.title, firstErr)
		if resetErr := d.resetHongguoDevice(ctx); resetErr != nil {
			t.Logf("[详情] 换设备失败 series=%s err=%v", s.series, resetErr)
			failed++
			continue
		}
		entry, err = d.hongguoAppDetail(ctx, s.series)
		if err == nil && len(entry.Chapters) > 0 {
			rescued++
			first := strings.TrimPrefix(entry.Chapters[0].VideoURL, "hongguo-cenc://")
			last := strings.TrimPrefix(entry.Chapters[len(entry.Chapters)-1].VideoURL, "hongguo-cenc://")
			t.Logf("[详情] 换设备救回 series=%s 集数=%d 首集=%s 末集=%s", s.series, len(entry.Chapters), first, last)
		} else {
			failed++
			t.Logf("[详情] 换设备仍失败 series=%s err=%v", s.series, err)
		}
	}
	t.Logf("[汇总] 样本=%d 直连成功=%d 换设备救回=%d 仍失败=%d", len(samples), direct, rescued, failed)
}

// TestHongguoLiveProbePlaybackTmp 在详情成功后取一集，验证取流是否可用。
func TestHongguoLiveProbePlaybackTmp(t *testing.T) {
	requireProbe(t)
	d := probeDownloader(t)
	ctx, cancel := context.WithTimeout(context.Background(), 240*time.Second)
	defer cancel()
	if err := d.ensureHongguoDevice(ctx); err != nil {
		t.Fatalf("设备注册失败：%v", err)
	}
	rows := tmpHongguoCategoryRows(t, d, ctx)
	if len(rows) == 0 {
		t.Fatal("目录接口拿不到任何剧集")
	}
	for _, row := range rows {
		drama := hongguoDramaFromAny(row, "short_play")
		if drama.ID == "" {
			continue
		}
		_, seriesID, _ := splitProviderDramaID(drama.ID)
		if seriesID == "" {
			continue
		}
		entry, err := d.hongguoAppDetail(ctx, seriesID)
		if err != nil || len(entry.Chapters) == 0 {
			t.Logf("[取流] 详情不可用 series=%s err=%v，换设备", seriesID, err)
			if resetErr := d.resetHongguoDevice(ctx); resetErr != nil {
				t.Logf("[取流] 换设备失败：%v", resetErr)
				continue
			}
			entry, err = d.hongguoAppDetail(ctx, seriesID)
			if err != nil || len(entry.Chapters) == 0 {
				t.Logf("[取流] 换设备后详情仍不可用 series=%s err=%v", seriesID, err)
				continue
			}
		}
		videoID := strings.TrimPrefix(entry.Chapters[0].VideoURL, "hongguo-cenc://")
		t.Logf("[取流] 用 series=%s 剧名=%q 集数=%d 首集=%s 取流", seriesID, entry.Drama.Title, len(entry.Chapters), videoID)
		media, err := d.resolveHongguoAppMedia(ctx, videoID)
		if err != nil {
			t.Logf("[取流] 失败 video=%s err=%v", videoID, err)
			if resetErr := d.resetHongguoDevice(ctx); resetErr != nil {
				t.Logf("[取流] 换设备失败：%v", resetErr)
				continue
			}
			media, err = d.resolveHongguoAppMedia(ctx, videoID)
			if err != nil {
				t.Logf("[取流] 换设备后仍失败 video=%s err=%v", videoID, err)
				continue
			}
		}
		t.Logf("[取流] 成功 URL=%s Duration=%s CENCKey=%x", media.URL, media.Duration, media.CENCKey)
		return
	}
	t.Fatal("没有任何一集取流成功")
}
