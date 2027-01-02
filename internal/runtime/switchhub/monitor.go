package switchhub

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/sessionscan/sessionread"
)

// MonitorOptions controls the background stall watcher.
type MonitorOptions struct {
	Home        string
	HostHome    string
	Interval    time.Duration
	Threshold   time.Duration
	Cooldown    time.Duration
	AutoPopup   bool
	Logger      func(string, ...any)
	OnlySession string // optional filter (used for targeted verification runs)
}

func DefaultMonitorOptions(home string) MonitorOptions {
	threshold := 60 * time.Second
	if v := strings.TrimSpace(os.Getenv("AIH_STALL_POPUP_THRESHOLD_SEC")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 {
			threshold = time.Duration(n) * time.Second
		}
	}
	cooldown := 10 * time.Minute
	if v := strings.TrimSpace(os.Getenv("AIH_STALL_POPUP_COOLDOWN_SEC")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 10 {
			cooldown = time.Duration(n) * time.Second
		}
	}
	autoPopup := strings.TrimSpace(os.Getenv("AIH_STALL_AUTO_POPUP")) != "0"
	hostHome := strings.TrimSpace(os.Getenv("AIH_HOST_HOME"))
	if hostHome == "" {
		hostHome, _ = os.UserHomeDir()
	}
	return MonitorOptions{
		Home:      strings.TrimSpace(home),
		HostHome:  hostHome,
		Interval:  5 * time.Second,
		Threshold: threshold,
		Cooldown:  cooldown,
		AutoPopup: autoPopup,
	}
}

// MonitorResult reports one session's scan result.
type MonitorResult struct {
	Socket      string `json:"socket"`
	Session     string `json:"session"`
	NativeID    string `json:"native_id"`
	TurnState   string `json:"turn_state"`
	RunState    string `json:"run_state,omitempty"`
	Stalled     bool   `json:"stalled"`
	Reason      string `json:"reason,omitempty"`
	PopupOpened bool   `json:"popup_opened"`
	Skipped     string `json:"skipped,omitempty"`
	Error       string `json:"error,omitempty"`
}

type monitorState struct {
	mu        sync.Mutex
	lastAuto  map[string]time.Time
	lastBind  map[string]time.Time
	popups    map[string]*exec.Cmd
	stalledID map[string]bool
}

func newMonitorState() *monitorState {
	return &monitorState{
		lastAuto:  make(map[string]time.Time),
		lastBind:  make(map[string]time.Time),
		popups:    make(map[string]*exec.Cmd),
		stalledID: make(map[string]bool),
	}
}

func (s *monitorState) isTracking(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.popups[key]
	return ok
}

func (s *monitorState) addPopup(key string, cmd *exec.Cmd) {
	s.mu.Lock()
	s.popups[key] = cmd
	s.mu.Unlock()
	go func() {
		_ = cmd.Wait()
		s.mu.Lock()
		delete(s.popups, key)
		s.mu.Unlock()
	}()
}

func (s *monitorState) stopAll() {
	s.mu.Lock()
	list := make([]*exec.Cmd, 0, len(s.popups))
	for k, c := range s.popups {
		list = append(list, c)
		delete(s.popups, k)
	}
	s.mu.Unlock()
	for _, c := range list {
		if c.Process != nil {
			_ = c.Process.Kill()
		}
	}
}

// StartMonitor launches the background stall monitor tied to ctx.
func StartMonitor(ctx context.Context, home string, logger func(string, ...any)) {
	opts := DefaultMonitorOptions(home)
	opts.Logger = logger
	mctx, cancel := context.WithCancel(ctx)
	st := newMonitorState()
	go func() {
		defer cancel()
		defer st.stopAll()
		runMonitorLoop(mctx, opts, st)
	}()
}

// RunMonitor runs the monitor loop in the foreground until ctx is canceled.
func RunMonitor(ctx context.Context, opts MonitorOptions) {
	st := newMonitorState()
	defer st.stopAll()
	runMonitorLoop(ctx, opts, st)
}

func runMonitorLoop(ctx context.Context, opts MonitorOptions, st *monitorState) {
	interval := opts.Interval
	if interval <= 0 {
		interval = 5 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	runMonitorTick(ctx, opts, st, true)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runMonitorTick(ctx, opts, st, true)
		}
	}
}

// RunMonitorOnce executes a single scan tick. When openPopups is false it never
// displays popups (safe diagnostics mode).
func RunMonitorOnce(ctx context.Context, opts MonitorOptions, openPopups bool) []MonitorResult {
	st := newMonitorState()
	return runMonitorTick(ctx, opts, st, openPopups)
}

func runMonitorTick(
	ctx context.Context,
	opts MonitorOptions,
	st *monitorState,
	openPopups bool,
) []MonitorResult {
	home := strings.TrimSpace(opts.Home)
	if home == "" {
		return nil
	}
	threshold := opts.Threshold
	if threshold <= 0 {
		threshold = 60 * time.Second
	}
	cooldown := opts.Cooldown
	if cooldown <= 0 {
		cooldown = 10 * time.Minute
	}
	now := time.Now()

	registry, rErr := persistent.NewRegistry(home + "/run")
	if rErr != nil {
		return nil
	}
	rctx, rcancel := context.WithTimeout(ctx, 3*time.Second)
	entries, lErr := registry.List(rctx)
	rcancel()
	if lErr != nil {
		return nil
	}

	bySocket := make(map[string][]persistent.Entry)
	for _, entry := range entries {
		sock := strings.TrimSpace(entry.Socket)
		sess := strings.TrimSpace(entry.Session)
		if sock == "" || sess == "" || !strings.HasPrefix(sock, "aih-tmux-") {
			continue
		}
		if opts.OnlySession != "" && sess != opts.OnlySession {
			continue
		}
		bySocket[sock] = append(bySocket[sock], entry)
	}

	results := make([]MonitorResult, 0, len(entries))
	for sock, list := range bySocket {
		st.mu.Lock()
		needBind := now.Sub(st.lastBind[sock]) > 60*time.Second
		if needBind {
			st.lastBind[sock] = now
		}
		st.mu.Unlock()
		if needBind {
			EnsureKeybinding(ctx, sock, home)
		}

		// One list-panes per socket gives live session -> pane mapping cheaply.
		paneOut, pErr := runTmux(ctx, sock, "list-panes", "-a", "-F", "#{session_name}\t#{pane_id}\t#{pane_pid}")
		if pErr != nil {
			continue
		}
		type paneInfo struct {
			paneID string
			pid    int
		}
		livePanes := make(map[string]paneInfo)
		for _, line := range strings.Split(paneOut, "\n") {
			parts := strings.Split(line, "\t")
			if len(parts) < 3 {
				continue
			}
			pid := 0
			_, _ = fmt.Sscanf(parts[2], "%d", &pid)
			if _, exists := livePanes[parts[0]]; !exists {
				livePanes[parts[0]] = paneInfo{paneID: parts[1], pid: pid}
			}
		}

		for _, entry := range list {
			pane, ok := livePanes[entry.Session]
			res := MonitorResult{Socket: sock, Session: entry.Session, NativeID: strings.TrimSpace(entry.NativeID)}
			if !ok || res.NativeID == "" {
				res.Skipped = "pane_or_session_unbound"
				results = append(results, res)
				continue
			}

			probeCtx, pcancel := context.WithTimeout(ctx, 1200*time.Millisecond)
			facts := ProbeSession(probeCtx, home, opts.HostHome, entry)
			pcancel()
			facts.Threshold = threshold
			facts.Now = time.Now()
			res.TurnState = facts.TurnState
			if facts.HasRunState {
				res.RunState = facts.RunState
			}
			stalled, why := EvaluateStall(facts)
			res.Stalled = stalled
			res.Reason = why

			key := sock + "\x00" + entry.Session
			st.mu.Lock()
			wasStalled := st.stalledID[key]
			st.stalledID[key] = stalled
			lastAuto := st.lastAuto[key]
			st.mu.Unlock()

			if !stalled {
				results = append(results, res)
				continue
			}
			if opts.Logger != nil && !wasStalled {
				opts.Logger("stallwatch: 会话 %s/%s 疑似卡住（turn=%s run=%s 原因=%s）", sock, entry.Session, res.TurnState, res.RunState, why)
			}

			provLower := strings.ToLower(strings.TrimSpace(entry.Provider))
			if !sessionread.IsCodebuddyFamilyProvider(entry.Provider) && provLower != "opencode" {
				// CodeBuddy family and OpenCode have verified progress signals;
				// other providers still have the manual C-b a popup shortcut.
				res.Skipped = "autopopup_non_codebuddy_disabled"
				results = append(results, res)
				continue
			}
			if !openPopups || !opts.AutoPopup {
				res.Skipped = "autopopup_disabled"
				results = append(results, res)
				continue
			}
			if now.Sub(lastAuto) < cooldown {
				res.Skipped = "cooldown"
				results = append(results, res)
				continue
			}
			if st.isTracking(key) || IsPopupActive(home, sock, entry.Session) {
				res.Skipped = "popup_already_open"
				results = append(results, res)
				continue
			}

			clientsOut, cErr := runTmux(ctx, sock, "list-clients", "-t", "="+entry.Session, "-F", "#{client_name}")
			if cErr != nil || strings.TrimSpace(clientsOut) == "" {
				res.Skipped = "no_attached_client"
				results = append(results, res)
				continue
			}
			client := strings.Split(clientsOut, "\n")[0]
			cmd, oErr := StartDisplayPopup(home, sock, entry.Session, pane.paneID, pane.pid, client, "stall")
			if oErr != nil {
				res.Error = oErr.Error()
				results = append(results, res)
				continue
			}
			st.mu.Lock()
			st.lastAuto[key] = time.Now()
			st.mu.Unlock()
			st.addPopup(key, cmd)
			res.PopupOpened = true
			results = append(results, res)
		}
	}
	return results
}
