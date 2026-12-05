package networkidentity

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"github.com/madou1217/ai_home/core/network"
)

const migratedDispositionColumn = "disposition_authority INTEGER NOT NULL DEFAULT 1 CHECK(typeof(disposition_authority)='integer' AND disposition_authority=1)"

// Only the already reconciled archived table is removed. Active approvals
// and the authoritative issuer cursor are never rewritten.
func deleteMigratedDispositions(ctx context.Context, tx *sql.Tx) error {
	var n int64
	if e := tx.QueryRowContext(ctx, "SELECT count(*) FROM main.clipboard_inbox_disposition_archive").Scan(&n); e != nil || n < 0 || n > dispositionArchiveTotal {
		return ErrHistoryIndex
	}
	if _, e := tx.ExecContext(ctx, "ALTER TABLE main.clipboard_inbox_disposition_archive ADD COLUMN "+migratedDispositionColumn); e != nil {
		return e
	}
	r, e := tx.ExecContext(ctx, "DELETE FROM main.clipboard_inbox_disposition_archive")
	if e != nil {
		return e
	}
	removed, e := r.RowsAffected()
	if e != nil || removed != n {
		return ErrHistoryIndex
	}
	return nil
}

// Unlike v4/v5 local reconciliation, every archived key is external-only.
// Verify the retained issuer cursor supersedes the largest archived cursor
// for every issuer, and reject any active/local archive overlap.
func (h *historyIndex) reconcileExternalDispositions(ctx context.Context, db *sql.DB) (err error) {
	var n int64
	if e := db.QueryRowContext(ctx, "SELECT count(*) FROM main.clipboard_inbox_disposition_archive").Scan(&n); e != nil || n != 0 {
		return ErrHistoryIndex
	}
	if h.disk != nil {
		if h.disk.counts[0] > dispositionArchiveTotal {
			return ErrHistoryIndex
		}
		if e := h.reconcileDiskDispositions(ctx, func(issuer string, cursor int64) error {
			if e := db.QueryRowContext(ctx, `SELECT count(*) FROM main.clipboard_inbox_cursors WHERE issuer=? AND typeof(issuer)='text' AND typeof(cursor)='integer' AND cursor>? AND typeof(digest)='blob' AND length(digest)=32`, issuer, cursor).Scan(&n); e != nil || n != 1 {
				return ErrHistoryIndex
			}
			return nil
		}); e != nil {
			return e
		}
	} else {
		high := map[string]int64{}
		counts := map[string]int{}
		for k := range h.disposition {
			if e := ctx.Err(); e != nil {
				return e
			}
			c, e := strconv.ParseInt(k[1], 10, 64)
			if e != nil || c <= 0 || !network.ValidNodeID(network.NodeID(k[0])) {
				return ErrHistoryIndex
			}
			high[k[0]] = max(high[k[0]], c)
			counts[k[0]]++
			if counts[k[0]] > h.archivePrincipalLimit(dispositionArchivePerIssuer) {
				return ErrHistoryIndex
			}
		}
		if len(h.disposition) > dispositionArchiveTotal {
			return ErrHistoryIndex
		}
		for issuer, cursor := range high {
			if e := db.QueryRowContext(ctx, `SELECT count(*) FROM main.clipboard_inbox_cursors WHERE issuer=? AND typeof(issuer)='text' AND typeof(cursor)='integer' AND cursor>? AND typeof(digest)='blob' AND length(digest)=32`, issuer, cursor).Scan(&n); e != nil || n != 1 {
				return ErrHistoryIndex
			}
		}
	}
	rows, e := db.QueryContext(ctx, `SELECT CASE WHEN typeof(issuer)='text' AND octet_length(issuer)=71 THEN issuer ELSE '' END, CASE WHEN typeof(cursor)='integer' THEN cursor ELSE 0 END FROM main.clipboard_inbox_dispositions LIMIT ?`, inboxDispositionsTotal+1)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	n = 0
	activeCounts := map[string]int{}
	for rows.Next() {
		var issuer string
		var cursor int64
		if e = rows.Scan(&issuer, &cursor); e != nil {
			return e
		}
		n++
		if n > inboxDispositionsTotal || cursor <= 0 || !network.ValidNodeID(network.NodeID(issuer)) {
			return ErrHistoryIndex
		}
		activeCounts[issuer]++
		if activeCounts[issuer] > inboxDispositionsPerIssuer {
			return ErrHistoryIndex
		}
		if hit, e := h.dispositionValue(ctx, issuer, cursor); e != nil {
			return e
		} else if hit {
			return ErrHistoryIndex
		}
	}
	return rows.Err()
}
