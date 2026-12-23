package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// 黄果AI 在线搜索（2026-12 实测）：
//
//	GET {base}/api/search?q=<kw>&page=<n>&size=24
//
// 返回 JSON：`data.items` 字段与目录卡片一致（id / title / cover /
// description / episode_count / tags / score …），`data.pagination.pages`
// 是总页数。参数名必须是 `q`（`wd`/`keyword`/`search` 都会被拒绝）。
// 以前黄果AI 没有搜索分支，query 会落到本地剧库过滤（LocalSearch），
// 搜索结果看起来就是离线快照；现在改走这个真实搜索接口。
func (d *Downloader) fetchHuangguoAISearchPage(ctx context.Context, page int, query string) ([]Drama, bool, error) {
	base := strings.TrimRight(d.providerBaseURL(sourceHuangguoAI), "/")
	if base == "" {
		base = strings.TrimRight(huangguoAIBaseURL, "/")
	}
	page = max(1, page)
	address := fmt.Sprintf("%s/api/search?q=%s&page=%d&size=24", base, url.QueryEscape(query), page)
	body, err := d.fetchProviderTextRacing(ctx, address, base+"/")
	if err != nil {
		return nil, false, err
	}
	items, more := parseHuangguoAISearchJSON([]byte(body), address, page)
	return items, more, nil
}

func parseHuangguoAISearchJSON(raw []byte, pageURL string, page int) ([]Drama, bool) {
	items := parseHuangguoAIJSONCards(raw, pageURL, "")
	if len(items) == 0 {
		return nil, false
	}
	more := len(items) >= 24
	var envelope struct {
		Data struct {
			Pagination struct {
				Page  int `json:"page"`
				Pages int `json:"pages"`
			} `json:"pagination"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &envelope) == nil && envelope.Data.Pagination.Pages > 0 {
		more = max(1, page) < envelope.Data.Pagination.Pages
	}
	return items, more
}
