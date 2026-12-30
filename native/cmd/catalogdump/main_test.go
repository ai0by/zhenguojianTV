package main

import (
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func pageOf(hasMore bool, ids ...string) catalogPage {
	items := make([]json.RawMessage, 0, len(ids))
	for _, id := range ids {
		items = append(items, json.RawMessage(fmt.Sprintf(`{"id":%q}`, id)))
	}
	return catalogPage{Items: items, HasMore: hasMore}
}

func scriptedFetcher(pages map[int]catalogPage, calls *[]int) catalogFetcher {
	return func(source, category string, page int) (catalogPage, error) {
		*calls = append(*calls, page)
		result, ok := pages[page]
		if !ok {
			return catalogPage{}, fmt.Errorf("unexpected page %d", page)
		}
		return result, nil
	}
}

func TestDumpContinuesPastZeroAddedPage(t *testing.T) {
	// 2048AI 回归：中间一页全是已见条目（零新增）不等于到底，
	// 后面的页还有新条目，必须继续翻。
	// 零新增但 id 不同的页（主排序已抓过、分类枚举再遇到）不能收尾。
	var calls []int
	fetch := scriptedFetcher(map[int]catalogPage{
		1: pageOf(true, "a", "b"),
		2: pageOf(true, "x", "y"), // x/y 已在 seen 里，零新增但不是重复页
		3: pageOf(false, "c"),
	}, &calls)
	seen := map[string]bool{"x": true, "y": true}
	items, more, err := dumpCatalogPagesWith(fetch, "s", "cat", 10, seen, nil)
	if err != nil {
		t.Fatal(err)
	}
	if more {
		t.Fatal("翻到 hasMore=false 应判定到底")
	}
	if len(items) != 3 {
		t.Fatalf("应抓到 a/b/c 共 3 条，实际 %d 条", len(items))
	}
	if len(calls) != 3 {
		t.Fatalf("应翻 3 页，实际调用 %v", calls)
	}
}

func TestDumpStopsOnRepeatedPage(t *testing.T) {
	var calls []int
	fetch := scriptedFetcher(map[int]catalogPage{
		1: pageOf(true, "a", "b"),
		2: pageOf(true, "b", "a"), // 与上一页 id 集合完全相同
		3: pageOf(true, "c"),
	}, &calls)
	items, more, err := dumpCatalogPagesWith(fetch, "s", "", 10, map[string]bool{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if more {
		t.Fatal("重复页收尾应判定到底")
	}
	if len(items) != 2 || len(calls) != 2 {
		t.Fatalf("应在第 2 页收尾，items=%d calls=%v", len(items), calls)
	}
}

func TestDumpStopsOnEmptyPageAndNoMore(t *testing.T) {
	var calls []int
	fetch := scriptedFetcher(map[int]catalogPage{
		1: pageOf(true, "a"),
		2: pageOf(true),
	}, &calls)
	_, more, err := dumpCatalogPagesWith(fetch, "s", "", 10, map[string]bool{}, nil)
	if err != nil || more {
		t.Fatalf("空页应到底，more=%v err=%v", more, err)
	}
}

func TestDumpReportsMoreAtPageLimit(t *testing.T) {
	var calls []int
	fetch := scriptedFetcher(map[int]catalogPage{
		1: pageOf(true, "a"),
		2: pageOf(true, "b"),
	}, &calls)
	_, more, err := dumpCatalogPagesWith(fetch, "s", "", 2, map[string]bool{}, nil)
	if err != nil || !more {
		t.Fatalf("撞上限应 more=true，more=%v err=%v", more, err)
	}
}

func TestRateLimitRetryWaitsAndRecovers(t *testing.T) {
	var waits []time.Duration
	original := sleepBeforeRetry
	sleepBeforeRetry = func(d time.Duration) { waits = append(waits, d) }
	defer func() { sleepBeforeRetry = original }()

	attempts := 0
	fetch := func(source, category string, page int) (catalogPage, error) {
		attempts++
		if attempts < 3 {
			return catalogPage{}, fmt.Errorf("HTTP 429，请在 60 秒后重试")
		}
		return pageOf(false, "a"), nil
	}
	items, more, err := dumpCatalogPagesWith(fetch, "51duanju", "", 10, map[string]bool{}, nil)
	if err != nil || more || len(items) != 1 {
		t.Fatalf("429 重试后应成功，items=%d more=%v err=%v", len(items), more, err)
	}
	if len(waits) != 2 || waits[0] != 60*time.Second {
		t.Fatalf("应按站方提示等 60 秒重试两次，实际 %v", waits)
	}
}

func TestRateLimitRetryExhausts(t *testing.T) {
	original := sleepBeforeRetry
	sleepBeforeRetry = func(time.Duration) {}
	defer func() { sleepBeforeRetry = original }()

	attempts := 0
	fetch := func(source, category string, page int) (catalogPage, error) {
		attempts++
		return catalogPage{}, fmt.Errorf("HTTP 429")
	}
	_, _, err := dumpCatalogPagesWith(fetch, "51duanju", "", 10, map[string]bool{}, nil)
	if err == nil {
		t.Fatal("429 重试耗尽应报错")
	}
	if attempts != maxRateLimitRetries+1 {
		t.Fatalf("应尝试 %d 次，实际 %d 次", maxRateLimitRetries+1, attempts)
	}
}

func TestNonRateLimitErrorDoesNotRetry(t *testing.T) {
	attempts := 0
	fetch := func(source, category string, page int) (catalogPage, error) {
		attempts++
		return catalogPage{}, fmt.Errorf("HTTP 403")
	}
	_, _, err := dumpCatalogPagesWith(fetch, "s", "", 10, map[string]bool{}, nil)
	if err == nil || attempts != 1 {
		t.Fatalf("非 429 不应重试，attempts=%d err=%v", attempts, err)
	}
}

func TestCatalogPagePaceOnlyFor51(t *testing.T) {
	if catalogPagePace("51duanju") != 300*time.Millisecond {
		t.Fatal("51 目录翻页应限速 300ms")
	}
	if catalogPagePace("hongguo") != 0 {
		t.Fatal("其他站源不限速")
	}
	var paced []time.Duration
	old := pagePaceSleep
	pagePaceSleep = func(d time.Duration) { paced = append(paced, d) }
	defer func() { pagePaceSleep = old }()
	var calls []int
	fetch := scriptedFetcher(map[int]catalogPage{
		1: pageOf(true, "a"),
		2: pageOf(false, "b"),
	}, &calls)
	if _, _, err := dumpCatalogPagesWith(fetch, "51duanju", "", 10, map[string]bool{}, nil); err != nil {
		t.Fatal(err)
	}
	if len(paced) != 1 || paced[0] != 300*time.Millisecond {
		t.Fatalf("两页之间应限速一次，实际 %v", paced)
	}
}

func TestEffectivePagesBigSources(t *testing.T) {
	// 大库七源全量（开分类枚举）+ pages 为默认值 6/2000 ⇒ 放宽 10000
	// （2026-12-29 实测五源全部撞 4000 页未到底）。
	for _, source := range []string{"senlin", "taohua", "shayu", "zy155", "naixx", "91md", "2048ai"} {
		if effectivePages(source, 6, true) != 10000 ||
			effectivePages(source, 2000, true) != 10000 {
			t.Fatalf("%s 全量应放宽到 10000 页", source)
		}
		// 增量不开分类枚举不放宽；显式传其它值尊重原值。
		if effectivePages(source, 6, false) != 6 ||
			effectivePages(source, 2000, false) != 2000 ||
			effectivePages(source, 100, true) != 100 {
			t.Fatalf("%s 增量/显式 pages 不应放宽", source)
		}
	}
	if effectivePages("modu", 2000, true) != 2000 ||
		effectivePages("hongguo", 6, true) != 6 {
		t.Fatal("非大库源不应放宽")
	}
}

func TestDumpSourceSkipsEmptyCategories(t *testing.T) {
	// 空分类（第 1 页空列表，或站源回「暂未返回剧集」）不采集、不置 truncated；
	// 有数据的分类照常收集。
	fetch := func(source, category string, page int) (catalogPage, error) {
		switch category {
		case "":
			return pageOf(false, "main"), nil
		case "empty-list":
			return catalogPage{Items: nil, HasMore: false, Page: 1}, nil
		case "no-episode":
			return catalogPage{}, fmt.Errorf("站源暂未返回剧集，请稍后刷新")
		default:
			return pageOf(false, "cat-"+category), nil
		}
	}
	categories := func(string) ([]string, error) {
		return []string{"empty-list", "no-episode", "good"}, nil
	}
	items, truncated, err := dumpSourceWith(fetch, categories, "shayu", 3, true, 4)
	if err != nil {
		t.Fatal(err)
	}
	if truncated {
		t.Fatal("空分类不应置 truncated")
	}
	if len(items) != 2 {
		t.Fatalf("应只保留主排序+有数据分类 2 条，实际 %d", len(items))
	}
}

func TestDumpCategoriesConcurrentDedup(t *testing.T) {
	var inFlight, maxInFlight atomic.Int32
	fetch := func(source, category string, page int) (catalogPage, error) {
		current := inFlight.Add(1)
		for {
			peak := maxInFlight.Load()
			if current <= peak || maxInFlight.CompareAndSwap(peak, current) {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
		inFlight.Add(-1)
		if category == "" {
			return pageOf(false, "main", "shared"), nil
		}
		// 每类都含 shared（与主排序/其它类重复）+ 本类独有条目。
		return pageOf(false, "shared", "cat-"+category), nil
	}
	categories := func(string) ([]string, error) {
		return []string{"1", "2", "3", "4", "5", "6", "7", "8"}, nil
	}
	items, truncated, err := dumpSourceWith(fetch, categories, "senlin", 10, true, 4)
	if err != nil || truncated {
		t.Fatalf("并发枚举失败 truncated=%v err=%v", truncated, err)
	}
	// main + shared + 8 类独有 = 10，重复条目只留一份。
	if len(items) != 10 {
		t.Fatalf("去重后应 10 条，实际 %d", len(items))
	}
	seen := map[string]bool{}
	for _, item := range items {
		id := dramaID(item)
		if seen[id] {
			t.Fatalf("条目重复: %s", id)
		}
		seen[id] = true
	}
	if peak := maxInFlight.Load(); peak < 2 || peak > 4 {
		t.Fatalf("分类并发应在 2..4 路，实际峰值 %d", peak)
	}
}

func TestDumpCategoryFailureMarksTruncated(t *testing.T) {
	fetch := func(source, category string, page int) (catalogPage, error) {
		if category == "bad" {
			return catalogPage{}, fmt.Errorf("HTTP 403")
		}
		if category == "" {
			return pageOf(false, "main"), nil
		}
		return pageOf(true, "cat-"+category), nil // 撞 pages 上限
	}
	categories := func(string) ([]string, error) {
		return []string{"bad", "deep"}, nil
	}
	items, truncated, err := dumpSourceWith(fetch, categories, "shayu", 1, true, 4)
	if err != nil {
		t.Fatal(err)
	}
	if !truncated {
		t.Fatal("分类失败/撞上限应置 truncated")
	}
	if len(items) != 2 {
		t.Fatalf("主排序+成功分类条目应保留，实际 %d", len(items))
	}
}
