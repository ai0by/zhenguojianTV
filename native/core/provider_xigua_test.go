package core

import (
	"context"
	"testing"
)

func TestParseXiguaCardsFullCatalogWithoutKeywordFilter(t *testing.T) {
	raw := []byte(`{"data":{"items":[
		{"id":3709,"title":"都市丽人","cover":"https://pic.efzstic.cn/a.png","description":"d","episode_count":15,"hot":681480,"score":8.6,"is_finished":true,"created_at":"2026-10-22 21:00:16","tags":["都市"]},
		{"id":1,"title":"明星换脸故事","episode_count":3,"hot":10,"tags":["换脸","黑料"]},
		{"id":2,"title":"普通标题","episode_count":3,"hot":10,"tags":["乱伦","偷拍","破解"]},
		{"id":3,"title":"未成年记事","episode_count":3,"hot":10,"tags":[]},
		{"id":4,"title":"普通标题","episode_count":3,"hot":10,"tags":["萝莉"]}
	],"pagination":{"page":1,"pages":45,"total":1074}}}`)
	items, pages := parseXiguaCards(raw, "")
	if pages != 45 || len(items) != 3 {
		t.Fatalf("pages=%d items=%d", pages, len(items))
	}
	drama := items[0]
	if drama.Source != sourceXigua || drama.SourceID != "3709" || drama.Score != "8.6分" ||
		drama.ReleaseStatus != "finished" || drama.Remark != "全15集" || drama.Views == "" {
		t.Fatalf("unexpected drama: %+v", drama)
	}
	if items[1].SourceID != "1" || items[2].SourceID != "2" {
		t.Fatalf("keyword-filtered items missing: %+v", items)
	}
}

func TestXiguaCategoriesUseFullCatalog(t *testing.T) {
	engine := &nativeEngine{}
	categories, err := engine.nativeCategoriesFull(context.Background(), sourceXigua, false, false)
	if err != nil || len(categories) != 1 || categories[0].Name != "全部" {
		t.Fatalf("categories=%+v err=%v", categories, err)
	}
	if validNativeCategory(sourceXigua, "ai-duanju") {
		t.Fatal("legacy category whitelist still accepted")
	}
	if !validNativeCategory(sourceXigua, "") {
		t.Fatal("empty category should be accepted")
	}
}

func TestXiguaCanonicalAndMirrors(t *testing.T) {
	if canonicalProviderSource("x0kf2z.cxkdumxca.cc") != sourceXigua {
		t.Fatal("cxkdumxca host not recognized")
	}
	if providerSourceForURL("https://zg0rt.cxkdumxca.cc/video/1/") != sourceXigua {
		t.Fatal("xigua URL not recognized")
	}
	if len(xiguaBaseMirrors) != 11 || xiguaBaseMirrors[0] != "https://x0kf2z.cxkdumxca.cc" {
		t.Fatalf("unexpected mirrors: %v", xiguaBaseMirrors)
	}
}
