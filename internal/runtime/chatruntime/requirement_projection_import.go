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
	return r.db.withRead(ctx, func(db *sql.DB) error {
		rows, err := db.QueryContext(ctx, `SELECT i.item_id, i.source_json,
    json_extract(i.payload_json,'$.item.id'), json_extract(i.payload_json,'$.item.turnId'),
    json_extract(i.payload_json,'$.item.kind'), json_extract(i.payload_json,'$.item.status'),
    json_extract(i.payload_json,'$.item.detail'), json_type(i.payload_json,'$.stageSettlement')
    FROM chat_runtime_events e JOIN chat_runtime_events i
    ON i.session_id=e.session_id AND i.run_id=e.run_id AND i.turn_id=e.turn_id AND i.seq<e.seq
    WHERE e.session_id=? AND e.seq=? AND e.type='turn.completed' AND e.turn_id=? AND e.run_id!=''
    AND i.type='timeline.item.completed' AND i.item_id IN (
       SELECT item_id FROM chat_runtime_events WHERE session_id=? AND seq>? AND seq<? AND turn_id=?
       AND type='timeline.item.completed' AND json_extract(payload_json,'$.item.status')='failed'
    )`, s.SessionID, seq, held.ParentTurn, s.SessionID, seq, held.Seq, held.ParentTurn)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, source string
			var item, turn, kind, status, detail, derived sql.NullString
			if err := rows.Scan(&id, &source, &item, &turn, &kind, &status, &detail, &derived); err != nil {
				return err
			}
			src := parseJSONObject(source)
			if imports[id] == nil || src["provider"] != s.Provider || src["runtimeId"] != sessionEventSource(s).RuntimeID || derived.Valid || item.String != id || turn.String != held.ParentTurn || kind.String != "shell" || status.String != "failed" || !CanonicalJSONEquals(parseJSONObject(detail.String), imports[id]) {
				return stageControlMismatch()
			}
			delete(imports, id)
		}
		if err := rows.Err(); err != nil {
			return err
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
