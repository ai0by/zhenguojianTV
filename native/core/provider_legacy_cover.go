package core

import (
	"net/url"
	"strings"
)

// legacyCoverURL 把黄果封面字段转成绝对地址。
//
// 新站（2026-12-31 起）封面是相对路径（如 `cf230705/image/...jpg`），
// 拼在新站图片 CDN 上；旧站 `upload/` 系列仍按老域名兼容旧缓存。
func legacyCoverURL(value any) string {
	address := strings.TrimSpace(coverPathFromAny(value))
	if address == "" {
		return ""
	}
	if strings.HasPrefix(address, "//") {
		address = "https:" + address
	}
	parsed, err := url.Parse(address)
	if err != nil || parsed.User != nil {
		return ""
	}
	if parsed.IsAbs() {
		if validNativeCoverURL(parsed) {
			return address
		}
		return ""
	}
	if strings.Contains(address, "..") || strings.Contains(address, "://") {
		return ""
	}
	address = strings.TrimLeft(address, "/")
	if strings.HasPrefix(address, "upload/") || strings.HasPrefix(address, "upload_01/") {
		return "https://pic.zdmhyg.cn/" + address
	}
	return legacyImageBaseURL + "/" + address
}

func repairLegacyCoverURL(drama nativeDrama) string {
	if sourceFromDramaID(drama.ID) != sourceCloudFront && drama.Source != sourceCloudFront {
		return drama.Cover
	}
	address, err := url.Parse(drama.Cover)
	media, _ := url.Parse(defaultCDNURL)
	if err == nil && strings.EqualFold(address.Hostname(), media.Hostname()) {
		address.Scheme, address.Host = "", ""
		return legacyCoverURL(address.String())
	}
	return legacyCoverURL(drama.Cover)
}
