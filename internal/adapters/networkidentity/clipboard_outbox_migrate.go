package networkidentity

import (
	"context"
	"database/sql"
	"errors"
	"sort"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
)

const migratedOutboxColumn = "outbox_authority INTEGER NOT NULL DEFAULT 1 CHECK(typeof(outbox_authority)='integer' AND outbox_authority=1)"

type externalOutboxRow struct {
	id    string
	value outboxIndexEntry
}

func deleteMigratedOutbox(ctx context.Context, tx *sql.Tx) error {
	var n int64
	if e := tx.QueryRowContext(ctx, "SELECT count(*) FROM main.clipboard_outbox WHERE archived=1 AND "+outboxArchiveTerminal).Scan(&n); e != nil || n > outboxArchiveTotal {
		return ErrHistoryIndex
	}
	if _, e := tx.ExecContext(ctx, "ALTER TABLE main.clipboard_outbox ADD COLUMN "+migratedOutboxColumn); e != nil {
		return e
	}
	r, e := tx.ExecContext(ctx, "DELETE FROM main.clipboard_outbox WHERE archived=1 AND "+outboxArchiveTerminal)
	if e != nil {
		return e
	}
	removed, e := r.RowsAffected()
	if e != nil || removed != n {
		return ErrHistoryIndex
	}
	return nil
}
func verifyExternalOutboxAbsent(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, issuer network.NodeID, id string, v outboxIndexEntry) error {
	var n int
	if e := q.QueryRowContext(ctx, "SELECT count(*) FROM main.clipboard_outbox WHERE (issuer=? AND message_id=?) OR seq=?", issuer, id, v.seq).Scan(&n); e != nil {
		return e
	}
	if n != 0 {
		return ErrHistoryIndex
	}
	return nil
}
func (h *historyIndex) reconcileExternalOutbox(ctx context.Context, db *sql.DB) error {
	if len(h.outbox) > outboxArchiveTotal {
		return ErrHistoryIndex
	}
	high := h.outboxHigh
	if h.disk == nil {
		high = 0
		h.outboxByIssuer = make(map[string][]externalOutboxRow)
		h.outboxSequences = make(map[int64]struct{}, len(h.outbox))
		for k, v := range h.outbox {
			if e := ctx.Err(); e != nil {
				return e
			}
			if !network.ValidNodeID(network.NodeID(k[0])) || !wire.ValidMessageID(k[1]) || v.seq <= 0 {
				return ErrHistoryIndex
			}
			if _, hit := h.outboxSequences[v.seq]; hit {
				return ErrHistoryIndex
			}
			h.outboxSequences[v.seq] = struct{}{}
			h.outboxByIssuer[k[0]] = append(h.outboxByIssuer[k[0]], externalOutboxRow{k[1], v})
			if len(h.outboxByIssuer[k[0]]) > h.archivePrincipalLimit(outboxArchivePerIssuer) {
				return ErrHistoryIndex
			}
			high = max(high, v.seq)
		}
		h.outboxHigh = high
		for _, rows := range h.outboxByIssuer {
			sort.Slice(rows, func(i, j int) bool { return rows[i].value.seq > rows[j].value.seq })
		}
	} else if h.disk.counts[4] > outboxArchiveTotal {
		return ErrHistoryIndex
	}
	// Preserve AUTOINCREMENT high-water even if all local rows were deleted.
	var n int
	var ddl string
	if e := db.QueryRowContext(ctx, "SELECT sql FROM main.sqlite_schema WHERE type='table' AND name='sqlite_sequence'").Scan(&ddl); e != nil || ddl != "CREATE TABLE sqlite_sequence(name,seq)" {
		return ErrHistoryIndex
	}
	if e := db.QueryRowContext(ctx, "SELECT count(*) FROM main.sqlite_sequence WHERE typeof(name)!='text' OR name NOT IN ('path_versions','clipboard_outbox') OR typeof(seq)!='integer' OR seq<0").Scan(&n); e != nil || n != 0 {
		return ErrHistoryIndex
	}
	if e := db.QueryRowContext(ctx, "SELECT count(*) FROM (SELECT name FROM main.sqlite_sequence GROUP BY name COLLATE BINARY HAVING count(*)!=1)").Scan(&n); e != nil || n != 0 {
		return ErrHistoryIndex
	}
	var seq int64
	e := db.QueryRowContext(ctx, "SELECT seq FROM main.sqlite_sequence WHERE name='clipboard_outbox'").Scan(&seq)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	rows, e := db.QueryContext(ctx, `SELECT CASE WHEN typeof(issuer)='text' AND octet_length(issuer)=71 THEN issuer ELSE '' END,
 CASE WHEN typeof(message_id)='text' AND octet_length(message_id)=32 THEN message_id ELSE '' END,
 seq, CASE WHEN typeof(archived)='integer' THEN archived ELSE -1 END FROM main.clipboard_outbox LIMIT ?`, outboxRows+1)
	if e != nil {
		return e
	}
	defer rows.Close()
	counts := map[string]int{}
	n = 0
	for rows.Next() {
		var k [2]string
		var v, a int64
		if e = rows.Scan(&k[0], &k[1], &v, &a); e != nil {
			return e
		}
		n++
		counts[k[0]]++
		if n > outboxRows || counts[k[0]] > outboxIssuerRows || v <= 0 || a != 0 || !network.ValidNodeID(network.NodeID(k[0])) || !wire.ValidMessageID(k[1]) {
			return ErrHistoryIndex
		}
		if _, hit, e := h.outboxValue(ctx, k[0], k[1]); e != nil {
			return e
		} else if hit {
			return ErrHistoryIndex
		}
		if hit, e := h.hasSequence(ctx, v); e != nil {
			return e
		} else if hit {
			return ErrHistoryIndex
		}
		high = max(high, v)
	}
	if e = rows.Err(); e != nil {
		return e
	}
	if seq < high {
		return ErrHistoryIndex
	}
	return ctx.Err()
}
func externalOutboxStatus(issuer network.NodeID, id string, v outboxIndexEntry) wire.OutboxStatus {
	return wire.OutboxStatus{Issuer: issuer, MessageID: id, State: wire.OutboxState(v.state), Attempts: int(v.attempts), Revision: v.revision, Cursor: v.cursor, Reason: v.reason}
}
func (s *Store) externalOutbox(ctx context.Context, issuer network.NodeID, id string) (outboxIndexEntry, bool, error) {
	if s.receiptIndex == nil || !s.receiptIndex.history.migratedOutbox {
		return outboxIndexEntry{}, false, nil
	}
	return s.receiptIndex.history.outboxValue(ctx, string(issuer), id)
}

// Recheck the independent external floor and the local high-water in the
// same immediate writer transaction as every fresh allocation.
func outboxAllocationFloor(ctx context.Context, tx identityTx) (int64, error) {
	h := historyForTx(tx)
	if h == nil || !h.migratedOutbox {
		return 0, nil
	}
	var count int
	var watermark, local int64
	if e := tx.QueryRowContext(ctx, `SELECT count(*),coalesce(max(CASE WHEN typeof(seq)='integer' AND seq>=0 THEN seq ELSE -1 END),0) FROM main.sqlite_sequence WHERE name='clipboard_outbox'`).Scan(&count, &watermark); e != nil {
		return 0, e
	}
	if e := tx.QueryRowContext(ctx, "SELECT coalesce(max(seq),0) FROM main.clipboard_outbox").Scan(&local); e != nil {
		return 0, e
	}
	if count > 1 || watermark < 0 || watermark < max(h.outboxHigh, local) || watermark == 1<<63-1 {
		return 0, ErrHistoryIndex
	}
	return watermark, nil
}
func verifyOutboxAllocation(ctx context.Context, tx identityTx, issuer network.NodeID, id string, before int64) error {
	h := historyForTx(tx)
	if h == nil || !h.migratedOutbox {
		return nil
	}
	var seq int64
	if e := tx.QueryRowContext(ctx, "SELECT seq FROM main.clipboard_outbox WHERE issuer=? AND message_id=?", issuer, id).Scan(&seq); e != nil {
		return e
	}
	if seq <= before || seq <= h.outboxHigh {
		return ErrHistoryIndex
	}
	if hit, e := h.hasSequence(ctx, seq); e != nil {
		return e
	} else if hit {
		return ErrHistoryIndex
	}
	// SQLite must have recorded this exact allocation, not a stale/ambiguous
	// watermark. Allow the final representable allocation, but not another.
	var n int
	if e := tx.QueryRowContext(ctx, "SELECT count(*) FROM main.sqlite_sequence WHERE name='clipboard_outbox' AND typeof(seq)='integer' AND seq=?", seq).Scan(&n); e != nil || n != 1 {
		return ErrHistoryIndex
	}
	return nil
}
