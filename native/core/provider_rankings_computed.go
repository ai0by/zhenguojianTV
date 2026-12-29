package core

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 计算榜：接口不认排序参数（by=hits 实测无效），用真字段本地排序。
// Giri limit=500 可全量拉取（3807 条约 8 请求），hits_day/week/month
// 为真日/周/月热度；魔都全量 9984 条接口 pagesize 上限 100、
// ac=detail 单页约 0.6MB，全量现拉不现实，优先本地剧库全量
// （快照同步/目录刷新后带 views），覆盖不足时各分类最新样本兜底，
// 口径在 UpdatedText 明示，不冒充全库榜。

const (
	computedRankingTop     = 100
	computedRankingPageLen = 20
	computedDatasetTTL     = 30 * time.Minute
)

type computedRankingEntry struct {
	drama  Drama
	metric int64
	online string
}

type computedDataset struct {
	entries   []computedRankingEntry
	scope     string
	fetchedAt time.Time
}

type computedRankingCache struct {
	mu   sync.Mutex
	sets map[string]computedDataset
}

func (d *Downloader) fetchComputedRankingPage(ctx context.Context, board rankingBoard, page int) (rankingPage, error) {
	if page < 1 || page > computedRankingTop/computedRankingPageLen {
		return rankingPage{}, errors.New("榜单页码无效")
	}
	var dataset computedDataset
	var err error
	switch board.Source {
	case sourceGiri:
		dataset, err = d.giriRankingDataset(ctx, board.upstreamKey)
	case sourceModu, sourceModuR18, source91MD:
		dataset, err = d.moduRankingDataset(ctx, board)
	default:
		return rankingPage{}, fmt.Errorf("不支持的计算榜站源 %s", board.Source)
	}
	if err != nil {
		return rankingPage{}, err
	}
	return computedRankingPage(dataset, board, page)
}

func computedRankingPage(dataset computedDataset, board rankingBoard, page int) (rankingPage, error) {
	entries := append([]computedRankingEntry{}, dataset.entries...)
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].metric != entries[j].metric {
			return entries[i].metric > entries[j].metric
		}
		if entries[i].online != entries[j].online {
			return entries[i].online > entries[j].online
		}
		return entries[i].drama.Title < entries[j].drama.Title
	})
	if len(entries) > computedRankingTop {
		entries = entries[:computedRankingTop]
	}
	if len(entries) == 0 {
		return rankingPage{}, errors.New(board.Name + "暂无可用数据，请先同步数据源或稍后刷新")
	}
	totalPages := (len(entries) + computedRankingPageLen - 1) / computedRankingPageLen
	if page > totalPages {
		return rankingPage{}, errors.New("榜单页码无效")
	}
	label := computedMetricLabel(board)
	start := (page - 1) * computedRankingPageLen
	end := start + computedRankingPageLen
	if end > len(entries) {
		end = len(entries)
	}
	result := rankingPage{
		HasMore:     page < totalPages,
		TotalPages:  totalPages,
		UpdatedText: dataset.scope + " · " + dataset.fetchedAt.Format("2006-01-02"),
	}
	for index := start; index < end; index++ {
		result.Items = append(result.Items, rankingItem{
			Rank:   index + 1,
			Drama:  entries[index].drama,
			Metric: label + " " + strconv.FormatInt(entries[index].metric, 10),
		})
	}
	return result, nil
}

func computedMetricLabel(board rankingBoard) string {
	switch board.upstreamKey {
	case "day":
		return "日热度"
	case "week":
		return "周热度"
	case "month":
		return "月热度"
	default:
		return "总播放量"
	}
}

func (d *Downloader) cachedComputedDataset(key string) (computedDataset, bool) {
	d.computedRankings.mu.Lock()
	defer d.computedRankings.mu.Unlock()
	set, found := d.computedRankings.sets[key]
	if !found || time.Since(set.fetchedAt) > computedDatasetTTL {
		return computedDataset{}, false
	}
	return set, true
}

func (d *Downloader) storeComputedDataset(key string, set computedDataset) {
	d.computedRankings.mu.Lock()
	defer d.computedRankings.mu.Unlock()
	if d.computedRankings.sets == nil {
		d.computedRankings.sets = map[string]computedDataset{}
	}
	d.computedRankings.sets[key] = set
}

// giriRankingDataset 全量拉取目录行（limit=500 实测可用），
// 三张榜共用同一份原始行、只换指标，缓存按指标分开存排序前条目。
func (d *Downloader) giriRankingDataset(ctx context.Context, window string) (computedDataset, error) {
	key := sourceGiri + ":" + window
	if set, found := d.cachedComputedDataset(key); found {
		return set, nil
	}
	entries := []computedRankingEntry{}
	seen := map[string]bool{}
	total := 0
	for offset := 0; offset < 500*20; offset += 500 {
		values := url.Values{"offset": {strconv.Itoa(offset)}, "limit": {"500"}}
		var payload giriListPayload
		if err := d.giriRequest(ctx, "get_list", values, &payload); err != nil {
			return computedDataset{}, err
		}
		if payload.Code != 1 {
			return computedDataset{}, errors.New("Giri动漫接口错误：" + truncate(strings.TrimSpace(payload.Msg), 120))
		}
		total = int(payload.Info.Total)
		for _, row := range payload.Info.Rows {
			drama := giriDramaFromRow(row)
			if drama.ID == "" || drama.Title == "" || seen[drama.ID] {
				continue
			}
			seen[drama.ID] = true
			metric := int64(row.HitsDay)
			switch window {
			case "week":
				metric = int64(row.HitsWeek)
			case "month":
				metric = int64(row.HitsMon)
			}
			entries = append(entries, computedRankingEntry{drama: drama, metric: metric, online: drama.OnlineDate})
		}
		if len(payload.Info.Rows) < 500 || (total > 0 && len(seen) >= total) {
			break
		}
	}
	if len(entries) == 0 {
		return computedDataset{}, errors.New("Giri动漫榜单未返回内容，站点可能暂不可用")
	}
	set := computedDataset{
		entries:   entries,
		scope:     fmt.Sprintf("全库 %d 条按%s排序", len(entries), computedMetricLabel(rankingBoard{upstreamKey: window})),
		fetchedAt: time.Now(),
	}
	d.storeComputedDataset(key, set)
	return set, nil
}

func parseViewsMetric(text string) int64 {
	value, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
	if err != nil || value < 0 {
		return 0
	}
	return value
}

// moduLibraryDataset 用本地剧库全量排（仅魔都双源按分类白名单过滤）。
func (d *Downloader) moduLibraryDataset(board rankingBoard) (computedDataset, bool) {
	if d.rankingLibrary == nil {
		return computedDataset{}, false
	}
	profile, found := maccmsAPIProfileFor(board.Source)
	if !found {
		return computedDataset{}, false
	}
	recent := board.upstreamKey == "recent"
	cutoff := time.Now().AddDate(0, 0, -7).Format("2006-01-02")
	entries := []computedRankingEntry{}
	withViews := 0
	for _, row := range d.rankingLibrary(board.Source) {
		if row.Source != board.Source || row.Title == "" {
			continue
		}
		// 魔都双源保留分类过滤：旧全站缓存混入的里番/伦理不进榜单。
		if !profile.categoryNameAllowed(row.Category) {
			continue
		}
		metric := parseViewsMetric(row.Views)
		if metric > 0 {
			withViews++
		}
		if recent && row.OnlineDate < cutoff {
			continue
		}
		entries = append(entries, computedRankingEntry{
			drama: Drama{
				ID: row.ID, Source: row.Source, SourceID: row.SourceID,
				Title: row.Title, Name: row.Title, Cover: row.Cover, CoverURL: row.Cover,
				EpisodeCount: row.Episodes, Category: row.Category, ChannelName: profile.name,
				Remark: row.Remark, Score: row.Score, Views: row.Views,
				OnlineDate: row.OnlineDate, ReleaseStatus: row.ReleaseStatus, PlayURL: row.PlayURL,
			},
			metric: metric, online: row.OnlineDate,
		})
	}
	threshold := 100
	if recent {
		threshold = 20
	}
	recentWithViews := 0
	for _, entry := range entries {
		if entry.metric > 0 {
			recentWithViews++
		}
	}
	if withViews < threshold || recentWithViews < threshold || len(entries) == 0 {
		return computedDataset{}, false
	}
	scope := fmt.Sprintf("本地剧库 %d 条按总播放量排序", len(entries))
	if recent {
		scope = fmt.Sprintf("本地剧库近7天更新 %d 条按总播放量排序", len(entries))
	}
	return computedDataset{entries: entries, scope: scope, fetchedAt: time.Now()}, true
}

func (d *Downloader) moduRankingDataset(ctx context.Context, board rankingBoard) (computedDataset, error) {
	if set, found := d.moduLibraryDataset(board); found {
		return set, nil
	}
	key := board.Source + ":" + board.upstreamKey
	if set, found := d.cachedComputedDataset(key); found {
		return set, nil
	}
	profile, found := maccmsAPIProfileFor(board.Source)
	if !found {
		return computedDataset{}, fmt.Errorf("不支持的榜单站源 %s", board.Source)
	}
	recent := board.upstreamKey == "recent"
	maxPages := 3
	if recent {
		maxPages = 5
	}
	categoryIDs := []string{}
	if profile.defaultTypeID != "" {
		categoryIDs = append(categoryIDs, profile.defaultTypeID)
	} else if len(profile.categories) > 0 {
		// 魔都动漫保留分类过滤：榜单在线抓取只遍历白名单五类。
		for _, category := range profile.categories {
			categoryIDs = append(categoryIDs, category.ID)
		}
	} else {
		categories, fetchErr := d.fetchMaccmsAPICategories(ctx, profile)
		if fetchErr != nil {
			return computedDataset{}, fetchErr
		}
		for _, category := range categories {
			categoryIDs = append(categoryIDs, category.ID)
		}
	}
	type job struct{ category string }
	jobs := make(chan job)
	var mu sync.Mutex
	entries := []computedRankingEntry{}
	seen := map[string]bool{}
	var firstErr error
	var wg sync.WaitGroup
	for worker := 0; worker < 4; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for item := range jobs {
				for page := 1; page <= maxPages; page++ {
					values := url.Values{
						"ac": {"detail"}, "t": {item.category},
						"pg": {strconv.Itoa(page)}, "pagesize": {"100"},
					}
					if recent {
						values.Set("h", "168")
					}
					payload, err := d.maccmsAPIRequest(ctx, profile, values)
					if err != nil {
						mu.Lock()
						if firstErr == nil {
							firstErr = err
						}
						mu.Unlock()
						break
					}
					mu.Lock()
					for _, row := range payload.List {
						if !profile.allowedCategory(int(row.TypeID)) {
							continue
						}
						drama := profile.dramaFromRow(row)
						if drama.ID == "" || drama.Title == "" || seen[drama.ID] {
							continue
						}
						seen[drama.ID] = true
						entries = append(entries, computedRankingEntry{
							drama: drama, metric: int64(row.Hits), online: drama.OnlineDate,
						})
					}
					mu.Unlock()
					if len(payload.List) < 100 {
						break
					}
				}
			}
		}()
	}
	for _, category := range categoryIDs {
		jobs <- job{category: category}
	}
	close(jobs)
	wg.Wait()
	if len(entries) == 0 {
		if firstErr != nil {
			return computedDataset{}, firstErr
		}
		return computedDataset{}, errors.New(board.Name + "未返回内容，站点可能暂不可用")
	}
	scope := fmt.Sprintf("各分类最新样本 %d 条内按总播放量排序（同步数据源后为全库榜）", len(entries))
	if recent {
		scope = fmt.Sprintf("近7天更新样本 %d 条按总播放量排序", len(entries))
	}
	set := computedDataset{entries: entries, scope: scope, fetchedAt: time.Now()}
	d.storeComputedDataset(key, set)
	return set, nil
}
