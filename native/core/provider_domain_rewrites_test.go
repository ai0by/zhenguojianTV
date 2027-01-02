package core

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// encryptDomainRewritePlain 按 scripts/domain_rewrites_crypto.py 的确定性 nonce
// 封装 version=2 加密信封，用于验证 Go 侧解密与 Python 工具互通。
func encryptDomainRewritePlain(t *testing.T, plain string) []byte {
	t.Helper()
	key := sha256.Sum256([]byte(domainRewriteSecret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := sha256.Sum256([]byte(plain))
	blob := aead.Seal(nil, nonce[:12], []byte(plain), nil)
	envelope := map[string]any{
		"version":   2,
		"algorithm": "aes-256-gcm",
		"data":      base64.StdEncoding.EncodeToString(append(nonce[:12], blob...)),
	}
	body, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestDomainOverrideBuiltinArrays(t *testing.T) {
	resetDomainRewriteCache()
	cases := []struct{ source, kind, in, want string }{
		{sourceTaohua, domainRewritePlay, "https://thm3u8.com/x/index.m3u8", "https://tjm3u8.cc/x/index.m3u8"},
		{sourceTaohua, domainRewriteCover, "https://thjpg25.cyou/upload/x.jpg", "https://thjpg27.cyou/upload/x.jpg"},
		{sourceShayu, domainRewritePlay, "https://2609.sysl2026.com/20261127/x/index.m3u8", "https://2611.sysl2026.com/20261127/x/index.m3u8"},
		{sourceShayu, domainRewriteCover, "https://sycdn.kd-pic6669.com/x.jpg", "http://un.shayu260522.top/x.jpg"},
		{sourceSenlin, domainRewriteCover, "https://1028.slp261028.top/upload/vod/x.jpg", "https://2604.senlin2026.com/upload/vod/x.jpg"},
		{sourceSenlin, domainRewritePlay, "https://example.com/x/index.m3u8", "https://example.com/x/index.m3u8"},
		{source155, domainRewritePlay, "https://2612.v155p.com/20261228/x/index.m3u8", "https://b.v155p261209.com/20261228/x/index.m3u8"},
		{sourceNaixx, domainRewritePlay, "https://tsbfnxx.com:65/20261228/x/index.ts", "https://bfkjnwevjvnxx.com/20261228/x/index.ts"},
		{sourceNaixx, domainRewriteCover, "https://nxxzyimg.com/x.jpg", "https://guzwiayz.com/x.jpg"},
		{sourceHuangguoAI, domainRewriteCover, "https://pic.tuafjz.cn/upload_01/x.jpg?auth_key=1", "https://pic.efzstic.cn/upload_01/x.jpg?auth_key=1"},
		{sourceHuangguoAI, domainRewritePlay, "https://pic.tuafjz.cn/upload_01/x.jpg", "https://pic.tuafjz.cn/upload_01/x.jpg"},
	}
	for _, c := range cases {
		if got := applyDomainRewrite(c.source, c.kind, c.in); got != c.want {
			t.Fatalf("apply %s/%s %s = %s, want %s", c.source, c.kind, c.in, got, c.want)
		}
	}
	// 候选链：数组按序 + 原 host 兜底。
	urls := domainOverrideURLs(sourceTaohua, domainRewritePlay, "https://thm3u8.com/x/index.m3u8")
	want := []string{
		"https://tjm3u8.cc/x/index.m3u8", "https://thm3u8.org/x/index.m3u8",
		"https://thm3u8.co/x/index.m3u8", "https://aim3u8.vip/x/index.m3u8",
		"https://thm3u8.com/x/index.m3u8",
	}
	if len(urls) != len(want) {
		t.Fatalf("urls = %v", urls)
	}
	for i := range want {
		if urls[i] != want[i] {
			t.Fatalf("urls[%d] = %s, want %s", i, urls[i], want[i])
		}
	}
	// 鲨鱼路径前缀条目只对匹配月份生效且排最前。
	urls = domainOverrideURLs(sourceShayu, domainRewritePlay, "https://2609.sysl2026.com/20261001/x/index.m3u8")
	if urls[0] != "https://2610.sysl2026.com/20261001/x/index.m3u8" {
		t.Fatalf("shayu prefix urls = %v", urls)
	}
}

func TestDomainOverrideRemoteAndLegacyCompat(t *testing.T) {
	resetDomainRewriteCache()
	defer resetDomainRewriteCache()
	body := encryptDomainRewritePlain(t, `{
		"version":2,"revision":100,"ttlSeconds":3600,"sources":{
			"huangguoai":{"cover":["pic.nextcover.cn"]},
			"taohua":{"play":["bad host","newplay.example.com"]}
		}}`)
	sources, ttl, revision := parseDomainRewriteDocument(body)
	if len(sources) != 2 || revision != 100 || ttl <= 0 {
		t.Fatalf("parse = %v %v %v", sources, ttl, revision)
	}
	domainRewriteCache.Lock()
	domainRewriteCache.sources = sources
	domainRewriteCache.Unlock()
	if got := applyDomainRewrite(sourceHuangguoAI, domainRewriteCover, "https://pic.tuafjz.cn/x.jpg"); got != "https://pic.nextcover.cn/x.jpg" {
		t.Fatalf("remote override = %s", got)
	}
	if got := applyDomainRewrite(sourceTaohua, domainRewritePlay, "https://thm3u8.com/x.m3u8"); got != "https://newplay.example.com/x.m3u8" {
		t.Fatalf("remote play = %s", got)
	}
	// 远程没配的类用内置兜底。
	if got := applyDomainRewrite(sourceTaohua, domainRewriteCover, "https://thjpg25.cyou/x.jpg"); got != "https://thjpg27.cyou/x.jpg" {
		t.Fatalf("builtin kept = %s", got)
	}
	// 旧版 rules 兼容转换（CDN 滞后）。
	legacy := encryptDomainRewritePlain(t, `{
		"version":1,"revision":99,"ttlSeconds":3600,"rules":[
			{"source":"taohua","hostFrom":"thm3u8.com","hostTo":"thm3u8.net","kind":"play"},
			{"source":"shayu","hostFrom":"2609.sysl2026.com","hostTo":"2611.sysl2026.com","kind":"play","pathPrefix":"/202611"},
			{"source":"shayu","hostFrom":"sycdn.example.com","hostTo":"un.example.top","kind":"cover","schemeTo":"http"}
		]}`)
	sources, _, _ = parseDomainRewriteDocument(legacy)
	if sources[sourceTaohua].Play[0] != "thm3u8.net" ||
		sources[sourceShayu].Play[0] != "2611.sysl2026.com/202611" ||
		sources[sourceShayu].Cover[0] != "http://un.example.top" {
		t.Fatalf("legacy convert = %v", sources)
	}
	// 明文配置必须拒绝。
	if sources, _, _ := parseDomainRewriteDocument([]byte(`{"version":2,"revision":99,"sources":{}}`)); len(sources) != 0 {
		t.Fatalf("plaintext accepted: %v", sources)
	}
}

// 仓库 config/domain_rewrites.json 必须是加密信封，且与内置兜底同覆盖。
func TestDomainRewriteConfigFileParses(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "config", "domain_rewrites.json"))
	if err != nil {
		t.Skipf("config not found: %v", err)
	}
	var envelope providerMirrorEnvelope
	if json.Unmarshal(body, &envelope) != nil || envelope.Version != 2 || envelope.Algorithm != "aes-256-gcm" {
		t.Fatal("config/domain_rewrites.json must be a version=2 encrypted envelope")
	}
	sources, _, revision := parseDomainRewriteDocument(body)
	if len(sources) != len(builtinDomainOverrides) || revision == 0 {
		t.Fatalf("config sources=%d builtin=%d revision=%d", len(sources), len(builtinDomainOverrides), revision)
	}
	for source, hosts := range builtinDomainOverrides {
		got := sources[source]
		if len(got.Play) != len(hosts.Play) || len(got.Cover) != len(hosts.Cover) {
			t.Fatalf("config %s = %v, builtin %v", source, got, hosts)
		}
		for i := range hosts.Play {
			if got.Play[i] != hosts.Play[i] {
				t.Fatalf("config %s play = %v, builtin %v", source, got.Play, hosts.Play)
			}
		}
		for i := range hosts.Cover {
			if got.Cover[i] != hosts.Cover[i] {
				t.Fatalf("config %s cover = %v, builtin %v", source, got.Cover, hosts.Cover)
			}
		}
	}
}
