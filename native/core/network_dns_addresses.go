package core

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

var nonPublicCDNNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"), netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
}

func protectedCDNHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, domain := range []string{"tuafjz.cn", "efzstic.cn", "zdmhyg.cn", "lkkwip.cn", "bnfuiu.cn", "huangguoai.fit", "huangguoai.world"} {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

// cdnRacingDomains 是 DNS 返回多个 A 记录、其中混有「TCP 可连但 TLS 握手
// 挂死」坏 IP 的域名。Go 默认拨号（Happy Eyeballs）只看 TCP 是否连上，一旦
// 落到坏 IP 就会一直等到 TLS 握手超时（10s），整个请求失败。
//
// girigirilove.com（Giri动漫，2026-12 实测）：ani/m3u8 的 7 个 A 记录里
// 108.181.7.69、173.224.219.126、173.224.219.166 三个 TLS 挂死；默认拨号
// 首请求稳定 TLS handshake timeout，目录/搜索/详情/播放全部表现为不可用。
// 对这类域名改为并发探测 DoH 返回的地址，取最先成功的并记住。
var cdnRacingDomains = []string{"girigirilove.com", "girigirilove.net"}

func racingCDNHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, domain := range cdnRacingDomains {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

func validateCDNAddresses(addresses []string) error {
	if len(addresses) == 0 {
		return errors.New("CDN 没有可用的公网地址")
	}
	for _, value := range addresses {
		address, err := netip.ParseAddr(value)
		if err != nil || address.Zone() != "" {
			return errors.New("CDN 返回无效地址")
		}
		address = address.Unmap()
		if !address.IsGlobalUnicast() || address.IsPrivate() {
			return fmt.Errorf("CDN 返回非公网地址：%s", address)
		}
		for _, network := range nonPublicCDNNetworks {
			if network.Contains(address) {
				return fmt.Errorf("CDN 返回保留地址：%s", address)
			}
		}
	}
	return nil
}
