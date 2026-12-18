package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

func (d *Downloader) loadRankingCache() {
	cache := &d.rankings
	cache.pages, cache.pending = map[string]rankingPage{}, map[string]*rankingCall{}
	file, err := os.Open(filepath.Join(d.cfg.dataDir, "rankings.json"))
	if err != nil {
		return
	}
	defer file.Close()
	body, err := io.ReadAll(io.LimitReader(file, (8<<20)+1))
	if err != nil || len(body) > 8<<20 {
		return
	}
	var pages map[string]rankingPage
	if json.Unmarshal(body, &pages) != nil {
		return
	}
	for key, page := range pages {
		board, valid := findRankingBoard(page.BoardID)
		age := time.Since(page.FetchedAt)
		if !valid || !nativeSourceAvailable(board.Source) || page.Page < 1 || page.Page > 500 ||
			key != page.BoardID+":"+strconv.Itoa(page.Page) || age < 0 || age >= 24*time.Hour || len(page.Items) > 100 {
			continue
		}
		valid = true
		for _, item := range page.Items {
			if sourceFromDramaID(item.Drama.ID) != board.Source || item.Rank < 1 {
				valid = false
				break
			}
		}
		if valid && len(cache.pages) < 128 {
			cache.pages[key] = page
		}
	}
}

func (d *Downloader) writeRankingCacheLocked() {
	if d.cfg.dataDir == "" {
		return
	}
	body, err := json.Marshal(d.rankings.pages)
	if err == nil && len(body) <= 8<<20 {
		_ = writeNativeCacheFile(filepath.Join(d.cfg.dataDir, "rankings.json"), body)
	}
}

func (engine *nativeEngine) nativeRanking(ctx context.Context, input nativeInput) (any, error) {
	board, found := findRankingBoard(input.Board)
	if !found || !nativeSourceAvailable(board.Source) {
		return nil, errNativeBuildSource
	}
	if input.Page < 1 || input.Page > 500 {
		return nil, errors.New("榜单页码无效")
	}
	page, err := engine.downloader.loadRankingPage(ctx, board, input.Page, input.Force)
	if err != nil {
		return nil, err
	}
	type item struct {
		Rank   int         `json:"rank"`
		Drama  nativeDrama `json:"drama"`
		Metric string      `json:"metric,omitempty"`
	}
	items := make([]item, 0, len(page.Items))
	engine.mu.Lock()
	defer engine.mu.Unlock()
	library := map[string]nativeDrama{}
	for _, drama := range engine.catalogs[board.Source] {
		library[drama.ID] = drama
	}
	fresh := make([]nativeDrama, 0, len(page.Items))
	for _, row := range page.Items {
		drama := nativeNormalize(row.Drama)
		if old, found := library[drama.ID]; found {
			drama = mergeNativeDrama(old, drama)
		}
		fresh = append(fresh, drama)
		items = append(items, item{Rank: row.Rank, Drama: drama, Metric: row.Metric})
	}
	if warning := engine.absorbRankingsLocked(board.Source, fresh); warning != "" {
		page.Warning = joinNativeWarnings(page.Warning, warning)
	}
	return map[string]any{"boardId": page.BoardID, "page": page.Page, "items": items,
		"hasMore": page.HasMore, "totalPages": page.TotalPages, "updatedText": page.UpdatedText,
		"fetchedAt": page.FetchedAt, "stale": page.Stale, "warning": page.Warning}, nil
}

// absorbRankingsLocked 把排行榜里的条目写回本地剧库（0.9.0）。
//
// 调用方必须已经持有 engine.mu —— 这样榜单 30 条只落一次盘，
// 而不是每条一次 writeCatalogDiskLocked（那个函数会 gzip 整个剧库，
// 单条调用会把 60 MiB 的库反复压缩几十遍）。
//
// 榜单条目通常带最新热度，这正好补上「热度远程采集 → 本地同步」这条链：
// 首页轮播、排序 chip 读的都是本地库，用户刷完排行榜回首页就能看到新热度。
//
// 不动 catalogStates：榜单不是目录流的一部分，改 Page/HasMore 会让首页
// 翻页状态错乱。
func (engine *nativeEngine) absorbRankingsLocked(source string, items []nativeDrama) string {
	source = canonicalProviderSource(source)
	if source == "" || len(items) == 0 {
		return ""
	}
	previous := engine.catalogs[source]
	index := make(map[string]int, len(previous))
	for position, drama := range previous {
		index[drama.ID] = position
	}
	changed, appended := false, make([]nativeDrama, 0, len(items))
	for _, item := range items {
		if item.ID == "" || sourceFromDramaID(item.ID) != source {
			continue
		}
		if position, found := index[item.ID]; found {
			merged := mergeNativeDrama(previous[position], item)
			if nativeDramaEqual(previous[position], merged) {
				continue
			}
			previous[position] = merged
			changed = true
			continue
		}
		index[item.ID] = len(previous) + len(appended)
		appended = append(appended, item)
		changed = true
	}
	if !changed {
		return ""
	}
	engine.catalogs[source] = append(append([]nativeDrama{}, previous...), appended...)
	if err := engine.writeCatalogDiskLocked(); err != nil {
		return err.Error()
	}
	return ""
}
