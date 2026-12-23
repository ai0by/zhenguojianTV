package core

// 0.8.27 播放专用取流链路的回归测试（2026-11-11 随签名修复更新）。
//
// 「一个注册身份只能成功取流一次」已在 2026-11-11 被实测推翻（同一身份连取
// 4 集 4/4 成功），真正原因是取流接口改认播放器专用签名。每轮换身份的机制
// 保留作容错，这里继续钉住「GET tab 优先」「单发即换」「失败不缓存」「全失败
// 再注册一次」，避免改回共用 hongguoAppRequest 的秒级退避重试。
// 签名头本身的断言在 provider_hongguo_player_sign_test.go。

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestHongguoPlaybackRoutesPreferVideoTab(t *testing.T) {
	const videoID = "7605502162419846206"
	routes := hongguoPlaybackRoutes(videoID)
	if len(routes) != 3 {
		t.Fatalf("应有三条路由，实际 %d", len(routes))
	}
	want := []struct {
		name   string
		method string
		path   string
	}{
		{"video_tab", http.MethodGet, hongguoPlaybackTabPath},
		{"legacy_primary", http.MethodPost, hongguoPlaybackLegacyPath},
		{"legacy_backup", http.MethodPost, hongguoPlaybackLegacyPath},
	}
	for index, expected := range want {
		if routes[index].name != expected.name || routes[index].method != expected.method || routes[index].path != expected.path {
			t.Fatalf("第 %d 条路由不对：%+v", index, routes[index])
		}
	}
	if routes[0].body != nil {
		t.Fatal("GET video_tab 不应带 POST body")
	}
	if routes[1].body == nil || routes[2].body == nil {
		t.Fatal("旧 POST 路由必须带 mixed_video_id_map")
	}
	// 少任何一个 snake_case 参数都会被上游判 100103 PARAM_INVALID。
	required := map[string]string{
		"video_id":                  videoID,
		"video_id_type":             "0",
		"device_level":              "1",
		"need_all_video_definition": "1",
		"need_mp4_align":            "0",
		"use_os_player":             "0",
		"video_platform":            "1024",
		"source":                    "0",
		"from_video_id":             "",
	}
	for key, value := range required {
		if !routes[0].extra.Has(key) || routes[0].extra.Get(key) != value {
			t.Fatalf("GET tab 参数 %s 缺失或不对：%q", key, routes[0].extra.Get(key))
		}
	}
}

// GET tab 的 video_model 可能是 JSON 字符串，容器也换成了 video_model_data。
func TestHongguoPlaybackModelFromVideoTab(t *testing.T) {
	const videoID = "7605502162419846206"
	result := map[string]any{
		"code": "0",
		"data": map[string]any{
			"video_model_data": map[string]any{
				videoID: map[string]any{
					"video_model": `{"video_duration":79.5,"video_list":{"video_1":{"main_url":"https://v5-reading-video-d.qznovelvod.com/a/720p.mp4"}}}`,
				},
			},
		},
	}
	model, err := hongguoPlaybackModelFromResult(result, videoID)
	if err != nil {
		t.Fatalf("应解析出 GET tab 的 model：%v", err)
	}
	if got := mapString(model, "video_duration"); got != "79.5" {
		t.Fatalf("model 内容不对：%q", got)
	}
	if _, err := hongguoPlaybackModelFromResult(map[string]any{"code": 0, "data": map[string]any{}}, videoID); !errors.Is(err, errHongguoAppEmptyModel) {
		t.Fatalf("空 model 应返回哨兵，实际 %v", err)
	}
}

// 三条路径全失败时，第二轮要换一个**全新**身份，并且只重试首选路径一次。
func TestHongguoPlaybackRetriesWithAnotherFreshIdentity(t *testing.T) {
	const videoID = "7605502162419846206"
	registrations := 0
	var modelPaths []string
	d := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		path := request.URL.Path
		if strings.Contains(path, "device_register") {
			registrations++
			device := fmt.Sprintf("7633881722242%d", registrations)
			return sourceFixtureResponse(request, http.StatusOK,
				fmt.Sprintf(`{"device_id_str":"%s","install_id_str":"7633881722652%d"}`, device, registrations)), nil
		}
		if strings.Contains(path, "multi_video_model") {
			modelPaths = append(modelPaths, path)
			// 上游「按身份静默屏蔽」的典型形态：200 + 0 字节。
			return sourceFixtureResponse(request, http.StatusOK, ""), nil
		}
		return hongguoProbeResponse(request, 79*time.Second), nil
	})
	_, err := d.resolveHongguoAppMedia(context.Background(), videoID)
	if !errors.Is(err, errHongguoAppEmptyModel) {
		t.Fatalf("全失败应收敛成空 model 哨兵，实际 %v", err)
	}
	if registrations != 2 {
		t.Fatalf("第二轮应再注册一个新身份，实际注册 %d 次", registrations)
	}
	if len(modelPaths) != 4 {
		t.Fatalf("应为「三条单发 + 首选路径一次」，实际取流 %d 次：%v", len(modelPaths), modelPaths)
	}
	// 失败结果绝不进短缓存：紧接着重试要能立刻重新发请求。
	client := d.hongguoClient()
	client.mu.Lock()
	cached := len(client.mediaCache)
	client.mu.Unlock()
	if cached != 0 {
		t.Fatalf("失败结果不该写缓存，实际 %d 条", cached)
	}
}

// 0.8.27 构建前 12 集复测里唯一一次失败：注册抖动超时后，第二轮跳过了
// 重新注册，拿目录侧旧身份单发必然空正文，最后硬报「设备注册失败」。
// 注册是暂态抖动，第二轮必须再注册一次新身份并成功出片。
func TestHongguoPlaybackReregistersAfterTransientRegisterFailure(t *testing.T) {
	const videoID = "7694655440692448281"
	const freshDevice = "76338817222425"
	const catalogDevice = "1111111111111111"
	body := hongguoModelBody(t, videoID, map[string]any{
		"status":         10,
		"video_duration": 79.534,
		"video_list": []any{map[string]any{
			"main_url":   "https://v5-reading-video-d.qznovelvod.com/a/1080p.mp4",
			"video_meta": map[string]any{"codec_type": "h264", "vheight": 1920},
		}},
	})
	registrations := 0
	var modelDeviceIDs []string
	d := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		if strings.Contains(request.URL.Path, "device_register") {
			registrations++
			// 第一轮整组注册尝试都失败；之后恢复。
			if registrations <= hongguoDeviceRegisterAttempts {
				return nil, errors.New("注册接口偶发超时")
			}
			return sourceFixtureResponse(request, http.StatusOK,
				`{"device_id_str":"76338817222425","install_id_str":"76338817226521"}`), nil
		}
		if strings.Contains(request.URL.Path, "multi_video_model") {
			device := request.URL.Query().Get("device_id")
			modelDeviceIDs = append(modelDeviceIDs, device)
			// 只有新注册的身份能出片，目录侧旧身份按机制必然静默回空。
			if device == freshDevice {
				return sourceFixtureResponse(request, http.StatusOK, body), nil
			}
			return sourceFixtureResponse(request, http.StatusOK, ""), nil
		}
		return hongguoProbeResponse(request, 79*time.Second+534*time.Millisecond), nil
	})
	client := d.hongguoClient()
	client.mu.Lock()
	client.state.Registered = true
	client.state.DeviceID = catalogDevice
	client.state.InstallID = "2222222222222222"
	client.mu.Unlock()

	media, err := d.resolveHongguoAppMedia(context.Background(), videoID)
	if err != nil {
		t.Fatalf("注册抖动应在第二轮自愈，实际报错：%v", err)
	}
	if !strings.HasSuffix(media.URL, "1080p.mp4") {
		t.Fatalf("取到的地址不对：%s", media.URL)
	}
	// 第一轮 3 次失败 + 第二轮 1 次成功。
	if want := hongguoDeviceRegisterAttempts + 1; registrations != want {
		t.Fatalf("第二轮应重新注册，实际注册请求 %d 次（期望 %d）", registrations, want)
	}
	if len(modelDeviceIDs) == 0 || modelDeviceIDs[len(modelDeviceIDs)-1] != freshDevice {
		t.Fatalf("第二轮必须用新注册的身份取流，实际 %v", modelDeviceIDs)
	}
}

// 2026-11-19：v5 新接口 POST /novel/player/multi_video_model/player/v1 的真实
// 响应形态（真网抓包）：BaseResp + code=0（数字）+ data.<videoID>.video_model
// （JSON 字符串）。补齐这条夹具，确保 v5 拿到的数据能进既有解析链、产出可播
// 地址与 CENC key，而不是被误判成空 model 回退到已失效的 v4。
func TestHongguoPlaybackModelFromV5Response(t *testing.T) {
	const videoID = "7697465535398677529"
	model := `{"status":10,"video_duration":88,"video_id":"v02ebeg10000db9e87nog65rc9sgpfm0","video_list":{"video_1":{"main_url":"https://v9-reading-video.qznovelvod.com/a/720p.mp4","video_meta":{"codec_type":"bytevc1","vheight":720},"encrypt_info":{"encrypt":true,"spade_a":"nLwS816KF8Jsjxf0R486wHS5DfdEjjnGaL0WxFu9JfKlu+1nZw=="}}}}`
	result := map[string]any{
		"BaseResp": map[string]any{"StatusCode": json.Number("0"), "StatusMessage": "success"},
		"code":     json.Number("0"),
		"data": map[string]any{
			videoID: map[string]any{
				"expire_time":  json.Number("1795076142"),
				"video_height": json.Number("720"),
				"video_model":  model,
			},
		},
	}
	got, err := hongguoPlaybackModelFromResult(result, videoID)
	if err != nil {
		t.Fatalf("v5 响应应解析出 model：%v", err)
	}
	media, err := selectHongguoAppVideoList(got)
	if err != nil {
		t.Fatalf("v5 model 应产出可播地址：%v", err)
	}
	if !strings.HasSuffix(media.URL, "720p.mp4") {
		t.Fatalf("地址不对：%s", media.URL)
	}
	if len(media.CENCKey) != 16 {
		t.Fatalf("CENC key 应为 16 字节，实际 %d", len(media.CENCKey))
	}
	if want := "195c21c7dd8de75cb71be08dfa4ae6f3"; hex.EncodeToString(media.CENCKey) != want {
		t.Fatalf("CENC key 与真网向量不符：%x", media.CENCKey)
	}
}

// 2026-11-12：单集 POST 的响应把 model 直接铺在 data.video_model（字符串），
// 没有 video_model_data.<videoID> 这一层。
func TestHongguoPlaybackModelFromVideoModelV1(t *testing.T) {
	const videoID = "7703870387817303064"
	model := `{"status":10,"video_duration":119.282,"video_list":{"video_1":{"main_url":"https://v5-reading-video-d.qznovelvod.com/a/hvc1.mp4","video_meta":{"codec_type":"bytevc1","definition":"1080p"}}}}`
	result := map[string]any{
		"BaseResp": map[string]any{"StatusCode": 0},
		"code":     0,
		"data": map[string]any{
			"expire_time":  1794475338,
			"video_height": 720,
			"video_width":  1280,
			"video_model":  model,
		},
	}
	got, err := hongguoPlaybackModelFromResult(result, videoID)
	if err != nil {
		t.Fatalf("应解析出单集 POST 的 model：%v", err)
	}
	if got := mapString(got, "video_duration"); got != "119.282" {
		t.Fatalf("model 时长不对：%q", got)
	}
	if len(hongguoVideoRows(got["video_list"])) != 1 {
		t.Fatal("应解析出 1 档清晰度")
	}
}

func TestHongguoModelNeedsCodecRescue(t *testing.T) {
	row := func(codec, gear string) map[string]any {
		return map[string]any{
			"main_url":     "https://v5-reading-video-d.qznovelvod.com/a/720p.mp4",
			"video_meta":   map[string]any{"codec_type": codec, "definition": "720p"},
			"gear_des_key": gear,
		}
	}
	list := func(rows ...map[string]any) map[string]any {
		values := make([]any, 0, len(rows))
		for _, item := range rows {
			values = append(values, item)
		}
		return map[string]any{"video_duration": 119.282, "video_list": values}
	}
	cases := []struct {
		name  string
		model map[string]any
		want  bool
	}{
		{"全档 bytevc2", list(row("bytevc2", "0:MP4|2:bytevc2"), row("bytevc2", "0:MP4|2:bytevc2")), true},
		{"只有 gear 标 bytevc2", list(map[string]any{"gear_des_key": "0:MP4|2:bytevc2"}), true},
		{"全档 bytevc1", list(row("bytevc1", "0:MP4|2:h265_hvc1")), false},
		{"混合档位", list(row("bytevc2", ""), row("bytevc1", "")), false},
		{"缺编码字段", list(map[string]any{"main_url": "https://x/a.mp4"}), false},
		{"空清单", map[string]any{"video_list": []any{}}, false},
	}
	for _, item := range cases {
		if got := hongguoModelNeedsCodecRescue(item.model); got != item.want {
			t.Errorf("%s：want %v got %v", item.name, item.want, got)
		}
	}
}

// 用户报的《万倍返还…第二季》第 7 集形态：GET tab 只给 bytevc2，
// 生产必须补一发单集 POST 换到 hvc1，且这一发仍要用播放器专用签名。
func TestHongguoPlaybackRescuesBytevc2OnlyEpisode(t *testing.T) {
	const videoID = "7703870387817303064"
	tabBody := hongguoModelBody(t, videoID, map[string]any{
		"status":         10,
		"video_duration": 119.282,
		"video_list": []any{
			map[string]any{
				"main_url":     "https://v5-reading-video-d.qznovelvod.com/a/bvc2.mp4",
				"video_meta":   map[string]any{"codec_type": "bytevc2", "vheight": 1080},
				"gear_des_key": "0:MP4|1:encrypt|2:bytevc2|4:1080p",
			},
		},
	})
	v1Model := `{"status":10,"video_duration":119.282,"video_list":{"video_1":{"main_url":"https://v5-reading-video-d.qznovelvod.com/a/hvc1.mp4","video_meta":{"codec_type":"bytevc1","definition":"1080p","vheight":1080}}}}`
	v1Body, err := json.Marshal(map[string]any{
		"BaseResp": map[string]any{"StatusCode": 0},
		"code":     0,
		"data":     map[string]any{"video_model": v1Model},
	})
	if err != nil {
		t.Fatal(err)
	}
	tabCount, postCount := 0, 0
	var postHasPlayerSign, postHasMedusa bool
	var postDeviceID string
	d := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		path := request.URL.Path
		switch {
		case strings.Contains(path, "device_register"):
			return sourceFixtureResponse(request, http.StatusOK,
				`{"device_id_str":"76338817222429","install_id_str":"76338817226529"}`), nil
		case path == hongguoPlaybackModelV1Path:
			postCount++
			postHasPlayerSign = request.Header.Get("X-Gorgon") != "" && request.Header.Get("X-Argus") != ""
			postHasMedusa = request.Header.Get("X-Medusa") != "" || request.Header.Get("X-Helios") != ""
			postDeviceID = request.URL.Query().Get("device_id")
			return sourceFixtureResponse(request, http.StatusOK, string(v1Body)), nil
		case strings.Contains(path, "multi_video_model"):
			tabCount++
			return sourceFixtureResponse(request, http.StatusOK, tabBody), nil
		default:
			return hongguoProbeResponse(request, 119*time.Second), nil
		}
	})
	media, err := d.resolveHongguoAppMedia(context.Background(), videoID)
	if err != nil {
		t.Fatalf("bytevc2-only 集应被救济成功，实际报错：%v", err)
	}
	if postCount != 1 {
		t.Fatalf("应补发 1 次单集 POST，实际 %d 次", postCount)
	}
	if tabCount != 1 {
		t.Fatalf("GET tab 首次成功后不应再试 legacy 路由，实际 %d 次", tabCount)
	}
	if !strings.HasSuffix(media.URL, "hvc1.mp4") {
		t.Fatalf("最终片源应来自 hvc1 档，实际 %s", media.URL)
	}
	if !postHasPlayerSign || postHasMedusa {
		t.Fatalf("救济请求签名不对：player=%v medusa=%v", postHasPlayerSign, postHasMedusa)
	}
	// 2026-11-12 实测：救济若拿目录侧（可能未注册）的 fallback 身份发，
	// device_id 为空 → 上游回空正文 → 静默退回 bvc2，用户仍然播不了。
	// 必须沿用主取流成功那一发的新注册身份。
	if postDeviceID != "76338817222429" {
		t.Fatalf("救济必须用主取流的新身份，实际 device_id=%q", postDeviceID)
	}
}

// 正常集（bytevc1 / 明文）不该为编码救济多发一跳请求。
func TestHongguoPlaybackSkipsCodecRescueForNormalEpisode(t *testing.T) {
	const videoID = "7703870385393011736"
	tabBody := hongguoModelBody(t, videoID, map[string]any{
		"status":         10,
		"video_duration": 119.142,
		"video_list": []any{
			map[string]any{
				"main_url":     "https://v5-reading-video-d.qznovelvod.com/a/hvc1.mp4",
				"video_meta":   map[string]any{"codec_type": "bytevc1", "vheight": 1080},
				"gear_des_key": "0:MP4|1:encrypt|2:h265_hvc1|4:1080p",
			},
		},
	})
	postCount := 0
	d := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		switch {
		case strings.Contains(request.URL.Path, "device_register"):
			return sourceFixtureResponse(request, http.StatusOK,
				`{"device_id_str":"76338817222429","install_id_str":"76338817226529"}`), nil
		case request.URL.Path == hongguoPlaybackModelV1Path:
			postCount++
			return sourceFixtureResponse(request, http.StatusOK, `{"code":0}`), nil
		case strings.Contains(request.URL.Path, "multi_video_model"):
			return sourceFixtureResponse(request, http.StatusOK, tabBody), nil
		default:
			return hongguoProbeResponse(request, 119*time.Second), nil
		}
	})
	if _, err := d.resolveHongguoAppMedia(context.Background(), videoID); err != nil {
		t.Fatalf("正常集不该取流失败：%v", err)
	}
	if postCount != 0 {
		t.Fatalf("正常集不该补发单集 POST，实际 %d 次", postCount)
	}
}

// 0.9.4：全档 bytevc2 且救济失败时，不能把这份大概率不可播的地址钉进
// 10 分钟短缓存。否则一次救济抖动就让这一集在「切集卡住、下一集正常、
// 退出重进才好」里循环；不缓存，下次切回来会重新取流并重新尝试救济。
func TestHongguoPlaybackDoesNotCacheUnrescuedBytevc2(t *testing.T) {
	const videoID = "7703870387817303064"
	tabBody := hongguoModelBody(t, videoID, map[string]any{
		"status":         10,
		"video_duration": 119.282,
		"video_list": []any{
			map[string]any{
				"main_url":     "https://v5-reading-video-d.qznovelvod.com/a/bvc2.mp4",
				"video_meta":   map[string]any{"codec_type": "bytevc2", "vheight": 1080},
				"gear_des_key": "0:MP4|1:encrypt|2:bytevc2|4:1080p",
			},
		},
	})
	postCount := 0
	d := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		switch {
		case strings.Contains(request.URL.Path, "device_register"):
			return sourceFixtureResponse(request, http.StatusOK,
				`{"device_id_str":"76338817222429","install_id_str":"76338817226529"}`), nil
		case request.URL.Path == hongguoPlaybackModelV1Path:
			postCount++
			// 模拟救济接口抖动返回空正文，拿不到 hvc1 档位。
			return sourceFixtureResponse(request, http.StatusOK, ""), nil
		case strings.Contains(request.URL.Path, "multi_video_model"):
			return sourceFixtureResponse(request, http.StatusOK, tabBody), nil
		default:
			return hongguoProbeResponse(request, 119*time.Second), nil
		}
	})
	if _, err := d.resolveHongguoAppMedia(context.Background(), videoID); err != nil {
		t.Fatalf("救济失败时仍应保留原 model 返回，不该报错：%v", err)
	}
	if postCount != 1 {
		t.Fatalf("首次取流应补发 1 次救济 POST，实际 %d 次", postCount)
	}
	if _, ok := d.hongguoMediaCacheGet(videoID); ok {
		t.Fatal("全档 bytevc2 且救济失败的地址不该写进短缓存，否则本集会被钉死到重启")
	}
	// 再取一次：由于没有缓存，必须重新走救济，而不是命中坏地址。
	if _, err := d.resolveHongguoAppMedia(context.Background(), videoID); err != nil {
		t.Fatalf("二次取流不该失败：%v", err)
	}
	if postCount != 2 {
		t.Fatalf("二次取流应重新尝试救济，累计 2 次 POST，实际 %d 次", postCount)
	}
}
