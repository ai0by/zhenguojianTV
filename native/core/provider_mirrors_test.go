package core

import (
	"strings"
	"testing"
)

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
	// 2026-12 实测可用的是 thu/pku/fdu.dfyywnzli.cc；旧的 ediayikma.cc 整段下线。
	for _, host := range []string{"thu.dfyywnzli.cc", "pku.dfyywnzli.cc", "fdu.dfyywnzli.cc"} {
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
	for _, want := range []string{"thu.dfyywnzli.cc", "huangguoai.com"} {
		if !strings.Contains(joined, want) {
			t.Errorf("候选里缺少 %s：%#v", want, candidates)
		}
	}
	// 第一个候选必须是线路池里的第一条，否则 providerBaseURL 会把请求钉在
	// 一个已经连不通的主机上（黄果AI 的播放入口不走竞速）。
	if !strings.Contains(candidates[0], "thu.dfyywnzli.cc") {
		t.Errorf("首个候选不是当前可用线路: %q", candidates[0])
	}
}

func TestHuangguoAIBaseFallbackAvoidsBlockedOfficialHost(t *testing.T) {
	// 远程镜像配置拉不到时（jsDelivr 被墙），providerBaseURL 的兜底不能是被
	// DNS 污染的官方域名，否则整个站源直接不可用。
	resetProviderMirrorCaches()
	t.Cleanup(resetProviderMirrorCaches)
	d := &Downloader{}
	got := d.providerBaseURL(sourceHuangguoAI)
	if strings.Contains(got, "huangguoai.com") {
		t.Fatalf("兜底基址仍指向被污染的官方域名: %q", got)
	}
	if !strings.Contains(got, "dfyywnzli.cc") {
		t.Fatalf("兜底基址不是当前可用线路: %q", got)
	}
}

func TestParseProviderMirrorDocument(t *testing.T) {
	body := []byte(`{"version":1,"ttlSeconds":3600,"sources":{"huangdou":["https://a.example","https://a.example/","http://bad.example","https://b.example/path"]}}`)
	sources, ttl := parseProviderMirrorDocument(body)
	if ttl <= 0 {
		t.Fatal("expected ttl")
	}
	got := sources["huangdou"]
	if len(got) != 1 || got[0] != "https://a.example" {
		t.Fatalf("unexpected mirrors: %#v", got)
	}
}

func TestInvalidProviderMirrorDocumentFallsBack(t *testing.T) {
	sources, _ := parseProviderMirrorDocument([]byte(`{"version":9,"sources":{"huangdou":["https://a.example"]}}`))
	if sources != nil {
		t.Fatalf("unexpected sources: %#v", sources)
	}
}
