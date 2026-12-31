package core

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var fixtureLegacyProtocol = legacyProtocol{InterfaceKey: "fixture-interface", ParamKey: "0123456789abcdef", ParamIV: "fedcba9876543210"}

func legacyFixtureDownloader(t *testing.T, transport sourceFixtureTransport) *Downloader {
	t.Helper()
	d := sourceFixtureDownloader(t, transport)
	d.cfg.APIBase = "https://legacy.example.test"
	d.cfg.MaxPagesPerSort, d.cfg.PageSize = 1, 3
	return d
}

func legacyFixtureResponse(request *http.Request, payload any) *http.Response {
	body, _ := json.Marshal(map[string]any{"code": 200, "hash": false, "data": payload})
	return sourceFixtureResponse(request, 200, string(body))
}

func legacyFixtureLogin(t *testing.T, request *http.Request) {
	t.Helper()
	var body struct {
		Data string `json:"data"`
	}
	if request.Method != http.MethodPost || request.Header.Get("Authorization") != "" || json.NewDecoder(request.Body).Decode(&body) != nil {
		t.Error("anonymous login must use an encrypted POST without another user's token")
		return
	}
	encrypted, err := base64.StdEncoding.DecodeString(body.Data)
	if err != nil || len(encrypted) == 0 || len(encrypted)%16 != 0 {
		t.Error("invalid encrypted login")
		return
	}
	block, _ := aes.NewCipher([]byte(fixtureLegacyProtocol.ParamKey))
	cipher.NewCBCDecrypter(block, []byte(fixtureLegacyProtocol.ParamIV)).CryptBlocks(encrypted, encrypted)
	plain, err := pkcs7Unpad(encrypted, 16)
	var fields struct {
		Device string `json:"devID"`
		System string `json:"sysType"`
		Store  bool   `json:"isAppStore"`
	}
	if err != nil || json.Unmarshal(plain, &fields) != nil || len(fields.Device) != 29 || fields.System != "ios" || fields.Store ||
		!legacyDeviceIDPattern.MatchString(fields.Device) ||
		!strings.Contains(request.Header.Get("X-User-Agent"), "DevID="+fields.Device+";") {
		t.Error("login must carry a fresh consistent H5 device identity")
	}
}

func TestLegacyAnonymousCatalogAndSessionReuse(t *testing.T) {
	// 远程镜像缓存是包级变量、TTL 一小时：前序用例抓到的真实镜像会改变
	// 本用例的候选域名判定，导致单跑通过、全量失败。
	resetProviderMirrorCaches()
	t.Cleanup(resetProviderMirrorCaches)
	var loginCalls, scriptCalls atomic.Int32
	transport := sourceFixtureTransport(func(request *http.Request) (*http.Response, error) {
		switch request.URL.Path {
		case "/":
			return sourceFixtureResponse(request, 200, `<script src="https://unrelated.example/main-bad.js"></script><script src="/js/main-fixture.js"></script>`), nil
		case "/js/main-fixture.js":
			scriptCalls.Add(1)
			return sourceFixtureResponse(request, 200, `t(F,"interfaceKey","fixture-interface");t(F,"parameterKey","0123456789abcdef");t(F,"parameterIv","fedcba9876543210")`), nil
		case "/api/app/mine/login/h5":
			loginCalls.Add(1)
			legacyFixtureLogin(t, request)
			return legacyFixtureResponse(request, map[string]string{"token": "own-anonymous-session"}), nil
		case "/api/app/media/drama/list":
			if request.Header.Get("Authorization") != "own-anonymous-session" {
				t.Error("catalog lost its session")
			}
			return legacyFixtureResponse(request, map[string]any{
				"total": 1, "hasNext": false,
				"list": []legacyMedia{{ID: "current-drama", Title: "无图剧库样本", TotalEpisode: 2, VerticalCover: "cf230705/image/sample.jpg"}},
			}), nil
		case "/api/app/media/info":
			if request.Header.Get("Authorization") != "own-anonymous-session" {
				t.Error("detail lost its session")
			}
			return legacyFixtureResponse(request, legacyMedia{
				ID: "current-drama", Title: "无图剧库样本", TotalEpisode: 2,
				Summary: "合成简介", VerticalCover: "cf230705/image/sample.jpg",
				TagDetails: []legacyTag{{ID: "tag-1", Name: "合成标签"}},
			}), nil
		case "/api/app/media_content/list":
			return legacyFixtureResponse(request, map[string]any{
				"total": 1, "hasNext": false,
				"list": []legacyContent{{ID: "episode-1", MediaID: "current-drama", EpisodeNumber: 1, Name: "第1集", CanPlay: true, IsFree: true, VideoURL: "opaque-video-id"}},
			}), nil
		default:
			t.Errorf("unexpected request blocked: %s", request.URL.Path)
			return nil, errors.New("unexpected endpoint")
		}
	})
	d := legacyFixtureDownloader(t, transport)
	items, _, err := d.fetchLegacyCatalogPage(context.Background(), 1)
	if err != nil || len(items) != 1 || items[0].Source != "cloudfront" ||
		items[0].Cover != "https://zzxcvb.kuqawj.cn/cf230705/image/sample.jpg" {
		t.Fatalf("catalog: count=%d error=%v", len(items), err)
	}
	_, chapters, err := d.fetchLegacyChapters(context.Background(), "current-drama")
	if err != nil || len(chapters) != 1 || chapters[0].VIP || chapters[0].VideoURL != "opaque-video-id" {
		t.Fatalf("chapters: count=%d error=%v", len(chapters), err)
	}
	if d.cfg.Token != "" || d.cfg.AESKeyHex != "" || d.cfg.InterfaceKey != "" {
		t.Fatal("automatic session changed user configuration")
	}
	info, err := os.Stat(filepath.Join(d.cfg.dataDir, "huangguo-session.json"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("anonymous session must be private", err)
	}
	restarted := &Downloader{cfg: d.cfg, providerHosts: map[string]string{}}
	restarted.client = &http.Client{Transport: transport}
	restarted.limiter = newRequestLimiter(8, time.Nanosecond)
	if _, err := restarted.legacyCredentials(context.Background()); err != nil {
		t.Fatal(err)
	}
	if loginCalls.Load() != 1 || scriptCalls.Load() != 1 {
		t.Fatal("restart did not reuse the anonymous session and public protocol")
	}
}

func TestLegacyLoginWaiterCancellationAndSingleFlight(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var logins atomic.Int32
	d := legacyFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		logins.Add(1)
		close(started)
		select {
		case <-release:
		case <-request.Context().Done():
			return nil, request.Context().Err()
		}
		return legacyFixtureResponse(request, map[string]string{"token": "shared-own-session"}), nil
	})
	d.cfg.InterfaceKey, d.cfg.ParamKey, d.cfg.ParamIV = fixtureLegacyProtocol.InterfaceKey, fixtureLegacyProtocol.ParamKey, fixtureLegacyProtocol.ParamIV
	var group sync.WaitGroup
	group.Add(1)
	go func() {
		defer group.Done()
		if _, err := d.legacyCredentials(context.Background()); err != nil {
			t.Error(err)
		}
	}()
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := d.legacyCredentials(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("a waiting caller cannot be canceled", err)
	}
	for i := 0; i < 8; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			if _, err := d.legacyCredentials(context.Background()); err != nil {
				t.Error(err)
			}
		}()
	}
	close(release)
	group.Wait()
	if logins.Load() != 1 {
		t.Fatal("concurrent callers created multiple anonymous logins")
	}
}

func TestLegacyExpiredAnonymousSessionRefreshesOnce(t *testing.T) {
	var logins atomic.Int32
	d := legacyFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/api/app/mine/login/h5" {
			logins.Add(1)
			return legacyFixtureResponse(request, map[string]string{"token": "renewed-session"}), nil
		}
		if request.Header.Get("Authorization") == "expired-session" {
			return sourceFixtureResponse(request, 200, `{"code":5005,"msg":"no token"}`), nil
		}
		return legacyFixtureResponse(request, map[string]any{"list": []legacyTopic{{TopicID: "valid", Name: "当前分类"}}}), nil
	})
	state := legacySessionState{Version: legacySessionVersion, Scope: d.legacySessionScope(), DeviceID: "AbCdEfGhIjKlMnOp1789290000000", Token: "expired-session", Protocol: fixtureLegacyProtocol, UpdatedAt: time.Now()}
	if err := d.saveLegacySession(state); err != nil {
		t.Fatal(err)
	}
	var topics legacyTopicPage
	if err := d.fetchAPI(context.Background(), "/api/app/media/drama/topics", nil, &topics); err != nil || len(topics.List) != 1 {
		t.Fatal("anonymous recovery failed", err)
	}
	if logins.Load() != 1 {
		t.Fatal("session refresh did not stay bounded")
	}
}

func TestLegacyExplicitTokenIsPreservedWithoutMediaKey(t *testing.T) {
	var calls atomic.Int32
	d := legacyFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		calls.Add(1)
		if request.URL.Path != "/api/app/media/drama/topics" || request.Header.Get("Authorization") != "configured-session" {
			t.Error("explicit configuration was replaced or sent to another endpoint")
		}
		return sourceFixtureResponse(request, 200, `{"code":5005,"msg":"expired configured session"}`), nil
	})
	d.cfg.Token = "configured-session"
	d.cfg.InterfaceKey, d.cfg.ParamKey, d.cfg.ParamIV = fixtureLegacyProtocol.InterfaceKey, fixtureLegacyProtocol.ParamKey, fixtureLegacyProtocol.ParamIV
	var topics legacyTopicPage
	if err := d.fetchAPI(context.Background(), "/api/app/media/drama/topics", nil, &topics); err == nil {
		t.Fatal("expired explicit token was ignored")
	}
	if calls.Load() != 1 || d.cfg.Token != "configured-session" {
		t.Fatal("explicit token was silently renewed")
	}
}

func TestLegacyPublicProtocolValidation(t *testing.T) {
	for _, script := range []string{"", `t(F,"parameterKey","short")`, `t(F,"interfaceKey","fixture");t(F,"parameterKey","short");t(F,"parameterIv","fedcba9876543210")`} {
		if _, err := parseLegacyProtocol(script); err == nil {
			t.Fatal("accepted incomplete or invalid public protocol")
		}
	}
	var tabs legacyTabList
	for _, raw := range []string{`[{"id":"a","name":"甲"}]`, `{"list":[{"id":"a","name":"甲"}],"count":1}`} {
		if json.Unmarshal([]byte(raw), &tabs) != nil || len(tabs) != 1 || tabs[0].ID != "a" {
			t.Fatal("tab response format not supported")
		}
	}
}

// 0.9.2：黄果旧版的 tags 是 ObjectId，必须用同一响应里的 tagNames 换成可读标签；
// 没有 tagNames 时丢掉纯 ObjectId，别把十六进制串当标签塞进筛选面板。
func TestLegacyReadableTagsPrefersNames(t *testing.T) {
	got := legacyReadableTags(
		[]string{"6ae8412f805e4996778ddc5f", "6a8ebf64c8f58c0d7d5410d4"},
		[]string{"师徒", "仙侠"},
	)
	if strings.Join(got, ",") != "师徒,仙侠" {
		t.Fatalf("tags = %v, want 师徒,仙侠", got)
	}
	if got := legacyReadableTags([]string{"6ae8412f805e4996778ddc5f", "都市"}, nil); strings.Join(got, ",") != "都市" {
		t.Fatalf("object id was not filtered: %v", got)
	}
	var detail detailResponse
	raw := `{"title":"剧","tags":["6ae8412f805e4996778ddc5f","6a8ebf64c8f58c0d7d5410d4"],"tagNames":["师徒","仙侠"]}`
	if err := json.Unmarshal([]byte(raw), &detail); err != nil {
		t.Fatal(err)
	}
	if strings.Join(legacyReadableTags(detail.Tags, detail.TagNames), ",") != "师徒,仙侠" {
		t.Fatalf("detail tagNames not parsed: %#v %#v", detail.Tags, detail.TagNames)
	}
}

// 2026-12-19 实测：存量访客 token 失效时详情接口回 5009 invalid token
// （不再是 5005），必须同样触发重新登录，否则详情页报 token 异常不自愈。
func TestLegacyInvalidToken5009RefreshesOnce(t *testing.T) {
	var logins atomic.Int32
	d := legacyFixtureDownloader(t, func(request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/api/app/mine/login/h5" {
			logins.Add(1)
			return legacyFixtureResponse(request, map[string]string{"token": "renewed-session"}), nil
		}
		if request.Header.Get("Authorization") == "expired-session" {
			return sourceFixtureResponse(request, 200, `{"code":5009,"msg":"invalid token","tip":"用户信息已经过期，请重新登陆"}`), nil
		}
		switch request.URL.Path {
		case "/api/app/media/info":
			return legacyFixtureResponse(request, legacyMedia{ID: "current-drama", Title: "样本"}), nil
		case "/api/app/media_content/list":
			return legacyFixtureResponse(request, map[string]any{
				"hasNext": false,
				"list":    []legacyContent{{ID: "episode-1", EpisodeNumber: 1, CanPlay: true, VideoURL: "opaque-video-id"}},
			}), nil
		}
		return nil, errors.New("unexpected endpoint")
	})
	state := legacySessionState{Version: legacySessionVersion, Scope: d.legacySessionScope(), DeviceID: "AbCdEfGhIjKlMnOp1789290000000", Token: "expired-session", Protocol: fixtureLegacyProtocol, UpdatedAt: time.Now()}
	if err := d.saveLegacySession(state); err != nil {
		t.Fatal(err)
	}
	_, chapters, err := d.fetchLegacyChapters(context.Background(), "current-drama")
	if err != nil || len(chapters) != 1 {
		t.Fatal("5009 recovery failed", err)
	}
	if logins.Load() != 1 {
		t.Fatal("5009 refresh did not stay bounded")
	}
}

func TestParseAPIHostsFromPublishedArray(t *testing.T) {
	script := `x('[\"https://d31pgsjbfnn8fq.cloudfront.net\",\"https://d3g495gr5mf1dy.cloudfront.net\",\"https://adjasdhk.rlkfus.cn\"]');y("https://unrelated.example.com")`
	hosts := parseAPIHosts(script)
	want := []string{"https://d31pgsjbfnn8fq.cloudfront.net", "https://d3g495gr5mf1dy.cloudfront.net", "https://adjasdhk.rlkfus.cn"}
	if strings.Join(hosts, ",") != strings.Join(want, ",") {
		t.Fatalf("hosts = %v, want %v", hosts, want)
	}
}
