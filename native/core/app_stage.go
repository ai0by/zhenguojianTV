package core

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// nativeStage 首页舞台聚合（P0）：原生一次扫描本地桶，只回计数、
// 每类前 4 条与轮播候选前 25 条。以前整桶过桥给 Dart 再全扫排序，
// 桃花同步 11 万分片后首页卡死。
type nativeStageResult struct {
	Total     int                      `json:"total"`
	Counts    map[string]int           `json:"counts"`
	Sections  map[string][]nativeDrama `json:"sections"`
	Billboard []nativeDrama            `json:"billboard"`
	Label     string                   `json:"label"`
}

var stageMetricPattern = regexp.MustCompile(`^(\d+(?:\.\d+)?)([亿万千wkmb]?)(?:\+)?(?:次播放|次观看|人看过|热度|播放|观看|次|分)?\+?$`)
var stageMetricCleaner = strings.NewReplacer(",", "", "，", "", " ", "", "\t", "")

func stageMetric(text string) float64 {
	cleaned := stageMetricCleaner.Replace(strings.ToLower(text))
	match := stageMetricPattern.FindStringSubmatch(cleaned)
	if match == nil {
		return 0
	}
	number, err := strconv.ParseFloat(match[1], 64)
	if err != nil {
		return 0
	}
	switch match[2] {
	case "亿":
		number *= 100000000
	case "万", "w":
		number *= 10000
	case "千", "k":
		number *= 1000
	case "m":
		number *= 1000000
	case "b":
		number *= 1000000000
	}
	return number
}

func stageCategoryName(name string) string {
	compact := strings.Join(strings.Fields(name), "")
	if len(compact) > 4 && compact[4:] != "" {
		for _, season := range []string{"一月", "四月", "七月", "十月"} {
			if strings.HasSuffix(compact, "年"+season) {
				return season + "番"
			}
		}
	}
	switch compact {
	case "AI成人短剧", "AI短剧":
		return "AI 短剧"
	case "AI成人漫剧", "AI漫剧":
		return "AI 漫剧"
	case "AI换脸":
		return "AI 换脸"
	case "AI魔改":
		return "AI 魔改"
	case "AI剧":
		return "AI 剧"
	case "":
		return "未分类"
	}
	return strings.TrimSpace(name)
}

func (engine *nativeEngine) nativeStage(source string) nativeStageResult {
	source = canonicalProviderSource(source)
	if isShardCacheSource(source) {
		if stage, ok := engine.nativeStageShard(source); ok {
			return stage
		}
	}
	engine.mu.Lock()
	items := append([]nativeDrama{}, engine.catalogs[source]...)
	engine.mu.Unlock()
	result := nativeStageResult{
		Total:    len(items),
		Counts:   map[string]int{},
		Sections: map[string][]nativeDrama{},
		Label:    "推荐",
	}
	type scored struct {
		item  nativeDrama
		heat  float64
		dated bool
		rich  bool
	}
	pool := make([]scored, 0, len(items))
	hot, dated := 0, 0
	for _, item := range items {
		item.Cover = repairLegacyCoverURL(item)
		name := stageCategoryName(item.Category)
		if name != "未分类" {
			result.Counts[name]++
			if len(result.Sections[name]) < 4 {
				result.Sections[name] = append(result.Sections[name], item)
			}
		}
		heat := stageMetric(item.Heat)
		if heat == 0 {
			heat = stageMetric(item.Views)
		}
		isDated := false
		if _, err := time.Parse("2006-01-02", strings.TrimSpace(item.OnlineDate)); err == nil {
			isDated = true
		} else if _, err := time.Parse("2006-01-02 15:04:05", strings.TrimSpace(item.OnlineDate)); err == nil {
			isDated = true
		}
		if heat > 0 {
			hot++
		}
		if isDated {
			dated++
		}
		pool = append(pool, scored{item, heat, isDated,
			item.Cover != "" && strings.TrimSpace(item.Description) != ""})
	}
	switch {
	case hot >= 3:
		result.Label = "热榜"
		sort.SliceStable(pool, func(i, j int) bool {
			if pool[i].heat != pool[j].heat {
				return pool[i].heat > pool[j].heat
			}
			return pool[i].item.Episodes > pool[j].item.Episodes
		})
	case dated >= 3:
		result.Label = "新上线"
		sort.SliceStable(pool, func(i, j int) bool {
			if pool[i].dated != pool[j].dated {
				return pool[i].dated
			}
			if pool[i].item.OnlineDate != pool[j].item.OnlineDate {
				return pool[i].item.OnlineDate > pool[j].item.OnlineDate
			}
			return pool[i].item.Episodes > pool[j].item.Episodes
		})
	}
	rich := make([]nativeDrama, 0, 25)
	for _, entry := range pool {
		if entry.rich && len(rich) < 25 {
			rich = append(rich, entry.item)
		}
	}
	if len(rich) >= 3 {
		result.Billboard = rich
		return result
	}
	for _, entry := range pool {
		if len(result.Billboard) >= 25 {
			break
		}
		result.Billboard = append(result.Billboard, entry.item)
	}
	return result
}

// nativeStageShard 分片源舞台：扫轻量索引+overlay，只回计数/每类前 4/
// 轮播前 25，下标排序不拷贝整桶。简介已剥离，rich 以封面+标题判定。
func (engine *nativeEngine) nativeStageShard(source string) (nativeStageResult, bool) {
	view := engine.shardViewFor(source)
	if view == nil || len(view.entries) == 0 {
		return nativeStageResult{}, false
	}
	result := nativeStageResult{
		Counts:   map[string]int{},
		Sections: map[string][]nativeDrama{},
		Label:    "推荐",
	}
	type scored struct {
		index int32
		heat  float64
		dated bool
		rich  bool
	}
	overlayIDs := make(map[string]bool, len(view.overlay))
	for _, item := range view.overlay {
		overlayIDs[item.ID] = true
	}
	pool := make([]scored, 0, view.len())
	hot, dated := 0, 0
	for index := 0; index < view.len(); index++ {
		item := view.at(int32(index))
		if index >= len(view.overlay) && overlayIDs[item.ID] {
			continue
		}
		result.Total++
		name := stageCategoryName(item.Category)
		if name != "未分类" {
			result.Counts[name]++
			if len(result.Sections[name]) < 4 {
				result.Sections[name] = append(result.Sections[name], item.drama(source))
			}
		}
		heat := stageMetric(item.Heat)
		if heat == 0 {
			heat = stageMetric(item.Views)
		}
		isDated := false
		if _, err := time.Parse("2006-01-02", strings.TrimSpace(item.OnlineDate)); err == nil {
			isDated = true
		} else if _, err := time.Parse("2006-01-02 15:04:05", strings.TrimSpace(item.OnlineDate)); err == nil {
			isDated = true
		}
		if heat > 0 {
			hot++
		}
		if isDated {
			dated++
		}
		pool = append(pool, scored{int32(index), heat, isDated,
			item.Cover != "" && strings.TrimSpace(item.Title) != ""})
	}
	switch {
	case hot >= 3:
		result.Label = "热榜"
		sort.SliceStable(pool, func(i, j int) bool {
			if pool[i].heat != pool[j].heat {
				return pool[i].heat > pool[j].heat
			}
			return view.at(pool[i].index).Episodes > view.at(pool[j].index).Episodes
		})
	case dated >= 3:
		result.Label = "新上线"
		sort.SliceStable(pool, func(i, j int) bool {
			if pool[i].dated != pool[j].dated {
				return pool[i].dated
			}
			left, right := view.at(pool[i].index), view.at(pool[j].index)
			if left.OnlineDate != right.OnlineDate {
				return left.OnlineDate > right.OnlineDate
			}
			return left.Episodes > right.Episodes
		})
	}
	rich := make([]nativeDrama, 0, 25)
	for _, entry := range pool {
		if entry.rich && len(rich) < 25 {
			rich = append(rich, view.at(entry.index).drama(source))
		}
	}
	if len(rich) >= 3 {
		result.Billboard = rich
		return result, true
	}
	for _, entry := range pool {
		if len(result.Billboard) >= 25 {
			break
		}
		result.Billboard = append(result.Billboard, view.at(entry.index).drama(source))
	}
	return result, true
}
