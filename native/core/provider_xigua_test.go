package core

import "testing"

func TestParseXiguaCardsFieldsAndExclusion(t *testing.T) {
	raw := []byte(`{"data":{"items":[
		{"id":3709,"title":"都市丽人","cover":"https://pic.efzstic.cn/a.png","description":"d","episode_count":15,"hot":681480,"score":8.6,"is_finished":true,"created_at":"2026-10-22 21:00:16","tags":["都市"]},
		{"id":1,"title":"校园故事","episode_count":3,"hot":10,"score":0,"is_finished":false,"tags":[]},
		{"id":2,"title":"普通标题","episode_count":3,"hot":10,"tags":["乱伦"]}
	],"pagination":{"page":1,"pages":33,"total":780}}}`)
	items, pages := parseXiguaCards(raw, "AI 短剧")
	if pages != 33 || len(items) != 1 {
		t.Fatalf("pages=%d items=%d", pages, len(items))
	}
	drama := items[0]
	if drama.Source != sourceXigua || drama.SourceID != "3709" || drama.Score != "8.6分" ||
		drama.ReleaseStatus != "finished" || drama.Remark != "全15集" || drama.Views == "" {
		t.Fatalf("unexpected drama: %+v", drama)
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
