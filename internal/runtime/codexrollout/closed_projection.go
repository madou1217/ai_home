package codexrollout

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/jsondocument"
)

// ClosedProjection is evidence, not a successful stage result. Only IDs,
// counts and a digest cross the reader boundary, never stdin or command data.
type ClosedProjection struct {
	DoLedger                            *DoLedger
	exits                               map[string]int64
	Plan                                *PlanClosure
	Thread, Turn, Previous, Cwd, Digest string
	StartedAt, CompletedAt              int64
	Items                               map[string]string
	Commands                            map[string]projectionCommand
	CommandOrder                        []string
	PreviousItems                       map[string]string
	previousFailures                    map[string]priorFailure
	Compactions                         map[string]CompactionReceipt
	Calls                               int
}

type projectionCalls struct {
	pending   map[string]bool
	commands  map[string]string
	processes map[string]bool
}

// Plan never permits tty or nonempty input. Do still requires a separate
// closed, owner-bound ledger for every interactive write and process exit.
func (c projectionCalls) response(p map[string]any, cwd string, allowTTY bool) (map[string]any, bool) {
	id, _ := p["call_id"].(string)
	if id == "" || strings.TrimSpace(id) != id {
		return nil, false
	}
	switch p["type"] {
	case "function_call_output":
		if _, ok := p["output"].(string); !ok || !c.pending[id] {
			return nil, false
		}
		c.pending[id] = false
	case "function_call":
		if _, seen := c.pending[id]; seen || len(c.pending) >= maxTrackedTurns {
			return nil, false
		}
		raw, _ := p["arguments"].(string)
		args, err := jsondocument.Object([]byte(raw))
		if err != nil {
			return nil, false
		}
		switch p["name"] {
		case "exec_command":
			cmd, _ := args["cmd"].(string)
			if dir, set := args["workdir"]; cmd == "" || strings.ContainsRune(cmd, 0) || set && dir != cwd || args["tty"] != nil && args["tty"] != false && (!allowTTY || args["tty"] != true) {
				return nil, false
			}
			c.commands[id] = cmd
		case "write_stdin":
			proc, ok := args["session_id"].(json.Number)
			chars, valid := args["chars"].(string)
			if !ok || proc.String() == "" || !valid || !allowTTY && chars != "" {
				return nil, false
			}
		default:
			return nil, false
		}
		c.pending[id] = true
		return args, true
	default:
		return nil, false
	}
	return nil, true
}

func (p *ClosedProjection) commandExit(id string, item map[string]any) bool {
	n, ok := item["exit_code"].(json.Number)
	code, err := n.Int64()
	if !ok || err != nil || code < 0 || code > 255 || code == 0 && item["status"] != "completed" || code != 0 && item["status"] != "failed" {
		return false
	}
	if p.Plan != nil {
		p.Plan.Exits[id] = code
	} else {
		p.exits[id] = code
	}
	return true
}

func (c projectionCalls) item(p map[string]any, proof *ClosedProjection) bool {
	item, _ := p["item"].(map[string]any)
	id, _ := item["id"].(string)
	if id == "" || proof.Items[id] != "" || len(proof.Items) >= maxTrackedTurns {
		return false
	}
	kind, _ := item["type"].(string)
	switch kind {
	case "UserMessage", "AgentMessage", "Reasoning", "ContextCompaction":
	case "FileChange":
		changes, ok := item["changes"].(map[string]any)
		if item["status"] != "completed" || !strings.HasPrefix(c.commands[id], "apply_patch ") || !ok || len(changes) == 0 {
			return false
		}
		prefix := proof.Cwd + "/"
		for path, raw := range changes {
			change, valid := raw.(map[string]any)
			kind, _ := change["type"].(string)
			if !valid || !strings.HasPrefix(path, prefix) || len(path) <= len(prefix) ||
				(kind != "add" && kind != "update" && kind != "delete") {
				return false
			}
		}
		proof.Commands[id] = projectionCommand{}
	case "CommandExecution":
		pid, _ := item["process_id"].(string)
		argv, _ := item["command"].([]any)
		dir := (&url.URL{Scheme: "file", Path: proof.Cwd}).String()
		if pid == "" || item["source"] != "unified_exec_startup" || item["cwd"] != dir ||
			!proof.commandExit(id, item) || c.commands[id] == "" ||
			len(argv) != 3 || (argv[1] != "-lc" && argv[1] != "-c") || argv[2] != c.commands[id] {
			return false
		}
		c.processes[pid] = true
		shell, _ := argv[0].(string)
		if !strings.HasPrefix(shell, "/") || strings.ContainsAny(shell, " \t\r\n\x00") {
			return false
		}
		proof.Commands[id] = projectionCommand{pid, commandDigest(shell, argv[1].(string), c.commands[id])}
		proof.CommandOrder = append(proof.CommandOrder, id)
	default:
		return false
	}
	proof.Items[id] = kind
	return true
}

// ReadClosedProjection requires the named turn to be the last complete turn
// in a stable file. An interrupted turn, a divergent context after compaction,
// a trailing fragment or an unfamiliar tool keeps the original hold intact.
func (t HistoricalTurn) ReadClosedProjection(ctx context.Context, file *os.File, model, effort, tier, approval string) (*ClosedProjection, error) {
	if t.Terminal != "turn.failed" || model == "" || effort == "" {
		return nil, ErrStageContext
	}
	var proof *ClosedProjection
	err := t.readStageSnapshot(ctx, file, func(scan *bufio.Scanner) bool {
		proof = t.closedProjection(ctx, scan, model, effort, tier, approval)
		return proof != nil
	})
	if err != nil {
		return nil, err
	}
	return proof, nil
}

func (t HistoricalTurn) closedProjection(ctx context.Context, scan *bufio.Scanner, model, effort, tier, approval string) *ClosedProjection {
	proof := &ClosedProjection{exits: map[string]int64{}, Thread: t.ThreadID, Turn: t.TurnID, Cwd: t.Cwd, Items: map[string]string{}, Commands: map[string]projectionCommand{}}
	calls := newExecutionCalls()
	proof.Compactions = map[string]CompactionReceipt{}
	var compactedAt int64
	digest := sha256.New()
	var header bool
	var contexts stageContexts
	var prior string
	var priorItems map[string]string
	var failures map[string]priorFailure
	previous := t.NotBefore
	for scan.Scan() {
		if ctx.Err() != nil || scan.Err() != nil || proof.CompletedAt != 0 {
			return nil
		}
		row, err := jsondocument.Object(scan.Bytes())
		p, _ := row["payload"].(map[string]any)
		kind, _ := row["type"].(string)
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
		if proof.StartedAt == 0 && p["turn_id"] != t.TurnID {
			if kind == "event_msg" {
				switch p["type"] {
				case "task_started":
					prior, _ = p["turn_id"].(string)
					priorItems = map[string]string{}
					failures = map[string]priorFailure{}
				case "item_completed":
					if priorItems == nil || p["turn_id"] != prior || p["thread_id"] != t.ThreadID || len(priorItems) >= maxTrackedTurns {
						return nil
					}
					item, _ := p["item"].(map[string]any)
					id, _ := item["id"].(string)
					if id == "" || priorItems[id] != "" {
						return nil
					}
					priorItems[id], _ = item["type"].(string)
					if priorItems[id] == "CommandExecution" && item["status"] == "failed" {
						failures[id] = failedCommand(item, t.Cwd)
					}
				case "task_complete", "turn_aborted":
					if prior == "" || p["turn_id"] != prior {
						return nil
					}
					proof.Previous, proof.PreviousItems = prior, priorItems
					proof.previousFailures = failures
					if p["type"] != "task_complete" || p["root_turn_id"] != prior {
						proof.previousFailures = nil
					}
					prior, priorItems = "", nil
				}
			}
			continue
		}
		stamp, _ := row["timestamp"].(string)
		at, err := time.Parse(time.RFC3339Nano, stamp)
		if err != nil || at.UnixMilli() < previous || at.UnixMilli() > t.NotAfter {
			return nil
		}
		previous = at.UnixMilli()
		if !t.ownsStageRecord(p) {
			return nil
		}
		calls.trace.observeSummary(kind, p)
		digest.Write(scan.Bytes())
		digest.Write([]byte{'\n'})
		switch {
		case proof.StartedAt == 0:
			if prior != "" || kind != "event_msg" || p["type"] != "task_started" || p["root_turn_id"] != t.TurnID {
				return nil
			}
			proof.StartedAt = previous
		case kind == "turn_context":
			if !contexts.observe(t, p) || contexts.proof.Model != model || contexts.proof.Effort != effort || contexts.proof.Approval != approval ||
				!(approval == "never" && contexts.proof.Sandbox == "danger-full-access" || approval == "untrusted" && contexts.proof.Sandbox == "workspace-write") {
				return nil
			}
		case kind == "compacted":
			if compactedAt != 0 || !contexts.compact(p) {
				return nil
			}
			compactedAt = previous
		case kind == "event_msg" && p["type"] == "thread_settings_applied":
			s, _ := p["thread_settings"].(map[string]any)
			if !contexts.settings(t, p) || s["service_tier"] != tier {
				return nil
			}
		case kind == "event_msg" && p["type"] == "item_completed":
			if !contexts.ready() || p["turn_id"] != t.TurnID || p["thread_id"] != t.ThreadID || !calls.item(p, proof) {
				return nil
			}
			item, _ := p["item"].(map[string]any)
			calls.trace.item(p, item, previous)
			if item["type"] == "ContextCompaction" {
				if !proof.recordCompaction(p, item, compactedAt, previous) {
					return nil
				}
				compactedAt = 0
			}
		case kind == "event_msg" && p["type"] == "task_complete":
			if !contexts.ready() || p["turn_id"] != t.TurnID || p["root_turn_id"] != t.TurnID {
				return nil
			}
			proof.CompletedAt = previous
			last, _ := p["last_agent_message"].(string)
			if !calls.trace.MatchesMessage(calls.trace.answer, last) {
				calls.trace.unsupported = true
			}
		case kind == "response_item" && p["type"] == "message":
			calls.trace.frame(p)
		case kind == "response_item" && p["type"] == "reasoning",
			kind == "event_msg" && p["type"] == "token_count", kind == "world_state", kind == "token_usage_record":
		case kind == "response_item" && contexts.ready() && calls.accepts(p, t.Cwd, previous):
		default:
			return nil
		}
	}
	if compactedAt != 0 || !calls.closed(proof) || !contexts.proof.HasSettings || proof.CompletedAt == 0 || len(proof.Commands) == 0 || len(proof.Commands) != len(calls.commands) {
		return nil
	}
	for _, pending := range calls.pending {
		if pending {
			return nil
		}
	}
	proof.Calls = len(calls.pending)
	proof.Digest = hex.EncodeToString(digest.Sum(nil))
	return proof
}
