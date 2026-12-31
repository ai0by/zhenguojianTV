package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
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

// xiguaExcludedMarkers 仅保留未成年人相关的硬性拦截：目录 / 搜索 / 详情
// 全挡，不采集不展示。其余题材关键字不再过滤，按站点全集收录。
var xiguaExcludedMarkers = []string{
	"萝莉", "幼女", "未成年", "儿童", "正太", "小学生", "中学生",
	"初中生", "高中生", "学生", "校园",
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

// fetchXiguaCatalogPageSort 走 `/api/videos` 全集目录（不按分类白名单分
// 片请求，category 入参忽略），一次翻页覆盖全站 1074 部。sort 实测只认
// hot/new/score（views/date/bogus 均回落 hot）：date→new、score→score，
// 其余默认 hot。
func (d *Downloader) fetchXiguaCatalogPageSort(ctx context.Context, page int, _, sort string) ([]Drama, bool, error) {
	sortValue := "hot"
	switch normalizeCatalogSort(sort) {
	case "date":
		sortValue = "new"
	case "score":
		sortValue = "score"
	}
	base := strings.TrimRight(d.providerBaseURL(sourceXigua), "/")
	address := fmt.Sprintf("%s/api/videos?sort=%s&page=%d&size=24",
		base, sortValue, max(1, page))
	body, err := d.fetchProviderText(ctx, address, base+"/")
	if err != nil {
		return nil, true, err
	}
	items, pages := parseXiguaCards([]byte(body), "")
	return items, pages > max(1, page), nil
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
