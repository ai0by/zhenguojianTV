package core

import (
	"fmt"
	"testing"
)

func TestCatalogPagingAndStageAggregate(t *testing.T) {
	engine := &nativeEngine{
		directory:     t.TempDir(),
		catalogs:      map[string][]nativeDrama{},
		catalogStates: map[string]nativeCatalogState{},
	}
	items := make([]nativeDrama, 0, 250)
	for i := 0; i < 250; i++ {
		items = append(items, nativeDrama{
			ID: fmt.Sprintf("taohua:%d", i), Source: sourceTaohua,
			Title: fmt.Sprintf("剧%d", i), Category: "国产精品",
			Cover: "https://example.com/c.jpg", Description: "简介",
			Heat: fmt.Sprintf("%d万", i), Episodes: 10,
		})
	}
	result := nativeCatalogResult{Items: items[:100], Page: 1, HasMore: true}
	if err := engine.saveCatalogCache(sourceTaohua, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 100 || result.Total != 100 {
		t.Fatalf("page1 result = %d items total %d", len(result.Items), result.Total)
	}
	// 第二页落库后整桶 250，响应仍只回本页。
	result2 := nativeCatalogResult{Items: items[100:250], Page: 2, HasMore: false}
	if err := engine.saveCatalogCache(sourceTaohua, &result2); err != nil {
		t.Fatal(err)
	}
	if len(result2.Items) != 150 || result2.Total != 250 {
		t.Fatalf("page2 result = %d items total %d", len(result2.Items), result2.Total)
	}
	page := engine.nativeCachedPage(sourceTaohua, 2)
	if len(page.Items) != 100 || page.Total != 250 || !page.HasMore || page.Page != 2 {
		t.Fatalf("cached page2 = %d total %d hasMore %v page %d", len(page.Items), page.Total, page.HasMore, page.Page)
	}
	stage := engine.nativeStage(sourceTaohua)
	if stage.Total != 250 || stage.Counts["国产精品"] != 250 ||
		len(stage.Sections["国产精品"]) != 4 || len(stage.Billboard) != 25 ||
		stage.Label != "热榜" {
		t.Fatalf("stage = total %d counts %v sections %d billboard %d label %s",
			stage.Total, stage.Counts, len(stage.Sections["国产精品"]), len(stage.Billboard), stage.Label)
	}
	if stage.Billboard[0].ID != "taohua:249" {
		t.Fatalf("billboard top = %s", stage.Billboard[0].ID)
	}
	refs := engine.catalogRefsLocked("taohua:7")
	if len(refs) != 1 || refs[0].index != 7 {
		t.Fatalf("refs = %+v", refs)
	}
}
