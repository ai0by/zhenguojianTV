package core

// 临时探针（2026-12-04）：只用来回答「红果目录 / 集数 / 取流现在还正常吗」。
// 跑完即删，不进入版本库。

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestHongguoLiveProbeDetailTmp(t *testing.T) {
	requireProbe(t)
	d := probeDownloader(t)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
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
			t.Logf("[目录] 第 %d 次失败：%v", attempt+1, err)
			time.Sleep(time.Second)
			continue
		}
		rows, _ = nestedMap(result, "data")["video_data"].([]any)
	}
	if len(rows) == 0 {
		t.Fatal("目录接口拿不到任何剧集")
	}
	t.Logf("[目录] 返回 %d 部剧", len(rows))

	checked := 0
	for _, row := range rows {
		if checked >= 3 {
			break
		}
		drama := hongguoDramaFromAny(row, "short_play")
		if drama.ID == "" {
			continue
		}
		_, seriesID, _ := splitProviderDramaID(drama.ID)
		if seriesID == "" {
			continue
		}
		entry, err := d.hongguoAppDetail(ctx, seriesID)
		if err != nil {
			t.Errorf("[详情] series=%s 失败：%v", seriesID, err)
			continue
		}
		checked++
		t.Logf("[详情] #%d series=%s 剧名=%q 集数=%d", checked, seriesID, entry.Drama.Title, len(entry.Chapters))
		if len(entry.Chapters) == 0 {
			t.Errorf("[详情] series=%s 集数为 0", seriesID)
			continue
		}
		first := strings.TrimPrefix(entry.Chapters[0].VideoURL, "hongguo-cenc://")
		last := strings.TrimPrefix(entry.Chapters[len(entry.Chapters)-1].VideoURL, "hongguo-cenc://")
		t.Logf("[详情] series=%s 首集=%s 末集=%s", seriesID, first, last)
	}
	if checked == 0 {
		t.Fatal("没有成功校验任何一部剧的集数")
	}
}
