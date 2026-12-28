package core

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// 合成 fixture：中性标题，不使用站源真实内容。
func playletEncryptForTest(t *testing.T, plain string) string {
	t.Helper()
	raw := []byte(plain)
	pad := aes.BlockSize - len(raw)%aes.BlockSize
	for i := 0; i < pad; i++ {
		raw = append(raw, byte(pad))
	}
	block, err := aes.NewCipher(playletAESKey)
	if err != nil {
		t.Fatal(err)
	}
	ciphertext := make([]byte, len(raw))
	cipher.NewCBCEncrypter(block, playletAESIV).CryptBlocks(ciphertext, raw)
	return base64.StdEncoding.EncodeToString(ciphertext)
}

func playletEnvelopeForTest(t *testing.T, inner string) string {
	t.Helper()
	envelope, err := json.Marshal(map[string]any{
		"errcode":   0,
		"timestamp": 1,
		"data":      playletEncryptForTest(t, inner),
		"sign":      "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(envelope)
}

func TestPlayletDecrypt(t *testing.T) {
	plain, err := playletDecrypt(playletEncryptForTest(t, `{"data":{"ok":true},"status":1}`))
	if err != nil {
		t.Fatalf("解密失败: %v", err)
	}
	if string(plain) != `{"data":{"ok":true},"status":1}` {
		t.Fatalf("解密结果不符: %s", plain)
	}
	if _, err := playletDecrypt("not-base64!!"); err == nil {
		t.Fatal("非法密文应报错")
	}
}

func TestPlayletCatalogDetailPlayback(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("应为 POST，实际 %s", r.Method)
		}
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api.php/api/theater/exploreList":
			_, _ = w.Write([]byte(playletEnvelopeForTest(t, `{"data":{"total":30,"page":1,"limit":24,"list":[{"video_id":101,"title":"示例剧甲","cover":"https://example.com/a.jpg","tags":["都市"],"play_count":12345},{"video_id":102,"title":"示例剧乙","cover":"https://example.com/b.jpg","tags":[],"play_count":10}]},"status":1,"msg":""}`)))
		case "/api.php/api/search/result":
			if r.Form.Get("keyword") != "示例" {
				t.Errorf("搜索关键词未透传: %q", r.Form.Get("keyword"))
			}
			_, _ = w.Write([]byte(playletEnvelopeForTest(t, `{"data":{"total":1,"page":1,"limit":24,"list":[{"id":101,"video_id":101,"title":"示例剧甲","cover":"https://example.com/a.jpg","episodes":3,"tags":["都市"]}]},"status":1,"msg":""}`)))
		case "/api.php/api/playlet/detail":
			_, _ = w.Write([]byte(playletEnvelopeForTest(t, `{"data":{"video_id":101,"title":"示例剧甲","cover":"https://example.com/a.jpg","description":"简介","tags":["都市"],"episode_count":3,"episodes":[{"id":9002,"sort":2,"access":{"state":"free","can_play":true}},{"id":9001,"sort":1,"access":{"state":"free","can_play":true}},{"id":9003,"sort":3,"access":{"state":"free","can_play":true}}]},"status":1,"msg":""}`)))
		case "/api.php/api/playlet/play":
			if r.Form.Get("video_id") != "101" || r.Form.Get("episode_id") != "9002" {
				t.Errorf("播放参数不符: %v", r.Form)
			}
			_, _ = w.Write([]byte(playletEnvelopeForTest(t, `{"data":{"video_url":"https://example.com/v/9002.m3u8"},"status":1,"msg":""}`)))
		default:
			t.Errorf("未预期的路径 %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	original := playletCandidateBases
	playletCandidateBases = func(d *Downloader, ctx context.Context, source string) []string {
		return []string{server.URL + "/api.php"}
	}
	defer func() { playletCandidateBases = original }()

	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatalf("初始化原生引擎失败: %v", err)
	}
	d := engine.downloader
	d.proxyRouter = &proxyRouter{}
	d.client = server.Client()
	ctx := context.Background()

	items, more, err := d.fetchPlayletCatalogPage(ctx, source91DJ, 1, "", "")
	if err != nil || len(items) != 2 || !more {
		t.Fatalf("目录失败: items=%d more=%v err=%v", len(items), more, err)
	}
	if items[0].ID != "91dj:101" || items[0].Source != source91DJ || items[0].ChannelName != "91短剧" {
		t.Fatalf("目录条目映射不符: %+v", items[0])
	}

	found, _, err := d.fetchPlayletCatalogPage(ctx, source91DJ, 1, "", "示例")
	if err != nil || len(found) != 1 || found[0].EpisodeCount != 3 {
		t.Fatalf("搜索失败: found=%d err=%v", len(found), err)
	}

	drama, chapters, err := d.fetchPlayletDetail(ctx, source91DJ, "101")
	if err != nil {
		t.Fatalf("详情失败: %v", err)
	}
	if drama.EpisodeCount != 3 || len(chapters) != 3 {
		t.Fatalf("详情分集不符: episodes=%d chapters=%d", drama.EpisodeCount, len(chapters))
	}
	if chapters[0].ID != "1" || chapters[1].VideoURL != "playlet-play://9002" {
		t.Fatalf("分集排序或占位不符: %+v", chapters)
	}

	media, err := d.resolvePlayletPlayback(ctx, Task{
		DramaID: drama.ID, Chapter: chapters[1], Index: 1, Total: len(chapters),
	})
	if err != nil {
		t.Fatalf("取流失败: %v", err)
	}
	if !strings.HasSuffix(media.URL, "/v/9002.m3u8") {
		t.Fatalf("播放地址不符: %s", media.URL)
	}
}

func TestPlayletSourceRegistration(t *testing.T) {
	for _, source := range []string{source91DJ, sourceRelang} {
		if !isHuangguoProviderSource(source) {
			t.Fatalf("%s 未注册为 provider 站源", source)
		}
		if canonicalProviderSource(source) != source {
			t.Fatalf("%s canonical 映射不符", source)
		}
	}
	if canonicalProviderSource("91短剧") != source91DJ {
		t.Fatal("91短剧别名映射不符")
	}
	if canonicalProviderSource("热浪短剧") != sourceRelang {
		t.Fatal("热浪短剧别名映射不符")
	}
	if providerSourceForURL("https://7fe6cda7.cpcusxhw.cc/drama/detail/1/") != source91DJ {
		t.Fatal("91 国内线路域名识别不符")
	}
	if providerSourceForURL("https://4668.bcumrxvb.cc/drama-detail/1/") != sourceRelang {
		t.Fatal("热浪国内线路域名识别不符")
	}
}

// 线路池切换：第一条线路失败时自动试第二条，成功线路被记住。
func TestPlayletMirrorFailover(t *testing.T) {
	var firstHits atomic.Int32
	first := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		firstHits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer first.Close()
	second := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != secondOrigin(r) || r.Header.Get("Referer") != secondOrigin(r)+"/" {
			t.Errorf("Origin/Referer 应随实际线路走: origin=%q referer=%q",
				r.Header.Get("Origin"), r.Header.Get("Referer"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(playletEnvelopeForTest(t, `{"data":{"total":1,"page":1,"limit":24,"list":[{"video_id":201,"title":"示例剧丙","cover":"https://example.com/c.jpg","tags":[]}]},"status":1,"msg":""}`)))
	}))
	defer second.Close()

	original := playletCandidateBases
	playletCandidateBases = func(d *Downloader, ctx context.Context, source string) []string {
		return []string{first.URL + "/api.php", second.URL + "/api.php"}
	}
	defer func() { playletCandidateBases = original }()

	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatalf("初始化原生引擎失败: %v", err)
	}
	d := engine.downloader
	d.proxyRouter = &proxyRouter{}
	transport := second.Client().Transport
	d.client = &http.Client{Transport: transport}

	items, _, err := d.fetchPlayletCatalogPage(context.Background(), sourceRelang, 1, "", "")
	if err != nil || len(items) != 1 {
		t.Fatalf("线路切换后目录失败: items=%d err=%v", len(items), err)
	}
	if firstHits.Load() != 1 {
		t.Fatalf("第一条线路应被试一次，实际 %d 次", firstHits.Load())
	}
	d.providerMu.Lock()
	remembered := d.providerHosts[sourceRelang]
	d.providerMu.Unlock()
	if remembered != second.URL {
		t.Fatalf("成功线路未被记住: %q != %q", remembered, second.URL)
	}
}

func secondOrigin(r *http.Request) string {
	return "https://" + r.Host
}

// 候选顺序：远程镜像在前、内置线路随后、海外接口域名最后兜底。
func TestPlayletCandidateOrder(t *testing.T) {
	resetProviderMirrorCaches()
	t.Cleanup(resetProviderMirrorCaches)
	providerMirrorCache.Lock()
	providerMirrorCache.sources = map[string][]string{
		source91DJ: {"https://remote-line.example.com"},
	}
	providerMirrorCache.expires = time.Now().Add(time.Hour)
	providerMirrorCache.Unlock()

	engine, err := newNativeEngine(t.TempDir())
	if err != nil {
		t.Fatalf("初始化原生引擎失败: %v", err)
	}
	bases := playletDefaultCandidateBases(engine.downloader, context.Background(), source91DJ)
	want := []string{
		"https://remote-line.example.com/api.php",
		"https://7fe6cda7.ajeetzwj.cc/api.php",
		"https://9920b1bf.ajeetzwj.cc/api.php",
		"https://7fe6cda7.cpcusxhw.cc/api.php",
		"https://9920b1bf.qsutaxxc.cc/api.php",
		"https://d10prclcyt9oi4.cloudfront.net/api.php",
		"https://91dj1.com/api.php",
		"https://www.91dj1.com/api.php",
	}
	if len(bases) != len(want) {
		t.Fatalf("候选数量不符: %v", bases)
	}
	for i := range want {
		if bases[i] != want[i] {
			t.Fatalf("候选顺序不符 [%d]: %q != %q（全部 %v）", i, bases[i], want[i], bases)
		}
	}
}
