package codexrollout

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/jsondocument"
)

// ClosedProjection is evidence, not a successful stage result. Only IDs,
// counts and a digest cross the reader boundary, never stdin or command data.
type ClosedProjection struct {
	Thread, Turn, Previous, Cwd, Digest string
	StartedAt, CompletedAt              int64
	Items                               map[string]string
	Commands                            map[string]projectionCommand
	CommandOrder                        []string
	PreviousItems                       map[string]string
	Calls                               int
}

type projectionCalls struct {
	pending   map[string]bool
	commands  map[string]string
	processes map[string]bool
}

// Only single-workspace, successful execs and empty polls of these exact
// processes are understood. A returned function_call_output is NOT an exit.
func (c projectionCalls) response(p map[string]any, cwd string) bool {
	id, _ := p["call_id"].(string)
	if id == "" || strings.TrimSpace(id) != id {
		return false
	}
	switch p["type"] {
	case "function_call_output":
		if _, ok := p["output"].(string); !ok || !c.pending[id] {
			return false
		}
		c.pending[id] = false
	case "function_call":
		if _, seen := c.pending[id]; seen || len(c.pending) >= maxTrackedTurns {
			return false
		}
		raw, _ := p["arguments"].(string)
		args, err := jsondocument.Object([]byte(raw))
		if err != nil {
			return false
		}
		switch p["name"] {
		case "exec_command":
			cmd, _ := args["cmd"].(string)
			if dir, set := args["workdir"]; cmd == "" || strings.ContainsRune(cmd, 0) || set && dir != cwd || args["tty"] != nil && args["tty"] != false {
				return false
			}
			c.commands[id] = cmd
		case "write_stdin":
			proc, ok := args["session_id"].(json.Number)
			if !ok || !c.processes[proc.String()] || args["chars"] != "" {
				return false
			}
		default:
			return false
		}
		c.pending[id] = true
	default:
		return false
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
	case "CommandExecution":
		pid, _ := item["process_id"].(string)
		argv, _ := item["command"].([]any)
		dir := (&url.URL{Scheme: "file", Path: proof.Cwd}).String()
		if pid == "" || c.processes[pid] || item["source"] != "unified_exec_startup" || item["cwd"] != dir ||
			item["status"] != "completed" || item["exit_code"] != json.Number("0") || c.commands[id] == "" ||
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
func (t HistoricalTurn) ReadClosedProjection(ctx context.Context, file *os.File, model, effort, tier, approval string) *ClosedProjection {
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > hardMaxBytes || t.Terminal != "turn.failed" ||
		t.ThreadID == "" || t.TurnID == "" || t.Cwd == "" || t.NotBefore <= 0 || t.NotAfter < t.NotBefore || model == "" || effort == "" {
		return nil
	}
	var end [1]byte
	if _, err := file.ReadAt(end[:], info.Size()-1); err != nil || end[0] != '\n' {
		return nil
	}
	scan := bufio.NewScanner(io.NewSectionReader(file, 0, info.Size()))
	scan.Buffer(make([]byte, 4096), 1<<20)
	proof := &ClosedProjection{Thread: t.ThreadID, Turn: t.TurnID, Cwd: t.Cwd, Items: map[string]string{}, Commands: map[string]projectionCommand{}}
	calls := projectionCalls{map[string]bool{}, map[string]string{}, map[string]bool{}}
	digest := sha256.New()
	var header, observed, configured bool
	var prior string
	var priorItems map[string]string
	previous := t.NotBefore
	for scan.Scan() {
		if ctx.Err() != nil || proof.CompletedAt != 0 {
			return nil
		}
		row, err := jsondocument.Object(scan.Bytes())
		p, _ := row["payload"].(map[string]any)
		kind, _ := row["type"].(string)
		if err != nil || kind == "" || p == nil {
			return nil
		}
		if !header || kind == "session_meta" {
			if header || kind != "session_meta" || p["id"] != t.ThreadID || p["cwd"] != t.Cwd || p["history_mode"] != "paginated" ||
				p["session_id"] != t.ThreadID || p["source"] != "vscode" || p["originator"] != "ai_home" || p["account_scoped"] != true ||
				p["parent_thread_id"] != nil || p["forked_from_id"] != nil || p["thread_source"] != nil {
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
				case "task_complete", "turn_aborted":
					if prior == "" || p["turn_id"] != prior {
						return nil
					}
					proof.Previous, proof.PreviousItems = prior, priorItems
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
		if id, set := p["turn_id"]; set && id != t.TurnID {
			return nil
		}
		if id, set := p["root_turn_id"]; set && id != t.TurnID {
			return nil
		}
		if id, set := p["thread_id"]; set && id != t.ThreadID {
			return nil
		}
		digest.Write(scan.Bytes())
		digest.Write([]byte{'\n'})
		switch {
		case proof.StartedAt == 0:
			if prior != "" || kind != "event_msg" || p["type"] != "task_started" || p["root_turn_id"] != t.TurnID {
				return nil
			}
			proof.StartedAt = previous
		case kind == "turn_context":
			sandbox, _ := p["sandbox_policy"].(map[string]any)
			if !(approval == "never" && sandbox["type"] == "danger-full-access" || approval == "untrusted" && sandbox["type"] == "workspace-write") ||
				p["turn_id"] != t.TurnID || p["cwd"] != t.Cwd || p["model"] != model || p["effort"] != effort || p["approval_policy"] != approval {
				return nil
			}
			observed = true
		case kind == "event_msg" && p["type"] == "thread_settings_applied":
			s, _ := p["thread_settings"].(map[string]any)
			if p["thread_id"] != t.ThreadID || s["model"] != model || s["reasoning_effort"] != effort || s["service_tier"] != tier || s["cwd"] != t.Cwd || s["approval_policy"] != approval {
				return nil
			}
			configured = true
		case kind == "event_msg" && p["type"] == "item_completed":
			if !observed || p["turn_id"] != t.TurnID || p["thread_id"] != t.ThreadID || !calls.item(p, proof) {
				return nil
			}
		case kind == "event_msg" && p["type"] == "task_complete":
			if !observed || p["turn_id"] != t.TurnID || p["root_turn_id"] != t.TurnID {
				return nil
			}
			proof.CompletedAt = previous
		case kind == "response_item" && (p["type"] == "message" || p["type"] == "reasoning"),
			kind == "event_msg" && p["type"] == "token_count", kind == "world_state", kind == "token_usage_record", kind == "compacted":
		case kind == "response_item" && observed && calls.response(p, t.Cwd):
		default:
			return nil
		}
	}
	after, err := file.Stat()
	if ctx.Err() != nil || scan.Err() != nil || err != nil || after.Size() != info.Size() || verifySnapshot(file.Name(), file, info) != nil ||
		!configured || proof.CompletedAt == 0 || len(proof.Commands) == 0 || len(proof.Commands) != len(calls.commands) {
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
