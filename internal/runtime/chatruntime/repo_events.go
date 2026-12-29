package chatruntime

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
)

const PrewarmRetainedEventWindow int64 = 1000

// sessionRecordEventTypes 是「只是记录本身被建立或改写」的事件类型。
// 它们不是对话活动：打开会话、物化原生会话、重绑定执行账号或改策略都不该
// 把会话的 updated_at 推到当前时间，否则列表会按浏览顺序重排。
var sessionRecordEventTypes = map[string]bool{
	"session.created":         true,
	"session.runtime.bound":   true,
	"session.runtime.rebound": true,
	"session.policy.changed":  true,
}

// isSessionActivityEvent 判断事件是否代表真实的对话活动（会推进 updated_at）。
func isSessionActivityEvent(eventType string) bool {
	return !sessionRecordEventTypes[eventType]
}

// EventBounds 描述会话持久化事件序列上下界与计数。
type EventBounds struct {
	FirstSeq *int64 `json:"firstSeq"`
	LastSeq  int64  `json:"lastSeq"`
	Count    int64  `json:"count"`
}

// EventRepository 负责 chat_runtime_events 的追加、重放查询与时间线分页。
type EventRepository struct {
	db          *Database
	idFactory   func(prefix string) string
	turnMetrics *TurnMetricsRepository
}

func newEventRepository(db *Database, idFactory func(string) string) *EventRepository {
	repo := &EventRepository{db: db, idFactory: idFactory}
	repo.turnMetrics = newTurnMetricsRepository(db, repo)
	return repo
}

// NativeHistoryStatus 报告会话是否已有时间线条目，以及最后一条事件的类型与时间。
// 打开会话时用它判断是否需要补导原生历史，并识别仍在进行中的预热（避免重复导入）。
func (r *EventRepository) NativeHistoryStatus(ctx context.Context, sessionID string) (hasItems bool, lastType string, lastAt int64, err error) {
	err = r.db.withRead(ctx, func(_ *sql.DB) error {
		events, loadErr := r.db.eventLog.readSession(sessionID, false)
		if loadErr != nil {
			return loadErr
		}
		for _, ev := range events {
			if strings.HasPrefix(ev.Type, "timeline.item.") {
				hasItems = true
				break
			}
		}
		if n := len(events); n > 0 {
			lastType = events[n-1].Type
			lastAt = events[n-1].At
		}
		return nil
	})
	return hasItems, lastType, lastAt, err
}

// NativePrewarmSchemaVersion 返回最近一次 runtime.prewarm.ready 记录的历史导入 schema 版本（缺省为 0）。
func (r *EventRepository) NativePrewarmSchemaVersion(ctx context.Context, sessionID string) (int, error) {
	var version int
	err := r.db.withRead(ctx, func(_ *sql.DB) error {
		events, loadErr := r.db.eventLog.readSession(sessionID, false)
		if loadErr != nil {
			return loadErr
		}
		for i := len(events) - 1; i >= 0; i-- {
			if events[i].Type == "runtime.prewarm.ready" {
				if v, ok := asSafeInt64(events[i].Payload["nativeHistorySchemaVersion"]); ok {
					version = int(v)
				}
				break
			}
		}
		return nil
	})
	return version, err
}

// latestStageTerminal reads the latest lifecycle record, not the last N activity
// events. A later submission invalidates an old turn even in the same session.
// A matching record is evidence for reporting, NOT permission to resume/stop.
func (r *EventRepository) latestStageTerminal(ctx context.Context, s *Session, turn, run string) (EventEnvelope, error) {
	if s == nil || !stageOwnedSession(s) || s.ActiveTurn != nil || s.State != "idle" && s.State != "closed" || turn == "" || run == "" {
		return EventEnvelope{}, stageControlMismatch()
	}
	var ev EventEnvelope
	err := r.db.withRead(ctx, func(_ *sql.DB) error {
		found, loadErr := r.db.eventLog.lastTurnBoundary(s.SessionID, false)
		if loadErr != nil {
			return loadErr
		}
		if found == nil {
			return stageControlMismatch()
		}
		ev = *found
		if ev.TurnID != turn || ev.RunID != run || ev.Seq > s.LastEventSeq ||
			ev.Type != "turn.completed" && ev.Type != "turn.failed" && ev.Type != "turn.interrupted" && ev.Type != "run.lost" {
			return stageControlMismatch()
		}
		return nil
	})
	if err != nil {
		return EventEnvelope{}, err
	}
	return ev, nil
}

// An unsuccessful resume may leave the previous native anchor untouched. It
// still supersedes that turn's authority over descendants and terminals.
func (r *EventRepository) checkStageTerminal(ctx context.Context, s *Session, target stageControlTarget, submit *Command) (string, error) {
	ev, err := r.StageTerminal(ctx, s, submit)
	if err != nil {
		return "", err
	}
	if ev.TurnID != target.turn || ev.RunID != target.run || ev.StageOutcomeUnknown(s) {
		return "", stageControlMismatch()
	}
	if target.native == "" {
		failure, _ := ev.Payload["error"].(map[string]any)
		want := "stage_native_turn_rejected"
		if target.priorTurn != "" {
			want = "stage_native_resume_rejected"
		}
		if ev.Type != "turn.failed" || failure["code"] != want {
			return "", stageControlMismatch()
		}
	}
	return ev.Type, nil
}

func (r *EventRepository) Append(ctx context.Context, sessionID string, draft EventDraft) (EventEnvelope, error) {
	return r.appendRecording(ctx, sessionID, draft, nil)
}

// A receipt belongs to exactly one append transaction. Ordinary repository
// callers only need the primary event. A publisher must also deliver every
// derived row, but only after a successful commit (never by a second read).
type appendReceipt struct {
	events        []EventEnvelope
	timing        *stageProjectionTiming
	verifiedStage bool // Set only after matching the live stage inside this transaction.
}

// A normalized tool item cannot contribute assistant/reasoning output or a
// context-compaction notice. Do not re-read active_turn_json and policy_json
// under the stage writer lock for it. Deltas still need their item lookup.
func (r *appendReceipt) stageToolItem(ev EventEnvelope) bool {
	if r == nil || !r.verifiedStage {
		return false
	}
	switch ev.Type {
	case "timeline.item.started", "timeline.item.updated", "timeline.item.completed":
		item, _ := ev.Payload["item"].(map[string]any)
		switch item["kind"] {
		case "tool", "shell", "file_change":
			return true
		}
	}
	return false
}

func (r *EventRepository) appendRecording(ctx context.Context, sessionID string, draft EventDraft, receipt *appendReceipt) (EventEnvelope, error) {
	var out EventEnvelope
	err := r.db.withTx(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = r.appendRecordingInTx(ctx, tx, sessionID, draft, true, nil, receipt)
		return err
	})
	return out, err
}

func (r *EventRepository) appendInTx(ctx context.Context, tx *sql.Tx, sessionID string, draft EventDraft, measureTurn bool, guard *ToolHistoryIntegrityGuard) (EventEnvelope, error) {
	return r.appendRecordingInTx(ctx, tx, sessionID, draft, measureTurn, guard, nil)
}

func (r *EventRepository) appendRecordingInTx(ctx context.Context, tx *sql.Tx, sessionID string, draft EventDraft, measureTurn bool, guard *ToolHistoryIntegrityGuard, receipt *appendReceipt) (EventEnvelope, error) {
	if IsTransportEvent(draft.Type) {
		return EventEnvelope{}, NewError("chat_transport_event_not_persistable", http.StatusUnprocessableEntity, map[string]any{"type": draft.Type})
	}
	// A derived phase or policy row belongs to the parent metrics/context
	// step, not a second primary event. Never replace its timing cursor.
	var timing *stageProjectionTiming
	if measureTurn && receipt != nil {
		timing = receipt.timing
	}
	timing.enter("sequence")
	var lastSeq int64
	err := tx.QueryRowContext(ctx, `SELECT last_event_seq FROM chat_runtime_sessions WHERE session_id = ?`, sessionID).Scan(&lastSeq)
	if err == sql.ErrNoRows {
		return EventEnvelope{}, NewError("chat_session_not_found", http.StatusNotFound, nil)
	}
	if err != nil {
		return EventEnvelope{}, err
	}
	timing.enter("normalize")
	seq := lastSeq + 1
	eventID := strings.TrimSpace(draft.EventID)
	if eventID == "" {
		eventID = r.idFactory("event")
	}
	at := r.db.clock()
	if draft.At != nil {
		at = *draft.At
	}
	itemID := draft.ItemID
	if itemID == "" {
		itemID = resolveDraftItemID(draft.Payload)
	}
	env, err := NormalizeEventEnvelope(EventEnvelope{
		Schema:    EventSchema,
		EventID:   eventID,
		SessionID: sessionID,
		Seq:       seq,
		Type:      draft.Type,
		At:        at,
		TurnID:    draft.TurnID,
		RunID:     draft.RunID,
		ItemID:    itemID,
		Source:    draft.Source,
		Payload:   draft.Payload,
	})
	if err != nil {
		return EventEnvelope{}, err
	}
	timing.enter("owner_check")
	if guard == nil {
		guard = newToolHistoryIntegrityGuard(r.db, sessionID)
	}
	if err := guard.assertWithTiming(ctx, tx, []EventDraft{{
		EventID: env.EventID,
		Type:    env.Type,
		TurnID:  env.TurnID,
		RunID:   env.RunID,
		ItemID:  env.ItemID,
		Source:  env.Source,
		Payload: env.Payload,
	}}, timing); err != nil {
		return EventEnvelope{}, err
	}
	timing.enter("encode")
	if _, err := CanonicalJSON(env.Source); err != nil {
		return EventEnvelope{}, err
	}
	if _, err := CanonicalJSON(env.Payload); err != nil {
		return EventEnvelope{}, err
	}
	timing.enter("insert")
	r.db.eventLog.stageAppend(env)

	timing.enter("update")
	if strings.HasPrefix(env.Type, "runtime.prewarm.") {
		if _, err := tx.ExecContext(ctx, `UPDATE chat_runtime_sessions SET last_event_seq = ? WHERE session_id = ?`, seq, sessionID); err != nil {
			return EventEnvelope{}, err
		}
		if err := r.db.eventLog.stagePrunePrewarm(sessionID, seq-PrewarmRetainedEventWindow); err != nil {
			return EventEnvelope{}, err
		}
	} else if isSessionActivityEvent(env.Type) {
		// 活动时间只向前推进：补导历史事件带着原生旧时间，不能把「最后活动」倒拨。
		if _, err := tx.ExecContext(ctx, `UPDATE chat_runtime_sessions SET last_event_seq = ?, updated_at = MAX(updated_at, ?) WHERE session_id = ?`, seq, env.At, sessionID); err != nil {
			return EventEnvelope{}, err
		}
	} else {
		if _, err := tx.ExecContext(ctx, `UPDATE chat_runtime_sessions SET last_event_seq = ? WHERE session_id = ?`, seq, sessionID); err != nil {
			return EventEnvelope{}, err
		}
	}

	if receipt != nil {
		receipt.events = append(receipt.events, env)
	}
	if measureTurn && !receipt.stageToolItem(env) {
		timing.enter("metrics")
		if err := r.turnMetrics.observeInTx(ctx, tx, env, receipt); err != nil {
			return EventEnvelope{}, err
		}
		switch env.Type {
		case "session.goal.updated", "session.goal.cleared", "turn.metrics.updated",
			"timeline.item.started", "timeline.item.completed",
			"turn.failed", "turn.interrupted", "run.lost":
			timing.enter("context")
			if err := projectChatContextInTx(ctx, tx, r, env, receipt); err != nil {
				return EventEnvelope{}, err
			}
		}
	}
	return env, nil
}

func (r *EventRepository) List(ctx context.Context, sessionID string, after int64, through *int64, limit int) ([]EventEnvelope, error) {
	if after < 0 {
		after = 0
	}
	if limit <= 0 {
		limit = 100
	} else if limit > 1000 {
		limit = 1000
	}
	out := []EventEnvelope{}
	err := r.db.withRead(ctx, func(_ *sql.DB) error {
		events, loadErr := r.db.eventLog.readSession(sessionID, false)
		if loadErr != nil {
			return loadErr
		}
		hasThrough := through != nil && *through >= 0
		for _, ev := range events {
			if ev.Seq <= after {
				continue
			}
			if hasThrough && ev.Seq > *through {
				break
			}
			out = append(out, ev)
			if len(out) >= limit {
				break
			}
		}
		return nil
	})
	return out, err
}

func (r *EventRepository) ListAll(ctx context.Context, sessionID string) ([]EventEnvelope, error) {
	out := []EventEnvelope{}
	err := r.db.withRead(ctx, func(_ *sql.DB) error {
		events, loadErr := r.db.eventLog.readSession(sessionID, false)
		if loadErr != nil {
			return loadErr
		}
		out = append(out, events...)
		return nil
	})
	return out, err
}

func (r *EventRepository) GetBounds(ctx context.Context, sessionID string) (EventBounds, error) {
	var out EventBounds
	err := r.db.withRead(ctx, func(_ *sql.DB) error {
		events, loadErr := r.db.eventLog.readSession(sessionID, false)
		if loadErr != nil {
			return loadErr
		}
		out.Count = int64(len(events))
		if len(events) > 0 {
			first := events[0].Seq
			out.FirstSeq = &first
			out.LastSeq = events[len(events)-1].Seq
		}
		return nil
	})
	return out, err
}

func scanEventRows(rows *sql.Rows) ([]EventEnvelope, error) {
	out := []EventEnvelope{}
	for rows.Next() {
		var (
			ev          EventEnvelope
			turnID      sql.NullString
			runID       sql.NullString
			itemID      sql.NullString
			sourceJSON  string
			payloadJSON string
		)
		if err := rows.Scan(
			&ev.EventID, &ev.SessionID, &ev.Seq, &ev.Schema, &ev.Type, &ev.At,
			&turnID, &runID, &itemID, &sourceJSON, &payloadJSON,
		); err != nil {
			return nil, err
		}
		ev.TurnID = turnID.String
		ev.RunID = runID.String
		ev.ItemID = itemID.String
		srcMap := parseJSONObject(sourceJSON)
		ev.Source = EventSource{
			Provider:      asString(srcMap["provider"]),
			RuntimeID:     asString(srcMap["runtimeId"]),
			NativeEventID: asString(srcMap["nativeEventId"]),
		}
		ev.Payload = parseJSONObject(payloadJSON)
		norm, err := NormalizeEventEnvelope(ev)
		if err != nil {
			return nil, err
		}
		out = append(out, norm)
	}
	return out, rows.Err()
}

func resolveDraftItemID(payload map[string]any) string {
	if payload == nil {
		return ""
	}
	if item, ok := payload["item"].(map[string]any); ok && item != nil {
		return asString(item["id"])
	}
	return asString(payload["itemId"])
}

func nullableText(s string) sql.NullString {
	if strings.TrimSpace(s) == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}
