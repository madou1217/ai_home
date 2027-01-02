package switchhub

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/regularnativefile"
	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
	"github.com/madou1217/ai_home/internal/sessionscan/sessionread"
)

// StallFacts are the live inputs for deciding whether a session is stuck in a
// running state with no token/step output.
type StallFacts struct {
	TurnState     string
	HasQuestion   bool
	RunState      string
	RunLifecycle  string
	RunBusy       bool
	HasRunState   bool
	RunSince      time.Time
	TranscriptMod time.Time
	LastEventAt   time.Time
	LastEventType string
	Now           time.Time
	Threshold     time.Duration
}

// EvaluateStall returns whether a session is running (not completed, failed or
// interrupted, not waiting on the user) and producing no output for threshold.
// Compacting and tool execution are intentionally not auto-flagged as model
// stalls because builds/tests and context summaries can legitimately be quiet.
func EvaluateStall(f StallFacts) (bool, string) {
	turn := strings.ToLower(strings.TrimSpace(f.TurnState))
	if f.HasQuestion {
		return false, ""
	}
	switch turn {
	case "completed", "interrupted", "failed", "closed", "waiting":
		return false, ""
	}
	threshold := f.Threshold
	if threshold <= 0 {
		threshold = 60 * time.Second
	}
	now := f.Now
	if now.IsZero() {
		now = time.Now()
	}
	progress := laterTime(f.TranscriptMod, eventProgressAt(f))
	last := progress

	if f.HasRunState {
		rs := strings.ToLower(strings.TrimSpace(f.RunState))
		switch rs {
		case "idle", "compacting", "tool_executing", "model_done":
			return false, ""
		}
		if !f.RunSince.IsZero() {
			last = laterTime(last, f.RunSince)
		}
		last = laterTime(last, progress)
		if turn != "working" && !f.RunBusy {
			return false, ""
		}
		if last.IsZero() || now.Sub(last) < threshold {
			return false, ""
		}
		return true, "runstate_" + rs
	}

	if turn != "working" {
		return false, ""
	}
	last = laterTime(progress, eventProgressAt(f))
	if last.IsZero() || now.Sub(last) < threshold {
		return false, ""
	}
	return true, "turn_working"
}

func laterTime(a, b time.Time) time.Time {
	if a.IsZero() {
		return b
	}
	if b.IsZero() {
		return a
	}
	if b.After(a) {
		return b
	}
	return a
}

func eventProgressAt(f StallFacts) time.Time {
	switch strings.ToLower(strings.TrimSpace(f.LastEventType)) {
	case "turn-started", "turn-updated":
		return f.LastEventAt
	default:
		return time.Time{}
	}
}

func readSessionStateFile(path, provider, sid string) (sessionevents.SessionState, bool) {
	raw, err := regularnativefile.ReadLimited(path, 1<<20)
	if err != nil {
		return sessionevents.SessionState{}, false
	}
	var st sessionevents.SessionState
	if json.Unmarshal(raw, &st) != nil || st.Version != sessionevents.StateVersion {
		return sessionevents.SessionState{}, false
	}
	if strings.ToLower(strings.TrimSpace(st.Session.Provider)) != strings.ToLower(strings.TrimSpace(provider)) ||
		strings.TrimSpace(st.Session.SessionID) != strings.TrimSpace(sid) {
		return sessionevents.SessionState{}, false
	}
	if sessionevents.IsNonTurnIdleSnapshot(st.TurnState, st.LastEvent) {
		st.TurnState = ""
	}
	return st, true
}

func readBestSessionState(home, provider, sid, projectPath string) sessionevents.SessionState {
	projectPaths := []string{strings.TrimSpace(projectPath)}
	if projectPaths[0] != "" {
		if resolved, err := filepath.EvalSymlinks(projectPaths[0]); err == nil && resolved != projectPaths[0] {
			projectPaths = append(projectPaths, resolved)
		}
	}
	projectPaths = append(projectPaths, "")
	var best sessionevents.SessionState
	has := false
	providers := []string{strings.ToLower(strings.TrimSpace(provider))}
	if sessionread.IsCodebuddyFamilyProvider(provider) {
		providers = append(providers, "codebuddy", "codebuddycn")
	}
	seen := map[string]bool{}
	for _, p := range providers {
		if seen[p] {
			continue
		}
		seen[p] = true
		for _, pp := range projectPaths {
			path := sessionevents.StateFilePath(home, sessionevents.StateSession{
				Provider: p, SessionID: sid, ProjectPath: pp,
			})
			if path == "" {
				continue
			}
			if st, ok := readSessionStateFile(path, p, sid); ok {
				if st.TurnState != "" || !has {
					if !has || (st.TurnState != "" && best.TurnState == "") || st.LastEventAt > best.LastEventAt {
						best = st
						has = true
					}
				}
			}
		}
	}
	return best
}

// ProbeSession collects stall facts for one persistent tmux session.
func ProbeSession(ctx context.Context, home, hostHome string, entry persistent.Entry) StallFacts {
	provider := strings.ToLower(strings.TrimSpace(entry.Provider))
	sid := strings.TrimSpace(entry.NativeID)
	facts := StallFacts{Now: time.Now()}
	if sid == "" || provider == "" {
		return facts
	}
	accountRef := strings.TrimSpace(entry.CurrentAccountRef)
	if accountRef == "" {
		accountRef = strings.TrimSpace(entry.AccountRef)
	}
	opts := sessionread.Options{AIHomeDir: home, HostHomeDir: hostHome, AccountRef: accountRef}

	state := readBestSessionState(home, provider, sid, entry.CWD)
	facts.TurnState = state.TurnState
	facts.HasQuestion = state.Question != nil
	if state.LastEventAt > 0 {
		facts.LastEventAt = time.UnixMilli(state.LastEventAt)
	}
	if state.LastEvent != nil {
		facts.LastEventType = state.LastEvent.Type
	}

	if sessionread.IsCodebuddyFamilyProvider(provider) {
		if rs, ok := sessionread.ReadCodebuddyLiveRunState(ctx, opts, provider, sid); ok {
			facts.HasRunState = true
			facts.RunState = rs.State
			facts.RunLifecycle = rs.Lifecycle
			facts.RunBusy = rs.Busy
			facts.RunSince = rs.Since
		}
	}

	if provider == "opencode" {
		if partAt, compactingAt, ok := queryOpenCodeSessionProgress(hostHome, sid, ctx); ok {
			if partAt.After(facts.TranscriptMod) {
				facts.TranscriptMod = partAt
			}
			if compactingAt > 0 && nowWithin(facts.Now, compactingAt, 10*time.Minute) {
				facts.HasRunState = true
				facts.RunState = "compacting"
			}
		}
		return facts
	}

	tpath := sessionread.ResolveSessionFilePath(ctx, opts, provider, sid, "")
	if tpath != "" {
		if info, err := os.Stat(tpath); err == nil && info.Mode().IsRegular() {
			facts.TranscriptMod = info.ModTime()
		}
	}
	return facts
}

func queryOpenCodeSessionProgress(hostHome, sessionID string, parent context.Context) (time.Time, int64, bool) {
	if strings.TrimSpace(hostHome) == "" || strings.TrimSpace(sessionID) == "" {
		return time.Time{}, 0, false
	}
	dbPath := filepath.Join(hostHome, ".local", "share", "opencode", "opencode.db")
	if _, err := os.Stat(dbPath); err != nil {
		return time.Time{}, 0, false
	}
	ctx, cancel := context.WithTimeout(parent, 600*time.Millisecond)
	defer cancel()
	dsn := "file:" + dbPath + "?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(2000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return time.Time{}, 0, false
	}
	defer db.Close()

	var maxPart sql.NullInt64
	_ = db.QueryRowContext(ctx, "SELECT MAX(time_updated) FROM part WHERE session_id = ?", sessionID).Scan(&maxPart)
	var sessionUpdated, timeCompacting sql.NullInt64
	_ = db.QueryRowContext(ctx, "SELECT time_updated, time_compacting FROM session WHERE id = ?", sessionID).Scan(&sessionUpdated, &timeCompacting)

	bestMS := int64(0)
	if maxPart.Valid && maxPart.Int64 > bestMS {
		bestMS = maxPart.Int64
	}
	// Only use session.time_updated when there are no part timestamps yet
	// (session metadata updates can happen on title writes, which are activity too).
	if bestMS == 0 && sessionUpdated.Valid {
		bestMS = sessionUpdated.Int64
	}
	compacting := int64(0)
	if timeCompacting.Valid {
		compacting = timeCompacting.Int64
	}
	if bestMS <= 0 {
		return time.Time{}, compacting, false
	}
	return time.UnixMilli(bestMS), compacting, true
}

func nowWithin(now time.Time, tsMS int64, window time.Duration) bool {
	if tsMS <= 0 {
		return false
	}
	ms := tsMS
	if ms < 1e11 { // seconds timestamp
		ms *= 1000
	}
	d := now.Sub(time.UnixMilli(ms))
	return d >= -time.Minute && d <= window
}
