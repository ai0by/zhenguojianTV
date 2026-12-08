package core

import (
	"errors"
	"strings"
	"testing"
)

// 黄果剧场只有两条官方线路，国内出口对两者分别是超时与 TLS RST。
// 这类失败必须给出「配代理」的明确出口，而不是让用户以为剧坏了。
func TestHuangguoVideoLineErrorHintsProxy(t *testing.T) {
	cause := errors.New("dial tcp 104.21.59.218:443: connection reset by peer")
	err := wrapHuangguoVideoLineError("huangguo-video", cause)
	if err == nil {
		t.Fatal("网络不可达错误不能被吞掉")
	}
	message := err.Error()
	if !strings.Contains(message, "网络代理") {
		t.Fatalf("线路不可达时应提示配置代理，实际: %s", message)
	}
	if !strings.Contains(message, "connection reset") {
		t.Fatalf("原始错误信息要保留，方便排查，实际: %s", message)
	}
	if !errors.Is(err, cause) {
		t.Fatal("包装后仍应能 errors.Is 回原始错误")
	}
	if again := wrapHuangguoVideoLineError("huangguo-video", err); strings.Count(again.Error(), "网络代理") != 1 {
		t.Fatalf("重复包装会叠加提示，实际: %s", again.Error())
	}
}

func TestHuangguoVideoLineErrorLeavesOtherFailuresAlone(t *testing.T) {
	// 站点正常回 404：不是线路问题，不能引导用户去配代理。
	notFound := errors.New("HTTP 404")
	if got := wrapHuangguoVideoLineError("huangguo-video", notFound); got.Error() != "HTTP 404" {
		t.Fatalf("404 不应被改写成线路提示，实际: %s", got.Error())
	}
	// 黄果 AI 的镜像池完全不同，不能套剧场的文案。
	timeout := errors.New("dial tcp: i/o timeout")
	if got := wrapHuangguoVideoLineError("huangguoai", timeout); got.Error() != timeout.Error() {
		t.Fatalf("黄果 AI 不应套用剧场线路文案，实际: %s", got.Error())
	}
	if got := wrapHuangguoVideoLineError("51duanju", timeout); got.Error() != timeout.Error() {
		t.Fatalf("其它站源不应套用剧场线路文案，实际: %s", got.Error())
	}
}
