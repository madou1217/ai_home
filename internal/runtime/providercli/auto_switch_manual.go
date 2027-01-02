package providercli

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
)

// Manual in-session account switching for native auto-switch proxies.
//
// The transparent loopback proxy already swaps upstream credentials without
// restarting the CLI or touching its credential files. This file adds a
// token-authenticated local control surface so a tmux popup can switch the
// proxy's current account, interrupt a hung in-flight stream (so the CLI
// retries immediately on the new account), or wake a cooldown sleep.

const (
	manualControlTokenHeader = "X-Aih-Control-Token"
	manualControlStatusPath  = "/__aih/switch-control/status"
	manualControlSwitchPath  = "/__aih/switch-control/switch"
	manualBypassDuration     = 15 * time.Second
)

var errAutoSwitchManualWake = errors.New("manual account switch wake")

type inflightEntry struct {
	ref    string
	cancel context.CancelFunc
}

type inflightTracker struct {
	mu    sync.Mutex
	seq   uint64
	items map[uint64]inflightEntry
}

func (t *inflightTracker) add(ref string, cancel context.CancelFunc) uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.items == nil {
		t.items = make(map[uint64]inflightEntry)
	}
	t.seq++
	id := t.seq
	t.items[id] = inflightEntry{ref: ref, cancel: cancel}
	return id
}

func (t *inflightTracker) remove(id uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.items, id)
}

func (t *inflightTracker) count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.items)
}

// cancelExcluding cancels in-flight upstream requests that are not already on
// targetRef. Cancelling the request context aborts response.Body.Read, which
// lets the normal response close path unregister the entry.
func (t *inflightTracker) cancelExcluding(targetRef string) int {
	t.mu.Lock()
	list := make([]context.CancelFunc, 0, len(t.items))
	for _, item := range t.items {
		if item.ref == targetRef {
			continue
		}
		list = append(list, item.cancel)
	}
	t.mu.Unlock()
	for _, cancel := range list {
		cancel()
	}
	return len(list)
}

// trackUpstreamRequest runs fn's client.Do under a cancellable context and ties
// unregistering to response.Body.Close so all streaming/error paths clean up.
func trackUpstreamRequest(
	tracker *inflightTracker,
	ctx context.Context,
	ref string,
	do func(context.Context) (*http.Response, error),
) (*http.Response, error) {
	attemptCtx, cancel := context.WithCancel(ctx)
	id := tracker.add(ref, cancel)
	done := func() {
		tracker.remove(id)
		cancel()
	}
	response, err := do(attemptCtx)
	if err != nil {
		done()
		return nil, err
	}
	if response == nil {
		done()
		return nil, errors.New("nil upstream response")
	}
	response.Body = &inflightTrackedBody{ReadCloser: response.Body, done: done}
	return response, nil
}

type inflightTrackedBody struct {
	io.ReadCloser
	once sync.Once
	done func()
}

func (b *inflightTrackedBody) Close() error {
	b.once.Do(func() { b.done() })
	return b.ReadCloser.Close()
}

// manualControlCore holds manual-switch state whose lock is always a leaf lock
// (never nested under proxy.mu / switchMu).
type manualControlCore struct {
	mu          sync.Mutex
	wakeCh      chan struct{}
	bypassUntil time.Time
	bypassRef   string
	waiters     int
	inflight    inflightTracker
}

func (c *manualControlCore) wakeChannelLocked() chan struct{} {
	if c.wakeCh == nil {
		c.wakeCh = make(chan struct{})
	}
	return c.wakeCh
}

func (c *manualControlCore) wakeChannel() chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.wakeChannelLocked()
}

// signalWake closes the current wake channel and replaces it, waking EVERY
// goroutine currently sleeping in cooldown waitUntil (not just one).
func (c *manualControlCore) signalWake() {
	c.mu.Lock()
	ch := c.wakeChannelLocked()
	c.wakeCh = make(chan struct{})
	close(ch)
	c.mu.Unlock()
}

func (c *manualControlCore) waiterEnter() {
	c.mu.Lock()
	c.waiters++
	c.mu.Unlock()
}

func (c *manualControlCore) waiterExit() {
	c.mu.Lock()
	if c.waiters > 0 {
		c.waiters--
	}
	c.mu.Unlock()
}

func (c *manualControlCore) waiterCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.waiters
}

func (c *manualControlCore) setBypass(ref string, until time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.bypassRef = ref
	c.bypassUntil = until
}

func (c *manualControlCore) clearBypass() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.bypassRef = ""
	c.bypassUntil = time.Time{}
}

func (c *manualControlCore) hasBypass(ref string, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bypassRef == ref && c.bypassUntil.After(now)
}

type autoSwitchAccountSummary struct {
	AccountRef string `json:"account_ref"`
	AccountID  string `json:"account_id"`
	ProviderID string `json:"provider_id"`
}

type manualSwitchOutcome struct {
	OK                bool                     `json:"ok"`
	Error             string                   `json:"error,omitempty"`
	From              autoSwitchAccountSummary `json:"from"`
	To                autoSwitchAccountSummary `json:"to"`
	CancelledInflight int                      `json:"cancelled_inflight"`
	WokeCooldown      bool                     `json:"woke_cooldown"`
	CooldownWaiters   int                      `json:"cooldown_waiters"`
}

type manualAccountSwitchProxy interface {
	http.Handler
	manualAIHomeDir() string
	manualProviderID() string
	manualProxyKind() string
	manualCurrentSummary() autoSwitchAccountSummary
	manualInflightCount() int
	manualCooldownWaiters() int
	switchManualAccount(ctx context.Context, ref string, cancelInflight bool) (manualSwitchOutcome, error)
}

type autoSwitchControlDescriptor struct {
	Version     int    `json:"version"`
	PID         int    `json:"pid"`
	LaunchToken string `json:"launch_token"`
	Provider    string `json:"provider"`
	ProxyKind   string `json:"proxy_kind"`
	URL         string `json:"url"`
	Token       string `json:"token"`
	UpdatedAtMs int64  `json:"updated_at_ms"`
}

func setupManualSwitchControl(
	p manualAccountSwitchProxy,
	listenAddr string,
	launchToken string,
) (http.Handler, func(), error) {
	home := strings.TrimSpace(p.manualAIHomeDir())
	if home == "" {
		return p, func() {}, nil
	}
	rawToken := make([]byte, 24)
	if _, err := rand.Read(rawToken); err != nil {
		return p, func() {}, err
	}
	token := hex.EncodeToString(rawToken)
	dir := filepath.Join(home, "run", "auto-switch-control")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return p, func() {}, err
	}
	path := filepath.Join(dir, fmt.Sprintf("pane-%d.json", os.Getpid()))
	desc := autoSwitchControlDescriptor{
		Version:     1,
		PID:         os.Getpid(),
		LaunchToken: strings.TrimSpace(launchToken),
		Provider:    p.manualProviderID(),
		ProxyKind:   p.manualProxyKind(),
		URL:         "http://" + listenAddr,
		Token:       token,
		UpdatedAtMs: time.Now().UnixMilli(),
	}
	payload, err := json.Marshal(desc)
	if err != nil {
		return p, func() {}, err
	}
	tmp := filepath.Join(dir, fmt.Sprintf(".ctrl-%d-%d.tmp", os.Getpid(), time.Now().UnixNano()))
	if err := os.WriteFile(tmp, payload, 0o600); err != nil {
		return p, func() {}, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return p, func() {}, err
	}
	cleanup := func() { _ = os.Remove(path) }
	return &manualControlHTTPHandler{proxy: p, token: token}, cleanup, nil
}

type manualControlHTTPHandler struct {
	proxy manualAccountSwitchProxy
	token string
}

func (h *manualControlHTTPHandler) ServeHTTP(writer http.ResponseWriter, req *http.Request) {
	switch req.URL.Path {
	case manualControlStatusPath:
		if !h.authorize(writer, req) {
			return
		}
		if req.Method != http.MethodGet {
			writeManualControlJSON(writer, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		writeManualControlJSON(writer, http.StatusOK, map[string]any{
			"ok":               true,
			"pid":              os.Getpid(),
			"proxy_kind":       h.proxy.manualProxyKind(),
			"current":          h.proxy.manualCurrentSummary(),
			"inflight":         h.proxy.manualInflightCount(),
			"cooldown_waiters": h.proxy.manualCooldownWaiters(),
		})
	case manualControlSwitchPath:
		if !h.authorize(writer, req) {
			return
		}
		if req.Method != http.MethodPost {
			writeManualControlJSON(writer, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
			return
		}
		var body struct {
			AccountRef     string `json:"account_ref"`
			CancelInflight bool   `json:"cancel_inflight"`
		}
		limited := http.MaxBytesReader(writer, req.Body, 16<<10)
		if err := json.NewDecoder(limited).Decode(&body); err != nil {
			writeManualControlJSON(writer, http.StatusBadRequest, manualSwitchOutcome{OK: false, Error: "invalid_json_body"})
			return
		}
		outcome, err := h.proxy.switchManualAccount(req.Context(), body.AccountRef, body.CancelInflight)
		if err != nil {
			outcome = manualSwitchOutcome{OK: false, Error: err.Error()}
			writeManualControlJSON(writer, http.StatusBadRequest, outcome)
			return
		}
		writeManualControlJSON(writer, http.StatusOK, outcome)
	default:
		h.proxy.ServeHTTP(writer, req)
	}
}

func (h *manualControlHTTPHandler) authorize(writer http.ResponseWriter, req *http.Request) bool {
	got := req.Header.Get(manualControlTokenHeader)
	if subtle.ConstantTimeCompare([]byte(got), []byte(h.token)) != 1 {
		writeManualControlJSON(writer, http.StatusForbidden, map[string]any{"ok": false, "error": "forbidden"})
		return false
	}
	return true
}

func writeManualControlJSON(writer http.ResponseWriter, status int, payload any) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(payload)
}

func findOverviewByRef(ctx context.Context, store AutoSwitchStore, ref accountcore.AccountRef, providerIDs []string) (accountapp.AccountOverview, error) {
	if store == nil || ref == "" {
		return accountapp.AccountOverview{}, errors.New("账号不存在或未启用自动换号存储")
	}
	after := accountcore.AccountRef("")
	for {
		query, err := accountapp.NewProviderOverviewQuery(after, autoSwitchOverviewLimit, providerIDs)
		if err != nil {
			return accountapp.AccountOverview{}, err
		}
		rows, err := store.ListAccountOverviews(ctx, query)
		if err != nil {
			return accountapp.AccountOverview{}, err
		}
		for _, row := range rows {
			if row.Account().Ref() == ref {
				return row, nil
			}
		}
		if len(rows) < autoSwitchOverviewLimit {
			break
		}
		next := rows[len(rows)-1].Account().Ref()
		if next == after {
			break
		}
		after = next
	}
	return accountapp.AccountOverview{}, fmt.Errorf("账号 %s 不在当前可切号账号池内", ref.String())
}

func clearInMemoryCooldownForRef(inMemory map[string]autoSwitchCooldown, ref accountcore.AccountRef) {
	prefix := ref.String() + "\x00"
	for key := range inMemory {
		if strings.HasPrefix(key, prefix) {
			delete(inMemory, key)
		}
	}
}

// --- CodeBuddy family manual switch ---

func (proxy *codebuddyAutoSwitchProxy) manualAIHomeDir() string  { return proxy.aiHomeDir }
func (proxy *codebuddyAutoSwitchProxy) manualProviderID() string { return proxy.initialProviderID }
func (proxy *codebuddyAutoSwitchProxy) manualProxyKind() string  { return "codebuddy" }

func (proxy *codebuddyAutoSwitchProxy) manualCurrentSummary() autoSwitchAccountSummary {
	cur := proxy.currentAccount()
	return autoSwitchAccountSummary{AccountRef: cur.ref.String(), AccountID: cur.displayID, ProviderID: cur.providerID}
}

func (proxy *codebuddyAutoSwitchProxy) manualInflightCount() int {
	return proxy.manualCore.inflight.count()
}

func (proxy *codebuddyAutoSwitchProxy) manualCooldownWaiters() int {
	return proxy.manualCore.waiterCount()
}

func (proxy *codebuddyAutoSwitchProxy) switchManualAccount(ctx context.Context, accountRef string, cancelInflight bool) (manualSwitchOutcome, error) {
	ref := accountcore.AccountRef(strings.TrimSpace(accountRef))
	row, err := findOverviewByRef(ctx, proxy.store, ref, proxy.providerIDs())
	if err != nil {
		return manualSwitchOutcome{}, err
	}
	pool := make(map[string]bool, len(proxy.pool))
	for _, member := range proxy.pool {
		pool[member] = true
	}
	now := proxy.now()
	target, _, _, ok := proxy.evaluateStoreOverview(
		ctx, row, pool,
		map[string]runtimecore.AccountState{},
		map[string][]runtimecore.AccountBlock{},
		"", now,
	)
	if !ok {
		return manualSwitchOutcome{}, errors.New("目标账号不可用（已停用、非 OAuth、无有效凭据或不在当前站点池内）")
	}
	if strings.TrimSpace(target.token) == "" {
		return manualSwitchOutcome{}, errors.New("目标账号缺少有效 access token")
	}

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
	woke := true
	proxy.logf("手动切号：%s #%s → %s #%s（取消在途请求 %d 个，唤醒冷却等待）",
		previous.providerID, previous.displayID, target.providerID, target.displayID, cancelled)
	return manualSwitchOutcome{
		OK:                true,
		From:              autoSwitchAccountSummary{AccountRef: previous.ref.String(), AccountID: previous.displayID, ProviderID: previous.providerID},
		To:                autoSwitchAccountSummary{AccountRef: target.ref.String(), AccountID: target.displayID, ProviderID: target.providerID},
		CancelledInflight: cancelled,
		WokeCooldown:      woke,
		CooldownWaiters:   proxy.manualCore.waiterCount(),
	}, nil
}

// --- agy manual switch ---

func (proxy *agyAutoSwitchProxy) manualAIHomeDir() string { return proxy.aiHomeDir }
func (proxy *agyAutoSwitchProxy) manualProviderID() string {
	return strings.TrimSpace(proxy.initial.providerID)
}
func (proxy *agyAutoSwitchProxy) manualProxyKind() string { return "agy" }

func (proxy *agyAutoSwitchProxy) manualCurrentSummary() autoSwitchAccountSummary {
	cur := proxy.currentAccount()
	return autoSwitchAccountSummary{AccountRef: cur.ref.String(), AccountID: cur.displayID, ProviderID: cur.providerID}
}

func (proxy *agyAutoSwitchProxy) manualInflightCount() int {
	return proxy.manualCore.inflight.count()
}

func (proxy *agyAutoSwitchProxy) manualCooldownWaiters() int {
	return proxy.manualCore.waiterCount()
}

func (proxy *agyAutoSwitchProxy) switchManualAccount(ctx context.Context, accountRef string, cancelInflight bool) (manualSwitchOutcome, error) {
	ref := accountcore.AccountRef(strings.TrimSpace(accountRef))
	row, err := findOverviewByRef(ctx, proxy.store, ref, proxy.providerIDs())
	if err != nil {
		return manualSwitchOutcome{}, err
	}
	now := proxy.now()
	target, _, _, ok := proxy.evaluateStoreOverview(
		ctx, row,
		map[string]runtimecore.AccountState{},
		map[string][]runtimecore.AccountBlock{},
		"", now,
	)
	if !ok {
		return manualSwitchOutcome{}, errors.New("目标 agy 账号不可用（已停用、非 OAuth、无有效凭据或不在 agy 账号池内）")
	}

	proxy.switchMu.Lock()
	proxy.mu.Lock()
	previous := proxy.current
	proxy.current = target
	if proxy.inMemory == nil {
		proxy.inMemory = make(map[string]autoSwitchCooldown)
	}
	clearInMemoryCooldownForRef(proxy.inMemory, target.ref)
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
	proxy.logf("手动切号：agy #%s → agy #%s（取消在途请求 %d 个，唤醒冷却等待）",
		previous.displayID, target.displayID, cancelled)
	return manualSwitchOutcome{
		OK:                true,
		From:              autoSwitchAccountSummary{AccountRef: previous.ref.String(), AccountID: previous.displayID, ProviderID: previous.providerID},
		To:                autoSwitchAccountSummary{AccountRef: target.ref.String(), AccountID: target.displayID, ProviderID: target.providerID},
		CancelledInflight: cancelled,
		WokeCooldown:      true,
		CooldownWaiters:   proxy.manualCore.waiterCount(),
	}, nil
}
