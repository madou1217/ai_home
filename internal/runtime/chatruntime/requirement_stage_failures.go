package chatruntime

import (
	"context"

	"github.com/madou1217/ai_home/internal/runtime/codexrollout"
)

// Only retain the fields required to compare each shell command with its
// original start and native receipt, never its output or a user preview.
type stageShell struct{ command, cwd, process string }

func stageShellFields(detail map[string]any) stageShell {
	command, _ := detail["command"].(string)
	cwd, _ := detail["cwd"].(string)
	process, _ := detail["processId"].(string)
	return stageShell{command, cwd, process}
}

type stageToolRecord struct {
	kind   string
	shell  stageShell
	status string
}

type stageShellEvidence struct {
	projection   *codexrollout.ClosedProjection
	commands     map[string]stageToolRecord
	unresolved   int
	runtimeAbort bool
}

// Require an intact, bounded submission. Only known, paired tool records are
// eligible. A missing start or an unknown non-shell item keeps the whole hold.
func (r *EventRepository) unresolvedShells(ctx context.Context, session *Session, submit *Command, target stageControlTarget, held StageHold) (*stageShellEvidence, error) {
	last, err := r.latestStageTerminal(ctx, session, target.turn, target.run)
	if err != nil {
		return nil, err
	}
	failure, _ := last.Payload["error"].(map[string]any)
	seq := submit.AcceptedSeq
	stage := requirementStage(session)["stage"]
	plan := held.Projection != nil && held.Projection.Plan != nil
	if stage != "do" && stage != "plan" || (stage == "plan") != plan || plan && (seq != 1 || held.ParentTurn != "" || requirementStage(session)["approvalMode"] != "plan") {
		return nil, stageControlMismatch()
	}
	spanLimit := int64(32768)
	if held.RuntimeAbort {
		// A long native turn can emit far more than 32k streaming deltas. The
		// runtime-abort inspection still reads the complete bounded interval;
		// its upper bound is larger but finite.
		spanLimit = 262144
	}
	if session.State != "idle" || target.native == "" || last.Type != "turn.failed" || last.Payload["outcomeUnknown"] != true ||
		last.EventID == "" || last.EventID != held.EventID || last.SessionID != held.SessionID || last.RunID != held.RunID || last.TurnID != held.TurnID ||
		last.Seq != held.Seq || last.At != held.At || last.Type != held.Type || last.Seq > session.LastEventSeq || seq < 0 || last.Seq <= seq || last.Seq-seq > spanLimit {
		return nil, stageControlMismatch()
	}
	// A server restart may rebind the idle session after the held failure.
	// Only turn-less runtime binding records may follow the failed terminal.
	if last.Seq < session.LastEventSeq && !r.trailingHeldRuntime(ctx, session.SessionID, last.Seq, session.LastEventSeq) {
		return nil, stageControlMismatch()
	}
	if held.Projection != nil {
		if failure["code"] != "stage_projection_timeout" && failure["code"] != "stage_projection_busy" {
			return nil, stageControlMismatch()
		}
		return r.checkProjectionPrefix(ctx, session, submit, target, held)
	}
	if held.RuntimeAbort {
		if failure["code"] != "codex_tool_order_capacity" && failure["code"] != "codex_app_server_notification_overflow" {
			return nil, stageControlMismatch()
		}
	} else if failure["code"] != "codex_turn_failed" {
		return nil, stageControlMismatch()
	}
	records := map[string]stageToolRecord{}
	evidence := &stageShellEvidence{commands: map[string]stageToolRecord{}, runtimeAbort: held.RuntimeAbort}
	queued, started := false, false
	for seq < last.Seq {
		page, err := r.List(ctx, session.SessionID, seq, &last.Seq, 512)
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			return nil, stageControlMismatch()
		}
		for _, ev := range page {
			seq++
			if ev.Seq != seq || ev.SessionID != session.SessionID || ev.Source.Provider != session.Provider {
				return nil, stageControlMismatch()
			}
			if ev.TurnID == "" && ev.RunID == "" && (ev.Type == "session.runtime.bound" || ev.Type == "session.runtime.rebound" || ev.Type == "session.policy.changed") {
				continue
			}
			if ev.TurnID != target.turn || ev.RunID != target.run {
				return nil, stageControlMismatch()
			}
			switch ev.Type {
			case "turn.queued":
				if queued || started || ev.Payload["submissionCommandId"] != target.submit {
					return nil, stageControlMismatch()
				}
				queued = true
			case "turn.started":
				if !queued || started {
					return nil, stageControlMismatch()
				}
				started = true
			case "turn.failed":
				if !started || seq != last.Seq || ev.EventID != last.EventID {
					return nil, stageControlMismatch()
				}
			case "timeline.item.started", "timeline.item.completed":
				if !started || !collectStageTool(ev, records) {
					return nil, stageControlMismatch()
				}
			case "timeline.item.delta", "turn.phase.changed", "turn.metrics.updated":
			case "timeline.item.updated":
				// Patch previews only enrich an in-progress card. They do not
				// create or settle a command and are safe to ignore only for a
				// verified runtime abort whose native command tree is checked
				// separately by verifyHeldShells.
				if !held.RuntimeAbort {
					return nil, stageControlMismatch()
				}
			default:
				return nil, stageControlMismatch()
			}
		}
	}
	for id, record := range records {
		if record.status == "" {
			return nil, stageControlMismatch()
		}
		if record.kind == "shell" {
			evidence.commands[id] = record
			if record.status == "unknown" {
				evidence.unresolved++
			}
		}
	}
	if !started || evidence.unresolved == 0 && !evidence.runtimeAbort {
		return nil, stageControlMismatch()
	}
	return evidence, nil
}

func (r *EventRepository) trailingHeldRuntime(ctx context.Context, sid string, heldSeq, lastSeq int64) bool {
	if lastSeq <= heldSeq || lastSeq-heldSeq > 64 {
		return false
	}
	tail := heldSeq
	for tail < lastSeq {
		page, err := r.List(ctx, sid, tail, &lastSeq, 64)
		if err != nil || len(page) == 0 {
			return false
		}
		for _, ev := range page {
			tail++
			if ev.Seq != tail || ev.SessionID != sid || ev.TurnID != "" || ev.RunID != "" ||
				(ev.Type != "session.runtime.bound" && ev.Type != "session.runtime.rebound" && ev.Type != "session.policy.changed") {
				return false
			}
		}
	}
	return tail == lastSeq
}

func collectStageTool(ev EventEnvelope, records map[string]stageToolRecord) bool {
	item, _ := ev.Payload["item"].(map[string]any)
	kind, _ := item["kind"].(string)
	status, _ := item["status"].(string)
	id := ev.ItemID
	if id == "" || item["id"] != id || item["turnId"] != ev.TurnID {
		return false
	}
	if kind == "message" || kind == "reasoning" || kind == "notice" {
		// Notices are presentation-only adapter notices, not executable tools.
		// They never contribute to command resolution or failure counting.
		return status != "unknown"
	}
	if kind != "tool" && kind != "shell" && kind != "file_change" {
		return false
	}
	prior, seen := records[id]
	detail, _ := item["detail"].(map[string]any)
	if ev.Type == "timeline.item.started" {
		if seen || status != "running" {
			return false
		}
		record := stageToolRecord{kind: kind}
		if kind == "shell" {
			if detail["callId"] != id {
				return false
			}
			record.shell = stageShellFields(detail)
		} else if kind == "file_change" && detail["callId"] != id {
			return false
		}
		records[id] = record
		return true
	}
	if !seen {
		// Codex can persist a hook completion without a matching started
		// notification; the hook validator still checks its full detail.
		if kind == "tool" && (status == "completed" || status == "failed") {
			records[id] = stageToolRecord{kind: kind, status: status}
			return true
		}
		return false
	}
	if prior.status != "" || prior.kind != kind {
		return false
	}
	if kind == "shell" {
		shell := prior.shell
		// Some failed shell attempts never allocate a native processId
		// (exitCode -1). The command and cwd still identify the record; the
		// native turn/command reconciliation separately proves its terminal.
		if detail["callId"] != id || shell.command == "" || shell.cwd == "" || shell != stageShellFields(detail) {
			return false
		}
	} else if kind == "file_change" && detail["callId"] != id {
		return false
	}
	prior.status = status
	records[id] = prior
	return status == "completed" || status == "failed" || kind == "shell" && status == "unknown"
}

func verifyHeldShells(ctx context.Context, c CodexRPCClient, target stageControlTarget, evidence *stageShellEvidence) error {
	page, err := c.Request(ctx, "thread/turns/list", map[string]any{"threadId": target.thread, "limit": 1, "sortDirection": "desc", "itemsView": "full"})
	if err != nil {
		return err
	}
	rows, _ := page["data"].([]any)
	if len(rows) != 1 {
		return stageControlMismatch()
	}
	if p := evidence.projection; p != nil && (p.Plan != nil || p.DoLedger != nil) && (page["nextCursor"] != nil) != (p.Previous != "") {
		return stageControlMismatch()
	}
	turn, _ := rows[0].(map[string]any)
	items, ok := turn["items"].([]any)
	if !ok || turn["id"] != target.native || turn["itemsView"] != "full" {
		return stageControlMismatch()
	}
	if evidence.projection != nil {
		return evidence.verifyCompletedTurn(turn, items)
	}
	if evidence.runtimeAbort {
		// The runtime failed the stage, not the provider. It may abort a native
		// turn whose canonical projection is incomplete because the bounded
		// presentation queue stopped first. Recovery still requires a native
		// interrupted turn and every native command already terminal; it never
		// accepts in-progress work, an unknown exit, or a running child.
		if turn["status"] != "interrupted" {
			return stageControlMismatch()
		}
		for _, raw := range items {
			item, ok := raw.(map[string]any)
			if !ok || item["id"] == "" {
				return stageControlMismatch()
			}
			status, _ := item["status"].(string)
			if status == "inProgress" {
				return stageControlMismatch()
			}
			if item["type"] == "commandExecution" {
				exit, valid := asSafeInt64(item["exitCode"])
				if !valid || status != "completed" && status != "failed" || (exit == 0) != (status == "completed") {
					return stageControlMismatch()
				}
			}
		}
		return nil
	}
	if turn["status"] != "failed" {
		return stageControlMismatch()
	}
	matched := map[string]bool{}
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		id, _ := item["id"].(string)
		if !ok || id == "" || item["status"] == "inProgress" {
			return stageControlMismatch()
		}
		want, known := evidence.commands[id]
		if !known && item["type"] != "commandExecution" {
			continue
		}
		exit, valid := asSafeInt64(item["exitCode"])
		status := want.status
		if status == "unknown" {
			status = "failed"
		}
		if !known || matched[id] || item["type"] != "commandExecution" || item["status"] != status || !valid || (exit == 0) != (status == "completed") || stageShellFields(item) != want.shell {
			return stageControlMismatch()
		}
		matched[id] = true
	}
	if len(matched) != len(evidence.commands) {
		return stageControlMismatch()
	}
	return nil
}
