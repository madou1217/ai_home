package chatruntime

import (
	"context"
	"database/sql"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/codexrollout"
)

// StageHold is built from the stored submission, never from an HTTP body.
type StageHold struct {
	EventEnvelope
	Projection *codexrollout.ClosedProjection
	ParentTurn string
}

// Resuming a thread may import the previous turn between turn.started and
// the new native anchor. Verify its actual owner before skipping any import.
func (r *EventRepository) projectionParent(ctx context.Context, sid string, seq int64, held StageHold) error {
	if held.ParentTurn == "" {
		if held.Projection.Previous != "" {
			return stageControlMismatch()
		}
		return nil
	}
	p := held.Projection
	if p.Previous == "" || p.Previous == p.Turn || held.ParentTurn == held.TurnID {
		return stageControlMismatch()
	}
	return r.db.withRead(ctx, func(db *sql.DB) error {
		var n int
		err := db.QueryRowContext(ctx, `SELECT count(*) FROM chat_runtime_events a JOIN chat_runtime_events e ON a.session_id=e.session_id
			WHERE e.session_id=? AND e.seq=? AND e.type='turn.completed' AND e.turn_id=? AND a.seq<e.seq
			AND a.type IN ('session.runtime.bound','session.runtime.rebound')
			AND json_extract(a.payload_json,'$.runtimeBinding.stageCanonicalTurnId')=e.turn_id
			AND json_extract(a.payload_json,'$.runtimeBinding.nativeSessionId')=?
			AND json_extract(a.payload_json,'$.runtimeBinding.stageNativeTurnId')=?`, sid, seq, held.ParentTurn, p.Thread, p.Previous).Scan(&n)
		if err != nil {
			return err
		}
		if n != 1 {
			return stageControlMismatch()
		}
		return nil
	})
}

// Never authorize arbitrary gaps or an unknown tool just because the native
// turn closed. Only an intact prefix from the original delivery is eligible.
func (r *EventRepository) checkProjectionPrefix(ctx context.Context, s *Session, cmd *Command, target stageControlTarget, held StageHold) (*stageShellEvidence, error) {
	p := held.Projection
	seq := cmd.AcceptedSeq
	if p.Turn != target.native || p.Thread != target.thread || p.Cwd != s.ProjectPath || p.CompletedAt == held.At || p.CompletedAt < held.At && p.Plan == nil {
		return nil, stageControlMismatch()
	}
	if err := r.projectionParent(ctx, s.SessionID, seq, held); err != nil {
		return nil, err
	}
	evidence := &stageShellEvidence{projection: p, commands: map[string]stageToolRecord{}}
	records := map[string]stageToolRecord{}
	failures := map[string]map[string]any{}
	notices := projectionNotices{started: map[string]map[string]any{}, closed: map[string]bool{}}
	queued, started, anchored := false, false, false
	var plan *planPrefix
	if p.Plan != nil {
		plan = &planPrefix{messages: map[string]string{}, settled: map[string]bool{}}
		if held.finishedPlan() {
			plan.draft = newFailedDraft(p, held.At)
			if plan.draft == nil {
				return nil, stageControlMismatch()
			}
		} else if p.Plan.Structured {
			// In this format we can bind the entire persisted prefix to
			// native item order, including failures. Every command's actual
			// cwd must match the original dispatch again in the RPC receipt.
			if len(p.Plan.ItemOrder) != len(p.Items) || p.Plan.Denied != 0 || p.Plan.Searches != 0 {
				return nil, stageControlMismatch()
			}
			plan.ordered = p.Plan.ItemOrder
		} else if p.Plan.ImplicitWorkdir {
			return nil, stageControlMismatch()
		}
	}
	commands := 0
	for seq < held.Seq {
		page, err := r.List(ctx, s.SessionID, seq, &held.Seq, 256)
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			return nil, stageControlMismatch()
		}
		for _, ev := range page {
			seq++
			if ev.Seq != seq || ev.SessionID != s.SessionID || ev.Source.Provider != "codex" {
				return nil, stageControlMismatch()
			}
			if !anchored && started && held.ParentTurn != "" && ev.TurnID == held.ParentTurn && ev.RunID == "" && ev.Type == "timeline.item.completed" && ev.Source.RuntimeID == s.ExecutionAccountRef {
				if !previousProjectionItem(ev, p, failures) {
					return nil, stageControlMismatch()
				}
				continue
			}
			if notices.settled {
				if seq == held.Seq-1 {
					if ev.Type != "session.policy.changed" || ev.RunID != "" || ev.TurnID != "" || !CanonicalJSONEquals(ev.Payload["policy"], s.Policy) {
						return nil, stageControlMismatch()
					}
				} else if seq != held.Seq || ev.Type != "turn.failed" {
					return nil, stageControlMismatch()
				}
			}
			if ev.Source != sessionEventSource(s) {
				return nil, stageControlMismatch()
			}
			if plan != nil && (!plan.permits(ev) || plan.draft != nil && !plan.draft.observe(ev)) {
				return nil, stageControlMismatch()
			}
			if ev.TurnID == "" && ev.RunID == "" {
				switch ev.Type {
				case "session.policy.changed":
					if plan != nil && !plan.policy(ev, s, queued, target) {
						return nil, stageControlMismatch()
					}
					continue
				case "session.runtime.bound", "session.runtime.rebound":
					b, _ := ev.Payload["runtimeBinding"].(map[string]any)
					if !started || anchored || plan == nil && b["nativeSessionId"] != target.thread || plan != nil && !plan.binding(b, s, target) || !CanonicalJSONEquals(b["requirementStageObserved"], s.RuntimeBinding["requirementStageObserved"]) {
						return nil, stageControlMismatch()
					}
					if b["stageCanonicalTurnId"] == "" && b["stageNativeTurnId"] == "" {
						continue
					}
					if b["stageCanonicalTurnId"] != target.turn || b["stageNativeTurnId"] != target.native {
						return nil, stageControlMismatch()
					}
					anchored = true
					continue
				}
			}
			if ev.TurnID != target.turn || ev.RunID != target.run {
				return nil, stageControlMismatch()
			}
			switch ev.Type {
			case "turn.queued":
				if queued || ev.Payload["submissionCommandId"] != target.submit {
					return nil, stageControlMismatch()
				}
				queued = true
			case "turn.started":
				if !queued || started || ev.At > p.StartedAt {
					return nil, stageControlMismatch()
				}
				started = true
			case "turn.failed":
				if !anchored || seq != held.Seq || ev.EventID != held.EventID {
					return nil, stageControlMismatch()
				}
			case "timeline.item.started", "timeline.item.completed":
				if !anchored || plan == nil && !evidence.recordProjection(ev, records, &notices) || plan != nil && !plan.item(ev, p, records) {
					return nil, stageControlMismatch()
				}
				if notices.settled && (seq != held.Seq-2 || ev.At > held.At) {
					return nil, stageControlMismatch()
				}
				rec := records[ev.ItemID]
				if ev.Type == "timeline.item.completed" && rec.kind == "shell" && (rec.status == "completed" || plan != nil && plan.ordered != nil && rec.status == "failed") {
					if commands >= len(p.CommandOrder) || p.CommandOrder[commands] != ev.ItemID {
						return nil, stageControlMismatch()
					}
					commands++
				}
			case "timeline.item.delta":
				if !anchored || p.Items[ev.ItemID] == "" || ev.Payload["itemId"] != ev.ItemID || plan != nil && !plan.delta(ev, records[ev.ItemID]) {
					return nil, stageControlMismatch()
				}
			case "turn.phase.changed", "turn.metrics.updated":
				if !anchored {
					return nil, stageControlMismatch()
				}
			default:
				return nil, stageControlMismatch()
			}
		}
	}
	if len(notices.started) != 0 {
		return nil, stageControlMismatch()
	}
	if err := r.checkParentFailures(ctx, s, cmd.AcceptedSeq, held, failures); err != nil {
		return nil, err
	}
	if plan != nil {
		if !plan.initialPolicy || !plan.bound || plan.settling != plan.finalPolicy {
			return nil, stageControlMismatch()
		}
		for _, status := range plan.messages {
			if status != "completed" && status != "settled" {
				return nil, stageControlMismatch()
			}
		}
	}
	for id, rec := range records {
		if plan != nil && rec.status == "unknown" && plan.settled[id] {
			// A verified native command, but not a persisted exit receipt.
			evidence.unresolved++
			continue
		}
		if rec.status != "completed" && !(plan != nil && plan.ordered != nil && rec.status == "failed" && p.Plan.Exits[id] > 0) {
			return nil, stageControlMismatch()
		}
		if rec.kind == "shell" {
			evidence.commands[id] = rec
		}
	}
	if plan != nil && plan.draft != nil {
		if !plan.draft.closed || !plan.finalPolicy || evidence.unresolved != 0 || len(evidence.commands) != len(p.Commands) {
			return nil, stageControlMismatch()
		}
		return evidence, nil
	}
	if len(evidence.commands) == 0 || len(evidence.commands) >= len(p.Commands) {
		return nil, stageControlMismatch()
	}
	return evidence, nil
}

func projectionKind(native string, kind any) bool {
	switch native {
	case "UserMessage", "AgentMessage":
		return kind == "message"
	case "Reasoning":
		return kind == "reasoning"
	case "ContextCompaction":
		return kind == "notice"
	case "CommandExecution":
		return kind == "shell"
	}
	return false
}

func (e *stageShellEvidence) recordProjection(ev EventEnvelope, records map[string]stageToolRecord, notices *projectionNotices) bool {
	item, _ := ev.Payload["item"].(map[string]any)
	detail, _ := item["detail"].(map[string]any)
	id := ev.ItemID
	if id == "" || item["id"] != id || item["turnId"] != ev.TurnID {
		return false
	}
	native := e.projection.Items[id]
	if item["kind"] != "tool" && !projectionKind(native, item["kind"]) {
		return false
	}
	switch item["kind"] {
	case "tool":
		input, _ := detail["input"].(map[string]any)
		result, _ := detail["result"].(map[string]any)
		if native != "" || detail["callId"] != id || !strings.HasPrefix(asString(detail["name"]), "Hook: ") || input["executionMode"] != "sync" ||
			ev.Type == "timeline.item.completed" && result["status"] != "completed" {
			return false
		}
	case "notice":
		return notices.record(ev, e.projection, item, detail)
	case "shell":
		exit, ok := asSafeInt64(detail["exitCode"])
		shell := stageShellFields(detail)
		if !e.projection.MatchesCommand(id, shell.process, shell.command) || ev.Type == "timeline.item.completed" && (!ok || exit != 0) {
			return false
		}
	}
	return collectStageTool(ev, records)
}

// Re-read full native receipts under the actor's private, verified connection.
// This second source must independently agree with the rollout and every
// persisted command; imported timeline items are not native receipts.
func (e *stageShellEvidence) verifyCompletedTurn(turn map[string]any, items []any) error {
	p := e.projection
	start, _ := asSafeInt64(turn["startedAt"])
	end, _ := asSafeInt64(turn["completedAt"])
	if turn["rootTurnId"] != p.Turn || turn["status"] != "completed" || turn["error"] != nil || start != p.StartedAt/1000 || end != p.CompletedAt/1000 || len(items) != len(p.Items) {
		return stageControlMismatch()
	}
	seen := make(map[string]bool, len(items))
	commands := 0
	for i, raw := range items {
		item, _ := raw.(map[string]any)
		id, _ := item["id"].(string)
		kind, _ := item["type"].(string)
		if id == "" || seen[id] || kind == "" || !strings.EqualFold(kind, p.Items[id]) || item["status"] == "inProgress" {
			return stageControlMismatch()
		}
		if p.Plan != nil && (len(p.Plan.ItemOrder) != len(items) || p.Plan.ItemOrder[i] != id || item["pluginId"] != nil || item["scriptPath"] != nil) {
			return stageControlMismatch()
		}
		seen[id] = true
		if p.Items[id] == "ContextCompaction" {
			start, _ := asSafeInt64(item["startedAtMs"])
			end, _ := asSafeInt64(item["completedAtMs"])
			receipt, ok := p.Compactions[id]
			if !ok || receipt.Start != start || receipt.End != end || item["status"] != nil {
				return stageControlMismatch()
			}
		}
		if p.Items[id] != "CommandExecution" {
			if p.Plan != nil && !planRPCItem(p.Plan, item, p.Items[id]) {
				return stageControlMismatch()
			}
			continue
		}
		shell := stageShellFields(item)
		exit, valid := asSafeInt64(item["exitCode"])
		wantExit, status := int64(0), "completed"
		if p.Plan != nil {
			var ok bool
			wantExit, ok = p.Plan.Exits[id]
			if !ok {
				return stageControlMismatch()
			}
			if wantExit != 0 {
				status = "failed"
			}
		}
		if kind != "commandExecution" || item["status"] != status || item["source"] != "unifiedExecStartup" || !valid || exit != wantExit ||
			shell.cwd != p.Cwd || !p.MatchesCommand(id, shell.process, shell.command) || commands >= len(p.CommandOrder) || p.CommandOrder[commands] != id {
			return stageControlMismatch()
		}
		if want, known := e.commands[id]; known != (commands < len(e.commands)) || known && shell != want.shell {
			return stageControlMismatch()
		}
		commands++
	}
	return nil
}

// Verify both thread/read and the thread returned on hydration. A missing
// parent ID alone does not rule out subagents, attachments or forks.
func projectionRoot(t map[string]any, root string) bool {
	return t["id"] == root && t["sessionId"] == root && t["source"] == "vscode" && t["originator"] == "ai_home" &&
		t["threadSource"] == nil && t["parentThreadId"] == nil && t["attachedToThreadId"] == nil && t["forkedFromId"] == nil &&
		t["agentRole"] == nil && t["agentNickname"] == nil
}
