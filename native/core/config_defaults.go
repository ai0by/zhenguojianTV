package core

const (
	// 2026-12-31 实测：黄果旧版整站换成新站「黄果短剧2」，API 基址与
	// 协议参数都换了。新前端 main-*.js 公布的 API 线路数组第一条。
	defaultAPIBase = "https://d31pgsjbfnn8fq.cloudfront.net"
	// legacyImageBaseURL 是新站封面图 CDN（/ping/domain/h5 的 sourceList IMAGE）。
	// 封面字段是相对路径（如 cf230705/image/...jpg），拼在这个域名后面。
	legacyImageBaseURL = "https://zzxcvb.kuqawj.cn"
	// defaultCDNURL 是旧站播放线路参数，仅用于识别/修复旧缓存里的封面地址。
	defaultCDNURL = "https://sjljsla.lkkwip.cn"
	userAgent     = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.6 Mobile/15E148 Safari/604.1"
	// 新站 X-User-Agent：DevID 必须是 16 位 base62 + 13 位毫秒（否则登录回
	// 4001 参数错误），SID 为 32 位十六进制；占位符在 legacyAccess.userAgent()
	// 里按会话替换。
	xUserAgent = "BuildID=com.abc.Butterfly;SysType=ios;DevID=00000000000000000000000000000;Ver=1.0.0;DevType=iPhone;DeviceBrand=APPLE;DeviceModel=iPhone;SystemName=iOS;SystemVersion=17.0;Terminal=1;IsH5=1;SID=00000000000000000000000000000000"
)
