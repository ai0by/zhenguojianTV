package core

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// encryptProviderMirrorFixture 用与线上相同的密钥把明文 JSON 封成 version=2
// 加密文档，供各测试构造远程镜像配置（与 scripts/source_mirrors_crypto.py 同格式）。
func encryptProviderMirrorFixture(t *testing.T, plain string) string {
	t.Helper()
	key := providerMirrorKey()
	block, err := aes.NewCipher(key[:])
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("new gcm: %v", err)
	}
	digest := sha256.Sum256([]byte(plain))
	nonce := digest[:aead.NonceSize()]
	blob := append(append([]byte(nil), nonce...), aead.Seal(nil, nonce, []byte(plain), nil)...)
	raw, err := json.Marshal(providerMirrorEnvelope{
		Version:   providerMirrorDocumentVersion,
		Algorithm: providerMirrorAlgorithm,
		Data:      base64.StdEncoding.EncodeToString(blob),
	})
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}
	return string(raw)
}

// readProviderMirrorConfigSources 读取并解密仓库里的远程镜像配置。
func readProviderMirrorConfigSources(t *testing.T) map[string][]string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "config", "source_mirrors.json"))
	if err != nil {
		t.Fatalf("读取 source_mirrors.json 失败: %v", err)
	}
	sources, _, _ := parseProviderMirrorDocument(data)
	if len(sources) == 0 {
		t.Fatalf("解析 source_mirrors.json 失败（必须是 version=2 加密文档）")
	}
	return sources
}

func TestProviderMirrorConfigUsesJsDelivr(t *testing.T) {
	if !strings.HasPrefix(providerMirrorConfigURL, "https://cdn.jsdelivr.net/gh/ai0by/zhenguojianTV@main/") {
		t.Fatalf("remote provider config must use jsDelivr GitHub CDN, got %q", providerMirrorConfigURL)
	}
	if !strings.HasSuffix(providerMirrorConfigURL, "/config/source_mirrors.json") {
		t.Fatalf("unexpected remote provider config path: %q", providerMirrorConfigURL)
	}
}

func TestProviderMirrorConfigHasReachableFallbacks(t *testing.T) {
	// cdn.jsdelivr.net 在国内被 RST，单地址会让「改配置不发版」失效。
	// fastly 线路 2026-12 实测可直连，必须留在池子里。
	if len(providerMirrorConfigURLs) < 2 {
		t.Fatalf("镜像配置只有一条线路: %#v", providerMirrorConfigURLs)
	}
	joined := strings.Join(providerMirrorConfigURLs, " ")
	for _, want := range []string{"cdn.jsdelivr.net", "fastly.jsdelivr.net"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("缺少 %s 线路: %#v", want, providerMirrorConfigURLs)
		}
	}
	// 国内可达的那条排第一，否则每次冷启动都要先白等一条被 RST 的线路。
	if !strings.Contains(providerMirrorConfigURLs[0], "fastly.jsdelivr.net") {
		t.Fatalf("首选线路不是国内可用的那条: %#v", providerMirrorConfigURLs)
	}
	for _, endpoint := range providerMirrorConfigURLs {
		if !strings.HasSuffix(endpoint, "/config/source_mirrors.json") {
			t.Fatalf("兜底线路路径不一致: %q", endpoint)
		}
	}
}

func TestHuangguoVideoBuiltinUsesCurrentTheaterEndpoint(t *testing.T) {
	if huangguoVideoBaseURL != "https://huangguo.video" {
		t.Fatalf("unexpected Huangguo theater fallback: %q", huangguoVideoBaseURL)
	}
	// 官方发布页登记了两条线路，两条都得在池子里，否则国内出口（打不通
	// huangguo.video）会整源不可用。
	want := map[string]bool{"https://huangguo.video": false, "https://huangguoai.world": false}
	for _, mirror := range huangguoVideoBaseMirrors {
		if _, ok := want[mirror]; ok {
			want[mirror] = true
		}
	}
	for mirror, seen := range want {
		if !seen {
			t.Fatalf("黄果剧场线路池缺少 %s：%#v", mirror, huangguoVideoBaseMirrors)
		}
	}
}

func TestHuangguoVideoAlternateLineRecognized(t *testing.T) {
	// huangguoai.world 是发布页标注的「国内直连线路」，必须能被认成黄果剧场：
	// 认不出来的话 providerURLCandidates 不会换主机，/api/hls_key/ 也拿不到凭证。
	for _, host := range []string{"huangguoai.world", "www.huangguoai.world", "huangguo.video", "huangguoai.fit"} {
		if got := canonicalProviderSource(host); got != sourceHuangguoVideo {
			t.Errorf("canonicalProviderSource(%q) = %q", host, got)
		}
		if got := providerSourceForURL("https://" + host + "/videos?page=1"); got != sourceHuangguoVideo {
			t.Errorf("providerSourceForURL(%q) = %q", host, got)
		}
		if !huangguoVideoMirrorHost(host) {
			t.Errorf("huangguoVideoMirrorHost(%q) = false", host)
		}
	}
	if huangguoVideoMirrorHost("huangguoai.com") {
		t.Error("黄果AI 的主站不能被当成黄果剧场")
	}
	if huangguoVideoMirrorHost("example.com") {
		t.Error("无关域名不能被当成黄果剧场")
	}
}

func TestHuangguoAIAlternateMirrorsRecognized(t *testing.T) {
	// 2026-12-17 实测：新一代线路（ebjztzjm.cc / gcnvuvpqf.cc / spvozikpe.cc 泛解析
	// 与两条 CloudFront 高速线路）国内直连 200；旧一代 dfyywnzli.cc 等已直连超时，
	// 但仍需识别，避免旧缓存 URL 被当成未知来源。
	for _, host := range []string{
		"f17d8.gcnvuvpqf.cc", "thu.ebjztzjm.cc", "nju.spvozikpe.cc", "46a98.tzxlhplk.cc",
		"d2f1636icqru0f.cloudfront.net", "d2prlw64zv3q3a.cloudfront.net",
		"huangguoai.io", "huangguodrama.io",
		"thu.dfyywnzli.cc", "pku.dfyywnzli.cc", "fdu.dfyywnzli.cc",
	} {
		if got := providerSourceForURL("https://" + host + "/api/videos/1/play"); got != sourceHuangguoAI {
			t.Errorf("providerSourceForURL(%q) = %q", host, got)
		}
	}
	if got := providerSourceForURL("https://huangguoai.com/"); got != sourceHuangguoAI {
		t.Fatalf("官方主站识别失败: %q", got)
	}
	candidates := providerURLCandidates("https://huangguoai.com/videos/1")
	if len(candidates) < 4 {
		t.Fatalf("候选过少: %#v", candidates)
	}
	joined := strings.Join(candidates, " ")
	for _, want := range []string{"91e8b.ynnaguvm.cc", "f17d8.gcnvuvpqf.cc", "ebjztzjm.cc", "huangguoai.com"} {
		if !strings.Contains(joined, want) {
			t.Errorf("候选里缺少 %s：%#v", want, candidates)
		}
	}
	// 第一个候选必须是线路池里的第一条，否则 providerBaseURL 会把请求钉在
	// 一个已经连不通的主机上（黄果AI 的播放入口不走竞速）。
	if !strings.Contains(candidates[0], "91e8b.ynnaguvm.cc") {
		t.Errorf("首个候选不是当前可用线路: %q", candidates[0])
	}
}

func TestHuangguoAIBaseFallbackAvoidsBlockedOfficialHost(t *testing.T) {
	// 远程镜像配置拉不到时（jsDelivr 被墙），providerBaseURL 的兜底不能是被
	// DNS 污染的官方域名，也不能还是直连已超时的旧一代线路，否则整个站源不可用。
	resetProviderMirrorCaches()
	t.Cleanup(resetProviderMirrorCaches)
	d := &Downloader{}
	got := d.providerBaseURL(sourceHuangguoAI)
	if strings.Contains(got, "huangguoai.com") {
		t.Fatalf("兜底基址仍指向被污染的官方域名: %q", got)
	}
	if !strings.Contains(got, "ynnaguvm.cc") {
		t.Fatalf("兜底基址不是当前可用线路: %q", got)
	}
	if strings.Contains(got, "dfyywnzli.cc") {
		t.Fatalf("兜底基址仍指向已不可直连的旧线路: %q", got)
	}
}

// 0.9.1：黄剧接口走 CloudFront 分发域 + Host 头；51 短剧兜底用 CloudFront
// 分发域。内置池与 config/source_mirrors.json 必须一致。
// 0.9.4-rc.1：森林/155/奶香香按大陆实测重排远程池，内置池同步纳入校验。
func TestHuangjuAnd51MirrorsMatchRemoteConfig(t *testing.T) {
	configuredSources := readProviderMirrorConfigSources(t)
	senlinProfile, _ := maccmsAPIProfileFor(sourceSenlin)
	zy155Profile, _ := maccmsAPIProfileFor(source155)
	naixxProfile, _ := maccmsAPIProfileFor(sourceNaixx)
	moduProfile, _ := maccmsAPIProfileFor(sourceModu)
	moduR18Profile, _ := maccmsAPIProfileFor(sourceModuR18)
	taohuaProfile, _ := maccmsAPIProfileFor(sourceTaohua)
	md91Profile, _ := maccmsAPIProfileFor(source91MD)
	shayuProfile, _ := maccmsAPIProfileFor(sourceShayu)
	checks := map[string][]string{
		"huangju-api": {"https://" + huangjuAPICloudFrontHost, huangjuAPIBaseURL},
		"51duanju":    duanju51BaseMirrors,
		sourceSenlin:  senlinProfile.builtins,
		source155:     zy155Profile.builtins,
		sourceNaixx:   naixxProfile.builtins,
		sourceModu:    moduProfile.builtins,
		sourceModuR18: moduR18Profile.builtins,
		sourceTaohua:  taohuaProfile.builtins,
		source91MD:    md91Profile.builtins,
		sourceShayu:   shayuProfile.builtins,
	}
	for source, builtins := range checks {
		configured := configuredSources[source]
		if len(configured) != len(builtins) {
			t.Fatalf("%s 镜像数不一致: config=%d builtin=%d", source, len(configured), len(builtins))
		}
		for i := range configured {
			if configured[i] != builtins[i] {
				t.Fatalf("%s 第 %d 条镜像不一致: config=%q builtin=%q", source, i, configured[i], builtins[i])
			}
		}
	}
	if got := providerSourceForURL("https://" + huangjuAPICloudFrontHost + "/categories"); got != sourceHuangju {
		t.Fatalf("黄剧 CloudFront 接口域识别错误: %q", got)
	}
	if got := providerSourceForURL("https://" + huangjuMediaCloudFrontHost + "/hls/a/index.m3u8"); got != sourceHuangju {
		t.Fatalf("黄剧 CloudFront 视频域识别错误: %q", got)
	}
}

func TestHuangguoAIMirrorsMatchRemoteConfig(t *testing.T) {
	// 内置兜底池与 config/source_mirrors.json 必须一致：远端配置拉不到时靠内置池，
	// 两边漂移会出现「改了一份另一份还是旧域名」的排查陷阱。
	configured := readProviderMirrorConfigSources(t)["huangguoai"]
	if len(configured) != len(huangguoAIBaseMirrors) {
		t.Fatalf("huangguoai 镜像数不一致: config=%d builtin=%d", len(configured), len(huangguoAIBaseMirrors))
	}
	for i := range configured {
		if configured[i] != huangguoAIBaseMirrors[i] {
			t.Fatalf("第 %d 条镜像不一致: config=%q builtin=%q", i, configured[i], huangguoAIBaseMirrors[i])
		}
	}
}

func TestHuangguoAIPlayBasesFallbackOrder(t *testing.T) {
	// 取流接口是单地址请求：当前基址 → 内置线路池首条。
	resetProviderMirrorCaches()
	t.Cleanup(resetProviderMirrorCaches)
	d := &Downloader{}
	got := d.huangguoAIPlayBases()
	if len(got) != 1 || got[0] != huangguoAIBaseMirrors[0] {
		t.Fatalf("无缓存时取流基址应为 [内置首条]，得到 %#v", got)
	}
	d.providerHosts = map[string]string{sourceHuangguoAI: "https://thu.ebjztzjm.cc"}
	got = d.huangguoAIPlayBases()
	want := []string{"https://thu.ebjztzjm.cc", huangguoAIBaseMirrors[0]}
	if len(got) != len(want) {
		t.Fatalf("竞速成功域名应排第一: got=%#v want=%#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("第 %d 条取流基址不一致: got=%q want=%q", i, got[i], want[i])
		}
	}
}

func TestHuangdouMirrorsAvoidDeadDomains(t *testing.T) {
	// 2026-12-17 直连 + 代理双测：以下 6 个黄豆镜像已无 DNS 记录（NXDOMAIN /
	// 无 A 记录，阿里与腾讯 DoH 复核一致），必须从池子里清掉；兜底域名也不能
	// 再指 tideember.cc。内置池与 config/source_mirrors.json 保持一致。
	configured := readProviderMirrorConfigSources(t)["huangdou"]
	if len(configured) != len(huangdouBaseMirrors) {
		t.Fatalf("huangdou 镜像数不一致: config=%d builtin=%d", len(configured), len(huangdouBaseMirrors))
	}
	for i := range configured {
		if configured[i] != huangdouBaseMirrors[i] {
			t.Fatalf("第 %d 条黄豆镜像不一致: config=%q builtin=%q", i, configured[i], huangdouBaseMirrors[i])
		}
	}
	dead := []string{"tideember.cc", "ahievheved.cc", "momodrift.top", "zuzuspot.top", "zuzucast.top", "glowcanvas.cc"}
	for _, origin := range append([]string{huangdouBaseURL}, huangdouBaseMirrors...) {
		for _, host := range dead {
			if strings.Contains(origin, host) {
				t.Fatalf("镜像池仍含已失效域名 %s: %q", host, origin)
			}
		}
	}
}

func TestParseProviderMirrorDocument(t *testing.T) {
	// http origin 放行（魔都 http 直连），http 反代模板与带路径条目逐条跳过，
	// 整份文档不因单条非法被拒。
	plain := `{"revision":1,"ttlSeconds":3600,"sources":{"huangdou":["https://a.example","https://a.example/","http://direct.example","http://bad.example/?url={url}","https://b.example/path"]}}`
	sources, ttl, revision := parseProviderMirrorDocument([]byte(encryptProviderMirrorFixture(t, plain)))
	if ttl <= 0 || revision != 1 {
		t.Fatalf("expected ttl/revision, got ttl=%v revision=%d", ttl, revision)
	}
	got := sources["huangdou"]
	if len(got) != 2 || got[0] != "https://a.example" || got[1] != "http://direct.example" {
		t.Fatalf("unexpected mirrors: %#v", got)
	}
}

func TestInvalidProviderMirrorDocumentFallsBack(t *testing.T) {
	sources, _, _ := parseProviderMirrorDocument([]byte(`{"version":9,"sources":{"huangdou":["https://a.example"]}}`))
	if sources != nil {
		t.Fatalf("unexpected sources: %#v", sources)
	}
}

func TestProviderMirrorDocumentRejectsLegacyPlaintext(t *testing.T) {
	// 旧版明文（version=1）必须被拒绝：老客户端只认它，新客户端若也兼容，
	// 「必须升级到最新版才能用远程站源」就形同虚设。
	plain := []byte(`{"version":1,"revision":1,"ttlSeconds":3600,"sources":{"huangdou":["https://a.example"]}}`)
	if sources, _, _ := parseProviderMirrorDocument(plain); sources != nil {
		t.Fatalf("旧版明文不应被接受: %#v", sources)
	}
	// 加密文档被篡改/换密钥同样解不开。
	encrypted := encryptProviderMirrorFixture(t, `{"revision":1,"ttlSeconds":3600,"sources":{"huangdou":["https://a.example"]}}`)
	var envelope map[string]any
	if err := json.Unmarshal([]byte(encrypted), &envelope); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	data, _ := envelope["data"].(string)
	envelope["data"] = "A" + data[1:]
	tampered, _ := json.Marshal(envelope)
	if sources, _, _ := parseProviderMirrorDocument(tampered); sources != nil {
		t.Fatalf("篡改后的密文不应被接受: %#v", sources)
	}
}
