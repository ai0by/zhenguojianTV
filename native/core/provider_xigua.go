package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
)

// 西瓜短剧（2026-12-31 接入）：hg 模板 AI 成人短剧站，黄果旧版金币墙后
// 的同类免费替代。用户大陆实测 cxkdumxca.cc 族 9 条可开可播，排池前列；
// xiguaai.net / xiguadj.net 大陆不通，只作海外兜底尾部。
const sourceXigua = "xigua"

var xiguaBaseMirrors = []string{
	"https://x0kf2z.cxkdumxca.cc",
	"https://zg0rt.cxkdumxca.cc",
	"https://sefhp.cxkdumxca.cc",
	"https://d04ccg.cxkdumxca.cc",
	"https://h89lpc.cxkdumxca.cc",
	"https://pe713.cxkdumxca.cc",
	"https://b7f92.cxkdumxca.cc",
	"https://h12b.cxkdumxca.cc",
	"https://zvakzd.cxkdumxca.cc",
	"https://xiguaai.net",
	"https://xiguadj.net",
}

var xiguaCategories = []nativeCategory{
	{ID: "ai-duanju", Name: "AI 短剧"},
	{ID: "ai-xiguayuanchuang", Name: "西瓜原创"},
	{ID: "ai-manju", Name: "AI 漫剧"},
	{ID: "ai-mogai", Name: "AI 魔改"},
}

// xiguaExcludedMarkers 暗示未成年/非自愿/偷拍流出/乱伦/探花/换脸的
// 标题与标签标记：目录/搜索/详情全挡，不采集不 surfacing。
// 2026-12-31 全量 1073 部核查命中约一成（多为标签命中）。
var xiguaExcludedMarkers = []string{
	"萝莉", "幼女", "未成年", "学生", "校园", "乱伦", "探花", "偷拍",
	"流出", "换脸", "强奸", "迷奸", "母子", "父女", "兄妹", "姐弟",
	"黑料", "破解",
}

func xiguaExcluded(title string, tags []string) bool {
	haystack := title + " " + strings.Join(tags, " ")
	for _, marker := range xiguaExcludedMarkers {
		if strings.Contains(haystack, marker) {
			return true
		}
	}
	return false
}

type xiguaCard struct {
	ID           json.Number `json:"id"`
	Title        string      `json:"title"`
	Cover        string      `json:"cover"`
	Description  string      `json:"description"`
	EpisodeCount int         `json:"episode_count"`
	TotalEps     int         `json:"total_episodes"`
	Hot          int64       `json:"hot"`
	Score        float64     `json:"score"`
	IsFinished   bool        `json:"is_finished"`
	CreatedAt    string      `json:"created_at"`
	Tags         []string    `json:"tags"`
}

func (card xiguaCard) drama(category string) (Drama, bool) {
	sourceID := strings.TrimSpace(card.ID.String())
	title := strings.TrimSpace(card.Title)
	if sourceID == "" || title == "" || xiguaExcluded(title, card.Tags) {
		return Drama{}, false
	}
	eps := card.EpisodeCount
	if eps <= 0 {
		eps = card.TotalEps
	}
	remark := ""
	status := "ongoing"
	if card.IsFinished {
		status = "finished"
		if eps > 0 {
			remark = fmt.Sprintf("全%d集", eps)
		}
	} else if eps > 0 {
		remark = fmt.Sprintf("更新至%d集", eps)
	}
	score := ""
	if card.Score > 0 {
		score = strconv.FormatFloat(card.Score, 'f', -1, 64) + "分"
	}
	views := ""
	if card.Hot > 0 {
		views = normalizeViews(strconv.FormatInt(card.Hot, 10))
	}
	return Drama{
		ID: providerDramaID(sourceXigua, sourceID), Source: sourceXigua, SourceID: sourceID,
		Title: title, Name: title, Desc: card.Description, Intro: card.Description,
		Cover: card.Cover, CoverURL: card.Cover,
		TotalEpisode: eps, EpisodeCount: eps,
		CategoryName: category, ChannelName: "西瓜短剧",
		Remark: remark, ReleaseStatus: status, Score: score, Views: views,
		Heat: views, OnlineDate: providerReleaseDate(card.CreatedAt), Tags: card.Tags,
	}, true
}

type xiguaListResponse struct {
	Data struct {
		Items      []xiguaCard `json:"items"`
		Pagination struct {
			Page  int `json:"page"`
			Pages int `json:"pages"`
			Total int `json:"total"`
		} `json:"pagination"`
	} `json:"data"`
}

func parseXiguaCards(raw []byte, category string) ([]Drama, int) {
	var payload xiguaListResponse
	if json.Unmarshal(raw, &payload) != nil {
		return nil, 0
	}
	var out []Drama
	seen := map[string]bool{}
	for _, card := range payload.Data.Items {
		if drama, ok := card.drama(category); ok && !seen[drama.SourceID] {
			seen[drama.SourceID] = true
			out = append(out, drama)
		}
	}
	return out, payload.Data.Pagination.Pages
}

// fetchXiguaCatalogPageSort 目录接口 sort 只认 hot/new/score（2026-12-31
// 实测：views/date/bogus 均回落 hot 序，new 按 created_at 倒序，
// score 序与 hot 不同）。date→new、score→score，其余默认 hot。
func (d *Downloader) fetchXiguaCatalogPageSort(ctx context.Context, page int, category, sort string) ([]Drama, bool, error) {
	sortValue := "hot"
	switch normalizeCatalogSort(sort) {
	case "date":
		sortValue = "new"
	case "score":
		sortValue = "score"
	}
	categories := xiguaCategories
	if category != "" {
		for _, entry := range categories {
			if entry.ID == category {
				categories = []nativeCategory{entry}
				break
			}
		}
	}
	type result struct {
		items []Drama
		more  bool
		err   error
	}
	results := make([]result, len(categories))
	slots := make(chan struct{}, 2)
	var group sync.WaitGroup
	for index, entry := range categories {
		group.Add(1)
		go func(index int, entry nativeCategory) {
			defer group.Done()
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
				results[index].err = ctx.Err()
				return
			}
			base := d.providerBaseURL(sourceXigua)
			address := fmt.Sprintf("%s/api/videos/category/%s?sort=%s&page=%d&size=24",
				base, url.PathEscape(entry.ID), sortValue, max(1, page))
			body, err := d.fetchProviderText(ctx, address, base+"/"+entry.ID+"/")
			if err != nil {
				results[index].err = fmt.Errorf("%s: %w", entry.Name, err)
				return
			}
			items, pages := parseXiguaCards([]byte(body), entry.Name)
			results[index].items = items
			results[index].more = pages > max(1, page)
		}(index, entry)
	}
	group.Wait()
	var items []Drama
	var failures []error
	more := false
	for _, r := range results {
		items = append(items, r.items...)
		more = more || r.more || r.err != nil
		if r.err != nil {
			failures = append(failures, r.err)
		}
	}
	return items, more, joinErrors(failures)
}

func joinErrors(errs []error) error {
	var texts []string
	for _, err := range errs {
		if err != nil {
			texts = append(texts, err.Error())
		}
	}
	if len(texts) == 0 {
		return nil
	}
	return fmt.Errorf("%s", strings.Join(texts, "; "))
}

// fetchXiguaSearchPage 搜索走 /api/search?q=（向量搜索，无结果也回
// 相关推荐，故只按标题/标签含关键词再过滤一层，避免假命中）。
func (d *Downloader) fetchXiguaSearchPage(ctx context.Context, page int, query string) ([]Drama, bool, error) {
	base := strings.TrimRight(d.providerBaseURL(sourceXigua), "/")
	address := fmt.Sprintf("%s/api/search?q=%s&page=%d&size=24", base, url.QueryEscape(query), max(1, page))
	body, err := d.fetchProviderTextRacing(ctx, address, base+"/")
	if err != nil {
		return nil, false, err
	}
	items, pages := parseXiguaCards([]byte(body), "")
	return items, pages > max(1, page), nil
}

type xiguaDetailResponse struct {
	Data struct {
		xiguaCard
		Episodes []struct {
			EpNum  int    `json:"ep_num"`
			Title  string `json:"title"`
			Status int    `json:"status"`
		} `json:"episodes"`
	} `json:"data"`
}

func (d *Downloader) fetchXiguaDetail(ctx context.Context, sourceID string) (Drama, []Chapter, error) {
	sourceID = strings.Trim(strings.TrimSpace(sourceID), "/")
	if sourceID == "" {
		return Drama{}, nil, fmt.Errorf("empty xigua sourceID")
	}
	base := strings.TrimRight(d.providerBaseURL(sourceXigua), "/")
	address := base + "/api/videos/" + url.PathEscape(sourceID)
	body, err := d.fetchProviderTextRacing(ctx, address, base+"/")
	if err != nil {
		return Drama{}, nil, err
	}
	var payload xiguaDetailResponse
	if json.Unmarshal([]byte(body), &payload) != nil {
		return Drama{}, nil, fmt.Errorf("西瓜详情解析失败")
	}
	drama, ok := payload.Data.xiguaCard.drama("")
	if !ok {
		if xiguaExcluded(payload.Data.Title, payload.Data.Tags) {
			return Drama{}, nil, errContentExcluded
		}
		return Drama{}, nil, fmt.Errorf("西瓜详情为空")
	}
	var chapters []Chapter
	for _, ep := range payload.Data.Episodes {
		if ep.EpNum <= 0 {
			continue
		}
		title := strings.TrimSpace(ep.Title)
		if title == "" {
			title = fmt.Sprintf("第%d集", ep.EpNum)
		}
		chapters = append(chapters, Chapter{
			ID:     providerChapterID(sourceXigua, sourceID, strconv.Itoa(ep.EpNum)),
			Source: sourceXigua, Title: title,
			VideoURL:       fmt.Sprintf("xigua-play://%d", ep.EpNum),
			PageURL:        fmt.Sprintf("%s/video/%s/ep-%d/", base, sourceID, ep.EpNum),
			CurrentEpisode: rawEpisode(ep.EpNum),
		})
	}
	if len(chapters) == 0 && drama.EpisodeCount != nil {
		if count, ok := drama.EpisodeCount.(int); ok {
			for i := 1; i <= count; i++ {
				chapters = append(chapters, Chapter{
					ID:     providerChapterID(sourceXigua, sourceID, strconv.Itoa(i)),
					Source: sourceXigua, Title: fmt.Sprintf("第%d集", i),
					VideoURL:       fmt.Sprintf("xigua-play://%d", i),
					PageURL:        fmt.Sprintf("%s/video/%s/ep-%d/", base, sourceID, i),
					CurrentEpisode: rawEpisode(i),
				})
			}
		}
	}
	sortProviderChapters(chapters)
	return drama, uniqueChapters(chapters), nil
}

func (d *Downloader) xiguaPlayBases() []string {
	var bases []string
	seen := map[string]bool{}
	add := func(raw string) {
		origin := validProviderMirrorOrigin(raw)
		if origin == "" || seen[origin] {
			return
		}
		seen[origin] = true
		bases = append(bases, origin)
	}
	add(d.providerBaseURL(sourceXigua))
	for _, origin := range xiguaBaseMirrors {
		add(origin)
		if len(bases) >= 3 {
			break
		}
	}
	return bases
}

func (d *Downloader) resolveXiguaPlayback(ctx context.Context, task Task) (providerMedia, error) {
	_, sourceID, valid := splitProviderDramaID(task.DramaID)
	if !valid {
		return providerMedia{}, fmt.Errorf("西瓜剧集信息无效")
	}
	episode := hgPlayEpisodeNumber(task.Chapter, task.Index)
	pageURL := d.providerPageURL(task.Chapter.PageURL, sourceXigua)
	for _, base := range d.xiguaPlayBases() {
		if address := d.fetchHgPlayMedia(ctx, base, sourceID, episode, pageURL); address != "" {
			return providerMedia{URL: address, Referer: pageURL, Source: sourceXigua}, nil
		}
	}
	return providerMedia{}, fmt.Errorf("西瓜未返回有效播放地址，请稍后重试")
}
