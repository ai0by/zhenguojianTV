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

func TestDomainRewriteBuiltinRules(t *testing.T) {
	resetDomainRewriteCache()
	cases := []struct{ source, kind, in, want string }{
		{sourceTaohua, domainRewritePlay, "https://thm3u8.com/x/index.m3u8", "https://thm3u8.org/x/index.m3u8"},
		{sourceTaohua, domainRewritePlay, "https://thm3u8.vip/x/index.m3u8", "https://thm3u8.co/x/index.m3u8"},
		{sourceTaohua, domainRewritePlay, "https://aits1.vip/20261226/x/seg_00000.ts", "https://aim3u8.vip/20261226/x/seg_00000.ts"},
		{sourceTaohua, domainRewritePlay, "https://thts4.top/20261228/x/seg_00000.jpg", "https://thm3u8.co/20261228/x/seg_00000.jpg"},
		{sourceTaohua, domainRewriteCover, "https://98jpg1.vip/upload/vod/20261225-1/x.jpg", "https://jp98jpg5.bar/upload/vod/20261225-1/x.jpg"},
		{sourceShayu, domainRewritePlay, "https://2609.sysl2026.com/20261127/x/index.m3u8", "https://2611.sysl2026.com/20261127/x/index.m3u8"},
		{sourceShayu, domainRewriteCover, "https://sycdn.kd-pic6669.com/x.jpg", "http://un.shayu260522.top/x.jpg"},
		{sourceSenlin, domainRewriteCover, "https://1028.slp261028.top/upload/vod/x.jpg", "https://2604.senlin2026.com/upload/vod/x.jpg"},
		{sourceTaohua, domainRewriteCover, "https://thm3u8.com/x.jpg", "https://thm3u8.com/x.jpg"},
		{sourceSenlin, domainRewritePlay, "https://thm3u8.com/x/index.m3u8", "https://thm3u8.com/x/index.m3u8"},
		{source155, domainRewritePlay, "https://2612.v155p.com/20261228/x/index.m3u8", "https://b.v155p261209.com/20261228/x/index.m3u8"},
		{sourceNaixx, domainRewritePlay, "https://vostrely.com/20261228/x/index.m3u8", "https://bfkjnwevjvnxx.com/20261228/x/index.m3u8"},
		{sourceNaixx, domainRewritePlay, "https://tsbfnxx.com:65/20261228/x/index.ts", "https://bfkjnwevjvnxx.com/20261228/x/index.ts"},
		{sourceHuangguoAI, domainRewriteCover, "https://pic.tuafjz.cn/upload_01/x.jpg?auth_key=1", "https://pic.efzstic.cn/upload_01/x.jpg?auth_key=1"},
		{sourceHuangguoAI, domainRewritePlay, "https://pic.tuafjz.cn/upload_01/x.jpg", "https://pic.tuafjz.cn/upload_01/x.jpg"},
	}
	for _, c := range cases {
		if got := applyDomainRewrite(c.source, c.kind, c.in); got != c.want {
			t.Fatalf("apply %s/%s %s = %s, want %s", c.source, c.kind, c.in, got, c.want)
		}
	}
}

// 封面域名远端热更新：远端在黄果AI当前封面域上再指一个新域，旧快照里两代
// 之前的地址（pic.tuafjz.cn）要能沿内置兜底链一次改到位；黄果旧版相对路径
// 封面基址（legacyImageBaseURL）与旧 upload 域也能被远端规则改走。
func TestDomainRewriteCoverChainAndRemoteOverride(t *testing.T) {
	resetDomainRewriteCache()
	defer resetDomainRewriteCache()
	body := encryptDomainRewritePlain(t, `{
		"version":1,"revision":100,"ttlSeconds":3600,"rules":[
			{"source":"huangguoai","hostFrom":"pic.efzstic.cn","hostTo":"pic.nextcover.cn","kind":"cover"},
			{"source":"cloudfront","hostFrom":"zzxcvb.kuqawj.cn","hostTo":"pic.legacynew.cn","kind":"cover"},
			{"source":"huangguoai","hostFrom":"loop-a.example.com","hostTo":"loop-b.example.com","kind":"cover"},
			{"source":"huangguoai","hostFrom":"loop-b.example.com","hostTo":"loop-a.example.com","kind":"cover"}
		]}`)
	rules, _, _ := parseDomainRewriteDocument(body)
	if len(rules) != 4 {
		t.Fatalf("parse rules = %v", rules)
	}
	domainRewriteCache.Lock()
	domainRewriteCache.rules = rules
	domainRewriteCache.Unlock()
	if got := applyDomainRewrite(sourceHuangguoAI, domainRewriteCover, "https://pic.tuafjz.cn/upload_01/x.jpg?auth_key=1"); got != "https://pic.nextcover.cn/upload_01/x.jpg?auth_key=1" {
		t.Fatalf("chain = %s", got)
	}
	if got := applyDomainRewrite(sourceHuangguoAI, domainRewriteCover, "https://pic.efzstic.cn/upload_01/x.jpg"); got != "https://pic.nextcover.cn/upload_01/x.jpg" {
		t.Fatalf("remote override = %s", got)
	}
	if got := applyDomainRewrite(sourceCloudFront, domainRewriteCover, legacyImageBaseURL+"/cf230705/image/x.jpg"); got != "https://pic.legacynew.cn/cf230705/image/x.jpg" {
		t.Fatalf("legacy base = %s", got)
	}
	if got := applyDomainRewrite(sourceHuangguoAI, domainRewriteCover, "https://loop-a.example.com/x.jpg"); got != "https://loop-b.example.com/x.jpg" {
		t.Fatalf("cycle = %s", got)
	}
}

func TestDomainRewriteRemoteOverrideAndParse(t *testing.T) {
	resetDomainRewriteCache()
	defer resetDomainRewriteCache()
	body := encryptDomainRewritePlain(t, `{
		"version":1,"revision":99,"ttlSeconds":3600,"rules":[
			{"source":"taohua","hostFrom":"thm3u8.com","hostTo":"thm3u8.net","kind":"play"},
			{"source":"taohua","hostFrom":"bad host","hostTo":"x.example.com","kind":"play"},
			{"source":"taohua","hostFrom":"a.example.com","hostTo":"b.example.com","kind":"bogus"}
		]}`)
	rules, ttl, revision := parseDomainRewriteDocument(body)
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
	// 旧版明文配置必须拒绝，强制旧客户端升级。
	if rules, _, _ := parseDomainRewriteDocument([]byte(`{"version":1,"revision":99,"rules":[]}`)); len(rules) != 0 {
		t.Fatalf("plaintext accepted: %v", rules)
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
	rules, _, revision := parseDomainRewriteDocument(body)
	if len(rules) != len(builtinDomainRewriteRules) || revision == 0 {
		t.Fatalf("config rules=%d builtin=%d revision=%d", len(rules), len(builtinDomainRewriteRules), revision)
	}
}
