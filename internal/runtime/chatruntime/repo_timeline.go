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
		events, more, err = readTimelinePageTx(ctx, tx, sessionID, before, min(limit, 100))
		return err
	})
	return events, more, err
}

func readTimelinePageTx(ctx context.Context, tx *sql.Tx, sessionID, before string, limit int) ([]EventEnvelope, bool, error) {
	events := []EventEnvelope{}
	more, err := scanTimelinePagesTx(ctx, tx, sessionID, before, limit, 1, func(page []EventEnvelope) bool {
		events = page
		return false
	})
	return events, more, err
}

type timelineKey struct {
	id       string
	firstSeq int64
}

// Group only the item keys once per request. Fetch payloads one page at a time:
// even a single unused page can contain megabytes of tool output. The read-only
// transaction keeps firstSeq and the replay in the same SQLite snapshot.
func scanTimelinePagesTx(ctx context.Context, tx *sql.Tx, sessionID, before string, size, pages int, next func([]EventEnvelope) bool) (bool, error) {
	keys, err := timelineKeys(ctx, tx, sessionID, strings.TrimSpace(before), size*pages+1)
	if err != nil {
		return false, err
	}
	for len(keys) > 0 && pages > 0 {
		n := min(size, len(keys))
		events, err := timelineEvents(ctx, tx, sessionID, keys[:n])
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

func timelineEvents(ctx context.Context, tx *sql.Tx, sessionID string, keys []timelineKey) ([]EventEnvelope, error) {
	// The oldest selected firstSeq is a safe lower bound for the replay index.
	// Don't cap at the cursor: an older item may have been updated after it.
	args := make([]any, 0, len(keys)+2)
	args = append(args, sessionID, keys[len(keys)-1].firstSeq)
	for _, key := range keys {
		args = append(args, key.id)
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT event_id, session_id, seq, schema, type, at, turn_id, run_id, item_id, source_json, payload_json
		FROM chat_runtime_events
		WHERE session_id = ? AND seq >= ? AND item_id IN (?`+strings.Repeat(",?", len(keys)-1)+`)
		  AND type LIKE 'timeline.item.%'
	`, args...)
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
