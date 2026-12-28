package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 剧库落盘改 gzip 之后：写出来的必须是 gzip，且能原样读回来（0.8.45）。
func TestCatalogCacheGzipRoundTrip(t *testing.T) {
	directory := t.TempDir()
	engine := &nativeEngine{
		directory:     directory,
		catalogs:      map[string][]nativeDrama{sourceHongguo: {{ID: sourceHongguo + ":1", Source: sourceHongguo, Title: "压缩剧", Episodes: 62}}},
		catalogStates: map[string]nativeCatalogState{sourceHongguo: {Page: 1, HasMore: true}},
		sourceRecords: map[string]nativeSourceRecord{},
	}
	engine.mu.Lock()
	err := engine.writeCatalogDiskLocked()
	engine.mu.Unlock()
	if err != nil {
		t.Fatalf("写剧库失败：%v", err)
	}
	body, err := os.ReadFile(filepath.Join(directory, "catalogs.json"))
	if err != nil {
		t.Fatalf("读回剧库文件失败：%v", err)
	}
	if len(body) < 2 || body[0] != 0x1f || body[1] != 0x8b {
		t.Fatalf("剧库文件不是 gzip（前两字节 %x）", body[:min(2, len(body))])
	}

	restored := &nativeEngine{directory: directory}
	restored.loadCatalogCache()
	items := restored.catalogs[sourceHongguo]
	if len(items) != 1 || items[0].Title != "压缩剧" || items[0].Episodes != 62 {
		t.Fatalf("gzip 读回的内容不对：%+v", items)
	}
}

// 老版本写的是明文 JSON，升级后必须还能读（不能因为换格式把用户剧库清空）。
func TestCatalogCacheStillReadsPlainJSON(t *testing.T) {
	directory := t.TempDir()
	plain, err := json.Marshal(nativeCatalogDisk{
		Version:  3,
		Catalogs: map[string][]nativeDrama{sourceHongguo: {{ID: sourceHongguo + ":2", Source: sourceHongguo, Title: "明文剧"}}},
	})
	if err != nil {
		t.Fatalf("构造明文剧库失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(directory, "catalogs.json"), plain, 0o600); err != nil {
		t.Fatalf("写明文剧库失败：%v", err)
	}
	engine := &nativeEngine{directory: directory}
	engine.loadCatalogCache()
	if items := engine.catalogs[sourceHongguo]; len(items) != 1 || items[0].Title != "明文剧" {
		t.Fatalf("明文剧库没读出来：%+v", items)
	}
}

// v4 起 MacCMS 分类改为接口 class 动态获取：旧版静态菜单不清仓，
// 保留作拉取失败兜底并标记 stale 待动态菜单替换；其余源照常保留。
func TestCatalogCacheV3KeepsMaccmsCategoryAsStaleFallback(t *testing.T) {
	directory := t.TempDir()
	plain, err := json.Marshal(nativeCatalogDisk{
		Version:  3,
		Catalogs: map[string][]nativeDrama{},
		Categories: map[string][]nativeCategory{
			sourceSenlin:     {{ID: "22", Name: "国产色情"}},
			sourceHuangguoAI: {{ID: "ai-duanju", Name: "AI 短剧"}},
		},
	})
	if err != nil {
		t.Fatalf("构造 v3 剧库失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(directory, "catalogs.json"), plain, 0o600); err != nil {
		t.Fatalf("写 v3 剧库失败：%v", err)
	}
	engine := &nativeEngine{directory: directory}
	engine.loadCatalogCache()
	if len(engine.categoryOptions[sourceSenlin]) != 1 || !engine.categoryStale[sourceSenlin] {
		t.Fatalf("旧版分类缓存应保留并标记 stale：%+v stale=%v",
			engine.categoryOptions[sourceSenlin], engine.categoryStale)
	}
	if len(engine.categoryOptions[sourceHuangguoAI]) != 1 {
		t.Fatalf("非 MacCMS 源分类缓存应保留：%+v", engine.categoryOptions)
	}
}

// 上限报错要带上真实体积，用户才知道该清多少。
func TestCatalogLimitErrorMentionsSize(t *testing.T) {
	err := &nativeCatalogLimitError{size: 96 << 20}
	if message := err.Error(); !strings.Contains(message, "96 MB") || !strings.Contains(message, "640 MB") {
		t.Fatalf("上限报错没写清体积：%q", message)
	}
	if wrapped := nativeSaveError("剧库", err); !strings.Contains(wrapped.Error(), "96 MB") {
		t.Fatalf("包装后丢失了体积信息：%q", wrapped.Error())
	}
}

// 空间不足的报错要给出「需要多少 / 还剩多少」。
func TestSpaceErrorMentionsNeedAndFree(t *testing.T) {
	message := (&nativeSpaceError{need: 80 << 20, free: 12 << 20}).Error()
	if !strings.Contains(message, "80 MB") || !strings.Contains(message, "12 MB") {
		t.Fatalf("空间不足的提示不完整：%q", message)
	}
	wrapped := nativeSaveError("剧库", &nativeSpaceError{need: 80 << 20, free: 12 << 20})
	if !strings.Contains(wrapped.Error(), "12 MB") {
		t.Fatalf("包装后丢失了剩余空间：%q", wrapped.Error())
	}
}
