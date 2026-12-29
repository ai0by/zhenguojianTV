package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDomainRewriteBuiltinRules(t *testing.T) {
	resetDomainRewriteCache()
	cases := []struct{ source, kind, in, want string }{
		{sourceTaohua, domainRewritePlay, "https://thm3u8.com/x/index.m3u8", "https://thm3u8.org/x/index.m3u8"},
		{sourceTaohua, domainRewritePlay, "https://thm3u8.vip/x/index.m3u8", "https://thm3u8.co/x/index.m3u8"},
		{sourceTaohua, domainRewritePlay, "https://aits1.vip/20261226/x/seg_00000.ts", "https://aim3u8.vip/20261226/x/seg_00000.ts"},
		{sourceTaohua, domainRewritePlay, "https://thts4.top/20261228/x/seg_00000.jpg", "https://thm3u8.co/20261228/x/seg_00000.jpg"},
		{sourceShayu, domainRewritePlay, "https://2609.sysl2026.com/20261127/x/index.m3u8", "https://2611.sysl2026.com/20261127/x/index.m3u8"},
		{sourceShayu, domainRewriteCover, "https://sycdn.kd-pic6669.com/x.jpg", "http://un.shayu260522.top/x.jpg"},
		{sourceSenlin, domainRewriteCover, "https://1028.slp261028.top/upload/vod/x.jpg", "https://2604.senlin2026.com/upload/vod/x.jpg"},
		{sourceTaohua, domainRewriteCover, "https://thm3u8.com/x.jpg", "https://thm3u8.com/x.jpg"},
		{sourceSenlin, domainRewritePlay, "https://thm3u8.com/x/index.m3u8", "https://thm3u8.com/x/index.m3u8"},
		{source155, domainRewritePlay, "https://2612.v155p.com/20261228/x/index.m3u8", "https://b.v155p261209.com/20261228/x/index.m3u8"},
		{sourceNaixx, domainRewritePlay, "https://vostrely.com/20261228/x/index.m3u8", "https://bfkjnwevjvnxx.com/20261228/x/index.m3u8"},
		{sourceNaixx, domainRewritePlay, "https://tsbfnxx.com:65/20261228/x/index.ts", "https://bfkjnwevjvnxx.com/20261228/x/index.ts"},
	}
	for _, c := range cases {
		if got := applyDomainRewrite(c.source, c.kind, c.in); got != c.want {
			t.Fatalf("apply %s/%s %s = %s, want %s", c.source, c.kind, c.in, got, c.want)
		}
	}
}

func TestDomainRewriteRemoteOverrideAndParse(t *testing.T) {
	resetDomainRewriteCache()
	defer resetDomainRewriteCache()
	rules, ttl, revision := parseDomainRewriteDocument([]byte(`{
		"version":1,"revision":99,"ttlSeconds":3600,"rules":[
			{"source":"taohua","hostFrom":"thm3u8.com","hostTo":"thm3u8.net","kind":"play"},
			{"source":"taohua","hostFrom":"bad host","hostTo":"x.example.com","kind":"play"},
			{"source":"taohua","hostFrom":"a.example.com","hostTo":"b.example.com","kind":"bogus"}
		]}`))
	if len(rules) != 1 || revision != 99 || ttl <= 0 {
		t.Fatalf("parse = %v %v %v", rules, ttl, revision)
	}
	domainRewriteCache.Lock()
	domainRewriteCache.rules = rules
	domainRewriteCache.Unlock()
	if got := applyDomainRewrite(sourceTaohua, domainRewritePlay, "https://thm3u8.com/x/index.m3u8"); got != "https://thm3u8.net/x/index.m3u8" {
		t.Fatalf("remote override = %s", got)
	}
	// 内置其余规则仍在。
	if got := applyDomainRewrite(sourceTaohua, domainRewritePlay, "https://thm3u8.vip/x/index.m3u8"); got != "https://thm3u8.co/x/index.m3u8" {
		t.Fatalf("builtin kept = %s", got)
	}
}

// 仓库 config/domain_rewrites.json 必须能被解析且与内置兜底同覆盖。
func TestDomainRewriteConfigFileParses(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "config", "domain_rewrites.json"))
	if err != nil {
		t.Skipf("config not found: %v", err)
	}
	rules, _, revision := parseDomainRewriteDocument(body)
	if len(rules) != len(builtinDomainRewriteRules) || revision == 0 {
		t.Fatalf("config rules=%d builtin=%d revision=%d", len(rules), len(builtinDomainRewriteRules), revision)
	}
}
