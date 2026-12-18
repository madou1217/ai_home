package chatruntime

import "github.com/madou1217/ai_home/internal/runtime/codexrollout"

// A Do can lose its projection with a shell still open. For a terminal, its start
// belongs to the persisted prefix, but its exit can be much later than the
// first missing command. Never treat a derived settlement as that exit.
type interactivePrefix struct {
	proof             *codexrollout.ClosedProjection
	starts, remaining []string
	messages          map[string]string
	hooks             map[string]map[string]any
	preTool           map[string]any
	failedHook        string
	failedSeq         int64
	settledShell      string
	notices           projectionNotices
}

func newInteractivePrefix(p *codexrollout.ClosedProjection) *interactivePrefix {
	return &interactivePrefix{notices: projectionNotices{started: map[string]map[string]any{}, closed: map[string]bool{}}, proof: p, starts: p.DoLedger.Starts, remaining: p.DoLedger.Items, messages: map[string]string{}, hooks: map[string]map[string]any{}}
}

func (a *interactivePrefix) hook(ev EventEnvelope, item, detail map[string]any, records map[string]stageToolRecord) bool {
	id := ev.ItemID
	name, _ := detail["name"].(string)
	input, _ := detail["input"].(map[string]any)
	path, _ := input["sourcePath"].(string)
	if a.proof.Items[id] != "" || detail["callId"] != id || input["executionMode"] != "sync" || input["handlerType"] != "command" || path == "" || len(input) != 4 || !collectStageTool(ev, records) {
		return false
	}
	switch name {
	case "Hook: sessionStart":
		if input["scope"] != "thread" {
			return false
		}
	case "Hook: userPromptSubmit", "Hook: preToolUse", "Hook: postToolUse":
		if input["scope"] != "turn" {
			return false
		}
	default:
		return false
	}
	if ev.Type == "timeline.item.started" {
		if len(detail) != 3 || a.hooks[id] != nil {
			return false
		}
		a.hooks[id] = detail
		return true
	}
	start, started := a.hooks[id]
	result, _ := detail["result"].(map[string]any)
	ms, ok := asSafeInt64(result["durationMs"])
	if !ok || ms < 0 || len(detail) != 4 || len(result) != 2 || result["status"] != item["status"] {
		return false
	}
	if started {
		if start["name"] != name || !CanonicalJSONEquals(input, start["input"]) {
			return false
		}
		delete(a.hooks, id)
	}
	if item["status"] == "completed" {
		if name == "Hook: preToolUse" {
			a.preTool = input
		}
		return true
	}
	// Only a recorded slow, failed synchronous pre-tool hook paired with
	// the actual terminal launch is inspectable. Preserve it as a failure.
	if !started || a.proof.DoLedger.Terminal == "" || name != "Hook: preToolUse" || item["status"] != "failed" || ms < 10000 || a.failedHook != "" || !CanonicalJSONEquals(a.preTool, input) {
		return false
	}
	a.failedHook, a.failedSeq = id, ev.Seq
	return true
}

func (a *interactivePrefix) item(ev EventEnvelope, records map[string]stageToolRecord) bool {
	item, _ := ev.Payload["item"].(map[string]any)
	detail, _ := item["detail"].(map[string]any)
	id := ev.ItemID
	kind := a.proof.Items[id]
	if id == "" || item["id"] != id || item["turnId"] != ev.TurnID || a.settledShell != "" {
		return false
	}
	if item["kind"] == "tool" {
		return a.hook(ev, item, detail, records)
	}
	if !projectionKind(kind, item["kind"]) {
		return false
	}
	l := a.proof.DoLedger
	if ev.Type == "timeline.item.completed" {
		if len(a.remaining) == 0 || a.remaining[0] != id {
			return false
		}
		a.remaining = a.remaining[1:]
	}
	if kind == "ContextCompaction" {
		return l.Terminal == "" && a.notices.record(ev, a.proof, item, detail) && !a.notices.settled
	}
	if kind == "CommandExecution" {
		shell := stageShellFields(detail)
		if shell.cwd != a.proof.Cwd || !a.proof.MatchesPersistedCommand(id, shell.process, shell.command) || !collectStageTool(ev, records) {
			return false
		}
		if ev.Type == "timeline.item.started" {
			if id == l.Terminal {
				created, ok := asSafeInt64(item["createdAt"])
				if !ok || created != l.TerminalStarted || created > ev.At || a.failedHook == "" || ev.Seq != a.failedSeq+1 {
					return false
				}
			} else if a.failedHook != "" {
				return false
			}
			if len(a.starts) == 0 || a.starts[0] != id || detail["exitCode"] != nil {
				return false
			}
			a.starts = a.starts[1:]
			return true
		}
		exit, ok := asSafeInt64(detail["exitCode"])
		want, known := l.Exits[id]
		return ok && known && exit == want && (exit == 0 && item["status"] == "completed" || exit > 0 && item["status"] == "failed")
	}
	if kind == "FileChange" {
		if detail["callId"] != id || !collectStageTool(ev, records) {
			return false
		}
		if ev.Type == "timeline.item.started" {
			return item["status"] == "running"
		}
		return item["status"] == "completed"
	}
	missingStartPhase := ev.Type == "timeline.item.started" && (detail["phase"] == nil || detail["phase"] == "")
	if kind == "AgentMessage" && (detail["role"] != "assistant" || detail["phase"] != "commentary" && !missingStartPhase) || kind == "UserMessage" && detail["role"] != "user" {
		return false
	}
	if ev.Type == "timeline.item.started" {
		if a.messages[id] != "" || item["status"] != "running" {
			return false
		}
		a.messages[id] = "running"
		return true
	}
	if a.messages[id] != "running" || item["status"] != "completed" || kind == "AgentMessage" && !l.MatchesMessage(id, asString(item["content"])) {
		return false
	}
	a.messages[id] = "completed"
	return true
}

func (a *interactivePrefix) settle(ev EventEnvelope, records map[string]stageToolRecord) bool {
	item, _ := ev.Payload["item"].(map[string]any)
	detail, _ := item["detail"].(map[string]any)
	id := ev.ItemID
	if ev.Type != "timeline.item.completed" || ev.Payload["stageSettlement"] != true || id == "" || item["id"] != id || item["turnId"] != ev.TurnID || a.settledShell != "" {
		return false
	}
	// A completed commentary can be re-emitted as failed by UI cleanup.
	// Bind it to the exact previously completed message, not just its ID.
	if item["kind"] == "message" {
		if a.messages[id] != "completed" || item["status"] != "failed" || detail["metrics"] == nil || detail["role"] != "assistant" || detail["phase"] != "commentary" || !a.proof.DoLedger.MatchesMessage(id, asString(item["content"])) {
			return false
		}
		a.messages[id] = "settled"
		return true
	}
	if item["kind"] == "reasoning" {
		if item["status"] != "failed" {
			return false
		}
		if a.messages[id] == "running" {
			if detail["metrics"] == nil && len(detail) != 0 {
				return false
			}
			a.messages[id] = "settled"
			return true
		}
		return a.messages[id] == "completed"
	}
	if item["kind"] == "tool" {
		start, ok := a.hooks[id]
		if !ok || item["status"] != "unknown" || detail["callId"] != id || detail["name"] != start["name"] || !CanonicalJSONEquals(detail["input"], start["input"]) {
			return false
		}
		delete(a.hooks, id)
		if rec, ok := records[id]; ok {
			rec.kind, rec.status = "tool", "unknown"
			records[id] = rec
		} else {
			records[id] = stageToolRecord{kind: "tool", status: "unknown"}
		}
		return true
	}
	if terminal := a.proof.DoLedger.Terminal; terminal == "" {
		if len(a.remaining) == 0 || a.remaining[0] != id {
			return false
		}
	} else if terminal != id {
		return false
	}
	shell := stageShellFields(detail)
	if !a.proof.MatchesCommand(id, shell.process, shell.command) || item["kind"] != "shell" || item["status"] != "unknown" || detail["exitCode"] != nil || !collectStageTool(ev, records) {
		return false
	}
	a.settledShell = id
	return true
}

func (a *interactivePrefix) delta(ev EventEnvelope, rec stageToolRecord) bool {
	detail, _ := ev.Payload["detail"].(map[string]any)
	if rec.kind == "shell" {
		return rec.status == "" && detail["channel"] == "output"
	}
	return a.messages[ev.ItemID] == "running" && (a.proof.Items[ev.ItemID] == "Reasoning" && detail["channel"] == "summary" || a.proof.Items[ev.ItemID] == "AgentMessage" && ev.Payload["detail"] == nil)
}
