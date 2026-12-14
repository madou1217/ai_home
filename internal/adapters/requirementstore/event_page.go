package requirementstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/madou1217/ai_home/application/requirements"
)

// Only exact repeated synchronization records are folded. The first record is
// kept because old events cannot prove whether it also introduced model evidence.
// Actual actions, model/permission observations, controls and decisions remain.
const duplicatePollPredicate = `NOT (
    e.kind IN ('stage.running', 'stage.observed')
    AND ((e.kind = 'stage.running' AND e.message IN
        ('plan · 已确认原生会话状态', 'do · 已确认原生会话状态', 'review · 已确认原生会话状态'))
      OR (e.kind = 'stage.observed' AND e.message IN
        ('plan · 已核对本轮原生事件', 'do · 已核对本轮原生事件', 'review · 已核对本轮原生事件')))
    AND COALESCE(json_extract(NULLIF(trim(e.metadata_json, char(9,10,11,12,13,32)), ''), '$.stageRunId'), '') <> ''
    AND COALESCE(json_extract(NULLIF(trim(e.metadata_json, char(9,10,11,12,13,32)), ''), '$.turnId'), '') <> ''
    AND EXISTS (
        SELECT 1 FROM requirement_events p
        JOIN requirement_event_order po ON po.event_id = p.id
        WHERE p.requirement_id = e.requirement_id AND p.kind = e.kind
          AND p.message = e.message AND p.metadata_json = e.metadata_json
          AND po.sequence < o.sequence
    )
)`

const decisionPredicate = `(
    e.kind IN ('paused', 'resumed', 'canceled', 'cancelled', 'blocked', 'failed', 'submitted',
        'workspace.drift', 'source.published', 'turn.failed', 'turn.interrupted',
        'tool.cancelled', 'tool.outcome_unknown',
        'loop.continue', 'loop.waiting', 'loop.completed',
        'stage.resume', 'stage.resumed', 'stage.replan', 'stage.replanned',
        'stage.control.requested', 'stage.retry-review', 'stage.paused', 'stage.cancelled',
        'stage.outcome_unknown', 'stage.blocked', 'stage.failed', 'stage.completed', 'commit_failed', 'completion.incomplete', 'guidance.added')
    OR e.kind GLOB 'intervention.*' OR e.kind GLOB 'correction.*'
    OR e.kind GLOB 'rework.*' OR e.kind GLOB 'review.*' OR e.kind GLOB 'interaction.*'
    OR e.kind GLOB '*.failed' OR e.kind GLOB '*.blocked' OR e.kind GLOB '*_failed'
)`

func (store *Store) ListEventPage(ctx context.Context, requirementID string, query requirements.EventQuery) (requirements.EventPage, error) {
	var result requirements.EventPage
	q, err := query.Normalized()
	if err != nil {
		return result, err
	}
	id := strings.TrimSpace(requirementID)
	if id == "" {
		return result, fmt.Errorf("%w: 缺少需求 ID", requirements.ErrEventQuery)
	}
	binding := eventBinding(id, q)
	anchor := eventCursor{Version: 1, Binding: binding}
	rawCursor := q.Before
	if q.After != "" {
		rawCursor = q.After
	}
	if rawCursor != "" {
		anchor, err = decodeEventCursor(rawCursor, binding)
		if err != nil {
			return result, err
		}
	}
	transaction, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return result, err
	}
	defer transaction.Rollback()
	var workflow string
	if err = transaction.QueryRowContext(ctx, "SELECT workflow_json FROM requirements WHERE id = ?", id).Scan(&workflow); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return result, requirements.ErrNotFound
		}
		return result, err
	}
	if strings.TrimSpace(workflow) == "" {
		workflow = "{}"
	}
	var runs struct {
		StageRuns []struct {
			ID    string `json:"id"`
			Stage string `json:"stage"`
		} `json:"stageRuns"`
	}
	if err = json.Unmarshal([]byte(workflow), &runs); err != nil {
		return result, err
	}
	stages := map[string]string{}
	for _, run := range runs.StageRuns {
		stages[run.ID] = run.Stage
	}
	if anchor.Sequence > 0 {
		var eventID string
		err = transaction.QueryRowContext(ctx, `SELECT e.id FROM requirement_event_order o
            JOIN requirement_events e ON e.id = o.event_id
            WHERE o.requirement_id = ? AND e.requirement_id = ? AND o.sequence = ?`, id, id, anchor.Sequence).Scan(&eventID)
		if errors.Is(err, sql.ErrNoRows) || err == nil && eventID != anchor.EventID {
			return result, fmt.Errorf("%w: 游标记录已失效，请重新加载时间线", requirements.ErrEventCursorStale)
		}
		if err != nil {
			return result, err
		}
	}
	upper := eventCursor{Version: 1, Binding: binding}
	err = transaction.QueryRowContext(ctx, `SELECT o.sequence, e.id FROM requirement_event_order o
        JOIN requirement_events e ON e.id = o.event_id
        WHERE o.requirement_id = ? AND e.requirement_id = ? ORDER BY o.sequence DESC LIMIT 1`, id, id).Scan(&upper.Sequence, &upper.EventID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return result, err
	}
	where := []string{"o.requirement_id = ?", "e.requirement_id = ?", "o.sequence <= ?"}
	args := []any{id, id, upper.Sequence}
	info := requirements.EventPageInfo{Direction: "before", Order: "desc", View: q.View, Scope: q.Scope, Stage: q.Stage, RunID: q.RunID, Limit: q.Limit}
	if q.Before != "" {
		where = append(where, "o.sequence < ?")
		args = append(args, anchor.Sequence)
	}
	if q.After != "" {
		info.Direction, info.Order = "after", "asc"
		where = append(where, "o.sequence > ?")
		args = append(args, anchor.Sequence)
	}
	if q.View == "activity" {
		where = append(where, duplicatePollPredicate)
	}
	switch q.Scope {
	case "steps":
		where = append(where, `(e.kind GLOB 'step.*' OR json_extract(NULLIF(trim(e.metadata_json, char(9,10,11,12,13,32)), ''), '$.stepIndex') >= 0)`)
	case "decisions":
		where = append(where, decisionPredicate)
	}
	if q.RunID != "" {
		where = append(where, "json_extract(NULLIF(trim(e.metadata_json, char(9,10,11,12,13,32)), ''), '$.stageRunId') = ?")
		args = append(args, q.RunID)
	}
	if q.Stage != "all" {
		where = append(where, `json_extract(NULLIF(trim(e.metadata_json, char(9,10,11,12,13,32)), ''), '$.stageRunId') IN
            (SELECT json_extract(value, '$.id') FROM json_each(?, '$.stageRuns') WHERE json_extract(value, '$.stage') = ?)`)
		args = append(args, workflow, q.Stage)
	}
	args = append(args, q.Limit+1)
	rows, err := transaction.QueryContext(ctx, `SELECT o.sequence, e.id, e.requirement_id, e.kind, e.message, e.at_ms, e.metadata_json
        FROM requirement_event_order o JOIN requirement_events e ON e.id = o.event_id
        WHERE `+strings.Join(where, " AND ")+` ORDER BY o.sequence `+info.Order+` LIMIT ?`, args...)
	if err != nil {
		return result, err
	}
	result.Events = []requirements.TimelineEvent{}
	for rows.Next() {
		event := requirements.TimelineEvent{Event: requirements.Event{StepIndex: -1}}
		var metadata string
		if err = rows.Scan(&event.Sequence, &event.ID, &event.RequirementID, &event.Kind, &event.Message, &event.At, &metadata); err != nil {
			rows.Close()
			return result, err
		}
		if err = decodeEventMetadata(metadata, &event.Event); err != nil {
			rows.Close()
			return result, err
		}
		event.Stage = stages[event.StageRunID]
		result.Events = append(result.Events, event)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return result, err
	}
	info.HasMore = len(result.Events) > q.Limit
	if info.HasMore {
		result.Events = result.Events[:q.Limit]
	}
	cursorFor := func(event requirements.TimelineEvent) string {
		return (eventCursor{Version: 1, Binding: binding, Sequence: event.Sequence, EventID: event.ID}).encoded()
	}
	if len(result.Events) > 0 {
		first, last := result.Events[0], result.Events[len(result.Events)-1]
		oldest := last
		if info.Direction == "after" {
			oldest = first
		}
		info.BeforeCursor = cursorFor(oldest)
		if info.HasMore {
			info.NextCursor = cursorFor(last)
		}
	}
	if q.Before == "" {
		info.AfterCursor = upper.encoded()
		if info.Direction == "after" && info.HasMore {
			info.AfterCursor = info.NextCursor
		}
	}
	result.Page = info
	if err = transaction.Commit(); err != nil {
		return requirements.EventPage{}, err
	}
	return result, nil
}
