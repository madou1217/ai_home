package chatruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
)

// A Codex thread read has native turn IDs, not the execution run that owns
// the tool. In particular, an interrupted shell may come back as failed/-1.
// Never use that reconstruction to settle a stage's unknown outcome.
func stageHistoryItem(eventID, runID string, source EventSource, payload map[string]any) string {
	if runID != "" || source.Provider != "codex" || !strings.HasPrefix(eventID, "codex-hist-") {
		return ""
	}
	return resolveDraftItemID(payload)
}

// Keys are local to one session. Compare item IDs BEFORE the importer maps
// the native turn ID onto the measured turn; that mapping is not a receipt.
type uncertainStageItems map[string]int64

func (u uncertainStageItems) record(seq int64, id, kind string) {
	if _, execution := timelineExecutionKinds[kind]; execution && id != "" && u[id] == 0 {
		u[id] = seq
	}
}

// First paint and pagination each include the entire history of an item.
// Filter only the display projection, never the raw events or receipt reader.
func projectSessionTimeline(s *Session, events []EventEnvelope) []TimelineItem {
	if s.Provider != "codex" || !stageOwnedSession(s) {
		return ProjectTimeline(events)
	}
	unknown := uncertainStageItems{}
	var kept []EventEnvelope
	for i, ev := range events {
		if ev.SessionID == s.SessionID && ev.Source.Provider == s.Provider {
			if ev.RunID != "" && ev.TurnID != "" && ev.Type == "timeline.item.completed" {
				item, _ := ev.Payload["item"].(map[string]any)
				if item["status"] == "unknown" && item["id"] == ev.ItemID && item["turnId"] == ev.TurnID {
					unknown.record(ev.Seq, ev.ItemID, asString(item["kind"]))
				}
			}
			if len(unknown) > 0 && unknown[stageHistoryItem(ev.EventID, ev.RunID, ev.Source, ev.Payload)] != 0 {
				if kept == nil {
					kept = append(make([]EventEnvelope, 0, len(events)), events[:i]...)
				}
				continue
			}
		}
		if kept != nil {
			kept = append(kept, ev)
		}
	}
	if kept != nil {
		events = kept
	}
	return ProjectTimeline(events)
}

// Import and incremental replay may start after the original completion.
// Look up metadata for the batch once, without loading tool output into Go.
func readUncertainStageItems(ctx context.Context, db queryRunner, s *Session, ids []string) (uncertainStageItems, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	keys, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT seq, item_id, coalesce(json_extract(payload_json,'$.item.kind'),'')
		FROM chat_runtime_events WHERE session_id=? AND type='timeline.item.completed'
		AND run_id IS NOT NULL AND run_id!='' AND turn_id!=''
		AND item_id IN (SELECT value FROM json_each(?))
		AND json_extract(source_json,'$.provider')=?
		AND json_extract(payload_json,'$.item.status')='unknown'
		AND json_extract(payload_json,'$.item.id')=item_id
		AND json_extract(payload_json,'$.item.turnId')=turn_id ORDER BY seq`, s.SessionID, string(keys), s.Provider)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	unknown := uncertainStageItems{}
	for rows.Next() {
		var seq int64
		var id, kind string
		if err := rows.Scan(&seq, &id, &kind); err != nil {
			return nil, err
		}
		unknown.record(seq, id, kind)
	}
	return unknown, rows.Err()
}

func stageImportConflicts(ctx context.Context, tx *sql.Tx, s *Session, drafts []EventDraft) (uncertainStageItems, error) {
	if s.Provider != "codex" || !stageOwnedSession(s) {
		return nil, nil
	}
	var ids []string
	for _, draft := range drafts {
		if id := stageHistoryItem(strings.TrimSpace(draft.EventID), draft.RunID, draft.Source, draft.Payload); id != "" {
			ids = append(ids, id)
		}
	}
	return readUncertainStageItems(ctx, tx, s, ids)
}

// A legacy import can still be inside the SSE retention window. Return an
// authoritative snapshot instead of dropping a sequence or editing its payload.
func (r *EventRepository) stageReplayConflict(ctx context.Context, s *Session, events []EventEnvelope) (bool, error) {
	if s.Provider != "codex" || !stageOwnedSession(s) {
		return false, nil
	}
	var ids []string
	for _, ev := range events {
		if id := stageHistoryItem(ev.EventID, ev.RunID, ev.Source, ev.Payload); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return false, nil
	}
	var unknown uncertainStageItems
	err := r.db.withRead(ctx, func(db *sql.DB) error {
		var err error
		unknown, err = readUncertainStageItems(ctx, db, s, ids)
		return err
	})
	if err != nil || len(unknown) == 0 {
		return false, err
	}
	for _, ev := range events {
		seq := unknown[stageHistoryItem(ev.EventID, ev.RunID, ev.Source, ev.Payload)]
		if seq != 0 && seq < ev.Seq {
			return true, nil
		}
	}
	return false, nil
}
