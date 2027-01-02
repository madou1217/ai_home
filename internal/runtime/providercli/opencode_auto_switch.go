package providercli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/accountcredentials"
	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/application/providerlaunch"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/adapters/accountauth/opencodeoauth"
	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/adapters/opencode/authdb"
	runtimeegress "github.com/madou1217/ai_home/internal/runtime/egress"
	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
)

// OpenCode native OAuth in-session auto-switch transparent loopback proxy.
//
// OpenCode's opencode provider honours provider.opencode.options.baseURL (v1)
// and providers.opencode.settings.baseURL (v2) via OPENCODE_CONFIG_CONTENT /
// OPENCODE_CLI_CONFIG_CONTENT. We inject a per-pane loopback baseURL without
// touching shared opencode.db active flags, rewrite only inference auth headers
// to the selected account's OAuth token, and replay 401/403/429/5xx or transport
// failures on another healthy OpenCode account. The CLI process, TUI, draft and
// conversation session never restart.

func opencodeAutoSwitchProvider(id string) bool {
	return strings.EqualFold(strings.TrimSpace(id), "opencode")
}

const (
	openCodeUpstreamRoot       = "https://opencode.ai"
	openCodeChatPathMaxAttempt = 12
	openCodeMaxCooldownWait    = 30 * time.Second
	openCodeMaxCooldownWaits   = 2
)

type openCodeAccount struct {
	ref         accountcore.AccountRef
	displayID   string
	upstreamID  string // metadata.accountID
	orgID       string // metadata.orgID -> x-opencode-org-id
	token       string
	expiresAtMS int64
	weight      float64
	lastUsed    int64
}

type openCodeTokenFields struct {
	Access    string
	Refresh   string
	Expires   int64
	AccountID string
	OrgID     string
}

func parseOpenCodeTokenFields(credential accountapp.Credential) (openCodeTokenFields, bool) {
	native, ok := credential.(*accountcore.NativeCredential)
	if !ok || native == nil {
		return openCodeTokenFields{}, false
	}
	return parseOpenCodeTokenPayload(native.Payload())
}

func parseOpenCodeTokenPayload(payload []byte) (openCodeTokenFields, bool) {
	if len(payload) == 0 {
		return openCodeTokenFields{}, false
	}
	var envelope map[string]json.RawMessage
	if json.Unmarshal(payload, &envelope) != nil {
		return openCodeTokenFields{}, false
	}
	innerRaw := payload
	if raw, ok := envelope["native_auth_json"]; ok && len(raw) > 0 {
		var asString string
		if json.Unmarshal(raw, &asString) == nil && strings.TrimSpace(asString) != "" {
			innerRaw = []byte(asString)
		} else {
			innerRaw = raw
		}
	}
	var doc struct {
		Auth map[string]json.RawMessage `json:"auth"`
	}
	if json.Unmarshal(innerRaw, &doc) == nil && doc.Auth != nil {
		if oc, ok := doc.Auth["opencode"]; ok {
			innerRaw = oc
		}
	}
	var rec struct {
		Type     string `json:"type"`
		Access   string `json:"access"`
		Refresh  string `json:"refresh"`
		Expires  int64  `json:"expires"`
		Metadata struct {
			AccountID string `json:"accountID"`
			OrgID     string `json:"orgID"`
		} `json:"metadata"`
	}
	if json.Unmarshal(innerRaw, &rec) != nil {
		return openCodeTokenFields{}, false
	}
	return openCodeTokenFields{
		Access:    strings.TrimSpace(rec.Access),
		Refresh:   strings.TrimSpace(rec.Refresh),
		Expires:   rec.Expires,
		AccountID: strings.TrimSpace(rec.Metadata.AccountID),
		OrgID:     strings.TrimSpace(rec.Metadata.OrgID),
	}, strings.TrimSpace(rec.Access) != "" || strings.TrimSpace(rec.Refresh) != ""
}

type opencodeAutoSwitchProxy struct {
	store        AutoSwitchStore
	credentials  CredentialRefresher
	aiHomeDir    string
	hostHomeDir  string
	initial      openCodeAccount
	current      openCodeAccount
	upstreamHost *url.URL
	client       *http.Client
	refreshHTTP  *http.Client
	oauth        *opencodeoauth.Provider

	egressMu         sync.Mutex
	egressClients    map[string]*http.Client
	egressTransports []*http.Transport
	notice           io.Writer
	logPath          string
	logMu            sync.Mutex
	now              func() time.Time

	mu              sync.RWMutex
	lastUsed        map[string]int64
	inMemory        map[string]autoSwitchCooldown
	invalidAccounts map[string]autoSwitchInvalidAccount
	blockedModels   map[string]runtimecore.FailureKind

	manualCore manualControlCore

	switchMu       sync.Mutex
	onSwitch       func(sessionevents.AccountSwitch)
	switchSequence uint64
}

func newOpenCodeAutoSwitch(
	ctx context.Context,
	runner *Runner,
	spec providerlaunch.LaunchSpec,
) (*opencodeAutoSwitchProxy, error) {
	if runner == nil || runner.autoSwitchStore == nil || strings.TrimSpace(runner.aiHomeDir) == "" {
		return nil, nil
	}
	if spec.Runtime().Kind() != providerlaunch.RuntimeKindDirectProcess ||
		spec.Projection().Mode() != providerlaunch.ProjectionModeConfigDir ||
		!strings.EqualFold(strings.TrimSpace(spec.Credential().Kind()), "oauth") {
		return nil, nil
	}
	if !readAutoSwitchUsageConfig(ctx, runner.aiHomeDir).Enabled {
		return nil, nil
	}
	upstreamHost, _ := url.Parse(openCodeUpstreamRoot)
	oauthProvider, err := opencodeoauth.New(runner.httpClient, time.Now)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	initial := openCodeAccount{ref: spec.AccountRef(), displayID: spec.CLIAccountID().String(), lastUsed: now.UnixMilli()}
	if f, ok := parseOpenCodeTokenFields(spec.RevealCredential()); ok {
		initial.upstreamID = f.AccountID
		initial.orgID = f.OrgID
	}
	return &opencodeAutoSwitchProxy{
		store:           runner.autoSwitchStore,
		credentials:     runner.credentials,
		aiHomeDir:       runner.aiHomeDir,
		hostHomeDir:     runner.hostHomeDir,
		initial:         initial,
		current:         initial,
		upstreamHost:    upstreamHost,
		client:          runner.httpClient,
		refreshHTTP:     runner.httpClient,
		oauth:           oauthProvider,
		notice:          autoSwitchNoticeWriter(runner.stderr),
		logPath:         autoSwitchLogPathFor(runner.aiHomeDir, "opencode-auto-switch.log"),
		now:             time.Now,
		lastUsed:        map[string]int64{initial.ref.String(): now.UnixMilli()},
		inMemory:        make(map[string]autoSwitchCooldown),
		egressClients:   make(map[string]*http.Client),
		invalidAccounts: make(map[string]autoSwitchInvalidAccount),
		blockedModels:   make(map[string]runtimecore.FailureKind),
	}, nil
}

// --- nativeAutoSwitchProxy implementation ---

func (proxy *opencodeAutoSwitchProxy) envVarName() string { return "OPENCODE_BASE_URL" }

func (proxy *opencodeAutoSwitchProxy) close() {
	if proxy == nil {
		return
	}
	proxy.egressMu.Lock()
	transports := proxy.egressTransports
	proxy.egressTransports = nil
	proxy.egressClients = make(map[string]*http.Client)
	proxy.egressMu.Unlock()
	for _, tr := range transports {
		tr.CloseIdleConnections()
	}
}

func (proxy *opencodeAutoSwitchProxy) startSwitchEvents(ctx context.Context, environment []string) func() {
	emit, stop := startAutoSwitchEventsWorker(ctx, proxy.aiHomeDir, "opencode", environment, proxy.appendLogLine)
	proxy.onSwitch = emit
	return stop
}

// withProxyEnvironment implements autoSwitchEnvCustomizer: merges baseURL into
// OPENCODE_CONFIG_CONTENT and OPENCODE_CLI_CONFIG_CONTENT JSON objects so the
// per-pane proxy intercepts all three OpenCode protocol families without
// disturbing existing tabs/model config keys, and unsets legacy OPENCODE_BASE_URL.
func (proxy *opencodeAutoSwitchProxy) withProxyEnvironment(
	environment []string,
	proxyURL string,
) ([]string, map[string]string, []string) {
	configRaw, _ := environmentValue(environment, "OPENCODE_CONFIG_CONTENT")
	cliRaw, _ := environmentValue(environment, "OPENCODE_CLI_CONFIG_CONTENT")
	doc := map[string]any{}
	mergeInto := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		var m map[string]any
		if json.Unmarshal([]byte(raw), &m) == nil && m != nil {
			for k, v := range m {
				doc[k] = v
			}
		}
	}
	mergeInto(configRaw)
	mergeInto(cliRaw)

	ensureMap := func(parent map[string]any, key string) map[string]any {
		child, _ := parent[key].(map[string]any)
		if child == nil {
			child = map[string]any{}
			parent[key] = child
		}
		return child
	}
	provV1 := ensureMap(ensureMap(ensureMap(doc, "provider"), "opencode"), "options")
	provV1["baseURL"] = proxyURL
	provV2 := ensureMap(ensureMap(ensureMap(doc, "providers"), "opencode"), "settings")
	provV2["baseURL"] = proxyURL

	encoded, _ := json.Marshal(doc)
	extra := map[string]string{
		"OPENCODE_CONFIG_CONTENT":     string(encoded),
		"OPENCODE_CLI_CONFIG_CONTENT": string(encoded),
	}
	return environment, extra, []string{"OPENCODE_BASE_URL"}
}

// --- HTTP serving & upstream routing ---

func openCodeIsInferencePath(p string) bool {
	if strings.HasPrefix(p, "/inference/") {
		return true
	}
	trimmedBeta := strings.TrimPrefix(p, "/v1beta")
	trimmedV1 := strings.TrimPrefix(p, "/v1")
	switch {
	case trimmedV1 == "/responses" || strings.HasPrefix(trimmedV1, "/responses/"):
		return true
	case strings.HasPrefix(trimmedV1, "/chat/completions"):
		return true
	case trimmedV1 == "/messages" || strings.HasPrefix(trimmedV1, "/messages/"):
		return true
	case strings.HasPrefix(trimmedBeta, "/interactions") || strings.Contains(p, ":streamGenerateContent") || strings.Contains(p, ":generateContent"):
		return true
	default:
		return false
	}
}

// mapOpenCodeUpstreamPath maps a loopback request path to the exact upstream
// path on https://opencode.ai. Upstream bases already end in /v1 or /v1beta, so
// OpenCode's baseURL override appends /chat/completions, /responses, /messages
// or /interactions directly.
func mapOpenCodeUpstreamPath(path string) string {
	p := strings.TrimSpace(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	if strings.HasPrefix(p, "/inference/") {
		return p
	}
	if strings.HasPrefix(p, "/v1/") {
		p = strings.TrimPrefix(p, "/v1")
	}
	if p == "/messages" || strings.HasPrefix(p, "/messages/") {
		return "/inference/anthropic/v1" + p
	}
	if strings.HasPrefix(p, "/interactions") {
		return "/inference/google/v1beta" + p
	}
	if strings.Contains(p, ":streamGenerateContent") || strings.Contains(p, ":generateContent") {
		if strings.HasPrefix(path, "/v1beta") {
			return "/inference/google" + strings.TrimPrefix(path, "/v1beta")
		}
		return "/inference/google/v1beta" + p
	}
	return "/inference/openai/v1" + p
}

func (proxy *opencodeAutoSwitchProxy) upstreamInferenceURL(path, rawQuery string) (*url.URL, error) {
	t := *proxy.upstreamHost
	t.Path = mapOpenCodeUpstreamPath(path)
	t.RawQuery = rawQuery
	return &t, nil
}

func (proxy *opencodeAutoSwitchProxy) upstreamPassthroughURL(path, rawQuery string) (*url.URL, error) {
	t := *proxy.upstreamHost
	t.Path = path
	t.RawQuery = rawQuery
	return &t, nil
}

// newOpenCodeUpstreamRequest builds a request for the exact target URL without
// re-appending the original request path (newForwardRequest joins target.Path
// with incoming.URL.Path, which would double the path segment here).
func newOpenCodeUpstreamRequest(
	ctx context.Context,
	method string,
	target *url.URL,
	header http.Header,
	body []byte,
) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, target.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	copyHeaders(req.Header, header)
	removeHopByHopHeaders(req.Header)
	req.Host = target.Host
	return req, nil
}

func (proxy *opencodeAutoSwitchProxy) ServeHTTP(writer http.ResponseWriter, incoming *http.Request) {
	if proxy == nil || incoming == nil {
		http.Error(writer, "invalid proxy request", http.StatusBadRequest)
		return
	}
	body, err := readReplayableBody(incoming)
	if err != nil {
		writeProxyError(writer, http.StatusRequestEntityTooLarge, "request body is too large")
		return
	}
	if !openCodeIsInferencePath(incoming.URL.Path) {
		target, err := proxy.upstreamPassthroughURL(incoming.URL.Path, incoming.URL.RawQuery)
		if err != nil {
			writeProxyError(writer, http.StatusBadGateway, "upstream request failed")
			return
		}
		req, reqErr := newOpenCodeUpstreamRequest(incoming.Context(), incoming.Method, target, incoming.Header, body)
		if reqErr != nil {
			writeProxyError(writer, http.StatusBadGateway, "upstream request failed")
			return
		}
		client := proxy.client
		if cur := proxy.currentAccount(); cur.ref != "" {
			if c, cErr := proxy.clientForAccount(incoming.Context(), cur.ref); cErr == nil && c != nil {
				client = c
			}
		}
		resp, doErr := client.Do(req)
		if doErr != nil {
			writeProxyError(writer, http.StatusBadGateway, "upstream request failed")
			return
		}
		writeForwardResponse(writer, resp)
		return
	}
	proxy.serveInference(incoming, body, writer)
}

// clientForAccount returns an HTTP client bound to the account's configured
// egress proxy (lane/pool/url), so free-tier quota and region eligibility are
// evaluated on that account's own exit IP rather than the host's direct IP.
func (proxy *opencodeAutoSwitchProxy) clientForAccount(ctx context.Context, accountRef accountcore.AccountRef) (*http.Client, error) {
	egress, err := runtimeegress.ResolveAccountLaunchEgress(ctx, proxy.aiHomeDir, "opencode", accountRef.String())
	if err != nil {
		return nil, err
	}
	if !egress.Bound {
		return proxy.client, nil
	}
	var (
		cacheKey string
		proxyFn  func(*http.Request) (*url.URL, error)
	)
	if egress.Mode == "direct" || egress.Mode == "tun" {
		cacheKey = "direct"
		proxyFn = nil
	} else {
		rawProxy := strings.TrimSpace(egress.ProxyURL)
		if rawProxy == "" {
			return nil, errors.New("账号出口缺少代理地址")
		}
		parsed, parseErr := url.Parse(rawProxy)
		if parseErr != nil || parsed.Scheme == "" || parsed.Host == "" {
			return nil, errors.New("账号出口代理地址无效")
		}
		if strings.EqualFold(parsed.Scheme, "socks5h") {
			cp := *parsed
			cp.Scheme = "socks5"
			parsed = &cp
		}
		cacheKey = parsed.String()
		proxyFn = http.ProxyURL(parsed)
	}
	proxy.egressMu.Lock()
	defer proxy.egressMu.Unlock()
	if client, found := proxy.egressClients[cacheKey]; found {
		return client, nil
	}
	// No global http.Client.Timeout so streaming SSE responses are never cut off mid-turn.
	transport := &http.Transport{
		Proxy:                 proxyFn,
		DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	client := &http.Client{Transport: transport}
	proxy.egressClients[cacheKey] = client
	proxy.egressTransports = append(proxy.egressTransports, transport)
	return client, nil
}

func (proxy *opencodeAutoSwitchProxy) serveInference(incoming *http.Request, body []byte, writer http.ResponseWriter) {
	ctx := incoming.Context()
	model := codebuddyRequestModel(body)
	tried := make(map[accountcore.AccountRef]bool)
	retriedRefresh := make(map[accountcore.AccountRef]bool)
	waits := 0
	var lastResponse *http.Response
	var lastBody []byte

	for attempt := 0; attempt < openCodeChatPathMaxAttempt; attempt++ {
		if ctx.Err() != nil {
			return
		}
		account, selectedStatus := proxy.prepareAttemptAccount(ctx, model, tried)
		if ctx.Err() != nil {
			return
		}
		if selectedStatus != 0 {
			writeProxyError(writer, selectedStatus, "no healthy OpenCode accounts available")
			return
		}
		fresh, freshErr := proxy.ensureFreshToken(ctx, account, false)
		if freshErr != nil {
			tried[account.ref] = true
			if errors.Is(freshErr, accountcredentials.ErrReauthenticationRequired) || errors.Is(freshErr, accountcredentials.ErrCredentialNotRefreshable) {
				proxy.recordInvalidAccount(account, runtimecore.FailureReauthenticationRequired, proxy.now())
				if proxy.trySwitch(ctx, account, model, "凭据失效自动换号", tried) {
					continue
				}
				writeProxyError(writer, http.StatusUnauthorized, "OpenCode account reauthentication required")
				return
			}
			proxy.recordCooldown(account, model, runtimecore.FailureUpstreamUnavailable, proxy.now().Add(runtimecore.GuessedCooldown))
			if proxy.trySwitch(ctx, account, model, "凭据刷新失败自动换号", tried) {
				continue
			}
			writeProxyError(writer, http.StatusBadGateway, "OpenCode credential refresh failed")
			return
		}
		account = fresh

		resp, err := proxy.forwardWithAccount(ctx, incoming, body, account)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			proxy.logf("OpenCode 自动换号代理转发失败（%s #%s）: %v", account.ref.String(), account.displayID, err)
			tried[account.ref] = true
			proxy.recordCooldown(account, model, runtimecore.FailureUpstreamUnavailable, proxy.now().Add(15*time.Second))
			if proxy.trySwitch(ctx, account, model, "请求异常自动换号", tried) {
				continue
			}
			writeProxyError(writer, http.StatusBadGateway, "OpenCode upstream request failed")
			return
		}

		if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
			proxy.recordSuccess(account, model)
			writeForwardResponse(writer, resp)
			return
		}

		limitedBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		observedAt := proxy.now()
		class := classifyOpenCodeFailure(resp.StatusCode, limitedBody)

		if class == openCodeFailClient {
			// Non-account client errors (400 etc.) go back to CLI untouched.
			writeAutoSwitchBufferedResponse(writer, resp, limitedBody)
			return
		}
		tried[account.ref] = true

		if class == openCodeFailAuth {
			// Only 401 triggers a single forced token refresh; 403 permission
			// rejections switch without burning an OAuth refresh token.
			if resp.StatusCode == http.StatusUnauthorized && !retriedRefresh[account.ref] {
				retriedRefresh[account.ref] = true
				if refreshed, refErr := proxy.ensureFreshToken(ctx, account, true); refErr == nil {
					resp2, err2 := proxy.forwardWithAccount(ctx, incoming, body, refreshed)
					if err2 == nil {
						if resp2.StatusCode >= 200 && resp2.StatusCode < 300 {
							proxy.recordSuccess(refreshed, model)
							writeForwardResponse(writer, resp2)
							return
						}
						b2, _ := io.ReadAll(io.LimitReader(resp2.Body, 1<<20))
						_ = resp2.Body.Close()
						resp, limitedBody = resp2, b2
						class = classifyOpenCodeFailure(resp.StatusCode, limitedBody)
					}
				}
			}
			if class == openCodeFailClient {
				writeAutoSwitchBufferedResponse(writer, resp, limitedBody)
				return
			}
			if class == openCodeFailAuth {
				if resp.StatusCode == http.StatusUnauthorized {
					proxy.recordInvalidAccount(account, runtimecore.FailureReauthenticationRequired, observedAt)
				} else {
					proxy.recordCooldown(account, model, runtimecore.FailureRateLimited, observedAt.Add(10*time.Minute))
				}
				proxy.logf("OpenCode 账号认证被拒（HTTP %d），尝试自动换号：当前 #%s（模型 %s）", resp.StatusCode, account.displayID, model)
				if proxy.switchToOtherAvailable(ctx, account, model, tried, resp.StatusCode) {
					continue
				}
			}
			writeAutoSwitchBufferedResponse(writer, resp, limitedBody)
			return
		}

		switch class {
		case openCodeFailRegion:
			// RegionError is egress-country-specific, not an auth failure. Cool
			// down only this model on this account and try another account's
			// egress region without marking the account as needing re-login.
			proxy.recordCooldown(account, model, runtimecore.FailureRateLimited, observedAt.Add(30*time.Minute))
			proxy.logf("OpenCode 模型区域受限（RegionError），切换其它出口账号：当前 #%s（模型 %s）", account.displayID, model)
			if proxy.switchToOtherAvailable(ctx, account, model, tried, resp.StatusCode) {
				continue
			}
			writeAutoSwitchBufferedResponse(writer, resp, limitedBody)
			return
		case openCodeFailBalance:
			// Empty paid balance is account-wide (402), not auth failure.
			proxy.recordCooldown(account, "", runtimecore.FailureRateLimited, observedAt.Add(30*time.Minute))
			proxy.logf("OpenCode 账号余额不足（HTTP 402），切换其它账号：当前 #%s（模型 %s）", account.displayID, model)
			if proxy.switchToOtherAvailable(ctx, account, model, tried, resp.StatusCode) {
				continue
			}
			writeAutoSwitchBufferedResponse(writer, resp, limitedBody)
			return
		case openCodeFailRate:
			until := openCodeCooldownUntil(resp, limitedBody, observedAt)
			proxy.recordCooldown(account, model, runtimecore.FailureRateLimited, until)
			proxy.logf("OpenCode 账号触发限流/免费额度上限（HTTP 429），尝试自动换号：当前 #%s（模型 %s）", account.displayID, model)
		default:
			until := observedAt.Add(15 * time.Second)
			proxy.recordCooldown(account, model, runtimecore.FailureUpstreamUnavailable, until)
			proxy.logf("OpenCode 上游服务异常（HTTP %d），尝试自动换号：当前 #%s（模型 %s）", resp.StatusCode, account.displayID, model)
		}

		lastResponse, lastBody = resp, limitedBody
		if proxy.switchToOtherAvailable(ctx, account, model, tried, resp.StatusCode) {
			continue
		}
		next, earliest := proxy.nextCandidate(ctx, account.ref, model, tried)
		if next.ref != "" && next.ref != account.ref {
			continue
		}
		if !earliest.IsZero() && earliest.Sub(proxy.now()) <= openCodeMaxCooldownWait && waits < openCodeMaxCooldownWaits {
			waits++
			proxy.logf("OpenCode 账号均在短暂冷却中，等待至 %s 后重试", earliest.Local().Format("15:04:05"))
			if wErr := proxy.waitUntil(ctx, earliest); wErr != nil {
				if errors.Is(wErr, errAutoSwitchManualWake) {
					continue
				}
				return
			}
			continue
		}
		// Return upstream error to CLI so it never hangs silently with 0 tokens.
		proxy.writeBufferedWithClose(writer, orStatusResponse(lastResponse, http.StatusTooManyRequests), lastBody)
		return
	}
	writeAutoSwitchBufferedResponse(writer, orStatusResponse(lastResponse, http.StatusTooManyRequests), lastBody)
}

type openCodeFailureClass string

const (
	openCodeFailAuth    openCodeFailureClass = "auth"
	openCodeFailRegion  openCodeFailureClass = "region"
	openCodeFailBalance openCodeFailureClass = "balance"
	openCodeFailRate    openCodeFailureClass = "rate"
	openCodeFailServer  openCodeFailureClass = "server"
	openCodeFailClient  openCodeFailureClass = "client"
)

func classifyOpenCodeFailure(status int, body []byte) openCodeFailureClass {
	if status == http.StatusTooManyRequests {
		return openCodeFailRate
	}
	if status == http.StatusPaymentRequired {
		return openCodeFailBalance
	}
	lower := strings.ToLower(string(body))
	if strings.Contains(lower, "\"freeusagelimiterror\"") || strings.Contains(lower, "free usage limit reached") {
		return openCodeFailRate
	}
	if strings.Contains(lower, "regionerror") || strings.Contains(lower, "not available in your country") {
		return openCodeFailRegion
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return openCodeFailAuth
	}
	switch status {
	case 408, 500, 502, 503, 504:
		return openCodeFailServer
	}
	return openCodeFailClient
}

func orStatusResponse(r *http.Response, fallback int) *http.Response {
	if r != nil {
		return r
	}
	return &http.Response{StatusCode: fallback, Header: http.Header{"Content-Type": []string{"application/json"}}}
}

func (proxy *opencodeAutoSwitchProxy) writeBufferedWithClose(writer http.ResponseWriter, resp *http.Response, body []byte) {
	if resp.Body != nil {
		_ = resp.Body.Close()
	}
	writeAutoSwitchBufferedResponse(writer, resp, body)
}

func openCodeCooldownUntil(resp *http.Response, body []byte, now time.Time) time.Time {
	if raw := strings.TrimSpace(resp.Header.Get("Retry-After")); raw != "" {
		if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
			return now.Add(time.Duration(secs) * time.Second)
		}
		if when, err := http.ParseTime(raw); err == nil && when.After(now) {
			return when
		}
	}
	var payload map[string]any
	if json.Unmarshal(body, &payload) == nil {
		for _, key := range []string{"retry_after_ms", "retryAfterMs", "reset_at_ms", "resetAtMs"} {
			if v, ok := payload[key].(float64); ok && v > 0 {
				if v > 1e12 {
					return time.UnixMilli(int64(v))
				}
				return now.Add(time.Duration(v) * time.Millisecond)
			}
		}
		for _, key := range []string{"retry_after", "retryAfter", "reset_in"} {
			if v, ok := payload[key].(float64); ok && v > 0 {
				return now.Add(time.Duration(v) * time.Second)
			}
		}
	}
	if strings.Contains(strings.ToLower(string(body)), "freeusagelimiterror") || strings.Contains(strings.ToLower(string(body)), "free usage limit reached") {
		return now.Add(2 * time.Minute)
	}
	return now.Add(runtimecore.GuessedCooldown)
}

func (proxy *opencodeAutoSwitchProxy) forwardWithAccount(
	ctx context.Context,
	incoming *http.Request,
	body []byte,
	account openCodeAccount,
) (*http.Response, error) {
	target, err := proxy.upstreamInferenceURL(incoming.URL.Path, incoming.URL.RawQuery)
	if err != nil {
		return nil, err
	}
	client, clientErr := proxy.clientForAccount(ctx, account.ref)
	if clientErr != nil {
		return nil, fmt.Errorf("OpenCode 账号出口不可用: %w", clientErr)
	}
	if client == nil {
		client = proxy.client
	}
	return trackUpstreamRequest(&proxy.manualCore.inflight, ctx, account.ref.String(), func(c context.Context) (*http.Response, error) {
		req, reqErr := newOpenCodeUpstreamRequest(c, incoming.Method, target, incoming.Header, body)
		if reqErr != nil {
			return nil, reqErr
		}
		req.Header.Del("Accept-Encoding")
		// Replace every auth header family OpenCode may use so token always
		// matches org id. Never leave another account's credentials behind.
		req.Header.Del("Authorization")
		req.Header.Del("x-api-key")
		req.Header.Del("x-goog-api-key")
		req.Header.Set("Authorization", "Bearer "+account.token)
		if incoming.Header.Get("x-goog-api-key") != "" || strings.HasPrefix(incoming.URL.Path, "/interactions") {
			req.Header.Set("x-goog-api-key", account.token)
		}
		if incoming.Header.Get("x-api-key") != "" {
			req.Header.Set("x-api-key", account.token)
		}
		if strings.TrimSpace(account.orgID) != "" {
			req.Header.Set("x-opencode-org-id", strings.TrimSpace(account.orgID))
		} else {
			req.Header.Del("x-opencode-org-id")
		}
		return client.Do(req)
	})
}

// --- credential freshness & same-account persistence ---

func (proxy *opencodeAutoSwitchProxy) openCodeDataDir() string {
	return filepath.Join(proxy.hostHomeDir, ".local", "share", "opencode")
}

func (proxy *opencodeAutoSwitchProxy) ensureFreshToken(ctx context.Context, account openCodeAccount, forceRefresh bool) (openCodeAccount, error) {
	now := proxy.now()
	if !forceRefresh && account.upstreamID != "" {
		if token, expires, ok := authdb.FreshestAccessForAccount(ctx, proxy.openCodeDataDir(), account.upstreamID); ok &&
			(expires <= 0 || expires > now.Add(60*time.Second).UnixMilli()) {
			account.token = token
			account.expiresAtMS = expires
			return account, nil
		}
	}
	binding, err := proxy.store.GetCredentialBinding(ctx, account.ref)
	if err != nil || !binding.IsValid() {
		return account, accountcredentials.ErrCredentialNotRefreshable
	}
	if !forceRefresh {
		if f, ok := parseOpenCodeTokenFields(binding.Credential()); ok &&
			(f.Expires <= 0 || f.Expires > now.Add(60*time.Second).UnixMilli()) {
			if f.AccountID != "" {
				account.upstreamID = f.AccountID
			}
			if f.OrgID != "" {
				account.orgID = f.OrgID
			}
			account.token = f.Access
			account.expiresAtMS = f.Expires
			return account, nil
		}
	}

	var refreshed accountapp.CredentialBinding
	if proxy.credentials != nil {
		refreshed, err = proxy.credentials.ForceRefreshCredentialBinding(ctx, account.ref)
	} else {
		err = errors.New("no refresher configured")
	}
	if err != nil || !refreshed.IsValid() {
		// Fallback to opencodeoauth refresh + version-checked ledger write + DB sync.
		oauthProv := proxy.oauth
		if oauthProv == nil {
			oauthProv, err = opencodeoauth.New(proxy.refreshHTTP, proxy.now)
			if err != nil {
				return account, err
			}
		}
		newCred, refErr := oauthProv.Refresh(ctx, binding.Credential())
		if refErr != nil {
			return account, refErr
		}
		if versionStore, ok := proxy.store.(accountapp.CredentialVersionStore); ok {
			if snap, snapErr := versionStore.GetCredentialSnapshot(ctx, account.ref); snapErr == nil {
				repl, rErr := accountapp.NewCredentialReplacement(snap, newCred, proxy.now().UTC().Add(10*time.Millisecond))
				if rErr == nil {
					_ = versionStore.ReplaceCredential(ctx, repl)
				}
			}
		}
		f, ok := parseOpenCodeTokenFields(newCred)
		if !ok || strings.TrimSpace(f.Access) == "" {
			return account, accountcredentials.ErrRefreshUnavailable
		}
		if f.AccountID != "" {
			account.upstreamID = f.AccountID
		}
		if f.OrgID != "" {
			account.orgID = f.OrgID
		}
		account.token = f.Access
		account.expiresAtMS = f.Expires
		_ = authdb.SyncRefreshedOAuth(ctx, proxy.openCodeDataDir(), account.upstreamID, f.Access, f.Refresh, f.Expires)
		return account, nil
	}
	f, ok := parseOpenCodeTokenFields(refreshed.Credential())
	if !ok || strings.TrimSpace(f.Access) == "" {
		return account, accountcredentials.ErrRefreshUnavailable
	}
	if f.AccountID != "" {
		account.upstreamID = f.AccountID
	}
	if f.OrgID != "" {
		account.orgID = f.OrgID
	}
	account.token = f.Access
	account.expiresAtMS = f.Expires
	_ = authdb.SyncRefreshedOAuth(ctx, proxy.openCodeDataDir(), account.upstreamID, f.Access, f.Refresh, f.Expires)
	return account, nil
}

// --- candidate evaluation & switching ---

func (proxy *opencodeAutoSwitchProxy) currentAccount() openCodeAccount {
	proxy.mu.RLock()
	defer proxy.mu.RUnlock()
	return proxy.current
}

func (proxy *opencodeAutoSwitchProxy) prepareAttemptAccount(
	ctx context.Context,
	model string,
	tried map[accountcore.AccountRef]bool,
) (openCodeAccount, int) {
	now := proxy.now()
	account := proxy.currentAccount()
	if account.ref == "" {
		return account, 0
	}
	if proxy.manualCore.hasBypass(account.ref.String(), now) {
		return account, 0
	}
	if !proxy.accountUnavailable(ctx, account.ref, model, now) && !tried[account.ref] {
		return account, 0
	}
	next, earliest := proxy.nextCandidate(ctx, account.ref, model, tried)
	if next.ref != "" && next.ref != account.ref {
		proxy.logf("OpenCode 当前账号不可用，自动换号：#%s → #%s（模型 %s）", account.displayID, next.displayID, autoSwitchModelLabel(model))
		return next, 0
	}
	if !earliest.IsZero() && earliest.Sub(now) <= openCodeMaxCooldownWait {
		if wErr := proxy.waitUntil(ctx, earliest); wErr == nil || errors.Is(wErr, errAutoSwitchManualWake) {
			cur := proxy.currentAccount()
			if cur.ref != "" && (!proxy.accountUnavailable(ctx, cur.ref, model, proxy.now()) || proxy.manualCore.hasBypass(cur.ref.String(), proxy.now())) {
				return cur, 0
			}
			return proxy.nextAfterWake(ctx, model, tried), 0
		}
	}
	return openCodeAccount{}, http.StatusServiceUnavailable
}

func (proxy *opencodeAutoSwitchProxy) nextAfterWake(ctx context.Context, model string, tried map[accountcore.AccountRef]bool) openCodeAccount {
	now := proxy.now()
	cur := proxy.currentAccount()
	if cur.ref != "" && !proxy.accountUnavailable(ctx, cur.ref, model, now) && !tried[cur.ref] {
		return cur
	}
	next, _ := proxy.nextCandidate(ctx, cur.ref, model, tried)
	return next
}

func (proxy *opencodeAutoSwitchProxy) accountUnavailable(
	ctx context.Context,
	ref accountcore.AccountRef,
	model string,
	now time.Time,
) bool {
	proxy.mu.RLock()
	_, invalid := proxy.invalidAccounts[ref.String()]
	inMem := proxy.inMemory[autoSwitchCooldownKey(ref, model)]
	inMemAll := proxy.inMemory[autoSwitchCooldownKey(ref, "")]
	_, modelBlocked := proxy.blockedModels[autoSwitchCooldownKey(ref, model)]
	proxy.mu.RUnlock()
	if invalid || modelBlocked {
		return true
	}
	if inMem.until.After(now) || inMemAll.until.After(now) {
		return true
	}
	if proxy.store != nil {
		if blocks, err := proxy.store.ListAccountBlocks(ctx); err == nil {
			for _, b := range blocks {
				if b.AccountRef() == ref && b.Until().After(now) {
					return true
				}
			}
		}
	}
	return false
}

func (proxy *opencodeAutoSwitchProxy) nextCandidate(
	ctx context.Context,
	failedRef accountcore.AccountRef,
	model string,
	tried map[accountcore.AccountRef]bool,
) (openCodeAccount, time.Time) {
	proxy.switchMu.Lock()
	defer proxy.switchMu.Unlock()
	now := proxy.now()
	excluded := make(map[string]bool)
	if failedRef != "" {
		excluded[failedRef.String()] = true
	}
	for r, v := range tried {
		if v {
			excluded[r.String()] = true
		}
	}
	if cur := proxy.currentAccount(); cur.ref != "" && !excluded[cur.ref.String()] &&
		!proxy.accountUnavailable(ctx, cur.ref, model, now) {
		return cur, time.Time{}
	}
	usable, earliest, err := proxy.loadCandidates(ctx, model, now, excluded)
	if err != nil || len(usable) == 0 {
		return openCodeAccount{}, earliest
	}
	proxy.mu.Lock()
	previous := proxy.current
	proxy.current = usable[0]
	if proxy.lastUsed == nil {
		proxy.lastUsed = make(map[string]int64)
	}
	proxy.lastUsed[proxy.current.ref.String()] = now.UnixMilli()
	proxy.mu.Unlock()
	proxy.manualCore.clearBypass()
	proxy.announceAccountSwitch(previous, proxy.current, model)
	return proxy.current, time.Time{}
}

func (proxy *opencodeAutoSwitchProxy) loadCandidates(
	ctx context.Context,
	model string,
	now time.Time,
	excluded map[string]bool,
) ([]openCodeAccount, time.Time, error) {
	facts, err := listEnabledOpenCodeAccounts(ctx, proxy.aiHomeDir)
	if err != nil {
		return nil, time.Time{}, err
	}
	usable := make([]openCodeAccount, 0, len(facts))
	var earliest time.Time
	for _, item := range facts {
		ref := accountcore.AccountRef(item.ref)
		if excluded[ref.String()] {
			continue
		}
		if proxy.accountUnavailable(ctx, ref, model, now) {
			proxy.mu.RLock()
			cd := proxy.inMemory[autoSwitchCooldownKey(ref, model)].until
			proxy.mu.RUnlock()
			if cd.After(now) && (earliest.IsZero() || cd.Before(earliest)) {
				earliest = cd
			}
			continue
		}
		binding, bErr := proxy.store.GetCredentialBinding(ctx, ref)
		if bErr != nil || !binding.IsValid() {
			continue
		}
		native, isNative := binding.Credential().(*accountcore.NativeCredential)
		if !isNative || native == nil || !strings.EqualFold(strings.TrimSpace(native.AuthKind()), "oauth") {
			continue
		}
		f, ok := parseOpenCodeTokenFields(binding.Credential())
		if !ok {
			continue
		}
		cand := openCodeAccount{
			ref:        ref,
			displayID:  item.cliID,
			upstreamID: f.AccountID,
			orgID:      f.OrgID,
		}
		proxy.mu.RLock()
		cand.lastUsed = proxy.lastUsed[ref.String()]
		proxy.mu.RUnlock()
		usable = append(usable, cand)
	}
	sort.SliceStable(usable, func(i, j int) bool {
		if usable[i].lastUsed != usable[j].lastUsed {
			return usable[i].lastUsed < usable[j].lastUsed
		}
		ai, aErr := strconv.Atoi(usable[i].displayID)
		bi, bErr := strconv.Atoi(usable[j].displayID)
		if aErr == nil && bErr == nil && ai != bi {
			return ai < bi
		}
		return usable[i].ref.String() < usable[j].ref.String()
	})
	return usable, earliest, nil
}

type openCodeBasicAccount struct {
	ref      string
	provider string
	cliID    string
	enabled  bool
	hasCred  bool
	authKind string
}

func openOpenCodeBasicDB(ctx context.Context, aiHomeDir string) (*sql.DB, error) {
	dbPath, err := appstate.DatabasePath(strings.TrimSpace(aiHomeDir))
	if err != nil {
		return nil, err
	}
	return appstate.OpenReadOnly(ctx, dbPath)
}

func listEnabledOpenCodeAccounts(ctx context.Context, aiHomeDir string) ([]openCodeBasicAccount, error) {
	db, err := openOpenCodeBasicDB(ctx, aiHomeDir)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx,
		"SELECT account_ref, provider_id, COALESCE(cli_account_id, 0), enabled FROM accounts WHERE provider_id = 'opencode' AND enabled = 1")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []openCodeBasicAccount
	for rows.Next() {
		var ref, provider string
		var cliRaw, enRaw int64
		if scanErr := rows.Scan(&ref, &provider, &cliRaw, &enRaw); scanErr != nil {
			continue
		}
		cli := ""
		if cliRaw != 0 {
			cli = strconv.FormatInt(cliRaw, 10)
		}
		out = append(out, openCodeBasicAccount{ref: ref, provider: provider, cliID: cli, enabled: enRaw != 0})
	}
	return out, rows.Err()
}

func queryOpenCodeBasicAccount(ctx context.Context, aiHomeDir, accountRef string) (openCodeBasicAccount, error) {
	db, err := openOpenCodeBasicDB(ctx, aiHomeDir)
	if err != nil {
		return openCodeBasicAccount{}, err
	}
	defer db.Close()
	var ref, provider string
	var cliRaw, enRaw int64
	err = db.QueryRowContext(ctx,
		"SELECT a.account_ref, a.provider_id, COALESCE(a.cli_account_id, 0), a.enabled FROM accounts a WHERE a.account_ref = ?",
		accountRef).Scan(&ref, &provider, &cliRaw, &enRaw)
	if err == sql.ErrNoRows {
		return openCodeBasicAccount{}, errors.New("目标 OpenCode 账号不存在")
	}
	if err != nil {
		return openCodeBasicAccount{}, err
	}
	cli := ""
	if cliRaw != 0 {
		cli = strconv.FormatInt(cliRaw, 10)
	}
	item := openCodeBasicAccount{ref: ref, provider: provider, cliID: cli, enabled: enRaw != 0}
	if cErr := db.QueryRowContext(ctx, "SELECT COALESCE(auth_kind, '') FROM account_credentials WHERE account_ref = ?", ref).Scan(&item.authKind); cErr == nil {
		item.hasCred = strings.TrimSpace(item.authKind) != ""
	}
	return item, nil
}

func (proxy *opencodeAutoSwitchProxy) trySwitch(
	ctx context.Context,
	failed openCodeAccount,
	model, reason string,
	tried map[accountcore.AccountRef]bool,
) bool {
	return proxy.switchToOtherAvailable(ctx, failed, model, tried, 0)
}

func (proxy *opencodeAutoSwitchProxy) switchToOtherAvailable(
	ctx context.Context,
	failed openCodeAccount,
	model string,
	tried map[accountcore.AccountRef]bool,
	statusCode int,
) bool {
	next, _ := proxy.nextCandidate(ctx, failed.ref, model, tried)
	if next.ref != "" && next.ref != failed.ref {
		proxy.logf("OpenCode %s：#%s → #%s（模型 %s）", "自动换号", failed.displayID, next.displayID, autoSwitchModelLabel(model))
		return true
	}
	return false
}

func (proxy *opencodeAutoSwitchProxy) recordAccountCooldownFlag(tried map[accountcore.AccountRef]bool, ref accountcore.AccountRef) {
	tried[ref] = true
}

func (proxy *opencodeAutoSwitchProxy) recordCooldown(account openCodeAccount, model string, kind runtimecore.FailureKind, until time.Time) {
	proxy.mu.Lock()
	if proxy.inMemory == nil {
		proxy.inMemory = make(map[string]autoSwitchCooldown)
	}
	proxy.inMemory[autoSwitchCooldownKey(account.ref, model)] = autoSwitchCooldown{until: until, kind: kind}
	proxy.mu.Unlock()
}

func (proxy *opencodeAutoSwitchProxy) recordInvalidAccount(account openCodeAccount, kind runtimecore.FailureKind, now time.Time) {
	proxy.mu.Lock()
	if proxy.invalidAccounts == nil {
		proxy.invalidAccounts = make(map[string]autoSwitchInvalidAccount)
	}
	proxy.invalidAccounts[account.ref.String()] = autoSwitchInvalidAccount{kind: kind, observedAt: now, token: account.token}
	proxy.mu.Unlock()
}

func (proxy *opencodeAutoSwitchProxy) recordSuccess(account openCodeAccount, model string) {
	now := proxy.now()
	proxy.mu.Lock()
	delete(proxy.invalidAccounts, account.ref.String())
	delete(proxy.inMemory, autoSwitchCooldownKey(account.ref, model))
	delete(proxy.inMemory, autoSwitchCooldownKey(account.ref, ""))
	if proxy.lastUsed == nil {
		proxy.lastUsed = make(map[string]int64)
	}
	proxy.lastUsed[account.ref.String()] = now.UnixMilli()
	proxy.mu.Unlock()
}

func (proxy *opencodeAutoSwitchProxy) waitUntil(ctx context.Context, until time.Time) error {
	proxy.manualCore.waiterEnter()
	defer proxy.manualCore.waiterExit()
	wait := until.Sub(proxy.now())
	if wait <= 0 {
		return nil
	}
	if wait > openCodeMaxCooldownWait {
		wait = openCodeMaxCooldownWait
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-proxy.manualCore.wakeChannel():
		return errAutoSwitchManualWake
	case <-timer.C:
		return nil
	}
}

func (proxy *opencodeAutoSwitchProxy) announceAccountSwitch(from, to openCodeAccount, model string) {
	if proxy.onSwitch == nil || (from.ref == to.ref && from.ref != "") {
		return
	}
	proxy.switchSequence++
	identity := func(account openCodeAccount) sessionevents.AccountIdentity {
		return sessionevents.AccountIdentity{Provider: "opencode", AccountRef: account.ref.String(), AccountID: account.displayID}
	}
	proxy.onSwitch(sessionevents.AccountSwitch{
		EventID: fmt.Sprintf("%d:%d", proxy.now().UnixNano(), proxy.switchSequence),
		From:    identity(from), To: identity(to), Model: model, At: proxy.now().UnixMilli(),
	})
}

func (proxy *opencodeAutoSwitchProxy) logf(format string, args ...any) {
	if proxy == nil {
		return
	}
	msg := fmt.Sprintf(format, args...)
	if proxy.notice != nil {
		_, _ = fmt.Fprintf(proxy.notice, "[aih] %s\n", msg)
	}
	proxy.appendLogLine(msg)
}

func (proxy *opencodeAutoSwitchProxy) appendLogLine(line string) {
	if strings.TrimSpace(proxy.logPath) == "" {
		return
	}
	proxy.logMu.Lock()
	defer proxy.logMu.Unlock()
	f, err := os.OpenFile(proxy.logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = fmt.Fprintf(f, "%s [pid %d] %s\n", proxy.now().Format("2006-01-02 15:04:05"), os.Getpid(), line)
}

// --- manualAccountSwitchProxy implementation (reuses shared control server) ---

func (proxy *opencodeAutoSwitchProxy) manualAIHomeDir() string  { return proxy.aiHomeDir }
func (proxy *opencodeAutoSwitchProxy) manualProviderID() string { return "opencode" }
func (proxy *opencodeAutoSwitchProxy) manualProxyKind() string  { return "opencode" }

func (proxy *opencodeAutoSwitchProxy) manualCurrentSummary() autoSwitchAccountSummary {
	cur := proxy.currentAccount()
	return autoSwitchAccountSummary{AccountRef: cur.ref.String(), AccountID: cur.displayID, ProviderID: "opencode"}
}

func (proxy *opencodeAutoSwitchProxy) manualInflightCount() int {
	return proxy.manualCore.inflight.count()
}

func (proxy *opencodeAutoSwitchProxy) manualCooldownWaiters() int {
	return proxy.manualCore.waiterCount()
}

func (proxy *opencodeAutoSwitchProxy) switchManualAccount(
	ctx context.Context,
	accountRef string,
	cancelInflight bool,
) (manualSwitchOutcome, error) {
	ref := accountcore.AccountRef(strings.TrimSpace(accountRef))
	facts, err := queryOpenCodeBasicAccount(ctx, proxy.aiHomeDir, ref.String())
	if err != nil {
		return manualSwitchOutcome{}, err
	}
	if strings.ToLower(strings.TrimSpace(facts.provider)) != "opencode" || !facts.enabled || !facts.hasCred ||
		!strings.EqualFold(strings.TrimSpace(facts.authKind), "oauth") {
		return manualSwitchOutcome{}, errors.New("目标 OpenCode 账号已停用或不是 OAuth 凭据")
	}
	// Never switch manually to an account blocked by reauthentication_required.
	if proxy.accountUnavailable(ctx, ref, "", proxy.now()) {
		// Allow switch if only model cooldown (manualBypass handles trying), but reject account-wide invalid blocks.
		proxy.mu.RLock()
		_, inv := proxy.invalidAccounts[ref.String()]
		proxy.mu.RUnlock()
		if inv {
			return manualSwitchOutcome{}, errors.New("目标 OpenCode 账号凭据已失效（需重新登录），不能切号")
		}
	}
	binding, bErr := proxy.store.GetCredentialBinding(ctx, ref)
	if bErr != nil || !binding.IsValid() {
		return manualSwitchOutcome{}, errors.New("无法读取目标 OpenCode 账号凭据")
	}
	f, ok := parseOpenCodeTokenFields(binding.Credential())
	if !ok {
		return manualSwitchOutcome{}, errors.New("目标 OpenCode 凭据不是 OAuth 格式")
	}
	target := openCodeAccount{
		ref:        ref,
		displayID:  facts.cliID,
		upstreamID: f.AccountID,
		orgID:      f.OrgID,
	}
	// Verify credentials can produce an access token now (refresh if needed).
	fresh, fErr := proxy.ensureFreshToken(ctx, target, false)
	if fErr != nil {
		return manualSwitchOutcome{}, fmt.Errorf("目标 OpenCode 账号令牌不可用: %w", fErr)
	}
	target = fresh

	now := proxy.now()
	proxy.switchMu.Lock()
	proxy.mu.Lock()
	previous := proxy.current
	proxy.current = target
	if proxy.inMemory == nil {
		proxy.inMemory = make(map[string]autoSwitchCooldown)
	}
	clearInMemoryCooldownForRef(proxy.inMemory, target.ref)
	delete(proxy.invalidAccounts, target.ref.String())
	if proxy.lastUsed == nil {
		proxy.lastUsed = make(map[string]int64)
	}
	proxy.lastUsed[target.ref.String()] = now.UnixMilli()
	proxy.mu.Unlock()
	proxy.manualCore.setBypass(target.ref.String(), now.Add(manualBypassDuration))
	proxy.announceAccountSwitch(previous, target, "")
	proxy.switchMu.Unlock()

	proxy.manualCore.signalWake()
	cancelled := 0
	if cancelInflight {
		cancelled = proxy.manualCore.inflight.cancelExcluding(target.ref.String())
	}
	proxy.logf("OpenCode 手动切号：#%s → #%s（取消在途 %d 个，唤醒冷却等待）", previous.displayID, target.displayID, cancelled)
	return manualSwitchOutcome{
		OK:                true,
		From:              autoSwitchAccountSummary{AccountRef: previous.ref.String(), AccountID: previous.displayID, ProviderID: "opencode"},
		To:                autoSwitchAccountSummary{AccountRef: target.ref.String(), AccountID: target.displayID, ProviderID: "opencode"},
		CancelledInflight: cancelled,
		WokeCooldown:      true,
		CooldownWaiters:   proxy.manualCore.waiterCount(),
	}, nil
}
