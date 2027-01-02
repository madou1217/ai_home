package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/providersessionhook"
	"github.com/madou1217/ai_home/internal/runtime/regularnativefile"
	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
	"github.com/madou1217/ai_home/internal/runtime/terminalhost"
	"github.com/madou1217/ai_home/internal/runtime/terminaltitle"
	"github.com/madou1217/ai_home/internal/runtime/titlehost"
	"github.com/madou1217/ai_home/internal/sessionscan/sessionread"
	"github.com/madou1217/ai_home/internal/transport/http/webuisessionwatchapi"
)

// providerTitleOptions addresses one foreground provider session. The title
// runtime only reads host read models; it never mutates the session.
type providerTitleOptions struct {
	Home        string
	HostHome    string
	Socket      string
	Session     string
	Provider    string
	ProjectPath string
	AccountRef  string
	AccountID   string
	Model       string
	NativeID    string
	Gateway     bool
	Arguments   []string
	Stdout      io.Writer
	// BaseURL and ManagementKey enable the protocol-level hook stream. Empty
	// values keep the read-only polling fallback.
	BaseURL       string
	ManagementKey string
	LaunchToken   string
	CorrelationID string
	SwitchEvents  <-chan sessionevents.AccountSwitch
}

// providerTerminalTitleEnabled mirrors the historical suppression rules: a
// real terminal and the user's usage-title switch. Login/headless paths never
// reach this function.
func providerTerminalTitleEnabled(runtime commandRuntime) bool {
	if !terminaltitle.IsTerminal(runtime.stdout) {
		return false
	}
	raw, _ := runtime.lookupEnv(terminaltitle.RuntimeUsageEnv)
	return terminaltitle.UsageTitleEnabled(raw)
}

// startProviderTerminalTitle keeps the outer terminal title in sync with the
// session while the provider TUI runs. The title loop runs in an independent
// renderer child process (see titlehost), so style/animation changes can be
// hot-swapped when the on-disk binary is replaced without reopening the
// session. This process only supervises that renderer.
func startProviderTerminalTitle(ctx context.Context, opts providerTitleOptions) func() {
	if !terminaltitle.IsTerminal(opts.Stdout) {
		return func() {}
	}
	home := strings.TrimSpace(opts.Home)
	if home == "" {
		return func() {}
	}
	if strings.TrimSpace(opts.ProjectPath) == "" {
		if cwd, err := os.Getwd(); err == nil {
			opts.ProjectPath = cwd
		}
	}
	if strings.TrimSpace(opts.HostHome) == "" {
		opts.HostHome, _ = os.UserHomeDir()
	}
	project := ""
	if path := strings.TrimSpace(opts.ProjectPath); path != "" {
		project = filepath.Base(path)
	}
	announceTerminalCLIAgent(opts.Stdout, terminalhost.CLIAgentIdentity{
		Provider:  opts.Provider,
		SessionID: opts.Session,
		CWD:       opts.ProjectPath,
		Project:   project,
	})
	// This is a foreground launcher, so the calling tab is the active tab. Let
	// hosts that pin manually renamed titles clear that pin before OSC updates
	// start; no-op when the host has no working reset mechanism.
	resetManualTerminalTitle(ctx, true)
	config, err := titlehost.EncodeConfig("provider", newProviderTitleSpec(opts))
	if err != nil {
		return func() {}
	}
	return titlehost.Start(ctx, titlehost.Options{
		Config: config,
		Stdout: opts.Stdout,
		Events: opts.SwitchEvents,
	})
}

// runProviderTitleRenderer is the renderer-process loop: facts, watchers,
// rotator and the 120ms working animation. It writes OSC titles directly to
// the terminal handed down by the host process.
func runProviderTitleRenderer(ctx context.Context, opts providerTitleOptions, switchEvents <-chan sessionevents.AccountSwitch, heartbeat func()) {
	if opts.Stdout == nil {
		opts.Stdout = os.Stdout
	}
	beat := func() {
		if heartbeat != nil {
			heartbeat()
		}
	}
	facts := &providerTitleFacts{opts: opts, hostname: localHostname()}
	runCtx, cancel := context.WithCancel(ctx)
	// The renderer may be hot-swapped in the background, so only directly
	// session-scoped resets are safe here; active-tab resets happen in the
	// foreground launcher before the renderer starts.
	resetManualTerminalTitle(runCtx, false)
	wake := make(chan providerTitleEvent, 16)
	var watchers sync.WaitGroup
	watchers.Add(2)
	go func() { defer watchers.Done(); facts.watchSessionEvents(runCtx, wake) }()
	go func() { defer watchers.Done(); facts.watchLaunchEvents(runCtx, wake) }()
	defer func() {
		cancel()
		watchers.Wait()
	}()

	rotator := terminaltitle.NewRotator()
	ticker := time.NewTicker(rotator.Interval())
	defer ticker.Stop()
	var spinnerTicker *time.Ticker
	var spinnerC <-chan time.Time
	stopSpinner := func() {
		if spinnerTicker != nil {
			spinnerTicker.Stop()
			spinnerTicker = nil
			spinnerC = nil
		}
	}
	defer stopSpinner()
	lastWritten := ""
	var frames []terminaltitle.Frame
	working := false
	writeTitle := func(title string, reassert bool) {
		if title == "" || (!reassert && title == lastWritten) {
			return
		}
		if terminaltitle.Write(opts.Stdout, title) {
			lastWritten = title
		}
	}
	render := func(event *providerTitleEvent, tick bool) {
		beat()
		if event != nil && event.AccountSwitch != nil {
			facts.accountSwitched(*event.AccountSwitch)
		}
		titleContext := facts.context(runCtx, event != nil)
		if facts.shouldApplyNotice(event, time.Now()) {
			applyTitleEventNotice(rotator, event, titleContext)
		}
		rotator.SyncSubagents(titleContext.SubagentsRunning, time.Now())
		frames = terminaltitle.Build(titleContext)
		working = terminaltitle.Working(titleContext)
		rotator.SetWorking(working)
		if working {
			if spinnerTicker == nil {
				spinnerTicker = time.NewTicker(terminaltitle.SpinnerInterval)
				spinnerC = spinnerTicker.C
			}
		} else {
			stopSpinner()
		}
		title := ""
		if tick {
			// Only the rotation tick advances to the next slot, and re-asserts
			// the title even when unchanged so external overwrites are repaired.
			title = rotator.Next(frames, time.Now())
		} else {
			// Hook/route events refresh the current frame or active notice in
			// place; they never advance the carousel index.
			title = rotator.Peek(frames, time.Now())
		}
		writeTitle(title, tick)
	}
	render(nil, true)
	for {
		select {
		case <-runCtx.Done():
			return
		case event := <-wake:
			// Hook events often coincide with a provider writing its session
			// title. Refresh the native-title lookup on the next render, while
			// keeping the last good title visible until the new one arrives.
			beat()
			facts.invalidateNativeTitle()
			render(&event, false)
		case event := <-switchEvents:
			beat()
			render(&providerTitleEvent{AccountSwitch: &event}, false)
		case <-spinnerC:
			beat()
			if working {
				writeTitle(rotator.Spin(frames, time.Now()), false)
			}
		case <-ticker.C:
			beat()
			render(nil, true)
		}
	}
}

// startAttachTerminalTitle keeps outer terminal title updates alive while a CLI
// process attaches to an existing tmux session (for example via aih ss). Unlike
// initial launch, the pane's previous outer launcher is detached by attach -d, so
// this attach must own the title for as long as it stays attached.
func startAttachTerminalTitle(ctx context.Context, runtime commandRuntime, home string, registry *persistent.Registry, socket, name, fallbackDir string) func() {
	opts := providerTitleOptions{Home: home, Socket: socket, Session: name, Stdout: runtime.stdout}
	opts.HostHome = strings.TrimSpace(readEnv(runtime.lookupEnv, "AIH_HOST_HOME"))
	if opts.HostHome == "" {
		opts.HostHome, _ = runtime.userHomeDir()
	}
	if registry != nil {
		rCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		entry, found, _ := registry.Get(rCtx, socket, name)
		cancel()
		if found {
			opts.Provider = strings.TrimSpace(entry.Provider)
			opts.AccountRef = strings.TrimSpace(entry.AccountRef)
			opts.ProjectPath = strings.TrimSpace(entry.CWD)
			opts.Gateway = entry.Gateway
			opts.LaunchToken = strings.TrimSpace(entry.LaunchToken)
			opts.Arguments = entry.ForwardArgs
		}
	}
	if opts.Provider == "" {
		opts.Provider = strings.TrimPrefix(socket, "aih-tmux-")
	}
	if opts.ProjectPath == "" {
		opts.ProjectPath = fallbackDir
	}
	if opts.ProjectPath == "" {
		opts.ProjectPath, _ = os.Getwd()
	}
	if opts.AccountRef != "" {
		if dbPath, err := appstate.DatabasePath(home); err == nil {
			aCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
			if cliID, _, ok, _ := appstate.LookupAccountCLIIdentity(aCtx, dbPath, opts.AccountRef); ok && cliID > 0 {
				opts.AccountID = strconv.FormatInt(cliID, 10)
			}
			cancel()
		}
	}
	titleRuntime := withLocalGatewayDefaults(ctx, runtime)
	opts.BaseURL = lookupOrDefault(titleRuntime.lookupEnv, "AIH_SERVER_BASE_URL", defaultGatewayBaseURL)
	opts.ManagementKey = lookupOrDefault(titleRuntime.lookupEnv, "AIH_SERVER_MANAGEMENT_KEY", "")
	return startProviderTerminalTitle(ctx, opts)
}

type providerTitleFacts struct {
	opts     providerTitleOptions
	hostname string

	nativeID           string
	nativeIDAt         time.Time
	paneTitle          string
	paneTitleAt        time.Time
	state              sessionevents.SessionState
	stateAt            time.Time
	usage              terminaltitle.UsageSnapshot
	usageAt            time.Time
	nativeTitle        string
	nativeTitleAt      time.Time
	nativeTitleID      string
	currentAccount     sessionevents.AccountIdentity
	currentAccountAtMs int64
	syncAccountAt      time.Time
	seenNoticeEvents   map[string]time.Time
	subagentsCount     int
	subagentsAt        time.Time
	subagentsKey       string
	activity           sessionread.Activity
	activityAt         time.Time
	activityKey        string
}

const (
	titlePaneInterval        = 2 * time.Second
	titleSubagentInterval    = 2 * time.Second
	titleBindInterval        = 4 * time.Second
	titleStateInterval       = 10 * time.Second
	titleUsageInterval       = 30 * time.Second
	titleNativeInterval      = 20 * time.Second
	titleNativeRetryInterval = 5 * time.Second
	titleActivityInterval    = 2 * time.Second
)

// providerTitleEvent is one hook-driven session event delivered by the
// management watch SSE stream (the same sessionevents.Bus the WebUI uses).
type providerTitleEvent struct {
	Type          string                       `json:"type"`
	EventType     string                       `json:"eventType"`
	EventName     string                       `json:"eventName"`
	Reason        string                       `json:"reason"`
	Source        string                       `json:"source"`
	Phase         string                       `json:"phase"`
	RunID         string                       `json:"runId"`
	PromptID      string                       `json:"promptId"`
	AccountSwitch *sessionevents.AccountSwitch `json:"accountSwitch,omitempty"`
}

const (
	titleWatchRebindPoll = 5 * time.Second
	titleWatchMaxBackoff = 30 * time.Second
)

// watchSessionEvents subscribes to the server's hook-driven session stream as
// soon as the pane has a bound native id. The 4s ticker stays as a fallback:
// this stream makes question/interrupt/failure states visible immediately.
func (facts *providerTitleFacts) watchSessionEvents(ctx context.Context, wake chan<- providerTitleEvent) {
	baseURL := strings.TrimRight(strings.TrimSpace(facts.opts.BaseURL), "/")
	managementKey := strings.TrimSpace(facts.opts.ManagementKey)
	provider := strings.ToLower(strings.TrimSpace(facts.opts.Provider))
	if baseURL == "" || managementKey == "" || provider == "" {
		return
	}
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		nativeID := facts.lookupNativeID(ctx)
		if nativeID == "" {
			if !sleepContext(ctx, 2*time.Second) {
				return
			}
			continue
		}
		startedAt := time.Now()
		streamCtx, cancel := context.WithCancel(ctx)
		go facts.cancelStreamOnRebind(streamCtx, cancel, nativeID)
		err := facts.streamSessionEvents(streamCtx, baseURL, managementKey, provider, nativeID, wake)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			backoff *= 2
			if backoff > titleWatchMaxBackoff {
				backoff = titleWatchMaxBackoff
			}
		} else if time.Since(startedAt) > titleWatchMaxBackoff {
			backoff = time.Second
		}
		if !sleepContext(ctx, backoff) {
			return
		}
	}
}

// cancelStreamOnRebind closes the stream when the pane switches native
// sessions (for example a Codex /resume inside the same tmux window).
func (facts *providerTitleFacts) cancelStreamOnRebind(ctx context.Context, cancel context.CancelFunc, initial string) {
	ticker := time.NewTicker(titleWatchRebindPoll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if facts.lookupNativeID(ctx) != initial {
				cancel()
				return
			}
		}
	}
}

func (facts *providerTitleFacts) streamSessionEvents(
	ctx context.Context,
	baseURL, managementKey, provider, nativeID string,
	wake chan<- providerTitleEvent,
) error {
	target := baseURL + webuisessionwatchapi.Path +
		"?provider=" + url.QueryEscape(provider) +
		"&sessionId=" + url.QueryEscape(nativeID)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+managementKey)
	request.Header.Set("Accept", "text/event-stream")
	// Loopback must never go through the system proxy; a remote server still
	// follows the host's proxy environment.
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment}
	defer transport.CloseIdleConnections()
	if parsed, parseErr := url.Parse(baseURL); parseErr == nil {
		host := strings.ToLower(parsed.Hostname())
		if host == "127.0.0.1" || host == "localhost" || host == "::1" {
			transport.Proxy = nil
		}
	}
	client := &http.Client{Transport: transport}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("title watch status %d", response.StatusCode)
	}
	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" {
			continue
		}
		var event providerTitleEvent
		if json.Unmarshal([]byte(payload), &event) != nil {
			continue
		}
		if event.Type == "connected" {
			signalTitleEvent(ctx, wake, providerTitleEvent{Type: "connected"})
			continue
		}
		if event.Type != "update" {
			continue
		}
		signalTitleEvent(ctx, wake, event)
	}
	return scanner.Err()
}

func signalTitleEvent(ctx context.Context, wake chan<- providerTitleEvent, event providerTitleEvent) {
	if event.AccountSwitch != nil {
		// Unlike invalidations, route events carry facts. Backpressure stays in
		// this stream reader, never in the provider/inference goroutine.
		select {
		case wake <- event:
		case <-ctx.Done():
		}
		return
	}
	select {
	case wake <- event:
	default:
		// Never block a stream; ordinary hook ticks are just invalidations.
	}
}

func sleepContext(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

const noticeEventDedupeWindow = 3 * time.Second

// shouldApplyNotice deduplicates notice-changing hook events delivered on both
// the launch-scoped SSE stream and the native-session SSE stream. Pure re-render
// invalidations (turn-updated, file-changed, statusline-updated) are unaffected.
// Only called from the render goroutine.
func (facts *providerTitleFacts) shouldApplyNotice(event *providerTitleEvent, now time.Time) bool {
	if event == nil || event.AccountSwitch != nil {
		return true
	}
	kind := titleEventKind(event)
	switch {
	case kind == "connected", kind == "statusline-updated", kind == "route-updated",
		kind == "session-updated", kind == "session-update", kind == "file-changed",
		kind == "turn-updated", kind == "notification":
		return true
	}
	sig := kind + "|" + strings.ToLower(strings.TrimSpace(event.EventName)) + "|" + strings.ToLower(strings.TrimSpace(event.Source)) + "|" + strings.TrimSpace(event.RunID) + "|" + strings.TrimSpace(event.PromptID)
	if facts.seenNoticeEvents == nil {
		facts.seenNoticeEvents = make(map[string]time.Time, 16)
	}
	if last, ok := facts.seenNoticeEvents[sig]; ok && now.Sub(last) < noticeEventDedupeWindow {
		return false
	}
	facts.seenNoticeEvents[sig] = now
	if len(facts.seenNoticeEvents) > 64 {
		for k, at := range facts.seenNoticeEvents {
			if now.Sub(at) > 30*time.Second {
				delete(facts.seenNoticeEvents, k)
			}
		}
	}
	return true
}

func titleEventKind(event *providerTitleEvent) string {
	if event == nil {
		return ""
	}
	kind := strings.ToLower(strings.TrimSpace(firstNonEmptyValue(event.EventType, event.EventName, event.Reason)))
	return strings.TrimPrefix(kind, "session:")
}

// applyTitleEventNotice turns one hook event into an immediate title signal.
// State frames (question / interrupted / failed) already pin the title; the
// notices exist so the state is visible even before the state file is re-read.
func applyTitleEventNotice(rotator *terminaltitle.Rotator, event *providerTitleEvent, titleContext terminaltitle.Context) {
	if rotator == nil || event == nil {
		return
	}
	if event.AccountSwitch != nil {
		rotator.AnnounceAccountSwitch(*event.AccountSwitch, time.Now())
		return
	}
	kind := titleEventKind(event)
	now := time.Now()
	if isSubagentTitleEvent(event) {
		// Pure subagent lifecycle invalidation: SyncSubagents below reconciles
		// the visible label from the fresh subagent count without touching
		// question or failure notices.
		return
	}
	switch {
	case kind == "connected", kind == "statusline-updated", kind == "route-updated",
		kind == "session-updated", kind == "session-update", kind == "file-changed",
		kind == "turn-updated", kind == "notification":
		// Re-render only: a tool/statusline tick must not clear an active
		// question or failure warning.
	case strings.Contains(kind, "question") && !strings.Contains(kind, "clear"):
		if strings.TrimSpace(titleContext.Question) == "" {
			rotator.NotifyAttention("? 等待回答", 8*time.Second, now)
		} else {
			rotator.ClearNotice()
		}
	case strings.Contains(kind, "interrupt"), strings.Contains(kind, "cancel"):
		rotator.NotifyAttention("⚠ 已中断", 10*time.Second, now)
	case strings.Contains(kind, "fail"), strings.Contains(kind, "error"):
		rotator.NotifyAttention("⚠ 失败", 10*time.Second, now)
	case strings.Contains(kind, "retry"):
		if titleContext.RetryAttempt > 0 {
			rotator.Notify(fmt.Sprintf("↻ retry %d", titleContext.RetryAttempt), 8*time.Second, now)
		} else {
			rotator.Notify("↻ retrying", 8*time.Second, now)
		}
	case strings.Contains(kind, "closed"):
		rotator.NotifyAttention("■ 会话已结束", 10*time.Second, now)
	case strings.Contains(kind, "clear"), strings.Contains(kind, "turn-started"):
		rotator.ClearNotice()
	case strings.Contains(kind, "completed"):
		// The persistent ✓ prefix comes from Build's completed state; only a
		// still-running subagent group needs an immediate notice.
		if titleContext.SubagentsRunning > 0 {
			rotator.Notify(terminaltitle.SubagentRunningLabel(titleContext.SubagentsRunning), 12*time.Second, now)
		}
	}
}

func isSubagentTitleEvent(event *providerTitleEvent) bool {
	if event == nil {
		return false
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(event.EventName)), "subagent")
}

func firstNonEmptyValue(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func (facts *providerTitleFacts) context(ctx context.Context, forceState bool) terminaltitle.Context {
	provider := strings.ToLower(strings.TrimSpace(facts.opts.Provider))
	now := time.Now()
	nativeID := facts.boundNativeID(ctx, now)
	facts.syncCurrentAccount(ctx, now)
	paneTitle := facts.readPaneTitle(ctx, now)
	state := facts.readState(ctx, now, provider, nativeID, forceState)
	activity := facts.readActivity(ctx, now, provider, nativeID)
	reconciled := reconcileTitleState(state, activity, now)
	if reconciled.TurnState != state.TurnState {
		state = reconciled
		// Publish the terminal turn state so other readers of the same snapshot
		// (including long-lived statusline tickers) stop showing it as working.
		if sessionevents.PersistReconciledTurnState(facts.opts.Home, state) {
			facts.state = state
		}
	}
	if !activity.Active {
		activity = sessionread.WorkingFallbackActivity(provider, state.TurnState, sessionevents.WorkingSince(state))
	}

	project := ""
	if strings.TrimSpace(facts.opts.ProjectPath) != "" {
		project = filepath.Base(filepath.Clean(facts.opts.ProjectPath))
	}
	realTitle := terminaltitle.NormalizeObservedTitle(paneTitle, facts.hostname, project)
	if realTitle == "" && nativeID != "" {
		realTitle = facts.readNativeTitle(ctx, now, provider, nativeID)
	}
	sessionLabel := realTitle
	if sessionLabel == "" {
		sessionLabel = humanizeTmuxSession(facts.opts.Session)
	}
	if sessionLabel == "" {
		sessionLabel = project
	}
	shortID := titleShortID(nativeID)
	if realTitle == "" {
		switch {
		case project != "" && shortID != "":
			sessionLabel = project + " · #" + shortID
		case project != "":
			sessionLabel = project
		case shortID != "":
			sessionLabel = "#" + shortID
		}
	}

	model := titleFirstNonEmpty(facts.opts.Model, modelFromArgs(facts.opts.Arguments))
	displayProvider := provider
	if facts.currentAccount.Provider != "" {
		displayProvider = facts.currentAccount.Provider
	}
	result := terminaltitle.Context{
		Provider:      provider,
		ProviderLabel: terminaltitle.ProviderLabel(displayProvider),
		AccountID:     strings.TrimSpace(facts.opts.AccountID),
		Model:         model,
		SessionLabel:  sessionLabel,
		Question:      stateQuestion(state),
		TurnState:     state.TurnState,
		ErrorMessage:  stateError(state),
		RetryAttempt:  stateRetryAttempt(state),
		RetryMax:      stateRetryMax(state),
		ContextPct:    stateContextPct(state),
		Tokens:        stateTokens(state),
	}
	if activity.Active {
		result.Activity = activity.Text
		result.ActivityKind = activity.Kind
	}
	accountRefForSubagents := strings.TrimSpace(facts.opts.AccountRef)
	if facts.currentAccount.AccountRef != "" {
		accountRefForSubagents = strings.TrimSpace(facts.currentAccount.AccountRef)
	}
	result.SubagentsRunning = facts.readSubagentsRunning(ctx, now, provider, nativeID, state, accountRefForSubagents, forceState)
	if facts.currentAccount.AccountID != "" {
		result.AccountID = facts.currentAccount.AccountID
	}
	if facts.opts.Gateway {
		route := facts.readRoute(ctx, nativeID)
		if route == nil && strings.TrimSpace(facts.opts.CorrelationID) != "" {
			route = facts.readRoute(ctx, facts.opts.CorrelationID)
		}
		if route != nil {
			result.RouteAccountID = route.displayAccount()
			result.RouteModel = route.Model
		}
	}
	accountRef := strings.TrimSpace(facts.opts.AccountRef)
	if facts.currentAccount.AccountRef != "" {
		accountRef = facts.currentAccount.AccountRef
	}
	if accountRef != "" {
		snapshot := facts.readUsage(ctx, now, accountRef)
		result.Usage = snapshot.Frames
		raw, _ := os.LookupEnv(terminaltitle.RuntimeUsageEnv)
		if terminaltitle.IdentityTitleEnabled(raw) {
			result.ShowAccountIdentity = true
			result.AccountEmail = snapshot.Email
			result.AccountPlan = snapshot.Plan
		}
	}
	return result
}

// Display identity changes, but the launch/session binding must stay with the
// original harness. Only the render goroutine owns these facts.
func (facts *providerTitleFacts) accountSwitched(event sessionevents.AccountSwitch) {
	facts.currentAccount = event.To
	at := event.At
	if at <= 0 {
		at = time.Now().UnixMilli()
	}
	facts.currentAccountAtMs = at
	facts.usage = terminaltitle.UsageSnapshot{}
	facts.usageAt = time.Time{}
}

// syncCurrentAccount aligns the title with the persisted runtime account in the
// pane's registry entry (written by the verified hook ingress before publishing
// the bus event). Push events update instantly; this pull keeps reattached title
// loops and streams that missed an event on the exact same account. Silent: no
// switch banner is synthesized for a pull convergence.
func (facts *providerTitleFacts) syncCurrentAccount(ctx context.Context, now time.Time) {
	if !facts.syncAccountAt.IsZero() && now.Sub(facts.syncAccountAt) < titleBindInterval {
		return
	}
	facts.syncAccountAt = now
	socket := strings.TrimSpace(facts.opts.Socket)
	session := strings.TrimSpace(facts.opts.Session)
	if socket == "" || session == "" {
		return
	}
	registry, err := persistent.NewRegistry(filepath.Join(facts.opts.Home, "run"))
	if err != nil {
		return
	}
	entry, found, err := registry.Get(ctx, socket, session)
	if err != nil || !found {
		return
	}
	accountRef := strings.TrimSpace(entry.CurrentAccountRef)
	if accountRef == "" {
		return
	}
	if facts.currentAccount.AccountRef != "" && facts.currentAccountAtMs > 0 &&
		entry.CurrentAccountAtMs > 0 && entry.CurrentAccountAtMs < facts.currentAccountAtMs {
		return
	}
	if facts.currentAccount.AccountRef == accountRef {
		if entry.CurrentAccountAtMs > facts.currentAccountAtMs {
			facts.currentAccountAtMs = entry.CurrentAccountAtMs
		}
		return
	}
	accountProvider := strings.TrimSpace(entry.CurrentAccountProvider)
	if accountProvider == "" {
		accountProvider = facts.opts.Provider
	}
	accountID := strings.TrimSpace(entry.CurrentAccountID)
	if accountID == "" {
		accountID = facts.currentAccount.AccountID
	}
	facts.accountSwitched(sessionevents.AccountSwitch{
		To: sessionevents.AccountIdentity{
			Provider:   accountProvider,
			AccountRef: accountRef,
			AccountID:  accountID,
		},
		At: entry.CurrentAccountAtMs,
	})
}

func (facts *providerTitleFacts) boundNativeID(ctx context.Context, now time.Time) string {
	if !facts.nativeIDAt.IsZero() && now.Sub(facts.nativeIDAt) < titleBindInterval {
		return facts.nativeID
	}
	facts.nativeIDAt = now
	facts.nativeID = facts.lookupNativeID(ctx)
	return facts.nativeID
}

// lookupNativeID reads the launch-token binding written by the hook receiver.
func (facts *providerTitleFacts) lookupNativeID(ctx context.Context) string {
	socket := strings.TrimSpace(facts.opts.Socket)
	session := strings.TrimSpace(facts.opts.Session)
	if socket != "" && session != "" {
		registry, err := persistent.NewRegistry(filepath.Join(facts.opts.Home, "run"))
		if err == nil {
			if entry, found, getErr := registry.Get(ctx, socket, session); getErr == nil && found {
				if id := strings.TrimSpace(entry.NativeID); id != "" {
					return id
				}
			}
		}
	}
	// Exact hook-correlation binding written by the server for this launch's
	// correlation ID. Follows /clear and /resume inside a non-tmux process and
	// never infers identity from project directory or recency.
	if correlationID := strings.TrimSpace(facts.opts.CorrelationID); correlationID != "" {
		if id := readCorrelationNativeID(facts.opts.Home, correlationID, facts.opts.Provider); id != "" {
			return id
		}
	}
	// Non-tmux runs and launch-arg resumes know their native session identity
	// explicitly; never infer one by project directory or recency.
	if id := strings.TrimSpace(facts.opts.NativeID); validExplicitNativeID(id) {
		return id
	}
	return resumeSessionIDFromArgs(facts.opts.Provider, facts.opts.Arguments)
}

func readCorrelationNativeID(home, correlationID, provider string) string {
	home = strings.TrimSpace(home)
	correlationID = strings.TrimSpace(correlationID)
	if home == "" || correlationID == "" {
		return ""
	}
	path := filepath.Join(home, "run", "provider-session-correlations", fmt.Sprintf("%x", sha256.Sum256([]byte(correlationID)))+".json")
	raw, err := regularnativefile.ReadLimited(path, 64<<10)
	if err != nil {
		return ""
	}
	var doc struct {
		Key string `json:"key"`
	}
	if json.Unmarshal(raw, &doc) != nil || doc.Key == "" {
		return ""
	}
	var session struct {
		Provider  string `json:"provider"`
		SessionID string `json:"sessionId"`
	}
	if json.Unmarshal([]byte(doc.Key), &session) != nil {
		return ""
	}
	if session.Provider != "" && provider != "" && !strings.EqualFold(strings.TrimSpace(session.Provider), strings.TrimSpace(provider)) {
		return ""
	}
	id := strings.TrimSpace(session.SessionID)
	if !validExplicitNativeID(id) {
		return ""
	}
	return id
}

// prepareNonTmuxTitleCorrelation injects a correlation field into the existing
// AIH_SESSION_INTENT variable so provider hooks echo it to the server. The server
// then persists correlationId -> session identity, giving non-tmux title loops an
// exact nativeID binding without new environment variable names. Process-local:
// restored when the launch exits.
func prepareNonTmuxTitleCorrelation() (string, func()) {
	prev, hadPrev := os.LookupEnv(providersessionhook.SessionIntentEnv)
	correlationID := strings.TrimSpace(sessionIntentQueryField(prev, "correlation"))
	created := false
	if correlationID == "" {
		correlationID = newLaunchToken()
		created = correlationID != ""
	}
	if correlationID == "" {
		return "", func() {}
	}
	if created {
		updated := setSessionIntentQueryField(prev, "correlation", correlationID)
		_ = os.Setenv(providersessionhook.SessionIntentEnv, updated)
	}
	return correlationID, func() {
		if created {
			if hadPrev {
				_ = os.Setenv(providersessionhook.SessionIntentEnv, prev)
			} else {
				_ = os.Unsetenv(providersessionhook.SessionIntentEnv)
			}
		}
	}
}

func sessionIntentQueryField(raw, key string) string {
	for _, part := range strings.Split(raw, ",") {
		name, value, ok := strings.Cut(part, "=")
		if !ok || strings.TrimSpace(name) != key {
			continue
		}
		if decoded, err := url.QueryUnescape(value); err == nil {
			return decoded
		}
		return value
	}
	return ""
}

func setSessionIntentQueryField(raw, key, value string) string {
	parts := make([]string, 0, 8)
	for _, part := range strings.Split(raw, ",") {
		name, _, _ := strings.Cut(part, "=")
		if part != "" && strings.TrimSpace(name) != key {
			parts = append(parts, part)
		}
	}
	if value != "" {
		parts = append(parts, key+"="+url.QueryEscape(value))
	}
	return strings.Join(parts, ",")
}

func validExplicitNativeID(value string) bool {
	value = strings.TrimSpace(value)
	if len(value) < 8 || strings.HasPrefix(value, "-") {
		return false
	}
	for _, r := range value {
		if r <= 0x20 || r == 0x7f || r == '/' || r == '\\' {
			return false
		}
	}
	return true
}

// resumeSessionIDFromArgs matches the provider manifest's Resume.WithID argv
// template against the final launch arguments (for example ["--resume","{sessionId}"]
// or ["resume","{sessionId}"]) to recover an explicit resume session ID.
func resumeSessionIDFromArgs(providerID string, args []string) string {
	definition, ok := lookupProviderDefinition(strings.ToLower(strings.TrimSpace(providerID)))
	if !ok || definition.NativeBoundary == nil || definition.NativeBoundary.Sessions.Resume == nil {
		return ""
	}
	withID := definition.NativeBoundary.Sessions.Resume.WithID
	if len(withID) == 0 {
		return ""
	}
	if len(withID) == 1 {
		pre, suf, hasSlot := strings.Cut(withID[0], "{sessionId}")
		if !hasSlot {
			return ""
		}
		for _, token := range args {
			if len(token) > len(pre)+len(suf) && strings.HasPrefix(token, pre) && strings.HasSuffix(token, suf) {
				if candidate := token[len(pre) : len(token)-len(suf)]; validExplicitNativeID(candidate) {
					return candidate
				}
			}
		}
		return ""
	}
	if withID[len(withID)-1] != "{sessionId}" {
		return ""
	}
	literals := withID[:len(withID)-1]
	for i := 0; i+len(literals) < len(args); i++ {
		matched := true
		for j, lit := range literals {
			if args[i+j] != lit {
				matched = false
				break
			}
		}
		if !matched {
			continue
		}
		if candidate := strings.TrimSpace(args[i+len(literals)]); validExplicitNativeID(candidate) {
			return candidate
		}
	}
	// Also accept --flag=<id> when the template is ["--flag", "{sessionId}"].
	if len(literals) == 1 && strings.HasPrefix(literals[0], "-") {
		flagEq := literals[0] + "="
		for _, token := range args {
			if strings.HasPrefix(token, flagEq) {
				if candidate := strings.TrimSpace(strings.TrimPrefix(token, flagEq)); validExplicitNativeID(candidate) {
					return candidate
				}
			}
		}
	}
	return ""
}

func (facts *providerTitleFacts) readPaneTitle(ctx context.Context, now time.Time) string {
	if !facts.paneTitleAt.IsZero() && now.Sub(facts.paneTitleAt) < titlePaneInterval {
		return facts.paneTitle
	}
	facts.paneTitleAt = now
	socket := strings.TrimSpace(facts.opts.Socket)
	session := strings.TrimSpace(facts.opts.Session)
	if socket == "" || session == "" {
		facts.paneTitle = ""
		return ""
	}
	commandCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	// display-message needs a pane target; list-panes accepts the session target
	// and returns the same provider-written title.
	command := exec.CommandContext(commandCtx, "tmux", "-L", socket, "list-panes", "-t", "="+session, "-F", "#{pane_title}")
	output, err := command.Output()
	if err != nil {
		facts.paneTitle = ""
		return ""
	}
	title, _, _ := strings.Cut(string(output), "\n")
	facts.paneTitle = strings.TrimSpace(title)
	return facts.paneTitle
}

func (facts *providerTitleFacts) readState(ctx context.Context, now time.Time, provider, nativeID string, force bool) sessionevents.SessionState {
	if !force && !facts.stateAt.IsZero() && now.Sub(facts.stateAt) < titleStateInterval {
		return facts.state
	}
	facts.stateAt = now
	facts.state = sessionevents.SessionState{}
	if provider == "" || nativeID == "" {
		return facts.state
	}
	dir := filepath.Join(filepath.Clean(facts.opts.Home), "run", "provider-session-state")
	// Hook events are frequent (every tool call); the state snapshot is keyed
	// by (provider, sessionId, projectPath, projectDirName), so read the exact
	// file first and only fall back to a directory scan when the key misses.
	projectPaths := []string{strings.TrimSpace(facts.opts.ProjectPath)}
	if resolved, err := filepath.EvalSymlinks(projectPaths[0]); err == nil && resolved != projectPaths[0] {
		projectPaths = append(projectPaths, resolved)
	}
	projectPaths = append(projectPaths, "")
	stateCtx, cancel := context.WithTimeout(ctx, 600*time.Millisecond)
	defer cancel()
	var bestHit sessionevents.SessionState
	hasHit := false
	for _, projectPath := range projectPaths {
		if stateCtx.Err() != nil {
			return facts.state
		}
		path := sessionevents.StateFilePath(facts.opts.Home, sessionevents.StateSession{
			Provider:    provider,
			SessionID:   nativeID,
			ProjectPath: projectPath,
		})
		if path == "" {
			continue
		}
		if state, ok := readTitleStateFile(path, provider, nativeID); ok {
			if !hasHit || betterTitleState(state, bestHit) {
				bestHit = state
				hasHit = true
			}
		}
	}
	if hasHit {
		facts.state = bestHit
		return facts.state
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return facts.state
	}
	var best sessionevents.SessionState
	hasBest := false
	for _, entry := range entries {
		if stateCtx.Err() != nil {
			return facts.state
		}
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		if state, ok := readTitleStateFile(filepath.Join(dir, entry.Name()), provider, nativeID); ok {
			if !hasBest || betterTitleState(state, best) {
				best, hasBest = state, true
			}
		}
	}
	facts.state = best
	return facts.state
}

// readActivity derives the provider's current in-turn activity from the tail of
// the native transcript. Throttled so frequent hook events never re-read the
// transcript file more than once per interval.
func (facts *providerTitleFacts) readActivity(ctx context.Context, now time.Time, provider, nativeID string) sessionread.Activity {
	if provider == "" || nativeID == "" {
		return sessionread.Activity{}
	}
	key := provider + "|" + nativeID
	if key == facts.activityKey && !facts.activityAt.IsZero() && now.Sub(facts.activityAt) < titleActivityInterval {
		return facts.activity
	}
	activityCtx, cancel := context.WithTimeout(ctx, 700*time.Millisecond)
	activity := sessionread.ReadActivity(activityCtx, sessionread.Options{
		AIHomeDir:   facts.opts.Home,
		HostHomeDir: facts.opts.HostHome,
		AccountRef:  facts.opts.AccountRef,
	}, provider, nativeID, "")
	cancel()
	facts.activityKey = key
	facts.activityAt = now
	facts.activity = activity
	return activity
}

func betterTitleState(candidate, current sessionevents.SessionState) bool {
	candHasTurn := strings.TrimSpace(candidate.TurnState) != ""
	currHasTurn := strings.TrimSpace(current.TurnState) != ""
	if candHasTurn != currHasTurn {
		return candHasTurn
	}
	return candidate.LastEventAt >= current.LastEventAt
}

func readTitleStateFile(path, provider, nativeID string) (sessionevents.SessionState, bool) {
	raw, err := regularnativefile.ReadLimited(path, 1<<20)
	if err != nil {
		return sessionevents.SessionState{}, false
	}
	var state sessionevents.SessionState
	if json.Unmarshal(raw, &state) != nil || state.Version != sessionevents.StateVersion {
		return sessionevents.SessionState{}, false
	}
	if strings.ToLower(strings.TrimSpace(state.Session.Provider)) != provider ||
		strings.TrimSpace(state.Session.SessionID) != nativeID {
		return sessionevents.SessionState{}, false
	}
	if sessionevents.IsNonTurnIdleSnapshot(state.TurnState, state.LastEvent) {
		state.TurnState = ""
	}
	return state, true
}

// readSubagentsRunning combines hook lifecycle tracking from the session
// state snapshot with direct on-disk subagent transcript inspection. Taking
// the larger of the two avoids double counting a subagent seen by both.
func (facts *providerTitleFacts) readSubagentsRunning(ctx context.Context, now time.Time, provider, nativeID string, state sessionevents.SessionState, accountRef string, force bool) int {
	hookCount := 0
	nowMs := now.UnixMilli()
	for _, ts := range state.ActiveSubagents {
		if ts > 0 && (nowMs <= ts || nowMs-ts <= 15*60*1000) {
			hookCount++
		}
	}
	if nativeID == "" {
		return hookCount
	}
	key := provider + "|" + nativeID + "|" + strings.TrimSpace(accountRef)
	if !force && key == facts.subagentsKey && !facts.subagentsAt.IsZero() && now.Sub(facts.subagentsAt) < titleSubagentInterval {
		if hookCount > facts.subagentsCount {
			return hookCount
		}
		return facts.subagentsCount
	}
	subCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	diskCount := sessionread.ActiveSubagentCount(subCtx, sessionread.Options{
		AIHomeDir:   facts.opts.Home,
		HostHomeDir: facts.opts.HostHome,
		AccountRef:  accountRef,
	}, provider, nativeID, now)
	cancel()
	facts.subagentsKey = key
	facts.subagentsAt = now
	if hookCount > diskCount {
		facts.subagentsCount = hookCount
	} else {
		facts.subagentsCount = diskCount
	}
	return facts.subagentsCount
}

func (facts *providerTitleFacts) readUsage(ctx context.Context, now time.Time, accountRef string) terminaltitle.UsageSnapshot {
	if !facts.usageAt.IsZero() && now.Sub(facts.usageAt) < titleUsageInterval {
		return facts.usage
	}
	facts.usageAt = now
	snapshot, err := terminaltitle.ReadUsageSnapshot(ctx, facts.opts.Home, accountRef)
	if err == nil {
		facts.usage = snapshot
	}
	return facts.usage
}

// invalidateNativeTitle forces the next context build to re-read the native
// session store. The last good title stays in nativeTitle so a slow or empty
// transient read never blanks out a title already on screen.
func (facts *providerTitleFacts) invalidateNativeTitle() {
	facts.nativeTitleAt = time.Time{}
}

// readNativeTitle covers providers whose TUI does not publish an OSC title
// (or whose pane title is currently noise). Only runs while pane title is
// noise; a non-empty result is cached briefly and an empty result never wipes
// an already known title for the same native session.
func (facts *providerTitleFacts) readNativeTitle(ctx context.Context, now time.Time, provider, nativeID string) string {
	if facts.nativeTitleID != nativeID {
		facts.nativeTitleID = nativeID
		facts.nativeTitle = ""
		facts.nativeTitleAt = time.Time{}
	}
	ttl := titleNativeInterval
	if facts.nativeTitle == "" {
		ttl = titleNativeRetryInterval
	}
	if !facts.nativeTitleAt.IsZero() && now.Sub(facts.nativeTitleAt) < ttl {
		return facts.nativeTitle
	}
	facts.nativeTitleAt = now
	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	project := ""
	if strings.TrimSpace(facts.opts.ProjectPath) != "" {
		project = filepath.Base(filepath.Clean(facts.opts.ProjectPath))
	}
	title := strings.TrimSpace(sessionread.SessionTitleByID(readCtx, sessionread.Options{
		AIHomeDir:   facts.opts.Home,
		HostHomeDir: facts.opts.HostHome,
		AccountRef:  facts.opts.AccountRef,
	}, provider, nativeID))
	if strings.EqualFold(title, "Warmup") {
		title = ""
	}
	if normalized := terminaltitle.NormalizeObservedTitle(title, facts.hostname, project); normalized != "" {
		facts.nativeTitle = normalized
	}
	return facts.nativeTitle
}

type routeObservation struct {
	AccountRef string `json:"accountRef"`
	AccountID  string `json:"accountId"`
	Model      string `json:"model"`
	At         int64  `json:"at"`
}

func (route *routeObservation) displayAccount() string {
	if route == nil {
		return ""
	}
	if id := strings.TrimSpace(route.AccountID); id != "" {
		return id
	}
	ref := strings.TrimSpace(route.AccountRef)
	if len(ref) > 6 {
		return ref[len(ref)-6:]
	}
	return ref
}

func (facts *providerTitleFacts) readRoute(ctx context.Context, nativeID string) *routeObservation {
	if ctx.Err() != nil || strings.TrimSpace(nativeID) == "" {
		return nil
	}
	path := filepath.Join(filepath.Clean(facts.opts.Home), "run", "route-observation", nativeID+".json")
	raw, err := regularnativefile.ReadLimited(path, 64<<10)
	if err != nil {
		return nil
	}
	var route routeObservation
	if json.Unmarshal(raw, &route) != nil || route.At <= 0 {
		return nil
	}
	if time.Now().UnixMilli()-route.At > 30*60*1000 {
		return nil
	}
	return &route
}

func stateQuestion(state sessionevents.SessionState) string {
	if state.Question == nil {
		return ""
	}
	return strings.TrimSpace(state.Question.Question)
}

func stateError(state sessionevents.SessionState) string {
	if state.Error == nil {
		return ""
	}
	return strings.TrimSpace(state.Error.Message)
}

func stateRetryAttempt(state sessionevents.SessionState) int {
	if state.Retry == nil {
		return 0
	}
	value, _ := state.Retry["attempt"].(float64)
	return int(value)
}

func stateRetryMax(state sessionevents.SessionState) int {
	if state.Retry == nil {
		return 0
	}
	value, _ := state.Retry["maxAttempts"].(float64)
	return int(value)
}

func stateContextPct(state sessionevents.SessionState) *float64 {
	if state.Statusline == nil {
		return nil
	}
	value, ok := state.Statusline["contextPct"].(float64)
	if !ok {
		return nil
	}
	return &value
}

func stateTokens(state sessionevents.SessionState) int64 {
	if state.Statusline == nil {
		return 0
	}
	value, _ := state.Statusline["tokens"].(float64)
	return int64(value)
}

var (
	titleHashTail    = regexp.MustCompile(`-[a-z0-9]{6,}$`)
	titleHashSegment = regexp.MustCompile(`-[a-z0-9]{6}$`)
	titleMachineTail = regexp.MustCompile(`-[a-z0-9]{1,9}$`)
)

// humanizeTmuxSession recovers the project name from the managed session name.
func humanizeTmuxSession(value string) string {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "s-") {
		return terminaltitle.Clean(raw[2:], terminaltitle.SessionLabelRunes)
	}
	if !strings.HasPrefix(raw, "p-") {
		return ""
	}
	body := raw[2:]
	if titleHashTail.MatchString(body) {
		body = strings.TrimSuffix(body, titleHashTail.FindString(body))
		return terminaltitle.Clean(body, terminaltitle.SessionLabelRunes)
	}
	for !titleHashSegment.MatchString(body) {
		stripped := titleMachineTail.ReplaceAllString(body, "")
		if stripped == "" || stripped == body {
			break
		}
		body = stripped
	}
	project := titleHashSegment.ReplaceAllString(body, "")
	return terminaltitle.Clean(project, terminaltitle.SessionLabelRunes)
}

func titleShortID(value string) string {
	text := strings.TrimSpace(value)
	cleaned := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return r
		}
		return -1
	}, text)
	if len(cleaned) > 6 {
		cleaned = cleaned[:6]
	}
	return cleaned
}

func modelFromArgs(arguments []string) string {
	for index := 0; index < len(arguments); index++ {
		token := strings.TrimSpace(arguments[index])
		if token == "" {
			continue
		}
		if strings.HasPrefix(token, "--model=") {
			return terminaltitle.Clean(token[len("--model="):], 48)
		}
		if strings.HasPrefix(token, "-m=") {
			return terminaltitle.Clean(token[len("-m="):], 48)
		}
		if token == "--model" || token == "-m" {
			if index+1 < len(arguments) {
				value := strings.TrimSpace(arguments[index+1])
				if value != "" && !strings.HasPrefix(value, "-") {
					return terminaltitle.Clean(value, 48)
				}
			}
		}
	}
	return ""
}

func titleFirstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func localHostname() string {
	name, err := os.Hostname()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(name)
}
