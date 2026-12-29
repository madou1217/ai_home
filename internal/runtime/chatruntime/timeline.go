package chatruntime

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
)

var (
	timelineOpenStatuses = map[string]struct{}{
		"pending": {}, "running": {}, "waiting_input": {},
	}
	timelineExecutionKinds = map[string]struct{}{
		"tool": {}, "shell": {}, "file_change": {}, "subagent": {}, "command": {}, "terminal": {},
	}
)

// ProjectTimeline 把有序时间线事件流归约为最终条目切片（保留首次出现顺序）。
func ProjectTimeline(events []EventEnvelope) []TimelineItem {
	order := make([]string, 0)
	items := make(map[string]TimelineItem)
	// A full item replaces all preceding deltas for that ID. Join only the
	// surviving suffix once, not the whole response again on every token.
	parts := make(map[string][]string)
	for _, ev := range events {
		switch ev.Type {
		case "timeline.item.delta":
			id := asString(ev.Payload["itemId"])
			cur, exists := items[id]
			if !exists {
				continue
			}
			chunks := parts[id]
			if len(chunks) == 0 && cur.Content != nil {
				chunks = append(chunks, *cur.Content)
			}
			parts[id] = append(chunks, asString(ev.Payload["chunk"]))
		case "timeline.item.started", "timeline.item.updated", "timeline.item.completed":
			raw, ok := ev.Payload["item"].(map[string]any)
			if !ok || raw == nil {
				continue
			}
			parsed, err := itemFromMap(raw)
			if err != nil {
				continue
			}
			if _, exists := items[parsed.ID]; !exists {
				order = append(order, parsed.ID)
			}
			delete(parts, parsed.ID)
			items[parsed.ID] = parsed
		}
	}
	out := make([]TimelineItem, 0, len(order))
	for _, id := range order {
		if item, exists := items[id]; exists {
			if chunks := parts[id]; len(chunks) != 0 {
				content := strings.Join(chunks, "")
				item.Content = &content
			}
			out = append(out, item)
		}
	}
	return out
}

// A derived completion closes the displayed item, not the worker's report.
func settledPayload(session *Session, item TimelineItem) map[string]any {
	payload := map[string]any{"item": itemToMap(item)}
	if stageOwnedSession(session) {
		payload["stageSettlement"] = true
	}
	return payload
}

// Limit stage settlement and metrics to the same run. Ordinary Chat keeps
// its existing session/turn projection.
func readRunTimelineTx(el *EventLog, sessionID, turnID, runID, provider string) ([]TimelineItem, bool, error) {
	all, err := el.readSession(sessionID, true)
	if err != nil {
		return nil, false, err
	}
	var events []EventEnvelope
	unknown := false
	for _, ev := range all {
		if ev.TurnID != turnID || !strings.HasPrefix(ev.Type, "timeline.item.") {
			continue
		}
		if runID != "" && (ev.RunID != runID || ev.Source.Provider != provider) {
			continue
		}
		payload := ev.Payload
		if payload == nil {
			payload = map[string]any{}
		}
		if runID != "" && ev.Type == "timeline.item.delta" && (ev.ItemID == "" || payload["itemId"] != ev.ItemID) {
			unknown = true
			continue
		}
		if runID != "" && ev.Type != "timeline.item.delta" {
			item, _ := payload["item"].(map[string]any)
			if ev.ItemID == "" || item["id"] != ev.ItemID || item["turnId"] != turnID {
				unknown = true
				continue
			}
			if _, exec := timelineExecutionKinds[asString(item["kind"])]; exec && ev.Type == "timeline.item.completed" && !knownToolStatus(asString(item["status"])) {
				unknown = true
			}
		}
		events = append(events, EventEnvelope{Type: ev.Type, Payload: payload})
	}
	return ProjectTimeline(events), unknown, nil
}

func settleTurnTimelineTx(ctx context.Context, tx *sql.Tx, events *EventRepository, db *Database, session *Session, terminal EventDraft) (bool, error) {
	if terminal.TurnID == "" {
		return false, nil
	}
	sessionID, runID := session.SessionID, ""
	if stageOwnedSession(session) {
		if terminal.RunID == "" || terminal.Source.Provider != session.Provider || session.ActiveTurn == nil || session.ActiveTurn.TurnID != terminal.TurnID || session.ActiveTurn.RunID != terminal.RunID {
			return false, stageControlMismatch()
		}
		runID = terminal.RunID
	}
	items, outcomeUnknown, err := readRunTimelineTx(db.eventLog, sessionID, terminal.TurnID, runID, session.Provider)
	if err != nil {
		return false, err
	}
	if err := events.turnMetrics.finishInTx(ctx, tx, session, terminal, items); err != nil {
		return false, err
	}
	at := db.clock()
	if terminal.At != nil {
		at = *terminal.At
	}
	for _, item := range items {
		if _, exec := timelineExecutionKinds[item.Kind]; runID != "" && exec && item.Status == "unknown" {
			outcomeUnknown = true
		}
		if _, isOpen := timelineOpenStatuses[item.Status]; !isOpen {
			continue
		}
		nextStatus := "failed"
		if _, isExec := timelineExecutionKinds[item.Kind]; isExec {
			nextStatus = "unknown"
		} else if terminal.Type == "turn.completed" {
			nextStatus = "completed"
		} else if terminal.Type == "turn.interrupted" {
			nextStatus = "cancelled"
		}
		if nextStatus == "unknown" {
			outcomeUnknown = true
		}
		settled := item
		settled.Status = nextStatus
		settled.UpdatedAt = &at
		if _, err := events.appendInTx(ctx, tx, sessionID, EventDraft{
			Type:    "timeline.item.completed",
			TurnID:  terminal.TurnID,
			RunID:   terminal.RunID,
			At:      &at,
			Source:  terminal.Source,
			Payload: settledPayload(session, settled),
		}, false, nil); err != nil {
			return false, err
		}
	}
	return outcomeUnknown, nil
}

// CompactTimelineItem 对 shell / file_change 剔除与主字段完全重复的派生字段，减小持久化体积。
func CompactTimelineItem(item map[string]any) map[string]any {
	if item == nil {
		return nil
	}
	kind := asString(item["kind"])
	detail, _ := item["detail"].(map[string]any)
	if detail == nil {
		return item
	}
	switch kind {
	case "shell":
		contentStr, isStr := item["content"].(string)
		if !isStr || asString(detail["output"]) != contentStr || detail["output"] == nil {
			return item
		}
		out := CloneMap(item)
		nextDetail := CloneMap(detail)
		delete(nextDetail, "output")
		out["detail"] = nextDetail
		return out
	case "file_change":
		var diffs []string
		switch typed := detail["changes"].(type) {
		case []any:
			for _, raw := range typed {
				if c, ok := raw.(map[string]any); ok && c != nil {
					if d, isStr := c["diff"].(string); isStr && d != "" {
						diffs = append(diffs, d)
					}
				}
			}
		case []map[string]any:
			for _, c := range typed {
				if c != nil {
					if d, isStr := c["diff"].(string); isStr && d != "" {
						diffs = append(diffs, d)
					}
				}
			}
		default:
			return item
		}
		derived := strings.Join(diffs, "\n")
		_, hasDiff := detail["diff"]
		dropDiff := hasDiff && asString(detail["diff"]) == derived
		contentStr, hasContentStr := item["content"].(string)
		dropContent := hasContentStr && contentStr == derived
		if !dropDiff && !dropContent {
			return item
		}
		out := CloneMap(item)
		if dropContent {
			delete(out, "content")
		}
		if dropDiff {
			nextDetail := CloneMap(detail)
			delete(nextDetail, "diff")
			out["detail"] = nextDetail
		}
		return out
	default:
		return item
	}
}

// TimelineImportRepository 负责原生历史事件的幂等导入与实测指标保护。
type TimelineImportRepository struct {
	db     *Database
	events *EventRepository
}

func newTimelineImportRepository(db *Database, events *EventRepository) *TimelineImportRepository {
	return &TimelineImportRepository{db: db, events: events}
}

// ImportResult 返回一次历史导入的新增事件与跳过计数。
type ImportResult struct {
	Events  []EventEnvelope `json:"events"`
	Skipped int             `json:"skipped"`
}

func (r *TimelineImportRepository) Import(ctx context.Context, sessionID string, drafts []EventDraft) (*ImportResult, error) {
	if drafts == nil {
		return nil, NewError("chat_history_events_invalid", http.StatusUnprocessableEntity, nil)
	}
	// Resolve cross-session event owners before acquiring db.mu / SQLite write lock:
	// cold archive scans must never run inside an open write transaction.
	ids := make([]string, 0, len(drafts))
	for _, draft := range drafts {
		if evID := strings.TrimSpace(draft.EventID); evID != "" {
			ids = append(ids, evID)
		}
	}
	owners, err := r.db.eventLog.findEventOwners(sessionID, ids, true)
	if err != nil {
		return nil, err
	}
	var res *ImportResult
	err = r.db.withTx(ctx, func(tx *sql.Tx) error {
		var err error
		res, err = r.importInTxWithOwners(ctx, tx, sessionID, drafts, owners)
		return err
	})
	return res, err
}

func (r *TimelineImportRepository) importInTx(ctx context.Context, tx *sql.Tx, sessionID string, drafts []EventDraft) (*ImportResult, error) {
	return r.importInTxWithOwners(ctx, tx, sessionID, drafts, nil)
}

func (r *TimelineImportRepository) importInTxWithOwners(ctx context.Context, tx *sql.Tx, sessionID string, drafts []EventDraft, owners map[string]string) (*ImportResult, error) {
	id, err := RequiredText(sessionID, "chat_session_id_required")
	if err != nil {
		return nil, err
	}
	session, err := scanSessionRow(querySessionByID(ctx, tx, id))
	if err != nil {
		return nil, err
	}
	if session == nil {
		return nil, NewError("chat_session_not_found", http.StatusNotFound, nil)
	}

	guard := newToolHistoryIntegrityGuard(r.db, id)
	if err := guard.Assert(ctx, tx, drafts); err != nil {
		return nil, err
	}

	if owners == nil {
		ids := make([]string, 0, len(drafts))
		for _, draft := range drafts {
			if evID := strings.TrimSpace(draft.EventID); evID != "" {
				ids = append(ids, evID)
			}
		}
		owners, err = r.db.eventLog.findEventOwners(id, ids, true)
		if err != nil {
			return nil, err
		}
	}
	protected, err := stageImportConflicts(ctx, r.db.eventLog, session, drafts)
	if err != nil {
		return nil, err
	}
	imported := make([]EventEnvelope, 0)
	skipped := 0
	batchAppended := make(map[string]bool, len(drafts))
	for _, draft := range drafts {
		evID := strings.TrimSpace(draft.EventID)
		if evID == "" {
			return nil, NewError("chat_history_event_id_required", http.StatusUnprocessableEntity, nil)
		}
		owner := owners[evID]
		if owner != "" || batchAppended[evID] {
			if owner != "" && owner != id {
				return nil, NewError("chat_history_event_conflict", http.StatusConflict, map[string]any{"eventId": evID})
			}
			skipped++
			continue
		}
		if len(protected) > 0 && protected[stageHistoryItem(evID, draft.RunID, draft.Source, draft.Payload)] != 0 {
			skipped++
			continue
		}
		prepared, err := r.preserveMeasuredMetadataTx(ctx, tx, id, draft)
		if err != nil {
			return nil, err
		}
		if r.isStaleRepeatTx(ctx, tx, id, prepared) {
			skipped++
			continue
		}
		ev, err := r.events.appendInTx(ctx, tx, id, prepared, false, guard)
		if err != nil {
			return nil, err
		}
		batchAppended[evID] = true
		imported = append(imported, ev)
	}
	return &ImportResult{Events: imported, Skipped: skipped}, nil
}

func (r *TimelineImportRepository) isStaleRepeatTx(ctx context.Context, tx *sql.Tx, sessionID string, draft EventDraft) bool {
	if !strings.HasPrefix(draft.EventID, "history-") {
		return false
	}
	item, _ := draft.Payload["item"].(map[string]any)
	if item == nil {
		return false
	}
	itemID := asString(item["id"])
	if itemID == "" {
		return false
	}
	latest, err := r.db.eventLog.latestTimelineEventForItem(sessionID, itemID, true)
	if err != nil || latest == nil || !strings.HasPrefix(latest.EventID, "history-") || latest.Type != draft.Type {
		return false
	}
	return sameIgnoringUpdatedAt(latest.Payload, draft.Payload)
}

func sameIgnoringUpdatedAt(a, b map[string]any) bool {
	strip := func(payload map[string]any) string {
		cp := CloneMap(payload)
		if item, ok := cp["item"].(map[string]any); ok && item != nil {
			itemCp := CloneMap(item)
			delete(itemCp, "updatedAt")
			cp["item"] = itemCp
		}
		s, _ := CanonicalJSON(cp)
		return s
	}
	return strip(a) == strip(b)
}

func (r *TimelineImportRepository) preserveMeasuredMetadataTx(ctx context.Context, tx *sql.Tx, sessionID string, draft EventDraft) (EventDraft, error) {
	item, _ := draft.Payload["item"].(map[string]any)
	if item == nil {
		return draft, nil
	}
	itemID := asString(item["id"])
	prev, err := r.db.eventLog.latestFullTimelineEventForItem(sessionID, itemID, true)
	if err != nil {
		return draft, err
	}
	if prev == nil {
		return draft, nil
	}
	measured, _ := prev.Payload["item"].(map[string]any)
	if measured == nil {
		return draft, nil
	}
	measuredStatus := asString(measured["status"])
	incomingStatus := asString(item["status"])
	_, measuredOpen := timelineOpenStatuses[measuredStatus]
	_, incomingOpen := timelineOpenStatuses[incomingStatus]
	if !measuredOpen && (incomingOpen || incomingStatus == "unknown") {
		out := draft
		out.Type = "timeline.item.completed"
		if t := asString(measured["turnId"]); t != "" {
			out.TurnID = t
		}
		out.Payload = map[string]any{"item": CloneMap(measured)}
		return out, nil
	}
	nextItem := CloneMap(item)
	if t := asString(measured["turnId"]); t != "" {
		nextItem["turnId"] = t
	}
	measuredDetail, _ := measured["detail"].(map[string]any)
	nextDetail := CloneMap(mapOrNil(item["detail"]))
	if measuredDetail != nil {
		if inh, _ := measuredDetail["inherited"].(bool); inh {
			nextDetail["inherited"] = true
		}
		if m := asString(measuredDetail["model"]); m != "" {
			nextDetail["model"] = m
		}
		if e := asString(measuredDetail["effort"]); e != "" {
			nextDetail["effort"] = e
		}
		if metrics, ok := measuredDetail["metrics"]; ok && metrics != nil {
			nextDetail["metrics"] = cloneAny(metrics)
			nextItem["status"] = measured["status"]
			if uAt, ok := measured["updatedAt"]; ok && uAt != nil {
				nextItem["updatedAt"] = uAt
			}
		}
	}
	nextItem["detail"] = nextDetail
	out := draft
	if t := asString(measured["turnId"]); t != "" {
		out.TurnID = t
	}
	nextPayload := CloneMap(draft.Payload)
	nextPayload["item"] = nextItem
	out.Payload = nextPayload
	return out, nil
}
