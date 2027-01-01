package core

import (
	"context"
	"testing"
)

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
