package codexrollout

import (
	"bufio"
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/jsondocument"
)

// HistoricalTurn is an immutable local submission window. Unlike an interactive
// history projection, a retrospective comparison cannot pick the latest model
// from several contexts, infer a missing turn, or follow a growing transcript.
type HistoricalTurn struct {
	ThreadID, TurnID, Cwd, Terminal string
	NotBefore, NotAfter             int64
}

// StageContext exposes only the settled settings, never the transcript.
type StageContext struct {
	Model, Effort, Approval, Sandbox string
	ServiceTier                      string
	HasSettings                      bool
}

// ErrStageContext denotes invalid or insufficient evidence in a stable file.
// Storage failures and changing snapshots are retryable reads, not conflicts.
var ErrStageContext = errors.New("codex_stage_context_unverified")

// Both normal settlement and late projection recovery need one original
// context and exactly one identical echo per actual compaction. Never retain
// the replacement history, which can include previous turns and tool outputs.
type stageContexts struct {
	first   map[string]any
	window  string
	pending bool
	proof   StageContext
}

func (c *stageContexts) compact(p map[string]any) bool {
	prev, _ := p["previous_window_id"].(string)
	next, _ := p["window_id"].(string)
	history, _ := p["replacement_history"].([]any)
	if c.first == nil || c.pending || len(history) == 0 || prev == "" || next == "" || prev == next || c.window != "" && c.window != prev {
		return false
	}
	c.pending, c.window = true, next
	return true
}

func (c *stageContexts) observe(t HistoricalTurn, p map[string]any) bool {
	if c.first != nil {
		if !c.pending || !reflect.DeepEqual(c.first, p) {
			return false
		}
		c.pending = false
		return true
	}
	if p["turn_id"] != t.TurnID || p["root_turn_id"] != t.TurnID || p["cwd"] != t.Cwd {
		return false
	}
	sandbox, _ := p["sandbox_policy"].(map[string]any)
	c.proof.Model, _ = p["model"].(string)
	c.proof.Effort, _ = p["effort"].(string)
	c.proof.Approval, _ = p["approval_policy"].(string)
	c.proof.Sandbox, _ = sandbox["type"].(string)
	for _, v := range []string{c.proof.Model, c.proof.Effort, c.proof.Approval, c.proof.Sandbox} {
		if v == "" || strings.TrimSpace(v) != v {
			return false
		}
	}
	if strings.EqualFold(c.proof.Model, "<synthetic>") {
		return false
	}
	if c.proof.Sandbox == "read-only" {
		profile, _ := p["permission_profile"].(map[string]any)
		if network, ok := sandbox["network_access"]; ok && network != false || profile["type"] != "managed" || profile["network"] != "restricted" {
			return false
		}
	}
	c.first = p
	return true
}

// A resumed thread may apply settings BEFORE task_started. Never borrow
// such a record from outside this turn. Check every in-window declaration.
func (c *stageContexts) settings(t HistoricalTurn, p map[string]any) bool {
	s, _ := p["thread_settings"].(map[string]any)
	if c.first == nil || c.pending || p["thread_id"] != t.ThreadID || s["cwd"] != t.Cwd || s["model"] != c.proof.Model ||
		s["reasoning_effort"] != c.proof.Effort || s["approval_policy"] != c.proof.Approval || !reflect.DeepEqual(s["permission_profile"], c.first["permission_profile"]) {
		return false
	}
	tier, ok := s["service_tier"].(string)
	if !ok && s["service_tier"] != nil || c.proof.HasSettings && c.proof.ServiceTier != tier {
		return false
	}
	c.proof.HasSettings, c.proof.ServiceTier = true, tier
	return true
}

func (c *stageContexts) ready() bool { return c.first != nil && !c.pending }

func (t HistoricalTurn) ReadContext(ctx context.Context, file *os.File) (string, string, bool) {
	proof, err := t.ReadStageContext(ctx, file)
	return proof.Model, proof.Effort, err == nil
}

// ReadStageContext is for settlement, not live polling.
func (t HistoricalTurn) ReadStageContext(ctx context.Context, file *os.File) (StageContext, error) {
	end := map[string]string{"turn.interrupted": "turn_aborted", "turn.completed": "task_complete"}[t.Terminal]
	if end == "" {
		return StageContext{}, ErrStageContext
	}
	var proof *StageContext
	err := t.readStageSnapshot(ctx, file, func(scan *bufio.Scanner) bool {
		proof = t.readStageWindow(ctx, scan, end, false)
		return proof != nil
	})
	if err != nil {
		return StageContext{}, err
	}
	return *proof, nil
}

// ReadKilledStageContext proves the bound turn's settings when this runtime
// deliberately killed its own app-server for a bounded-queue overflow. The
// child cannot append turn_aborted after SIGKILL. This is only for a stable,
// already closed file and still requires the managed session header, exact
// turn ownership, ordered contexts/compactions and a complete settings echo.
// Callers must separately establish that the session is idle and effects were
// reviewed by an operator. It never authorizes retry or acceptance.
func (t HistoricalTurn) ReadKilledStageContext(ctx context.Context, file *os.File) (StageContext, error) {
	var proof *StageContext
	err := t.readStageSnapshot(ctx, file, func(scan *bufio.Scanner) bool {
		proof = t.readStageWindow(ctx, scan, "", true)
		return proof != nil
	})
	if err != nil {
		return StageContext{}, err
	}
	return *proof, nil
}

func (t HistoricalTurn) readStageWindow(ctx context.Context, scan *bufio.Scanner, end string, allowUnclosed bool) *StageContext {
	var header, started, closed bool
	var contexts stageContexts
	previous := t.NotBefore
	for scan.Scan() {
		if ctx.Err() != nil || scan.Err() != nil {
			return nil
		}
		record, err := jsondocument.Object(scan.Bytes())
		kind, _ := record["type"].(string)
		p, _ := record["payload"].(map[string]any)
		if err != nil || kind == "" || p == nil {
			return nil
		}
		if !header || kind == "session_meta" {
			if header || kind != "session_meta" || !t.managedSession(p) {
				return nil
			}
			header = true
			continue
		}
		event, _ := p["type"].(string)
		marker := kind == "turn_context" || kind == "event_msg" && (event == "task_started" || event == "task_complete" || event == "turn_aborted")
		if !started || closed {
			if !marker || p["turn_id"] != t.TurnID {
				continue
			}
			if closed || kind != "event_msg" || event != "task_started" {
				return nil
			}
		}
		if !t.ownsStageRecord(p) || marker && (p["turn_id"] != t.TurnID || p["root_turn_id"] != t.TurnID) {
			return nil
		}
		settings := kind == "event_msg" && event == "thread_settings_applied"
		if !marker && kind != "compacted" && !settings {
			continue
		}
		stamp, _ := record["timestamp"].(string)
		at, err := time.Parse(time.RFC3339Nano, stamp)
		if err != nil || at.UnixMilli() < previous || at.UnixMilli() > t.NotAfter {
			return nil
		}
		previous = at.UnixMilli()
		switch {
		case !started:
			started = true
		case kind == "compacted" && contexts.compact(p):
		case kind == "turn_context" && contexts.observe(t, p):
		case settings && contexts.settings(t, p):
		case kind == "event_msg" && (allowUnclosed && (event == "turn_aborted" || event == "task_complete") || event == end) && contexts.ready():
			closed = true
		default:
			return nil
		}
	}
	if allowUnclosed {
		if !header || !started || !contexts.ready() {
			return nil
		}
		return &contexts.proof
	}
	if !closed {
		return nil
	}
	return &contexts.proof
}

func (t HistoricalTurn) managedSession(p map[string]any) bool {
	return p["id"] == t.ThreadID && p["cwd"] == t.Cwd && p["history_mode"] == "paginated" && p["session_id"] == t.ThreadID &&
		p["source"] == "vscode" && p["originator"] == "ai_home" && p["account_scoped"] == true && p["parent_thread_id"] == nil && p["forked_from_id"] == nil && p["thread_source"] == nil
}

func (t HistoricalTurn) ownsStageRecord(p map[string]any) bool {
	if id, set := p["turn_id"]; set && id != t.TurnID {
		return false
	}
	if id, set := p["root_turn_id"]; set && id != t.TurnID {
		return false
	}
	if id, set := p["thread_id"]; set && id != t.ThreadID {
		return false
	}
	return true
}
