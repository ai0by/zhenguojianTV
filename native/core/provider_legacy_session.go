package core

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// legacySessionVersion 2：新站要求 DevID 为「16 位 base62 + 13 位毫秒」，
// 旧版（16 位大写 hex + 毫秒）登录会回 4001 参数错误，读到旧版本会话直接丢弃。
const legacySessionVersion = 2

// defaultLegacyProtocol 是新站前端 main-*.js 当前公布的协议常量。官网脚本
// 抓取失败（被墙/超时）时用它兜底，避免整条链路不可用；脚本能抓到且解析
// 失败说明官方已换参数，仍按协议变化报错。
var defaultLegacyProtocol = legacyProtocol{
	InterfaceKey: "65dc07d1b7915c6b2937432b091837a7",
	ParamKey:     "BxJand%xf5h3sycH",
	ParamIV:      "BxJand%xf5h3sycH",
}

const legacyDeviceAlphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

var legacyDeviceIDPattern = regexp.MustCompile(`^[A-Za-z0-9]{16}[0-9]{13}$`)

func newLegacyDeviceID() string {
	prefix := make([]byte, 16)
	if _, err := rand.Read(prefix); err != nil {
		return ""
	}
	for index := range prefix {
		prefix[index] = legacyDeviceAlphabet[int(prefix[index])%len(legacyDeviceAlphabet)]
	}
	return string(prefix) + strconv.FormatInt(time.Now().UnixMilli(), 10)
}

type legacyProtocol struct {
	InterfaceKey string `json:"interfaceKey"`
	ParamKey     string `json:"paramKey"`
	ParamIV      string `json:"paramIV"`
}

type legacySessionState struct {
	Version   int            `json:"version"`
	Scope     string         `json:"scope"`
	DeviceID  string         `json:"deviceId"`
	Token     string         `json:"token"`
	Protocol  legacyProtocol `json:"protocol"`
	UpdatedAt time.Time      `json:"updatedAt"`
}

type legacyAccess struct {
	legacyProtocol
	Token     string
	DeviceID  string
	Anonymous bool
}

type legacyAPIClient struct {
	mu      sync.Mutex
	loaded  bool
	state   legacySessionState
	access  *legacyAccess
	pending chan struct{}
	err     error
	retryAt time.Time
}

func (d *Downloader) legacyClient() *legacyAPIClient {
	d.legacyOnce.Do(func() { d.legacy = &legacyAPIClient{} })
	return d.legacy
}

func (d *Downloader) legacyCredentials(ctx context.Context) (legacyAccess, error) {
	client := d.legacyClient()
	for {
		if err := ctx.Err(); err != nil {
			return legacyAccess{}, err
		}
		client.mu.Lock()
		if client.access != nil {
			access := *client.access
			client.mu.Unlock()
			return access, nil
		}
		if pending := client.pending; pending != nil {
			client.mu.Unlock()
			select {
			case <-pending:
				continue
			case <-ctx.Done():
				return legacyAccess{}, ctx.Err()
			}
		}
		if client.err != nil && time.Now().Before(client.retryAt) {
			err := client.err
			client.mu.Unlock()
			return legacyAccess{}, err
		}
		if !client.loaded {
			client.state = d.loadLegacySession()
			client.loaded = true
		}
		state := client.state
		pending := make(chan struct{})
		client.pending = pending
		client.mu.Unlock()

		access, updated, err := d.bootstrapLegacySession(ctx, state)
		client.mu.Lock()
		client.state = updated
		client.err = err
		client.retryAt = time.Time{}
		if err == nil {
			client.access = &access
		} else if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			client.retryAt = time.Now().Add(time.Minute)
		}
		client.pending = nil
		close(pending)
		client.mu.Unlock()
		return access, err
	}
}

func (d *Downloader) legacySessionScope() string {
	return strings.TrimRight(firstNonEmpty(d.cfg.APIBase, defaultAPIBase), "/")
}

func (d *Downloader) loadLegacySession() legacySessionState {
	empty := legacySessionState{Version: legacySessionVersion, Scope: d.legacySessionScope()}
	file, err := os.Open(filepath.Join(d.cfg.dataDir, "huangguo-session.json"))
	if err != nil {
		return empty
	}
	defer file.Close()
	var state legacySessionState
	if json.NewDecoder(io.LimitReader(file, 16*1024)).Decode(&state) != nil || state.Version != legacySessionVersion || state.Scope != empty.Scope ||
		!legacyDeviceIDPattern.MatchString(state.DeviceID) || !validLegacyToken(state.Token) {
		return empty
	}
	return state
}

func validLegacyToken(token string) bool {
	return len(token) <= 4096 && !strings.ContainsAny(token, "\r\n\t ")
}

func (d *Downloader) saveLegacySession(state legacySessionState) error {
	directory := d.cfg.dataDir
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(directory, ".huangguo-session-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := json.NewEncoder(file).Encode(state); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(directory, "huangguo-session.json"))
}

func (d *Downloader) bootstrapLegacySession(ctx context.Context, state legacySessionState) (legacyAccess, legacySessionState, error) {
	access := legacyAccess{Token: d.cfg.Token, Anonymous: d.cfg.Token == ""}
	protocol := state.Protocol
	needsProtocol := d.cfg.InterfaceKey == "" || d.cfg.ParamKey == "" || d.cfg.ParamIV == ""
	if needsProtocol && (!validLegacyProtocol(protocol) || time.Since(state.UpdatedAt) > 24*time.Hour) {
		script, err := d.fetchLegacyFrontendScript(ctx)
		if err != nil {
			if !validLegacyProtocol(defaultLegacyProtocol) {
				return access, state, fmt.Errorf("获取黄果官网协议失败: %w", publicError(err))
			}
			protocol = defaultLegacyProtocol
		} else {
			protocol, err = parseLegacyProtocol(script)
			if err != nil {
				return access, state, err
			}
		}
		state.Protocol, state.UpdatedAt = protocol, time.Now()
	}
	access.legacyProtocol = legacyProtocol{
		InterfaceKey: firstNonEmpty(d.cfg.InterfaceKey, protocol.InterfaceKey),
		ParamKey:     firstNonEmpty(d.cfg.ParamKey, protocol.ParamKey),
		ParamIV:      firstNonEmpty(d.cfg.ParamIV, protocol.ParamIV),
	}
	if !validLegacyProtocol(access.legacyProtocol) || !validLegacyToken(access.Token) {
		return access, state, errors.New("黄果 API 协议配置无效，请更新应用后重试")
	}
	if access.Anonymous {
		if state.DeviceID == "" {
			state.DeviceID = newLegacyDeviceID()
			if state.DeviceID == "" {
				return access, state, errors.New("无法生成黄果访客标识")
			}
		}
		access.DeviceID, access.Token = state.DeviceID, state.Token
		if access.Token == "" {
			payload, err := d.legacyRequest(ctx, http.MethodPost, "/api/app/mine/login/h5", map[string]any{
				"devID": access.DeviceID, "sysType": "ios", "isAppStore": false,
			}, access)
			if err != nil && isLegacyLoginThrottle(err) {
				// 代理/VPN 出口 IP 常被服务端记成"登录太频繁"，改直连重试一次。
				payload, err = d.legacyRequest(context.WithValue(ctx, forceDirectKey{}, true),
					http.MethodPost, "/api/app/mine/login/h5", map[string]any{
						"devID": access.DeviceID, "sysType": "ios", "isAppStore": false,
					}, access)
			}
			if err != nil {
				return access, state, fmt.Errorf("黄果访客登录失败: %w", err)
			}
			var login struct {
				Token string `json:"token"`
			}
			if json.Unmarshal(payload, &login) != nil || login.Token == "" || !validLegacyToken(login.Token) {
				return access, state, errors.New("黄果访客登录未返回有效令牌")
			}
			access.Token, state.Token = login.Token, login.Token
		}
	}
	if access.Anonymous {
		if err := d.saveLegacySession(state); err != nil {
			fmt.Println("黄果访客会话未能保存，本次会话仍可使用")
		}
	}
	return access, state, nil
}

func validLegacyProtocol(protocol legacyProtocol) bool {
	return len(protocol.InterfaceKey) > 0 && len(protocol.InterfaceKey) <= 512 && len(protocol.ParamKey) == 16 && len(protocol.ParamIV) == 16
}

// isLegacyLoginThrottle 判断是否为"访客登录被限流"（黄果 API 4007）。
// 这类错误与网络无关，通常是代理出口 IP 被服务端风控，直连一般可恢复。
func isLegacyLoginThrottle(err error) bool {
	var apiErr *legacyAPIError
	if !errors.As(err, &apiErr) {
		return false
	}
	return apiErr.code == "4007" || strings.Contains(strings.ToLower(apiErr.message), "too frequently")
}

func parseLegacyProtocol(script string) (legacyProtocol, error) {
	value := func(name string) string {
		for _, pattern := range []string{
			`["']` + regexp.QuoteMeta(name) + `["']\s*[:,]\s*["']([^"'\\\r\n]+)["']`,
			`["']?` + regexp.QuoteMeta(name) + `["']?\s*:\s*["']([^"'\\\r\n]+)["']`,
		} {
			match := regexp.MustCompile(pattern).FindStringSubmatch(script)
			if len(match) == 2 {
				return match[1]
			}
		}
		return ""
	}
	protocol := legacyProtocol{InterfaceKey: value("interfaceKey"), ParamKey: value("parameterKey"), ParamIV: value("parameterIv")}
	if !validLegacyProtocol(protocol) {
		return legacyProtocol{}, errors.New("黄果官网协议已变化，无法识别当前接口参数")
	}
	return protocol, nil
}

func (d *Downloader) invalidateLegacyToken(access legacyAccess) {
	client := d.legacyClient()
	client.mu.Lock()
	defer client.mu.Unlock()
	if access.Anonymous && client.access != nil && client.access.Token == access.Token {
		client.state.Token = ""
		client.access = nil
		client.err = nil
	}
}

func (access legacyAccess) userAgent() string {
	ua := xUserAgent
	if access.DeviceID != "" {
		ua = strings.Replace(ua, "DevID=00000000000000000000000000000", "DevID="+access.DeviceID, 1)
	}
	if sid := randomHex(16); sid != "" {
		ua = strings.Replace(ua, "SID=00000000000000000000000000000000", "SID="+sid, 1)
	}
	return ua
}
