package core

import (
	"context"
	"os"
	"testing"
	"time"
)

// 黄果旧版联网冒烟：目录 → 详情。设 LEGACY_LIVE_TEST=1 才跑。
// 覆盖访客登录、API 线路选择与详情 token 链路（5009 刷新见离线用例）。
func TestLegacyLiveCatalogDetail(t *testing.T) {
	if os.Getenv("LEGACY_LIVE_TEST") != "1" {
		t.Skip("set LEGACY_LIVE_TEST=1 to test the live 黄果旧版 catalog and detail")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatalf("initialize native engine: %v", err)
	}
	d := engine.downloader
	items, _, err := d.fetchLegacyCatalogPage(ctx, 1)
	if err != nil || len(items) == 0 {
		t.Fatalf("catalog: count=%d error=%v", len(items), err)
	}
	_, chapters, err := d.fetchLegacyChapters(ctx, items[0].SourceID)
	if err != nil || len(chapters) == 0 {
		t.Fatalf("detail: chapters=%d error=%v", len(chapters), err)
	}
	t.Logf("catalog=%d detail chapters=%d endpoint=%s", len(items), len(chapters), d.apiBase)
}
