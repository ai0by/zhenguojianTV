package core

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// legacyTagIDPattern 匹配旧版接口 tags 里的 MongoDB ObjectId。
var legacyTagIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{24}$`)

// legacyReadableTags 把黄果的标签换成可读文本（0.9.2）。
//
// 接口的 `tags` 是标签 ID 列表（如 `6ae8412f805e4996778ddc5f`），直接拿去
// 展示和筛选毫无意义；同一份响应里的 `tagDetails` / `tagNames` 才是与之一一
// 对应的中文名。没有名称时把纯 ObjectId 丢掉，只保留本来就是文本的标签。
func legacyReadableTags(tags, names []string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(text string) {
		text = strings.TrimSpace(text)
		if text == "" || seen[text] {
			return
		}
		seen[text] = true
		out = append(out, text)
	}
	for _, name := range names {
		add(name)
	}
	if len(out) > 0 {
		return out
	}
	for _, tag := range tags {
		if legacyTagIDPattern.MatchString(strings.TrimSpace(tag)) {
			continue
		}
		add(tag)
	}
	return out
}

// ---- 黄果新站（黄果短剧2，2026-12-31 起）接口模型 ----

type legacyTag struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type legacyMedia struct {
	ID              string      `json:"id"`
	Title           string      `json:"title"`
	HorizontalCover string      `json:"horizontalCover"`
	VerticalCover   string      `json:"verticalCover"`
	Tags            []string    `json:"tags"`
	TagDetails      []legacyTag `json:"tagDetails"`
	Summary         string      `json:"summary"`
	TotalEpisode    int         `json:"totalEpisode"`
	CurrentEpisode  int         `json:"currentEpisode"`
	FreeEpisode     int         `json:"freeEpisode"`
	UpdateStatus    int         `json:"updateStatus"`
	CountBrowse     int64       `json:"countBrowse"`
	CountView       int64       `json:"countView"`
	ModuleName      string      `json:"moduleName"`
	CreatedAt       string      `json:"createdAt"`
}

type legacyMediaPage struct {
	List    []legacyMedia `json:"list"`
	Total   int           `json:"total"`
	HasNext bool          `json:"hasNext"`
}

type legacyContent struct {
	ID              string `json:"id"`
	MediaID         string `json:"mediaId"`
	EpisodeNumber   int    `json:"episodeNumber"`
	Name            string `json:"name"`
	VideoURL        string `json:"videoUrl"`
	H265URL         string `json:"h265Url"`
	PreviewEnabled  bool   `json:"previewEnabled"`
	PreviewStart    int    `json:"previewStart"`
	PreviewSeconds  int    `json:"previewSeconds"`
	PreviewVideoURL string `json:"previewVideoUrl"`
	PreviewH265URL  string `json:"previewH265Url"`
	CanPlay         bool   `json:"canPlay"`
	IsFree          bool   `json:"isFree"`
	HasBuy          bool   `json:"hasBuy"`
	AccessType      string `json:"accessType"`
	Price           int    `json:"price"`
	LockStatus      string `json:"lockStatus"`
}

type legacyContentPage struct {
	List    []legacyContent `json:"list"`
	Total   int             `json:"total"`
	HasNext bool            `json:"hasNext"`
}

type legacyTopic struct {
	TopicID string `json:"topicId"`
	Name    string `json:"name"`
}

type legacyTopicPage struct {
	List []legacyTopic `json:"list"`
}

type legacyPlayPolicy struct {
	Result      string `json:"result"`
	Source      string `json:"source"`
	PreviewTime int    `json:"previewTime"`
	FreeTime    int    `json:"freeTime"`
}

func legacyTagNames(details []legacyTag) []string {
	names := make([]string, 0, len(details))
	for _, detail := range details {
		if name := strings.TrimSpace(detail.Name); name != "" {
			names = append(names, name)
		}
	}
	return names
}

func legacyCategoryName(category string) string {
	switch category {
	case "hot_recommend":
		return "热门推荐"
	case "latest":
		return "最新上架"
	case "everyone_likes":
		return "大家爱看"
	}
	return ""
}

func legacyMediaDrama(media legacyMedia) Drama {
	title := strings.TrimSpace(media.Title)
	cover := firstNonEmpty(legacyCoverURL(media.VerticalCover), legacyCoverURL(media.HorizontalCover))
	releaseStatus := ""
	if media.UpdateStatus == 2 {
		releaseStatus = "已完结"
	}
	heat := ""
	if media.CountBrowse > 0 {
		heat = strconv.FormatInt(media.CountBrowse, 10)
	}
	views := ""
	if media.CountView > 0 {
		views = strconv.FormatInt(media.CountView, 10)
	}
	onlineDate := ""
	if len(media.CreatedAt) >= 10 {
		onlineDate = media.CreatedAt[:10]
	}
	return Drama{
		ID:            providerDramaID(sourceCloudFront, media.ID),
		Source:        sourceCloudFront,
		SourceID:      media.ID,
		Title:         title,
		Name:          title,
		Desc:          strings.TrimSpace(media.Summary),
		Cover:         cover,
		CoverURL:      cover,
		TotalEpisode:  media.TotalEpisode,
		CategoryName:  strings.TrimSpace(media.ModuleName),
		Heat:          heat,
		Views:         views,
		OnlineDate:    onlineDate,
		Tags:          legacyReadableTags(media.Tags, legacyTagNames(media.TagDetails)),
		ReleaseStatus: releaseStatus,
	}
}

// fetchLegacyCatalogPage 抓新站目录第一页（无分类，按综合排序）。
func (d *Downloader) fetchLegacyCatalogPage(ctx context.Context, page int) ([]Drama, bool, error) {
	return d.fetchLegacyCatalogCategoryPage(ctx, page, "")
}

// fetchLegacyCatalogCategoryPage 抓新站目录。
//
// category 是专题 topicId（hot_recommend / latest / everyone_likes）：
// 有专题走 `/media/drama/topic/works`，无专题走 `/media/drama/list`（sortType=1）。
func (d *Downloader) fetchLegacyCatalogCategoryPage(ctx context.Context, page int, category string) ([]Drama, bool, error) {
	page = max(1, page)
	pageSize := max(1, d.cfg.PageSize)
	path := "/api/app/media/drama/list"
	params := map[string]string{
		"sortType":   "1",
		"pageNumber": strconv.Itoa(page),
		"pageSize":   strconv.Itoa(pageSize),
	}
	category = strings.TrimSpace(category)
	if category != "" {
		path = "/api/app/media/drama/topic/works"
		params = map[string]string{
			"topicId":    category,
			"pageNumber": strconv.Itoa(page),
			"pageSize":   strconv.Itoa(pageSize),
		}
	}
	var result legacyMediaPage
	if err := d.fetchAPI(ctx, path, params, &result); err != nil {
		return nil, false, err
	}
	channelName := legacyCategoryName(category)
	seen := map[string]bool{}
	items := make([]Drama, 0, len(result.List))
	for _, media := range result.List {
		if media.ID == "" || seen[media.ID] {
			continue
		}
		seen[media.ID] = true
		drama := legacyMediaDrama(media)
		if channelName != "" {
			drama.ChannelName = channelName
		}
		items = append(items, drama)
	}
	hasMore := result.HasNext || len(result.List) >= pageSize
	return items, hasMore, nil
}

// searchLegacyDramas 新站在线搜索（kind=4 为短剧）。
func (d *Downloader) searchLegacyDramas(ctx context.Context, page int, query string) ([]Drama, bool, error) {
	page = max(1, page)
	pageSize := max(1, d.cfg.PageSize)
	var result legacyMediaPage
	err := d.fetchAPI(ctx, "/api/app/media/search", map[string]string{
		"keyword":    query,
		"kind":       "4",
		"pageNumber": strconv.Itoa(page),
		"pageSize":   strconv.Itoa(pageSize),
		"sortType":   "1",
	}, &result)
	if err != nil {
		return nil, false, err
	}
	seen := map[string]bool{}
	items := make([]Drama, 0, len(result.List))
	for _, media := range result.List {
		if media.ID == "" || seen[media.ID] {
			continue
		}
		seen[media.ID] = true
		items = append(items, legacyMediaDrama(media))
	}
	hasMore := result.HasNext || len(result.List) >= pageSize
	return items, hasMore, nil
}

// fetchLegacyTopics 新站短剧专题菜单（热门推荐 / 最新上架 / 大家爱看）。
func (d *Downloader) fetchLegacyTopics(ctx context.Context) ([]nativeCategory, error) {
	var result legacyTopicPage
	if err := d.fetchAPI(ctx, "/api/app/media/drama/topics", nil, &result); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	categories := make([]nativeCategory, 0, len(result.List))
	for _, topic := range result.List {
		id, name := strings.TrimSpace(topic.TopicID), strings.TrimSpace(topic.Name)
		if id == "" || name == "" || seen[id] || !validNativeCategory(sourceCloudFront, id) {
			continue
		}
		seen[id] = true
		categories = append(categories, nativeCategory{ID: id, Name: name})
	}
	if len(categories) == 0 {
		return nil, errors.New("黄果暂未返回可用分类")
	}
	return categories, nil
}

func (d *Downloader) fetchLegacyChapters(ctx context.Context, sourceID string) (string, []Chapter, error) {
	drama, chapters, err := d.fetchLegacyDetail(ctx, sourceID)
	return drama.DisplayTitle(), chapters, err
}

func (d *Downloader) fetchLegacyContents(ctx context.Context, mediaID string) ([]legacyContent, error) {
	const pageSize = 200
	var all []legacyContent
	for page := 1; page <= 20; page++ {
		var result legacyContentPage
		err := d.fetchAPI(ctx, "/api/app/media_content/list", map[string]string{
			"mediaId":    mediaID,
			"sortType":   "0",
			"pageNumber": strconv.Itoa(page),
			"pageSize":   strconv.Itoa(pageSize),
		}, &result)
		if err != nil {
			return nil, err
		}
		all = append(all, result.List...)
		if !result.HasNext || len(result.List) == 0 {
			break
		}
	}
	return all, nil
}

// fetchLegacyDetail 抓新站详情与分集。
//
// 付费集 `canPlay=false` 标成 VIP（客户端会先弹「VIP 内容，可能只提供试看」），
// 有试看的集把 `previewVideoUrl` 存进 VideoURL 作为 /video/play 失败时的兜底；
// 没有试看的集 VideoURL 为空，播放时给明确提示而不是拿空地址硬播。
func (d *Downloader) fetchLegacyDetail(ctx context.Context, sourceID string) (Drama, []Chapter, error) {
	var media legacyMedia
	if err := d.fetchAPI(ctx, "/api/app/media/info", map[string]string{"id": sourceID}, &media); err != nil {
		return Drama{}, nil, err
	}
	if media.ID != "" && media.ID != sourceID {
		return Drama{}, nil, errors.New("黄果详情与请求剧集不符")
	}
	if media.ID == "" {
		media.ID = sourceID
	}
	contents, err := d.fetchLegacyContents(ctx, sourceID)
	if err != nil {
		return Drama{}, nil, err
	}
	seen := map[string]bool{}
	chapters := make([]Chapter, 0, len(contents))
	for index, content := range contents {
		key := strings.TrimSpace(content.ID)
		if key == "" {
			key = strconv.Itoa(index + 1)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		number := content.EpisodeNumber
		if number <= 0 {
			number = index + 1
		}
		title := strings.TrimSpace(content.Name)
		if title == "" {
			title = "第" + strconv.Itoa(number) + "集"
		}
		fullURL := strings.TrimSpace(content.VideoURL)
		previewURL := ""
		if content.PreviewEnabled {
			previewURL = strings.TrimSpace(firstNonEmpty(content.PreviewVideoURL, content.PreviewH265URL))
		}
		locked := !content.CanPlay || fullURL == ""
		videoURL := ""
		if !locked {
			videoURL = fullURL
		} else {
			videoURL = previewURL
		}
		chapters = append(chapters, Chapter{
			VIP:            locked,
			ID:             providerChapterID(sourceCloudFront, sourceID, key),
			Source:         sourceCloudFront,
			Title:          title,
			VideoURL:       videoURL,
			CurrentEpisode: rawEpisode(number),
			Referer:        legacyFrontendURL + "/",
		})
	}
	sortProviderChapters(chapters)
	return legacyMediaDrama(media), chapters, nil
}

func legacyContentIDFromChapter(chapter Chapter, mediaID string) string {
	id := strings.TrimSpace(chapter.ID)
	if mediaID != "" {
		prefix := canonicalProviderSource(sourceCloudFront) + ":" + mediaID + ":"
		if strings.HasPrefix(id, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(id, prefix))
		}
	}
	if cut := strings.LastIndex(id, ":"); cut >= 0 {
		return strings.TrimSpace(id[cut+1:])
	}
	return id
}

func legacyPlaybackURL(base, source, token, cdn string) string {
	trimmedBase := strings.TrimRight(strings.TrimSpace(base), "/")
	withQuery := func(raw string) string {
		sep := "?"
		if strings.Contains(raw, "?") {
			sep = "&"
		}
		values := url.Values{}
		values.Set("token", token)
		values.Set("c", cdn)
		return raw + sep + values.Encode()
	}
	src := strings.TrimSpace(source)
	if isProviderHTTPMediaURL(src) {
		parsed, err := url.Parse(src)
		baseURL, baseErr := url.Parse(trimmedBase)
		if err == nil && baseErr == nil && strings.EqualFold(parsed.Host, baseURL.Host) &&
			(strings.Contains(parsed.Path, "/vid/h5/m3u8/") || strings.Contains(parsed.Path, "/vid/m3u8/")) {
			return withQuery(src)
		}
		return src
	}
	if strings.HasPrefix(src, "/api/") {
		return withQuery(trimmedBase + src)
	}
	return withQuery(trimmedBase + "/api/app/vid/h5/m3u8/" + strings.TrimLeft(src, "/"))
}

// legacyPreviewSource 调新站 POST /video/play 取试看策略（PREVIEW）的片源。
func (d *Downloader) legacyPreviewSource(ctx context.Context, mediaID, contentID string) (string, error) {
	if mediaID == "" || contentID == "" {
		return "", errors.New("试看参数不完整")
	}
	var result struct {
		Policy legacyPlayPolicy `json:"policy"`
	}
	err := d.postAPI(ctx, "/api/app/video/play", map[string]any{
		"videoId":     mediaID,
		"subId":       contentID,
		"videoType":   "drama",
		"supportH265": false,
	}, &result)
	if err != nil {
		return "", err
	}
	source := strings.TrimSpace(result.Policy.Source)
	if source == "" {
		return "", errors.New("试看策略未返回片源")
	}
	return source, nil
}

func (d *Downloader) resolveLegacyMedia(ctx context.Context, task Task) (providerMedia, error) {
	chapter := task.Chapter
	mediaID := ""
	if _, sourceID, valid := splitProviderDramaID(task.DramaID); valid {
		mediaID = sourceID
	}
	contentID := legacyContentIDFromChapter(chapter, mediaID)
	var key []byte
	if d.cfg.AESKeyHex != "" {
		var err error
		key, err = hex.DecodeString(d.cfg.AESKeyHex)
		if err != nil || len(key) != 16 {
			return providerMedia{}, errors.New("aesKeyHex 必须是 16 字节 AES 密钥的 hex 编码")
		}
	}
	for attempt := 0; attempt < 2; attempt++ {
		access, err := d.legacyCredentials(ctx)
		if err != nil {
			return providerMedia{}, err
		}
		base, err := d.apiEndpoint(ctx)
		if err != nil {
			return providerMedia{}, err
		}
		source := strings.TrimSpace(chapter.VideoURL)
		if chapter.VIP {
			preview, playErr := d.legacyPreviewSource(ctx, mediaID, contentID)
			if playErr == nil && preview != "" {
				source = preview
			} else if source == "" {
				if playErr != nil {
					var apiErr *legacyAPIError
					if errors.As(playErr, &apiErr) && apiErr.code == "-1010" {
						return providerMedia{}, errors.New("本集需付费解锁，当前未开启试看")
					}
					return providerMedia{}, fmt.Errorf("获取试看地址失败: %w", publicError(playErr))
				}
				return providerMedia{}, errors.New("本集需付费解锁，当前未开启试看")
			}
		}
		if source == "" {
			return providerMedia{}, errors.New("此分集没有可用的播放地址")
		}
		address := legacyPlaybackURL(base, source, access.Token, firstNonEmpty(d.cfg.CDNURL, ""))
		playlist, finalURL, err := d.fetchMediaPlaylist(ctx, address, legacyFrontendURL+"/")
		if err != nil {
			if attempt == 0 && access.Anonymous && isLegacyTokenExpired(err) {
				d.invalidateLegacyToken(access)
				continue
			}
			return providerMedia{}, err
		}
		return providerMedia{URL: finalURL, Playlist: playlist, Referer: legacyFrontendURL + "/", HLSKey: key, Duration: m3u8Duration(playlist)}, nil
	}
	return providerMedia{}, errors.New("黄果访客会话已失效，请稍后重试")
}
