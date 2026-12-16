package chatruntime

import (
	"cmp"
	"context"
	"database/sql"
	"net/http"
	"slices"
	"strings"
)

// ReadTimelinePage 保留事件仓库的单页上限。Store 的条目分页另有 200 条上限。
func (r *EventRepository) ReadTimelinePage(ctx context.Context, sessionID, before string, limit int) ([]EventEnvelope, bool, error) {
	if limit <= 0 {
		limit = InitialTimelineItemLimit
	}
	var events []EventEnvelope
	var more bool
	err := r.db.withReadTx(ctx, func(tx *sql.Tx) error {
		var err error
		events, more, err = readTimelinePageTx(ctx, tx, sessionID, before, min(limit, 100), rawTimeline)
		return err
	})
	return events, more, err
}

func readTimelinePageTx(ctx context.Context, tx *sql.Tx, sessionID, before string, limit int, mode timelineReadMode) ([]EventEnvelope, bool, error) {
	events := []EventEnvelope{}
	more, err := scanTimelinePagesTx(ctx, tx, sessionID, before, limit, 1, mode, func(page []EventEnvelope) bool {
		events = page
		return false
	})
	return events, more, err
}

type timelineReadMode uint8

const (
	rawTimeline timelineReadMode = iota
	chatProjection
)

func projectionMode(session *Session) timelineReadMode {
	// Only Go Chat writes deltas keyed by the same ID as the full item.
	// Native imports, stage receipts and raw event readers need full history.
	if IsChatSession(session) && session.RuntimeBinding["version"] == "go-chat-v2" && !stageOwnedSession(session) {
		return chatProjection
	}
	return rawTimeline
}

type timelineKey struct {
	id       string
	firstSeq int64
}

// Group only the item keys once per request. Fetch payloads one page at a time:
// even a single unused page can contain megabytes of tool output. The read-only
// transaction keeps firstSeq and the replay in the same SQLite snapshot.
func scanTimelinePagesTx(ctx context.Context, tx *sql.Tx, sessionID, before string, size, pages int, mode timelineReadMode, next func([]EventEnvelope) bool) (bool, error) {
	keys, err := timelineKeys(ctx, tx, sessionID, strings.TrimSpace(before), size*pages+1)
	if err != nil {
		return false, err
	}
	for len(keys) > 0 && pages > 0 {
		n := min(size, len(keys))
		events, err := timelineEvents(ctx, tx, sessionID, keys[:n], mode)
		if err != nil {
			return false, err
		}
		keys = keys[n:]
		if !next(events) {
			break
		}
		pages--
	}
	return len(keys) > 0, nil
}

func timelineKeys(ctx context.Context, tx *sql.Tx, sessionID, before string, limit int) ([]timelineKey, error) {
	var beforeSeq sql.NullInt64
	if before != "" {
		if err := tx.QueryRowContext(ctx, `
			SELECT MIN(seq) FROM chat_runtime_events
			WHERE session_id = ? AND item_id = ? AND type LIKE 'timeline.item.%'
		`, sessionID, before).Scan(&beforeSeq); err != nil {
			return nil, err
		}
		if !beforeSeq.Valid {
			return nil, NewError("chat_timeline_cursor_not_found", http.StatusBadRequest, nil)
		}
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT item_id, MIN(seq) AS first_seq FROM chat_runtime_events
		WHERE session_id = ? AND item_id IS NOT NULL AND type LIKE 'timeline.item.%'
		  AND (? IS NULL OR seq < ?)
		GROUP BY item_id ORDER BY first_seq DESC LIMIT ?
	`, sessionID, beforeSeq, beforeSeq, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []timelineKey
	for rows.Next() {
		var key timelineKey
		if err := rows.Scan(&key.id, &key.firstSeq); err != nil {
			return nil, err
		}
		if strings.TrimSpace(key.id) != "" {
			keys = append(keys, key)
		}
	}
	return keys, rows.Err()
}

func timelineEvents(ctx context.Context, tx *sql.Tx, sessionID string, keys []timelineKey, mode timelineReadMode) ([]EventEnvelope, error) {
	// The oldest selected firstSeq is a safe lower bound for the replay index.
	// Don't cap at the cursor: an older item may have been updated after it.
	args := make([]any, 0, len(keys)+2)
	args = append(args, sessionID, keys[len(keys)-1].firstSeq)
	for _, key := range keys {
		args = append(args, key.id)
	}
	placeholders := "?" + strings.Repeat(",?", len(keys)-1)
	query := `
		SELECT event_id, session_id, seq, schema, type, at, turn_id, run_id, item_id, source_json, payload_json
		FROM chat_runtime_events
		WHERE session_id = ? AND seq >= ? AND item_id IN (` + placeholders + `)
		  AND type LIKE 'timeline.item.%'`
	if mode == chatProjection {
		// ProjectTimeline replaces all earlier chunks on a full item. Keep every
		// full event (including the first, for ordering) and the live suffix.
		// CROSS JOIN drives indexed seeks by page key, not a scan of the session
		// per item. Both passes share the cursor's read transaction.
		query = `
			WITH page AS (
				SELECT item_id, COALESCE(MAX(seq) FILTER (WHERE type IN (
					'timeline.item.started', 'timeline.item.updated', 'timeline.item.completed'
				)), 0) AS last_full
				FROM chat_runtime_events
				WHERE session_id = ?1 AND seq >= ?2 AND item_id IN (` + placeholders + `)
				GROUP BY item_id
			)
			SELECT e.event_id, e.session_id, e.seq, e.schema, e.type, e.at, e.turn_id,
			       e.run_id, e.item_id, e.source_json, e.payload_json
			FROM page CROSS JOIN chat_runtime_events e
			WHERE e.session_id = ?1 AND e.seq >= ?2 AND e.item_id = page.item_id
			  AND e.type LIKE 'timeline.item.%'
			  AND (e.type <> 'timeline.item.delta' OR e.seq > page.last_full)`
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	// ORDER BY seq here makes SQLite walk the entire replay tail on older
	// pages. Seek by item instead, then restore event order on the selected
	// rows only. (session_id, seq) is unique, including late deltas.
	events, err := scanEventRows(rows)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(events, func(a, b EventEnvelope) int { return cmp.Compare(a.Seq, b.Seq) })
	return events, nil
}
