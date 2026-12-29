package chatruntime

import (
	"context"
	"database/sql"
)

func knownToolStatus(status string) bool {
	return status == "completed" || status == "failed" || status == "cancelled" || status == "canceled"
}

// StageReceipt is a read-only projection. Never synthesize an outcomeUnknown
// field on a historical event: recovery requires the actual native payload.
type StageReceipt struct {
	EventEnvelope
	Items []TimelineItem
	tools StageToolSummary
}

// After turn/start, a projection error is not a native failure. Even a
// fully paired timeline can be missing entire calls. Older events lack the
// hold flag, so apply the same rule on read without modifying their payload.
func terminalOutcomeUnknown(kind string, payload map[string]any, anchored bool) bool {
	if kind == "run.lost" || payload["outcomeUnknown"] == true {
		return true
	}
	failure, _ := payload["error"].(map[string]any)
	return anchored && kind == "turn.failed" && failure["code"] != "codex_turn_failed"
}

// Only for the current submission. The active anchor may already have
// committed when persisting the second (session binding) record failed.
func stageTurnAnchored(s *Session, turn, run string) bool {
	if s == nil || s.Provider != "codex" || !stageOwnedSession(s) || turn == "" || run == "" {
		return false
	}
	if a := s.ActiveTurn; a != nil && a.TurnID == turn && a.RunID == run && a.NativeTurnID != "" {
		return true
	}
	native, _ := s.RuntimeBinding["stageNativeTurnId"].(string)
	return native != "" && s.RuntimeBinding["stageCanonicalTurnId"] == turn
}

func (ev StageReceipt) StageOutcomeUnknown(s *Session) bool {
	ctrl, _ := s.Policy["queueControl"].(map[string]any)
	anchored := stageTurnAnchored(s, ev.TurnID, ev.RunID)
	return ev.tools.UnknownCount > 0 || ev.tools.Pending || terminalOutcomeUnknown(ev.Type, ev.Payload, anchored) ||
		ev.RunID != "" && ctrl["lastRunId"] == ev.RunID && ctrl["reason"] == "tool_outcome_unknown"
}

// StageTerminal never uses the session-wide, last-item-wins timeline. On
// resume that view can contain imports without run IDs, even for this turn.
func (r *EventRepository) StageTerminal(ctx context.Context, s *Session, cmd *Command) (StageReceipt, error) {
	if s == nil || cmd == nil || cmd.CommandID == "" || cmd.Type != "turn.submit" || cmd.Status != "completed" || cmd.SessionID != s.SessionID || cmd.AcceptedSeq < 0 {
		return StageReceipt{}, stageControlMismatch()
	}
	terminal, err := r.latestStageTerminal(ctx, s, asString(cmd.Result["turnId"]), asString(cmd.Result["runId"]))
	if err != nil {
		return StageReceipt{}, err
	}
	receipt := StageReceipt{EventEnvelope: terminal}
	if terminal.Source.Provider != s.Provider || terminal.Seq <= cmd.AcceptedSeq {
		return StageReceipt{}, stageControlMismatch()
	}
	// A durable hold takes precedence over gaps in the historical timeline.
	// Late-failure recovery verifies the original events separately.
	if receipt.StageOutcomeUnknown(s) {
		return receipt, nil
	}
	err = r.db.withRead(ctx, func(_ *sql.DB) error { return receipt.readItems(r.db.eventLog, cmd) })
	if err != nil {
		return StageReceipt{}, err
	}
	return receipt, nil
}

// This marker is on new derived completions. Older metric updates carry
// their own marker inside the item. Neither proves a native final answer.
func StageDerivedReport(payload, detail map[string]any) bool {
	return payload["stageSettlement"] == true || detail["metrics"] != nil
}

// Stream only submission metadata, final reports and child identities. No
// tool output, command or delta body is needed to prove ended activity.
func (receipt *StageReceipt) readItems(el *EventLog, cmd *Command) error {
	all, err := el.readSession(receipt.SessionID, false)
	if err != nil {
		return err
	}
	queued, started := false, false
	pending := map[string]string{}
	// Match the timeline's creation order, not the order in which open
	// messages happened to be closed during settlement.
	reports := map[string]int{}
	for _, ev := range all {
		if ev.Seq <= cmd.AcceptedSeq || ev.Seq >= receipt.Seq {
			continue
		}
		isBoundary := ev.Type == "turn.queued" || ev.Type == "turn.started" || ev.Type == "turn.completed" ||
			ev.Type == "turn.interrupted" || ev.Type == "turn.failed" || ev.Type == "run.lost"
		isItem := ev.TurnID == receipt.TurnID && ev.RunID == receipt.RunID &&
			(ev.Type == "timeline.item.started" || ev.Type == "timeline.item.updated" || ev.Type == "timeline.item.completed")
		if !isBoundary && !isItem {
			continue
		}
		if ev.TurnID != receipt.TurnID || ev.RunID != receipt.RunID || ev.Source.Provider != receipt.Source.Provider {
			return stageControlMismatch()
		}
		switch ev.Type {
		case "turn.queued":
			if queued || asString(ev.Payload["submissionCommandId"]) != cmd.CommandID {
				return stageControlMismatch()
			}
			queued = true
			continue
		case "turn.started":
			if !queued || started {
				return stageControlMismatch()
			}
			started = true
			continue
		case "turn.completed", "turn.failed", "turn.interrupted", "run.lost":
			return stageControlMismatch()
		}
		raw, _ := ev.Payload["item"].(map[string]any)
		innerID := asString(raw["id"])
		turn := asString(raw["turnId"])
		kind := asString(raw["kind"])
		status := asString(raw["status"])
		if !queued || ev.ItemID == "" || ev.ItemID != innerID || turn != receipt.TurnID {
			return stageControlMismatch()
		}
		item := TimelineItem{ID: ev.ItemID, TurnID: turn, Kind: kind, Status: status}
		// Only requested for a sealed historical projection failure. A start,
		// update or uncertain completion is present, not an entirely lost item.
		if ids := receipt.tools.Original.ShellIDs; ids != nil && item.Kind == "shell" {
			ids[item.ID] = struct{}{}
		}
		_, exec := timelineExecutionKinds[item.Kind]
		if exec {
			if prior := pending[item.ID]; prior != "" && prior != item.Kind {
				return stageControlMismatch()
			}
			if ev.Type != "timeline.item.completed" {
				pending[item.ID] = item.Kind
			} else {
				delete(pending, item.ID)
				if !knownToolStatus(item.Status) {
					receipt.tools.UnknownCount++
					if receipt.tools.FirstUnknownSeq == 0 {
						receipt.tools.FirstUnknownSeq = ev.Seq
					}
				}
			}
		}
		includePayload := kind == "subagent" || (ev.Type != "timeline.item.updated" && (kind == "message" || kind == "plan"))
		if includePayload {
			item, err = itemFromMap(raw)
			if err != nil {
				return err
			}
			if item.Kind != "subagent" {
				if err := receipt.recordReport(reports, ev.Type, item, StageDerivedReport(ev.Payload, item.Detail)); err != nil {
					return err
				}
				continue
			}
		} else if !exec || ev.Type != "timeline.item.completed" {
			continue
		}
		receipt.Items = append(receipt.Items, item)
	}
	if !queued || !started && receipt.Type == "turn.completed" {
		return stageControlMismatch()
	}
	receipt.tools.Pending = len(pending) > 0
	return nil
}

// Reserve a position even for an orphan completion. It must not make an
// earlier report authoritative by disappearing. Never use text from starts.
func (receipt *StageReceipt) recordReport(reports map[string]int, event string, item TimelineItem, derived bool) error {
	if item.Kind == "plan" && item.ID == "codex-plan:"+receipt.TurnID {
		return nil // turn/plan/updated is progress, not a report.
	}
	role, _ := item.Detail["role"].(string)
	if item.Kind == "message" && role != "user" && role != "assistant" {
		return stageControlMismatch()
	}
	slot, seen := reports[item.ID]
	if !seen {
		reports[item.ID] = len(receipt.Items)
		item.Content = nil
		item.Status = "unconfirmed"
		if event == "timeline.item.started" && !derived {
			item.Status = "running"
		}
		receipt.Items = append(receipt.Items, item)
		return nil
	}
	if derived {
		return nil
	}
	prior := receipt.Items[slot]
	if event != "timeline.item.completed" || prior.Status != "running" || prior.Kind != item.Kind || asString(prior.Detail["role"]) != role {
		return stageControlMismatch()
	}
	receipt.Items[slot] = item
	return nil
}
