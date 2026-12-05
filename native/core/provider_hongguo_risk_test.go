package core

// 红果风控（110001）恢复路径的离线回归。
//
// 2026-12-05 真网实测：同一份代码、同一台设备，一分钟内可能 6/6 全部
// 110001，也可能 5/6 正常；上一轮 6 部里 2 部 110001、换设备救回 1 部。
// 所以这个码必须当「概率性状态」处理，而不是终态。

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestHongguoAppRequestRetriesRiskControl(t *testing.T) {
	var requests int32
	d := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		if atomic.AddInt32(&requests, 1) <= 2 {
			return sourceFixtureResponse(request, http.StatusOK, `{"code":110001,"message":"risk"}`), nil
		}
		return sourceFixtureResponse(request, http.StatusOK, `{"code":0,"data":{"ok":true}}`), nil
	})
	result, err := d.hongguoAppRequest(context.Background(), http.MethodPost, "/novel/x/v1/", nil, map[string]any{"a": 1})
	if err != nil {
		t.Fatalf("110001 后应换维度重试成功：%v", err)
	}
	if nestedMap(result, "data")["ok"] != true {
		t.Fatalf("返回内容不对：%v", result)
	}
	if got := atomic.LoadInt32(&requests); got != 3 {
		t.Fatalf("应当在第 3 次成功，实际请求 %d 次", got)
	}
}

func TestHongguoAppRequestRiskControlStopsAtBudget(t *testing.T) {
	var requests int32
	d := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		atomic.AddInt32(&requests, 1)
		return sourceFixtureResponse(request, http.StatusOK, `{"code":110001,"message":"risk"}`), nil
	})
	_, err := d.hongguoAppRequest(context.Background(), http.MethodPost, "/novel/x/v1/", nil, map[string]any{"a": 1})
	if err == nil {
		t.Fatal("一直风控时应当返回错误")
	}
	if !errors.Is(err, errHongguoRiskControl) {
		t.Fatalf("错误应当可识别为风控，实际：%v", err)
	}
	if got := atomic.LoadInt32(&requests); got != 3 {
		t.Fatalf("风控预算应为 3 次，实际 %d 次", got)
	}
}

// 其它业务码仍是终态：不能因为加了风控重试，把会话失效/内容下架也重试一遍。
func TestHongguoAppRequestKeepsOtherCodesTerminal(t *testing.T) {
	var requests int32
	d := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		atomic.AddInt32(&requests, 1)
		return sourceFixtureResponse(request, http.StatusOK, `{"code":100001,"message":"bad param"}`), nil
	})
	_, err := d.hongguoAppRequest(context.Background(), http.MethodPost, "/novel/x/v1/", nil, map[string]any{"a": 1})
	if err == nil {
		t.Fatal("非风控业务码应当返回错误")
	}
	if errors.Is(err, errHongguoRiskControl) {
		t.Fatalf("100001 不应被当成风控：%v", err)
	}
	if got := atomic.LoadInt32(&requests); got != 1 {
		t.Fatalf("非风控码不应重试，实际 %d 次", got)
	}
}

const hongguoRiskTestSeries = "7713099410963450905"

const hongguoRiskTestDetailBody = `{"code":0,"data":{"video_data":{` +
	`"series_id_str":"7713099410963450905","episode_cnt":"2","video_list":[` +
	`{"vid":"7713101235552783385","vid_index":"1","series_id":"7713099410963450905"},` +
	`{"vid":"7713101235552783386","vid_index":"2","series_id":"7713099410963450905"}]}}}`

// 请求内换过域名和 device_id 仍被风控时，详情应当换一台真注册过的设备再试。
func TestHongguoDetailResetsDeviceOnRiskControl(t *testing.T) {
	const freshDeviceID = "76338817222426"
	const freshInstallID = "76338817226527"
	var registrations int32
	var detailCalls int32

	d := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		if strings.Contains(request.URL.Path, "device_register") {
			atomic.AddInt32(&registrations, 1)
			return sourceFixtureResponse(request, http.StatusOK,
				`{"device_id_str":"`+freshDeviceID+`","install_id_str":"`+freshInstallID+`"}`), nil
		}
		atomic.AddInt32(&detailCalls, 1)
		// 只有换过设备之后（请求带的是新注册的设备号）才放行。
		if request.URL.Query().Get("device_id") == freshDeviceID {
			return sourceFixtureResponse(request, http.StatusOK, hongguoRiskTestDetailBody), nil
		}
		return sourceFixtureResponse(request, http.StatusOK, `{"code":110001,"message":"risk"}`), nil
	})

	// 先从「未注册」起步：首轮请求会被风控，随后换设备注册。
	client := d.hongguoClient()
	client.mu.Lock()
	client.state.Registered = false
	client.state.DeviceID = ""
	client.state.InstallID = ""
	client.mu.Unlock()
	if err := d.ensureHongguoDevice(context.Background()); err != nil {
		t.Fatalf("首次注册失败：%v", err)
	}
	client.mu.Lock()
	client.state.DeviceID = "7000000000000000001"
	client.state.InstallID = "7000000000000000002"
	client.mu.Unlock()

	entry, err := d.hongguoAppDetail(context.Background(), hongguoRiskTestSeries)
	if err != nil {
		t.Fatalf("风控后换设备应当救回：%v", err)
	}
	if len(entry.Chapters) != 2 {
		t.Fatalf("分集数量不对：%d", len(entry.Chapters))
	}
	if got := atomic.LoadInt32(&registrations); got != 2 {
		t.Fatalf("应当注册两台设备（初始 + 风控换机），实际 %d 次", got)
	}
	// 3 次风控重试 + 换设备后 1 次成功。
	if got := atomic.LoadInt32(&detailCalls); got != 4 {
		t.Fatalf("详情请求次数不对：%d", got)
	}
}

// 冷却期内不能连续换设备：十几部详情同时风控时，注册接口会被打出 444。
func TestHongguoDeviceResetThrottled(t *testing.T) {
	var registrations int32
	d := sourceFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		atomic.AddInt32(&registrations, 1)
		return sourceFixtureResponse(request, http.StatusOK,
			`{"device_id_str":"76338817222426","install_id_str":"76338817226527"}`), nil
	})
	client := d.hongguoClient()
	client.mu.Lock()
	client.state.Registered = false
	client.state.DeviceID = ""
	client.state.InstallID = ""
	client.mu.Unlock()

	reset, err := d.resetHongguoDeviceThrottled(context.Background())
	if err != nil || !reset {
		t.Fatalf("首次换设备应当执行：reset=%v err=%v", reset, err)
	}
	reset, err = d.resetHongguoDeviceThrottled(context.Background())
	if err != nil || reset {
		t.Fatalf("冷却期内不应再换设备：reset=%v err=%v", reset, err)
	}
	if got := atomic.LoadInt32(&registrations); got != 1 {
		t.Fatalf("冷却期内只应注册一次，实际 %d 次", got)
	}
}
