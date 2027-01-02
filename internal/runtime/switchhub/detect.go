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
		prog, ok := queryOpenCodeSessionProgress(hostHome, sid, ctx)
		if ok {
			if prog.LastPartAt.After(facts.TranscriptMod) {
				facts.TranscriptMod = prog.LastPartAt
			}
			if prog.Archived {
				// Free-limit migrations archive the old session id and open a new
				// one; an archived session is never a running stall.
				facts.TurnState = "closed"
				return facts
			}
			if prog.IdleSettled {
				facts.HasRunState = true
				facts.RunState = "idle"
				facts.RunBusy = false
				return facts
			}
			if prog.CompactingAt > 0 && nowWithin(facts.Now, prog.CompactingAt, 20*time.Minute) {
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

type openCodeProgress struct {
	LastPartAt   time.Time
	CompactingAt int64
	Archived     bool
	IdleSettled  bool
}

// queryOpenCodeSessionProgress reads OpenCode 2.x live progress from session_v2 /
// session_part / session_message (and falls back to v1 session/part tables).
func queryOpenCodeSessionProgress(hostHome, sessionID string, parent context.Context) (openCodeProgress, bool) {
	if strings.TrimSpace(hostHome) == "" || strings.TrimSpace(sessionID) == "" {
		return openCodeProgress{}, false
	}
	dbPath := filepath.Join(hostHome, ".local", "share", "opencode", "opencode.db")
	if _, err := os.Stat(dbPath); err != nil {
		return openCodeProgress{}, false
	}
	ctx, cancel := context.WithTimeout(parent, 600*time.Millisecond)
	defer cancel()
	dsn := "file:" + dbPath + "?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(2000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return openCodeProgress{}, false
	}
	defer db.Close()

	out := openCodeProgress{}
	found := false
	bestMS := int64(0)
	scanMax := func(q string) int64 {
		var v sql.NullInt64
		if err := db.QueryRowContext(ctx, q, sessionID).Scan(&v); err == nil && v.Valid {
			return v.Int64
		}
		return 0
	}

	var (
		sUpdated, sCompacting, sArchived, sIdle, sBusy sql.NullInt64
		sIdleOutcome                                   sql.NullString
	)
	err = db.QueryRowContext(ctx,
		"SELECT time_updated, time_compacting, time_archived, time_idle, time_busy, idle_outcome FROM session_v2 WHERE id = ?",
		sessionID).Scan(&sUpdated, &sCompacting, &sArchived, &sIdle, &sBusy, &sIdleOutcome)
	if err == nil {
		found = true
		if sCompacting.Valid {
			out.CompactingAt = sCompacting.Int64
		}
		if sArchived.Valid && sArchived.Int64 > 0 {
			out.Archived = true
		}
		if sIdle.Valid && sIdle.Int64 > 0 && (!sBusy.Valid || sIdle.Int64 >= sBusy.Int64) {
			switch strings.ToLower(strings.TrimSpace(sIdleOutcome.String)) {
			case "failed", "completed", "interrupted", "cancelled":
				out.IdleSettled = true
			}
		}
	} else {
		var sUpdatedV1, sCompV1 sql.NullInt64
		if qErr := db.QueryRowContext(ctx, "SELECT time_updated, time_compacting FROM session WHERE id = ?", sessionID).
			Scan(&sUpdatedV1, &sCompV1); qErr == nil {
			found = true
			sUpdated = sUpdatedV1
			if sCompV1.Valid {
				out.CompactingAt = sCompV1.Int64
			}
		}
	}

	for _, q := range []string{
		"SELECT MAX(time_updated) FROM session_part WHERE session_id = ?",
		"SELECT MAX(time_updated) FROM session_message WHERE session_id = ?",
		"SELECT MAX(time_updated) FROM part WHERE session_id = ?",
	} {
		if v := scanMax(q); v > bestMS {
			bestMS = v
		}
	}
	if bestMS == 0 && sUpdated.Valid {
		bestMS = sUpdated.Int64
	}
	if bestMS > 0 {
		out.LastPartAt = time.UnixMilli(normalizeOpenCodeMS(bestMS))
	}
	if !found && bestMS == 0 {
		return openCodeProgress{}, false
	}
	return out, true
}

func normalizeOpenCodeMS(v int64) int64 {
	if v > 0 && v < 1e11 {
		return v * 1000
	}
	return v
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
