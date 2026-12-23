package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

const huangguoAISearchFixture = `{
  "data": {
    "engine": "vector",
    "keyword": "总裁",
    "pagination": {"page": 1, "pages": 3, "size": 24, "total": 50},
    "type": "video",
    "items": [
      {
        "id": 6290,
        "title": "总裁的替身新娘",
        "cover": "https://pic.example.test/6290.jpg",
        "description": "搜索命中条目",
        "episode_count": 9,
        "total_episodes": 9,
        "tags": ["都市", "逆袭"],
        "score": 8.5,
        "is_finished": true
      },
      {
        "id": 17642,
        "title": "总裁夫人她又跑了",
        "cover": "https://pic.example.test/17642.jpg",
        "description": "第二条",
        "episode_count": 12,
        "tags": ["甜宠"],
        "score": 7.8
      }
    ]
  },
  "status": "ok"
}`

func TestParseHuangguoAISearchJSON(t *testing.T) {
	items, more := parseHuangguoAISearchJSON([]byte(huangguoAISearchFixture), "https://huangguoai.example.test/api/search?q=x", 1)
	if len(items) != 2 {
		t.Fatalf("搜索 JSON 解析条数错误: %d", len(items))
	}
	first := items[0]
	if first.ID != "huangguoai:6290" || first.SourceID != "6290" || first.Source != sourceHuangguoAI {
		t.Fatalf("搜索条目 ID 错误: %+v", first)
	}
	if first.Title != "总裁的替身新娘" || first.CoverURL != "https://pic.example.test/6290.jpg" {
		t.Fatalf("搜索条目字段错误: %+v", first)
	}
	if first.TotalEpisode != "9" || first.Score != "8.5分" {
		t.Fatalf("搜索条目集数/评分错误: %+v", first)
	}
	if len(first.Tags) != 2 {
		t.Fatalf("搜索条目标签错误: %+v", first.Tags)
	}
	if !more {
		t.Fatal("第 1 页应还有下一页（pages=3）")
	}
	if _, more := parseHuangguoAISearchJSON([]byte(huangguoAISearchFixture), "https://huangguoai.example.test/api/search?q=x", 3); more {
		t.Fatal("第 3 页不应再有下一页")
	}
}

func TestNativeCatalogHuangguoAISearchUsesOnlineAPI(t *testing.T) {
	var calls atomic.Int32
	var gotPath, gotQuery string
	var gotPage, gotSize string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		gotPath = r.URL.Path
		gotQuery = r.URL.Query().Get("q")
		gotPage = r.URL.Query().Get("page")
		gotSize = r.URL.Query().Get("size")
		if r.URL.Path != "/api/search" {
			t.Errorf("搜索请求路径错误: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var envelope map[string]any
		if err := json.Unmarshal([]byte(huangguoAISearchFixture), &envelope); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		data := envelope["data"].(map[string]any)
		pagination := data["pagination"].(map[string]any)
		page := 1
		fmt.Sscanf(r.URL.Query().Get("page"), "%d", &page)
		pagination["page"] = page
		json.NewEncoder(w).Encode(envelope)
	}))
	defer upstream.Close()

	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	engine.downloader.cfg.HuangguoAIURL = upstream.URL
	engine.downloader.limiter = newRequestLimiter(3, 0)

	result, err := engine.nativeCatalog(context.Background(), nativeInput{Source: sourceHuangguoAI, Query: "总裁", Page: 1})
	if err != nil {
		t.Fatalf("黄果AI 在线搜索失败: %v", err)
	}
	if calls.Load() == 0 || gotPath != "/api/search" || gotQuery != "总裁" || gotPage != "1" || gotSize != "24" {
		t.Fatalf("未调用真实搜索接口: calls=%d path=%q q=%q page=%q size=%q", calls.Load(), gotPath, gotQuery, gotPage, gotSize)
	}
	if len(result.Items) != 2 || !result.HasMore {
		t.Fatalf("搜索结果错误: %+v", result)
	}
	if result.Items[0].ID != "huangguoai:6290" {
		t.Fatalf("搜索结果条目错误: %+v", result.Items[0])
	}

	// 第 2 页：pages=3 → 仍应 HasMore。
	result, err = engine.nativeCatalog(context.Background(), nativeInput{Source: sourceHuangguoAI, Query: "总裁", Page: 2})
	if err != nil || !result.HasMore || gotPage != "2" {
		t.Fatalf("第 2 页搜索错误: %+v err=%v page=%q", result, err, gotPage)
	}
}

func TestNativeCatalogOfflineSearchForSourceWithoutOnlineSearch(t *testing.T) {
	var calls atomic.Int32
	engine := sourceFixtureEngine(t, func(request *http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, fmt.Errorf("unexpected request: %s", request.URL)
	})
	engine.catalogs[sourceWangguo] = []nativeDrama{
		{ID: "wangguo:1", Source: sourceWangguo, Title: "本地缓存示例"},
		{ID: "wangguo:2", Source: sourceWangguo, Title: "无关剧目"},
	}
	result, err := engine.nativeCatalog(context.Background(), nativeInput{Source: sourceWangguo, Query: "示例", Page: 1})
	if err != nil {
		t.Fatalf("没有在线搜索的站源应保留离线搜索: %v", err)
	}
	if !result.LocalSearch {
		t.Fatalf("离线搜索应标记 LocalSearch: %+v", result)
	}
	if len(result.Items) != 1 || result.Items[0].ID != "wangguo:1" {
		t.Fatalf("离线搜索结果错误: %+v", result.Items)
	}
	if calls.Load() != 0 {
		t.Fatalf("离线搜索不应发起网络请求: %d", calls.Load())
	}
}
