package codexrollout

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/jsondocument"
)

// A Plan may be discarded, never adopted or replayed. A denied invocation
// has NO command receipt. Require an independent sandbox and dispatch record
// for that call; do not count it among command executions or infer no effects.
type PlanDenial struct {
	Thread, Turn, Call string
	Start, End         int64
}

type DenialLookup func(context.Context, PlanDenial) (process, digest string, err error)

type PlanClosure struct {
	Exits                         map[string]int64
	Denied, Searches, Discoveries int
	Report                        [sha256.Size]byte
	ReportAt                      int64
	ImplicitWorkdir, Structured   bool
	ItemOrder                     []string
	Comments                      map[string][sha256.Size]byte
	searchDigests                 map[string][sha256.Size]byte
}

type planCall struct {
	start, end           int64
	poll, handle         string
	implicitDir, noLogin bool
	next                 *planCall
	exit                 int64
}

type planLedger struct {
	projectionCalls
	functions               map[string]*planCall
	available               map[string]*planCall
	searches                map[string]map[string]any
	discovery               map[string]bool
	commentaryFrames        map[string]bool
	user, report, delivered bool
}

func (l *planLedger) response(p map[string]any, cwd string, at int64) bool {
	id, _ := p["call_id"].(string)
	if p["type"] == "web_search_call" {
		key, _ := p["id"].(string)
		action := l.searches[key]
		if action == nil || p["status"] != "completed" || !reflect.DeepEqual(action, p["action"]) {
			return false
		}
		delete(l.searches, key)
		return true
	}
	if id == "" || strings.TrimSpace(id) != id {
		return false
	}
	if p["type"] == "tool_search_call" || p["type"] == "tool_search_output" {
		if p["execution"] != "client" || p["status"] != "completed" || l.functions[id] != nil {
			return false
		}
		open, exists := l.discovery[id]
		if p["type"] == "tool_search_call" {
			args, _ := p["arguments"].(map[string]any)
			query, _ := args["query"].(string)
			if exists || len(args) != 1 || query == "" || len(l.discovery) >= maxTrackedTurns {
				return false
			}
			l.discovery[id] = true
			return true
		}
		if _, ok := p["tools"].([]any); !open || !ok {
			return false
		}
		l.discovery[id] = false
		return true
	}
	args, ok := l.projectionCalls.response(p, cwd, false)
	if _, exists := l.discovery[id]; exists || !ok {
		return false
	}
	if p["type"] == "function_call" {
		if p["status"] != "completed" {
			return false
		}
		c := &planCall{start: at}
		if p["name"] == "write_stdin" {
			proc, ok := args["session_id"].(json.Number)
			if !ok || l.available[proc.String()] == nil {
				return false
			}
			c.poll = proc.String()
			l.available[c.poll].next = c
			delete(l.available, c.poll)
		} else {
			// projectionCalls.response already rejects any explicit mismatch.
			// Omission needs both a process receipt and corroborating RPC
			// evidence, never just the configured working directory.
			_, explicit := args["workdir"]
			c.implicitDir = !explicit
		}
		for k := range args {
			if k == "tty" && c.poll == "" && args[k] == false {
				continue
			}
			if k == "login" && c.poll == "" && args[k] == false {
				c.noLogin = true
				continue
			}
			if k == "yield_time_ms" || k == "max_output_tokens" {
				n, ok := args[k].(json.Number)
				value, err := n.Int64()
				if !ok || err != nil || value < 0 {
					return false
				}
				continue
			}
			if c.poll == "" && (k == "cmd" || k == "workdir") || c.poll != "" && (k == "chars" || k == "session_id") {
				continue
			}
			return false
		}
		l.functions[id] = c
		return true
	}
	c := l.functions[id]
	out, _ := p["output"].(string)
	m := processOutputHeader.FindStringSubmatch(out)
	if c == nil || m == nil {
		return false
	}
	c.end, c.handle = at, m[2]
	if c.handle != "" {
		// Only this exact handle can be polled, sequentially, until exit.
		if l.available[c.handle] != nil || c.poll != "" && c.poll != c.handle {
			return false
		}
		l.available[c.handle] = c
		return true
	}
	code, err := strconv.ParseInt(m[1], 10, 16)
	c.exit = code
	return err == nil && code <= 255 && strconv.FormatInt(code, 10) == m[1]
}

func (l *planLedger) item(p map[string]any, proof *ClosedProjection) bool {
	item, _ := p["item"].(map[string]any)
	id, _ := item["id"].(string)
	_, tool := l.discovery[id]
	if id == "" || strings.TrimSpace(id) != id || proof.Items[id] != "" || len(proof.Items) >= maxTrackedTurns || l.report || tool ||
		l.functions[id] != nil && item["type"] != "CommandExecution" {
		return false
	}
	proof.Plan.ItemOrder = append(proof.Plan.ItemOrder, id)
	kind, _ := item["type"].(string)
	switch kind {
	case "UserMessage":
		if l.user || len(proof.Items) != 0 {
			return false
		}
		l.user = true
	case "Plan":
		text, _ := item["text"].(string)
		if text == "" {
			return false
		}
		proof.Plan.Report = sha256.Sum256([]byte(text))
		l.report = true
	case "AgentMessage":
		if phase, _ := item["phase"].(string); phase == "commentary" && !l.report {
			parts, _ := item["content"].([]any)
			if len(parts) != 1 {
				return false
			}
			part, _ := parts[0].(map[string]any)
			text, _ := part["text"].(string)
			if part["type"] != "Text" || len(part) != 2 || text == "" {
				return false
			}
			if proof.Plan.Comments == nil {
				proof.Plan.Comments = map[string][sha256.Size]byte{}
			}
			proof.Plan.Comments[id] = sha256.Sum256([]byte(text))
			proof.Items[id] = kind
			return true
		}
		report, ok := structuredPlan(item)
		if !ok {
			return false
		}
		proof.Plan.Report, proof.Plan.Structured, l.report = report, true, true
	case "WebSearch":
		action, _ := item["action"].(map[string]any)
		if action["type"] != "search" && action["type"] != "find_in_page" {
			return false
		}
		digest, ok := searchDigest(item)
		if !ok {
			return false
		}
		proof.Plan.searchDigests[id] = digest
		l.searches[id] = action
		proof.Plan.Searches++
	case "CommandExecution":
		args, _ := item["command"].([]any)
		if c := l.functions[id]; c == nil || c.noLogin && (len(args) != 3 || args[1] != "-c") {
			return false
		}
		return l.projectionCalls.item(p, proof)
	case "Reasoning":
		return l.projectionCalls.item(p, proof)
	default:
		return false
	}
	proof.Items[id] = kind
	return true
}

// Every async startup must have a matching empty poll with the actual exit,
// and every process receipt must agree with the final function output.
func (l *planLedger) close(proof *ClosedProjection) (*PlanDenial, bool) {
	if !l.user || !l.report || !l.delivered || len(l.searches) != 0 || len(proof.Commands) == 0 || len(l.commentaryFrames) != len(proof.Plan.Comments) {
		return nil, false
	}
	for id, open := range l.discovery {
		if open || proof.Items[id] != "" {
			return nil, false
		}
	}
	if len(l.available) != 0 {
		return nil, false
	}
	for id, c := range l.functions {
		if c.end == 0 || l.pending[id] || c.poll != "" && proof.Items[id] != "" {
			return nil, false
		}
	}
	var missing *PlanDenial
	for id := range l.commands {
		c := l.functions[id]
		cmd, ok := proof.Commands[id]
		if c.implicitDir {
			if !ok {
				return nil, false
			}
			proof.Plan.ImplicitWorkdir = true
		}
		if !ok {
			if missing != nil || c.handle != "" || c.exit == 0 || proof.Items[id] != "" {
				return nil, false
			}
			missing = &PlanDenial{Thread: proof.Thread, Turn: proof.Turn, Call: id, Start: c.start, End: c.end}
			continue
		}
		for c.handle != "" {
			if cmd.process != c.handle || c.next == nil || c.next.start < c.end {
				return nil, false
			}
			c = c.next
		}
		if c.exit != proof.Plan.Exits[id] {
			return nil, false
		}
	}
	proof.Calls, proof.Plan.Discoveries = len(l.functions), len(l.discovery)
	return missing, true
}

func planPermissions(context map[string]any) bool {
	profile, _ := context["permission_profile"].(map[string]any)
	fs, _ := profile["file_system"].(map[string]any)
	entries, _ := fs["entries"].([]any)
	if fs["type"] != "restricted" || len(entries) == 0 {
		return false
	}
	for _, entry := range entries {
		rule, _ := entry.(map[string]any)
		if rule["access"] != "read" {
			return false
		}
	}
	return true
}

// Unlike the Do reader this accepts only a single fresh, strictly read-only
// Plan. The content digest is bound to any independent denial proof as well.
func (t HistoricalTurn) ReadClosedPlan(ctx context.Context, file *os.File, model, effort, tier string, lookup DenialLookup) (*ClosedProjection, error) {
	if t.Terminal != "turn.failed" || model == "" || effort == "" || tier == "" {
		return nil, ErrStageContext
	}
	pr := &ClosedProjection{Thread: t.ThreadID, Turn: t.TurnID, Cwd: t.Cwd, Items: map[string]string{}, Commands: map[string]projectionCommand{}, Plan: &PlanClosure{Exits: map[string]int64{}, searchDigests: map[string][sha256.Size]byte{}}}
	l := planLedger{projectionCalls: projectionCalls{map[string]bool{}, map[string]string{}, map[string]bool{}}, functions: map[string]*planCall{}, available: map[string]*planCall{}, searches: map[string]map[string]any{}, discovery: map[string]bool{}}
	digest := sha256.New()
	var contexts stageContexts
	var missing *PlanDenial
	err := t.readStageSnapshot(ctx, file, func(scan *bufio.Scanner) bool {
		previous := t.NotBefore
		header := false
		for scan.Scan() {
			if ctx.Err() != nil || pr.CompletedAt != 0 {
				return false
			}
			row, err := jsondocument.Object(scan.Bytes())
			p, _ := row["payload"].(map[string]any)
			kind, _ := row["type"].(string)
			if err != nil || p == nil {
				return false
			}
			digest.Write(scan.Bytes())
			digest.Write([]byte{'\n'})
			if !header {
				if kind != "session_meta" || !t.managedSession(p) {
					return false
				}
				header = true
				continue
			}
			stamp, _ := row["timestamp"].(string)
			at, err := time.Parse(time.RFC3339Nano, stamp)
			if err != nil || at.UnixMilli() < previous || at.UnixMilli() > t.NotAfter || !t.ownsStageRecord(p) {
				return false
			}
			previous = at.UnixMilli()
			switch {
			case pr.StartedAt == 0:
				a, _ := p["turn_attribution"].(map[string]any)
				if kind != "event_msg" || p["type"] != "task_started" || p["turn_id"] != t.TurnID || p["root_turn_id"] != t.TurnID || p["collaboration_mode_kind"] != "plan" || a["turn_id"] != t.TurnID || a["root_turn_id"] != t.TurnID || a["parent_turn_id"] != nil || a["initiating_agent_path"] != nil {
					return false
				}
				pr.StartedAt = previous
			case kind == "turn_context":
				if !contexts.observe(t, p) || contexts.proof.Model != model || contexts.proof.Effort != effort || contexts.proof.Sandbox != "read-only" || contexts.proof.Approval != "never" || !planPermissions(p) || !planMode(p, model, effort) || p["realtime_active"] != false {
					return false
				}
			case kind == "event_msg" && p["type"] == "thread_settings_applied":
				s, _ := p["thread_settings"].(map[string]any)
				if contexts.proof.HasSettings || !contexts.settings(t, p) || contexts.proof.ServiceTier != tier || !planMode(s, model, effort) || !reflect.DeepEqual(s["runtime_workspace_roots"], []any{t.Cwd}) {
					return false
				}
			case kind == "response_item" && p["type"] == "message":
				if !l.message(p, pr.Plan) {
					return false
				}
			case kind == "response_item" && p["type"] == "reasoning" && !l.report, kind == "event_msg" && p["type"] == "token_count", kind == "world_state", kind == "token_usage_record":
			case !contexts.ready() || !contexts.proof.HasSettings:
				return false
			case kind == "event_msg" && p["type"] == "item_completed":
				if p["turn_id"] != t.TurnID || p["thread_id"] != t.ThreadID || !l.item(p, pr) {
					return false
				}
				if l.report {
					pr.Plan.ReportAt = previous
				}
			case kind == "event_msg" && p["type"] == "task_complete":
				if p["turn_id"] != t.TurnID || p["root_turn_id"] != t.TurnID || !l.report {
					return false
				}
				if pr.Plan.Structured {
					last, _ := p["last_agent_message"].(string)
					if !l.delivered || sha256.Sum256([]byte(last)) != pr.Plan.Report {
						return false
					}
				}
				pr.CompletedAt = previous
			case kind == "response_item" && l.user && !l.report && l.response(p, t.Cwd, previous):
			default:
				return false
			}
		}
		var ok bool
		missing, ok = l.close(pr)
		return ok && pr.CompletedAt != 0
	})
	if err != nil {
		return nil, err
	}
	if missing != nil {
		if lookup == nil {
			return nil, ErrStageContext
		}
		process, receipt, err := lookup(ctx, *missing)
		if err != nil {
			return nil, err
		}
		if process == "" || l.processes[process] || len(receipt) != 64 {
			return nil, ErrStageContext
		}
		digest.Write([]byte("\x00sandbox-denial\x00" + receipt))
		pr.Plan.Denied = 1
	}
	pr.Digest = hex.EncodeToString(digest.Sum(nil))
	return pr, ctx.Err()
}
