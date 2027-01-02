package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/core/harnesses"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/host/sessioninventory"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/platform"
	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
	"github.com/madou1217/ai_home/internal/runtime/terminaltitle"
	"github.com/madou1217/ai_home/internal/runtime/tmuxstatus"
	"github.com/madou1217/ai_home/internal/sessionscan/sessionread"
)

// tmuxStatusCommand is the internal on-demand renderer entry (manual inspection).
const tmuxStatusCommand = "__tmux-status"

var safeStatusPartPattern = regexp.MustCompile("^[A-Za-z0-9._-]{1,160}$")

// managedTmuxStatusArgs appends session-local statusline tmux commands to the
// new-session command queue (each entry starts with ";" separator semantics
// handled by tmux CLI).
func managedTmuxStatusArgs(ctx context.Context, runtime commandRuntime, exe, aiHomeDir, socket, name, cwd string) []string {
	dbPath, err := appstate.DatabasePath(aiHomeDir)
	if err != nil {
		return nil
	}
	loadCtx, cancel := context.WithTimeout(ctx, 600*time.Millisecond)
	cfg, loadErr := tmuxstatus.Load(loadCtx, dbPath)
	cancel()
	if loadErr != nil {
		cfg = tmuxstatus.DefaultConfig()
	}
	windowLabel := ""
	if strings.TrimSpace(cwd) != "" {
		windowLabel = filepath.Base(filepath.Clean(cwd))
	}
	args := tmuxstatus.SessionOptionArgs(cfg, name, windowLabel)
	if cfg.Enabled {
		args = append(args, tmuxstatus.CopyBindingArgs(socket, exe, resolveStatusTmuxPath())...)
		// Initial content rendered at launch; the pane's resident ticker replaces it
		// with live data within milliseconds and keeps pushing on every real change.
		initCtx, initCancel := context.WithTimeout(ctx, 500*time.Millisecond)
		left, right, _ := computeStatusStrings(initCtx, aiHomeDir, socket, name, dbPath, cfg, time.Now(), tmuxstatus.Cache{})
		initCancel()
		args = append(args, tmuxstatus.ContentOptionArgs(name, left, right, true, true)...)
	}
	return args
}

func runTmuxStatus(args []string) int {
	if len(args) != 4 {
		return 0
	}
	side, home, socket, session := args[0], strings.TrimSpace(args[1]), strings.TrimSpace(args[2]), strings.TrimSpace(args[3])
	if (side != "left" && side != "right") || home == "" ||
		!safeStatusPartPattern.MatchString(socket) || !safeStatusPartPattern.MatchString(session) {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1800*time.Millisecond)
	defer cancel()
	dbPath, err := appstate.DatabasePath(home)
	if err != nil {
		return 0
	}
	cached, _ := tmuxstatus.ReadCache(home, socket, session)
	cfg, _ := tmuxstatus.Load(ctx, dbPath)
	if !cfg.Enabled {
		return 0
	}
	left, right, cache := computeStatusStrings(ctx, home, socket, session, dbPath, cfg, time.Now(), cached)
	cache.Left, cache.Right = left, right
	_ = tmuxstatus.WriteCache(home, socket, session, cache)
	writeStatusStdout(cachedSide(side, cache))
	return 0
}

// computeStatusStrings collects facts and renders both sides with shared fact
// caches (account id, usage, native title) carried in prev -> returned cache.
func computeStatusStrings(ctx context.Context, home, socket, session, dbPath string, cfg tmuxstatus.Config, now time.Time, prev tmuxstatus.Cache) (string, string, tmuxstatus.Cache) {
	data, cache := collectStatusData(ctx, home, socket, session, dbPath, now, prev)
	left, right := renderStatusData(ctx, cfg, data)
	cache.ConfigKey = statusConfigKey(cfg)
	cache.RenderedAtMs = now.UnixMilli()
	cache.Left, cache.Right = left, right
	return left, right, cache
}

func renderStatusData(ctx context.Context, cfg tmuxstatus.Config, data tmuxstatus.Data) (string, string) {
	if cfg.Type == tmuxstatus.TypeCommand && strings.TrimSpace(cfg.Command) != "" {
		cmdCtx, cmdCancel := context.WithTimeout(ctx, 1200*time.Millisecond)
		cl, cr, cmdErr := tmuxstatus.RunCommand(cmdCtx, cfg.Command, data)
		cmdCancel()
		return tmuxstatus.Render(cfg, data, cl, cr, cmdErr != nil)
	}
	return tmuxstatus.Render(cfg, data, "", "", false)
}

// startTmuxPaneStatusTicker runs inside the resident aih __tmux-pane process, so
// it lives exactly as long as the tmux session itself (survives client detach and
// 'aih ss' reattach where no outer aih process stays alive). It only invokes tmux
// when a rendered value actually changed — zero redundant writes or flicker.
func startTmuxPaneStatusTicker(home, socket, session string) func() {
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		interval := 3 * time.Second
		var cache tmuxstatus.Cache
		var data tmuxstatus.Data
		var cfg tmuxstatus.Config
		var lastLeft, lastRight, lastStyle string
		var lastPlainLeft, lastPlainRight string
		var lastEnabled, initialized, haveData bool
		frame := 0
		var animTicker *time.Ticker
		var animC <-chan time.Time
		stopAnim := func() {
			if animTicker != nil {
				animTicker.Stop()
				animTicker = nil
				animC = nil
			}
		}
		startAnim := func() {
			if animTicker == nil {
				animTicker = time.NewTicker(terminaltitle.SpinnerInterval)
				animC = animTicker.C
			}
		}
		target := "=" + session + ":"

		pushStatus := func(cfg tmuxstatus.Config, left, right string, persist bool) bool {
			style := tmuxstatus.StatusStyle(cfg)
			// While the user is selecting status text the mouse helper owns
			// status-left/right; keep the raw mirror fresh and defer the visible
			// push until the selection is released.
			selectionActive := false
			if !initialized || left != lastLeft || right != lastRight {
				selectionActive = tmuxStatusSelectionActive(socket, target)
			}
			push := make([]string, 0, 48)
			add := func(key, value string) {
				push = append(push, ";", "set-option", "-t", target, key, value)
			}
			if !initialized || !lastEnabled {
				add("status", "on")
			}
			if !initialized || !lastEnabled || style != lastStyle {
				add("status-style", style)
			}
			if !initialized || left != lastLeft {
				if selectionActive {
					add("@aih_status_left_raw", left)
				} else {
					add("status-left", left)
					add("@aih_status_left_raw", left)
				}
			}
			if !initialized || right != lastRight {
				if selectionActive {
					add("@aih_status_right_raw", right)
				} else {
					add("status-right", right)
					add("@aih_status_right_raw", right)
				}
			}
			plainLeft, plainRight := tmuxstatus.PlainText(left), tmuxstatus.PlainText(right)
			if !initialized || plainLeft != lastPlainLeft {
				add("@aih_status_left", plainLeft)
			}
			if !initialized || plainRight != lastPlainRight {
				add("@aih_status_right", plainRight)
			}
			if len(push) == 0 {
				return true
			}
			if !pushTmuxStatusArgs(socket, push) {
				return false
			}
			if !selectionActive {
				lastLeft, lastRight = left, right
			}
			lastStyle = style
			lastPlainLeft, lastPlainRight = plainLeft, plainRight
			lastEnabled, initialized = true, true
			if persist {
				cache.Left, cache.Right = left, right
				_ = tmuxstatus.WriteCache(home, socket, session, cache)
			}
			return true
		}

		runDataTick := func() {
			defer func() { _ = recover() }()
			tickCtx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
			defer cancel()
			dbPath, err := appstate.DatabasePath(home)
			if err != nil {
				return
			}
			loaded, loadErr := tmuxstatus.Load(tickCtx, dbPath)
			if loadErr != nil {
				loaded = tmuxstatus.DefaultConfig()
			}
			sec := loaded.Interval
			if sec < 1 {
				sec = 3
			}
			if sec > 60 {
				sec = 60
			}
			interval = time.Duration(sec) * time.Second
			if !loaded.Enabled {
				stopAnim()
				haveData = false
				if !initialized || lastEnabled {
					if pushTmuxStatusArgs(socket, []string{";", "set-option", "-t", target, "status", "off"}) {
						lastEnabled = false
						initialized = true
						lastLeft, lastRight = "", ""
						lastPlainLeft, lastPlainRight = "", ""
					}
				}
				return
			}
			cfg = loaded
			now := time.Now()
			nextData, nextCache := collectStatusData(tickCtx, home, socket, session, dbPath, now, cache)
			cache = nextCache
			cache.ConfigKey = statusConfigKey(cfg)
			cache.RenderedAtMs = now.UnixMilli()
			if !nextData.Animating() {
				frame = 0
				stopAnim()
			} else {
				if !haveData || nextData.Activity != data.Activity || nextData.ActivityKind != data.ActivityKind {
					frame = 0
				}
				if statusAnimationEnabled(cfg, nextData) {
					startAnim()
				} else {
					stopAnim()
				}
			}
			nextData.Frame = frame
			left, right := renderStatusData(tickCtx, cfg, nextData)
			cache.Left, cache.Right = left, right
			data = nextData
			haveData = true
			_ = pushStatus(cfg, left, right, true)
		}

		runAnimTick := func() {
			defer func() { _ = recover() }()
			if !haveData || animTicker == nil {
				return
			}
			frame++
			data.Frame = frame
			data.Now = time.Now()
			left, right := tmuxstatus.Render(cfg, data, "", "", false)
			_ = pushStatus(cfg, left, right, false)
		}

		for {
			runDataTick()
			timer := time.NewTimer(interval)
			for {
				select {
				case <-stop:
					timer.Stop()
					stopAnim()
					return
				case <-animC:
					runAnimTick()
				case <-timer.C:
					goto nextDataTick
				}
			}
		nextDataTick:
		}
	}()
	return func() {
		close(stop)
		<-done
	}
}

func statusAnimationEnabled(cfg tmuxstatus.Config, data tmuxstatus.Data) bool {
	if cfg.Type == tmuxstatus.TypeCommand && strings.TrimSpace(cfg.Command) != "" {
		return false
	}
	// Detached sessions do not display the statusline; keep facts fresh on the
	// normal interval, but skip 120ms tmux pushes until a client attaches.
	return data.AttachedClients > 0 && data.Animating()
}

// tmuxStatusSelectionActive reports whether a fresh statusline selection is
// being dragged. Stale markers (for example a missed mouse-up) are ignored so
// the ticker never stops updating the statusline.
func tmuxStatusSelectionActive(socket, target string) bool {
	runCtx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(runCtx, resolveStatusTmuxPath(), "-L", socket, "show-options", "-t", target, "-qv", "@aih_status_sel").Output()
	if err != nil {
		return false
	}
	parts := strings.Split(strings.TrimSpace(string(out)), ":")
	if len(parts) != 4 {
		return false
	}
	age, ok := selectionTokenAge(strings.TrimSpace(parts[3]), time.Now())
	return ok && age >= 0 && age < 15*time.Second
}

func pushTmuxStatusArgs(socket string, extraArgs []string) bool {
	runCtx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	args := append([]string{"-L", socket}, extraArgs...)
	return exec.CommandContext(runCtx, resolveStatusTmuxPath(), args...).Run() == nil
}

func writeStatusStdout(text string) {
	_, _ = io.WriteString(os.Stdout, text)
}

func cachedSide(side string, c tmuxstatus.Cache) string {
	if side == "left" {
		return c.Left
	}
	return c.Right
}

func statusConfigKey(cfg tmuxstatus.Config) string {
	return fmt.Sprintf("%t|%d|%s|%s|%s|%s|%s", cfg.Enabled, cfg.Interval, cfg.Theme, cfg.Left, cfg.Right, cfg.Type, cfg.Command)
}

func collectStatusData(ctx context.Context, home, socket, session, dbPath string, now time.Time, cache tmuxstatus.Cache) (tmuxstatus.Data, tmuxstatus.Cache) {
	nowMs := now.UnixMilli()
	data := tmuxstatus.Data{
		Now:         now,
		TmuxSession: session,
		TmuxSocket:  socket,
	}

	registry, regErr := persistent.NewRegistry(filepath.Join(home, "run"))
	var entry persistent.Entry
	entryFound := false
	if regErr == nil {
		entry, entryFound, _ = registry.Get(ctx, socket, session)
	}

	paneTitle, paneCWD, panePID, attachedClients := queryStatusPaneInfo(ctx, socket, session)
	data.AttachedClients = attachedClients
	launchAccountRef := ""
	if entryFound {
		data.Provider = entry.Provider
		launchAccountRef = strings.TrimSpace(entry.AccountRef)
		data.AccountRef = launchAccountRef
		if currentRef := strings.TrimSpace(entry.CurrentAccountRef); currentRef != "" {
			// Display and usage follow the live runtime account after a switch,
			// matching the push-updated terminal title.
			data.AccountRef = currentRef
		}
		data.Gateway = entry.Gateway
		data.CWD = entry.CWD
		data.NativeID = strings.TrimSpace(entry.NativeID)
		data.CreatedAt = entry.CreatedAt
		data.AccountProvider = cache.AccountProvider
	} else {
		data.Provider = strings.TrimPrefix(socket, "aih-tmux-")
	}
	if data.CWD == "" {
		data.CWD = paneCWD
	}

	// Live session id from the pane's verified harness child process endpoint
	// (/api/v1/sessions/live follows /clear, /new and /resume; PID file sessionId does
	// not because CodeBuddy's syncSessionId is one-shot). Process tree discovery is
	// cached while the same child PID stays alive; HTTP is one fast loopback GET.
	cacheFreshTree := cache.HarnessPanePID == panePID && cache.HarnessPID > 0 &&
		platform.ProcessAlive(cache.HarnessPID) &&
		nowMs-cache.HarnessTreeAtMs >= 0 && nowMs-cache.HarnessTreeAtMs < 20000
	if panePID <= 0 || !platform.ProcessAlive(panePID) {
		cacheFreshTree = false
	}
	if !cacheFreshTree {
		hCtx, hCancel := context.WithTimeout(ctx, 250*time.Millisecond)
		proc, ok := sessioninventory.ResolvePaneHarnessProcess(hCtx, home, statusHostHome(), data.Provider, launchAccountRef, socket, session, panePID)
		hCancel()
		cache.HarnessTreeAtMs = nowMs
		cache.HarnessPanePID = panePID
		if ok {
			cache.HarnessPID = proc.PID
			cache.HarnessURL = proc.EndpointURL
			cache.HarnessPidFileSessID = proc.SessionID
		} else {
			cache.HarnessPID = 0
			cache.HarnessURL = ""
			cache.HarnessPidFileSessID = ""
		}
	}
	resolvedID := ""
	if cache.HarnessURL != "" && cache.HarnessPID > 0 && platform.ProcessAlive(cache.HarnessPID) {
		lCtx, lCancel := context.WithTimeout(ctx, 550*time.Millisecond)
		resolvedID = sessioninventory.FetchHarnessLiveSessionID(lCtx, cache.HarnessURL)
		lCancel()
	}
	if resolvedID == "" {
		resolvedID = cache.HarnessPidFileSessID
	}
	if resolvedID != "" && resolvedID != data.NativeID {
		data.NativeID = resolvedID
		if entryFound && registry != nil {
			bCtx, bCancel := context.WithTimeout(ctx, 300*time.Millisecond)
			_ = registry.BindNativeID(bCtx, socket, session, resolvedID)
			bCancel()
		}
	}

	if data.Project == "" && data.CWD != "" {
		data.Project = filepath.Base(filepath.Clean(data.CWD))
	}
	if h, external := harnesses.Get(data.Provider); external {
		data.Harness = h.ID
	}
	data.ProviderLabel = terminaltitle.ProviderLabel(data.Provider)
	data.NativeID = strings.TrimSpace(data.NativeID)

	// Account numeric CLI id + owning provider (cached per account_ref for 60s).
	prevDisplayAccountRef := cache.AccountRef
	if data.AccountRef != "" {
		cacheFresh := cache.AccountRef == data.AccountRef && nowMs-cache.AccountAtMs < 60000
		if cacheFresh {
			data.CLIID = cache.CLIID
			data.AccountProvider = cache.AccountProvider
		} else {
			qCtx, qCancel := context.WithTimeout(ctx, 350*time.Millisecond)
			cliID, ownerProvider, ok, _ := appstate.LookupAccountCLIIdentity(qCtx, dbPath, data.AccountRef)
			qCancel()
			if ok {
				data.CLIID = strconv.FormatInt(cliID, 10)
				data.AccountProvider = ownerProvider
			}
			cache.AccountRef = data.AccountRef
			cache.CLIID = data.CLIID
			cache.AccountProvider = data.AccountProvider
			cache.AccountAtMs = nowMs
		}
	} else {
		cache.AccountRef = ""
		cache.CLIID = ""
		cache.AccountAtMs = nowMs
	}
	if prevDisplayAccountRef != cache.AccountRef {
		// Account changed: refresh usage bar immediately for the new account.
		cache.UsageAtMs = 0
	}

	// Gateway pool sessions show the currently routed account's numeric id once known.
	routeID := ""
	facts := &providerTitleFacts{opts: providerTitleOptions{
		Home:        home,
		HostHome:    statusHostHome(),
		Socket:      socket,
		Session:     session,
		Provider:    data.Provider,
		ProjectPath: data.CWD,
	}}
	if data.Gateway && data.NativeID != "" {
		if route := facts.readRoute(ctx, data.NativeID); route != nil {
			routeID = strings.TrimSpace(route.AccountID)
		}
	}
	data.RouteCLIID = routeID

	// Session state (turn state, question, retry, context%, tokens) from hook snapshots.
	providerLower := strings.ToLower(strings.TrimSpace(data.Provider))
	state := facts.readState(ctx, now, providerLower, data.NativeID, false)
	if state.LastEventAt == 0 && providers.IsCodeBuddyFamilyProvider(providerLower) && providerLower != "codebuddy" {
		state = facts.readState(ctx, now, "codebuddy", data.NativeID, true)
	}
	data.TurnState = state.TurnState
	data.Question = stateQuestion(state)
	data.ErrorMessage = stateError(state)
	data.RetryAttempt = stateRetryAttempt(state)
	data.RetryMax = stateRetryMax(state)
	data.ContextPct = stateContextPct(state)
	if data.ContextPct == nil {
		data.ContextPct = statusNumberPtr(state.Statusline, "context_pct")
	}
	data.Tokens = stateTokens(state)
	data.SubagentsRunning = statusSubagentsRunning(ctx, home, &cache, providerLower, data.NativeID, data.AccountRef, state, now)

	data.Model = modelFromArgs(entryForwardArgs(entryFound, entry))
	if data.Model == "" {
		data.Model = modelFromStatusline(state.Statusline)
	}

	// Session title: live pane title first, bounded+cached native transcript title fallback.
	realTitle := terminaltitle.NormalizeObservedTitle(paneTitle, localHostname(), data.Project)
	if realTitle == "" && data.NativeID != "" {
		if cache.NativeTitleID != data.NativeID {
			cache.NativeTitleID = data.NativeID
			cache.NativeTitle = ""
			cache.NativeTitleAtMs = 0
		}
		if cache.NativeTitleAtMs != 0 && nowMs-cache.NativeTitleAtMs < 20000 {
			realTitle = cache.NativeTitle
		} else {
			looked := lookupStatusNativeTitle(ctx, home, statusHostHome(), data.Provider, data.NativeID, 900*time.Millisecond)
			if looked != "" {
				cache.NativeTitle = looked
				cache.NativeTitleAtMs = nowMs
			} else if cache.NativeTitle != "" {
				// Transient lookup miss: keep last good title and retry after 20s.
				cache.NativeTitleAtMs = nowMs
			} else {
				// Still untitled (e.g. brand-new session): retry next status tick.
				cache.NativeTitleAtMs = 0
			}
			realTitle = cache.NativeTitle
		}
	}
	data.SessionTitle = realTitle

	if data.NativeID != "" {
		aCtx, aCancel := context.WithTimeout(ctx, 500*time.Millisecond)
		activity := sessionread.ReadActivity(aCtx, sessionread.Options{
			AIHomeDir:   home,
			HostHomeDir: statusHostHome(),
			AccountRef:  data.AccountRef,
		}, data.Provider, data.NativeID, "")
		aCancel()
		reconciled := reconcileTitleState(state, activity, time.Now())
		if reconciled.TurnState != data.TurnState || reconciled.Error != state.Error {
			state = reconciled
			data.TurnState = state.TurnState
			data.ErrorMessage = stateError(state)
		}
		if !activity.Active {
			activity = sessionread.WorkingFallbackActivity(data.Provider, data.TurnState, sessionevents.WorkingSince(state))
		}
		if activity.Active {
			data.Activity = activity.Text
			data.ActivityKind = activity.Kind
		}
	}

	// Account usage snapshot (30s cache so steady ticks never open sqlite for usage).
	if data.AccountRef != "" {
		if nowMs-cache.UsageAtMs < 30000 {
			data.UsageLabel = cache.UsageLabel
			data.UsageRemain = cache.UsageRemain
			data.Plan = cache.UsagePlan
		} else {
			uCtx, uCancel := context.WithTimeout(ctx, 600*time.Millisecond)
			snapshot, _ := terminaltitle.ReadUsageSnapshot(uCtx, home, data.AccountRef)
			uCancel()
			cache.UsageAtMs = nowMs
			cache.UsageLabel = ""
			cache.UsageRemain = nil
			cache.UsagePlan = snapshot.Plan
			for _, frame := range snapshot.Frames {
				if frame.RemainingPct != nil {
					pct := *frame.RemainingPct
					cache.UsageLabel = strings.TrimSpace(frame.Label)
					cache.UsageRemain = &pct
					break
				}
			}
			data.UsageLabel = cache.UsageLabel
			data.UsageRemain = cache.UsageRemain
			data.Plan = cache.UsagePlan
		}
	}
	return data, cache
}

func entryForwardArgs(found bool, entry persistent.Entry) []string {
	if !found {
		return nil
	}
	return entry.ForwardArgs
}

func statusHostHome() string {
	if v := strings.TrimSpace(os.Getenv("AIH_HOST_HOME")); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return home
}

func resolveStatusTmuxPath() string {
	if p, err := exec.LookPath("tmux"); err == nil && p != "" {
		return p
	}
	for _, candidate := range []string{"/opt/homebrew/bin/tmux", "/usr/local/bin/tmux", "/usr/bin/tmux", "/bin/tmux"} {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return "tmux"
}

func statusSubagentsRunning(ctx context.Context, home string, cache *tmuxstatus.Cache, provider, nativeID, accountRef string, state sessionevents.SessionState, now time.Time) int {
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
	if cache.SubagentsKey == key && cache.SubagentsAtMs > 0 {
		age := nowMs - cache.SubagentsAtMs
		if age >= 0 && age < 15000 {
			if hookCount > cache.SubagentsCount {
				return hookCount
			}
			return cache.SubagentsCount
		}
	}
	subCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	diskCount := sessionread.ActiveSubagentCount(subCtx, sessionread.Options{
		AIHomeDir:   home,
		HostHomeDir: statusHostHome(),
		AccountRef:  accountRef,
	}, provider, nativeID, now)
	cancel()
	count := diskCount
	if hookCount > count {
		count = hookCount
	}
	cache.SubagentsKey = key
	cache.SubagentsAtMs = nowMs
	cache.SubagentsCount = count
	return count
}

func queryStatusPaneInfo(ctx context.Context, socket, session string) (string, string, int, int) {
	cmdCtx, cancel := context.WithTimeout(ctx, 700*time.Millisecond)
	defer cancel()
	command := exec.CommandContext(cmdCtx, resolveStatusTmuxPath(), "-L", socket, "list-panes", "-t", "="+session, "-F", "#{pane_title}\n#{pane_current_path}\n#{pane_pid}\n#{session_attached}")
	out, err := command.Output()
	if err != nil {
		return "", "", 0, 0
	}
	lines := strings.Split(string(out), "\n")
	title := strings.TrimSpace(lines[0])
	cwd := ""
	if len(lines) > 1 {
		cwd = strings.TrimSpace(lines[1])
	}
	panePID := 0
	if len(lines) > 2 {
		panePID, _ = strconv.Atoi(strings.TrimSpace(lines[2]))
	}
	attached := 0
	if len(lines) > 3 {
		attached, _ = strconv.Atoi(strings.TrimSpace(lines[3]))
	}
	return title, cwd, panePID, attached
}

func lookupStatusNativeTitle(ctx context.Context, home, hostHome, provider, nativeID string, budget time.Duration) string {
	if provider == "" || nativeID == "" {
		return ""
	}
	type result struct{ title string }
	ch := make(chan result, 1)
	go func() {
		title := strings.TrimSpace(sessionread.SessionTitleByID(ctx, sessionread.Options{
			AIHomeDir:   home,
			HostHomeDir: hostHome,
		}, provider, nativeID))
		if strings.EqualFold(title, "Warmup") {
			title = ""
		}
		if title != "" {
			title = terminaltitle.Clean(title, terminaltitle.SessionLabelRunes)
		}
		ch <- result{title: title}
	}()
	timer := time.NewTimer(budget)
	defer timer.Stop()
	select {
	case r := <-ch:
		return r.title
	case <-timer.C:
		return ""
	case <-ctx.Done():
		return ""
	}
}

func statusNumberPtr(m map[string]any, key string) *float64 {
	if m == nil {
		return nil
	}
	switch v := m[key].(type) {
	case float64:
		out := v
		return &out
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err == nil {
			return &parsed
		}
	}
	return nil
}

func modelFromStatusline(m map[string]any) string {
	if m == nil {
		return ""
	}
	switch v := m["model"].(type) {
	case string:
		return terminaltitle.Clean(v, 48)
	case map[string]any:
		for _, key := range []string{"display_name", "displayName", "name", "id"} {
			if s, ok := v[key].(string); ok && strings.TrimSpace(s) != "" {
				return terminaltitle.Clean(s, 48)
			}
		}
	}
	return ""
}
