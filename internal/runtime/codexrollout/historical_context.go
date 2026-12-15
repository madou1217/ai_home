package codexrollout

import (
	"bufio"
	"context"
	"errors"
	"io"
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

// ReadStageContext is for settlement, not live polling. Check stability even
// after a parse error: a concurrent truncate must not settle a failed stage.
func (t HistoricalTurn) ReadStageContext(ctx context.Context, file *os.File) (StageContext, error) {
	var empty StageContext
	end := map[string]string{"turn.interrupted": "turn_aborted", "turn.completed": "task_complete"}[t.Terminal]
	info, err := file.Stat()
	if err != nil {
		return empty, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > hardMaxBytes ||
		t.ThreadID == "" || t.TurnID == "" || t.Cwd == "" || end == "" || t.NotBefore <= 0 || t.NotAfter < t.NotBefore {
		return empty, ErrStageContext
	}
	var last [1]byte
	if _, err := file.ReadAt(last[:], info.Size()-1); err != nil {
		return empty, err
	}
	var proof StageContext
	readErr := ErrStageContext
	if last[0] == '\n' {
		proof, readErr = t.readStageWindow(ctx, io.NewSectionReader(file, 0, info.Size()), end)
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if err := verifySnapshot(file.Name(), file, info); err != nil {
		return empty, err
	}
	after, err := file.Stat()
	if err != nil {
		return empty, err
	}
	if after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return empty, io.ErrUnexpectedEOF
	}
	return proof, readErr
}

func (t HistoricalTurn) readStageWindow(ctx context.Context, input io.Reader, end string) (StageContext, error) {
	var empty StageContext
	scan := bufio.NewScanner(input)
	scan.Buffer(make([]byte, 4096), 1<<20)
	var header, started, closed bool
	var contexts stageContexts
	previous := t.NotBefore
	for scan.Scan() {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		// Scan may yield an incomplete final token alongside a read error.
		if err := scan.Err(); err != nil {
			return empty, err
		}
		record, err := jsondocument.Object(scan.Bytes())
		kind, _ := record["type"].(string)
		p, _ := record["payload"].(map[string]any)
		if err != nil || kind == "" || p == nil {
			return empty, ErrStageContext
		}
		if !header || kind == "session_meta" {
			if header || kind != "session_meta" || !t.managedSession(p) {
				return empty, ErrStageContext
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
				return empty, ErrStageContext
			}
		}
		if !t.ownsStageRecord(p) || marker && (p["turn_id"] != t.TurnID || p["root_turn_id"] != t.TurnID) {
			return empty, ErrStageContext
		}
		settings := kind == "event_msg" && event == "thread_settings_applied"
		if !marker && kind != "compacted" && !settings {
			continue
		}
		stamp, _ := record["timestamp"].(string)
		at, err := time.Parse(time.RFC3339Nano, stamp)
		if err != nil || at.UnixMilli() < previous || at.UnixMilli() > t.NotAfter {
			return empty, ErrStageContext
		}
		previous = at.UnixMilli()
		switch {
		case !started:
			started = true
		case kind == "compacted" && contexts.compact(p):
		case kind == "turn_context" && contexts.observe(t, p):
		case settings && contexts.settings(t, p):
		case kind == "event_msg" && event == end && contexts.ready():
			closed = true
		default:
			return empty, ErrStageContext
		}
	}
	if err := scan.Err(); err != nil && !errors.Is(err, bufio.ErrTooLong) {
		return empty, err
	}
	if !closed || scan.Err() != nil {
		return empty, ErrStageContext
	}
	return contexts.proof, nil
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
