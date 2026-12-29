package chatruntime

import (
	"context"
	"database/sql"

	"github.com/madou1217/ai_home/internal/runtime/codexrollout"
)

// A resume import has no execution run. A previous non-zero exit only
// belongs to that turn if both the native record and the original persisted
// receipt agree. Do not add these items to the held turn's tool ledger.
func (r *EventRepository) checkParentFailures(ctx context.Context, s *Session, seq int64, held StageHold, imports map[string]map[string]any) error {
	if len(imports) == 0 {
		return nil
	}
	return r.db.withRead(ctx, func(_ *sql.DB) error {
		all, err := r.db.eventLog.readSession(s.SessionID, false)
		if err != nil {
			return err
		}
		var end *EventEnvelope
		failedIDs := map[string]struct{}{}
		for i := range all {
			ev := &all[i]
			if ev.Seq == seq && ev.Type == "turn.completed" && ev.TurnID == held.ParentTurn && ev.RunID != "" {
				end = ev
			}
			if ev.Seq > seq && ev.Seq < held.Seq && ev.TurnID == held.ParentTurn && ev.Type == "timeline.item.completed" {
				item, _ := ev.Payload["item"].(map[string]any)
				if item["status"] == "failed" && ev.ItemID != "" {
					failedIDs[ev.ItemID] = struct{}{}
				}
			}
		}
		if end == nil {
			return stageControlMismatch()
		}
		expectedRuntimeID := sessionEventSource(s).RuntimeID
		for _, ev := range all {
			if ev.Seq >= end.Seq {
				break
			}
			if ev.RunID != end.RunID || ev.TurnID != end.TurnID || ev.Type != "timeline.item.completed" {
				continue
			}
			if _, wanted := failedIDs[ev.ItemID]; !wanted {
				continue
			}
			item, _ := ev.Payload["item"].(map[string]any)
			detail, _ := item["detail"].(map[string]any)
			_, hasDerived := ev.Payload["stageSettlement"]
			if imports[ev.ItemID] == nil || ev.Source.Provider != s.Provider || ev.Source.RuntimeID != expectedRuntimeID ||
				hasDerived || item["id"] != ev.ItemID || item["turnId"] != held.ParentTurn || item["kind"] != "shell" ||
				item["status"] != "failed" || !CanonicalJSONEquals(detail, imports[ev.ItemID]) {
				return stageControlMismatch()
			}
			delete(imports, ev.ItemID)
		}
		if len(imports) != 0 {
			return stageControlMismatch()
		}
		return nil
	})
}

func previousProjectionItem(ev EventEnvelope, p *codexrollout.ClosedProjection, failures map[string]map[string]any) bool {
	item, _ := ev.Payload["item"].(map[string]any)
	id := ev.ItemID
	if id == "" || !projectionKind(p.PreviousItems[id], item["kind"]) || p.Items[id] != "" || item["id"] != id || item["turnId"] != ev.TurnID || ev.EventID != codexHistoryEventID(p.Thread, p.Previous, id) || ev.Payload["stageSettlement"] != nil {
		return false
	}
	if item["status"] == "completed" {
		return !p.PreviousCommandFailed(id)
	}
	detail, _ := item["detail"].(map[string]any)
	shell := stageShellFields(detail)
	exit, ok := asSafeInt64(detail["exitCode"])
	if item["status"] != "failed" || item["kind"] != "shell" || detail["callId"] != id || failures[id] != nil || shell.cwd != p.Cwd || !ok || !p.MatchesPreviousFailure(id, shell.process, shell.command, exit) {
		return false
	}
	failures[id] = detail
	return true
}

// A failed notice is not a failed tool. Only accept the server's derived
// settlement for the very same open notice at the end of the held prefix.
// The native compaction must also be confirmed by the independent RPC.
type projectionNotices struct {
	started map[string]map[string]any
	closed  map[string]bool
	settled bool
}

func (n *projectionNotices) record(ev EventEnvelope, p *codexrollout.ClosedProjection, item, detail map[string]any) bool {
	id := ev.ItemID
	native, ok := p.Compactions[id]
	created, _ := asSafeInt64(item["createdAt"])
	if !ok || n.closed[id] || detail["code"] != "contextCompaction" || detail["level"] != "info" {
		return false
	}
	if ev.Type == "timeline.item.started" {
		if n.started[id] != nil || created != native.Start || ev.At < created || item["status"] != "running" || ev.Payload["stageSettlement"] != nil {
			return false
		}
		n.started[id] = item
		return true
	}
	first := n.started[id]
	if first == nil {
		return false
	}
	delete(n.started, id)
	n.closed[id] = true
	if item["status"] == "completed" {
		return ev.Payload["stageSettlement"] == nil && created == native.End
	}
	if n.settled || ev.Payload["stageSettlement"] != true || item["status"] != "failed" || native.End > ev.At {
		return false
	}
	expected := CloneMap(first)
	expected["updatedAt"] = ev.At
	expected["status"] = "failed"
	n.settled = CanonicalJSONEquals(expected, item)
	return n.settled
}
