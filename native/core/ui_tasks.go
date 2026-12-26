package core

import (
	"regexp"
	"strconv"
	"strings"
)

var finishedEpisodeRemark = regexp.MustCompile(`(?:全\s*\d+\s*集|\d+\s*集全|已完结|大结局)`)

// releaseStatusFromRemark 是全站源唯一的完结状态解析器：
// 全N集/集全/全集/完结/大结局 -> finished，更新至/连载/未完结 -> ongoing，
// 其余 unknown 不猜。注意「更新全集」是已完结，必须先于「更新」判；
// 「未完结」含「完结」二字，必须先于完结判；单字「全」不判（全球/全新误伤）。
func releaseStatusFromRemark(remark string) string {
	text := strings.TrimSpace(remark)
	switch {
	case text == "":
		return "unknown"
	case strings.Contains(text, "未完结"), strings.Contains(text, "更新至"),
		strings.Contains(text, "更新到"), strings.Contains(text, "连载"):
		return "ongoing"
	case finishedEpisodeRemark.MatchString(text),
		strings.Contains(text, "完结"), strings.Contains(text, "全集"):
		return "finished"
	case strings.Contains(text, "更新"):
		return "ongoing"
	}
	return "unknown"
}

// knownReleaseStatus 把解析结果收敛成下发值：unknown 不下发（空串），
// 免得单集视频源条条挂「状态未知」。
func knownReleaseStatus(remark string) string {
	if status := releaseStatusFromRemark(remark); status != "unknown" {
		return status
	}
	return ""
}

// normalizedVodScore：vod_score 是评分不是热度，0/0.0 是站方没评分的占位，
// 下发空串，免得评分排序恒原序、覆盖率还误判有数据。
func normalizedVodScore(score string) string {
	text := strings.TrimSpace(score)
	if value, err := strconv.ParseFloat(text, 64); err != nil || value <= 0 {
		return ""
	}
	return text
}

func vodHitsText(hits maccmsFlexInt) string {
	if hits <= 0 {
		return ""
	}
	return strconv.FormatInt(int64(hits), 10)
}
