package networkidentity

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
)

// Reconcile every positive member in the bound snapshot, without treating
// the other four categories as complete current sets. A later legitimate
// local classification can add rows, but cannot invalidate an old member.
// Stream bounded typed projections and keep only a bounded per-kind seen
// set; never materialize raw approvals or SQLite payloads as a cache.
func (h *historyIndex) reconcile(ctx context.Context, db *sql.DB, complete bool) error {
	if e := verifyHistorySchema(ctx, db, h.migratedDispositions, h.migratedExchanges, h.migratedOutbox); e != nil {
		return e
	}
	// A previously archived exchange cannot be resurrected as a live
	// key, stage, or commit. The archive operation excludes all of them.
	var live int
	if e := db.QueryRowContext(ctx, `SELECT count(*) FROM clipboard_exchange_history h WHERE h.archived=1 AND (
 EXISTS (SELECT 1 FROM clipboard_peer_keys k WHERE k.node_id=h.node_id AND CAST(k.exchange_id AS TEXT)=h.exchange_id)
 OR EXISTS (SELECT 1 FROM clipboard_key_stages k WHERE k.node_id=h.node_id AND CAST(k.exchange_id AS TEXT)=h.exchange_id)
 OR EXISTS (SELECT 1 FROM clipboard_key_commits k WHERE k.node_id=h.node_id AND CAST(k.exchange_id AS TEXT)=h.exchange_id))`).Scan(&live); e != nil {
		return e
	}
	if live != 0 {
		return ErrHistoryIndex
	}

	if h.migratedExchanges {
		if e := h.reconcileExternalExchanges(ctx, db); e != nil {
			return e
		}
	}
	if h.migratedOutbox {
		if e := h.reconcileExternalOutbox(ctx, db); e != nil {
			return e
		}
	}
	for _, kind := range []int{0, 1, 2, 4} {
		if kind == 4 && h.migratedOutbox {
			continue
		}
		if h.migratedExchanges && (kind == 1 || kind == 2) {
			continue
		}

		if kind == 0 && h.migratedDispositions {
			if e := h.reconcileExternalDispositions(ctx, db); e != nil {
				return e
			}
			continue
		}
		if e := h.reconcileKind(ctx, db, kind, complete); e != nil {
			return e
		}
	}
	var bad int
	if e := db.QueryRowContext(ctx, `SELECT count(*) FROM main.clipboard_inbox_disposition_archive a
 WHERE NOT EXISTS (SELECT 1 FROM main.clipboard_inbox_cursors c WHERE c.issuer=a.issuer
 AND typeof(c.cursor)='integer' AND c.cursor>a.cursor AND typeof(c.digest)='blob' AND length(c.digest)=32)
 OR EXISTS (SELECT 1 FROM main.clipboard_inbox_dispositions d WHERE d.issuer=a.issuer AND d.cursor=a.cursor)`).Scan(&bad); e != nil {
		return e
	}
	if bad != 0 {
		return ErrHistoryIndex
	}
	return ctx.Err()
}
func (h *historyIndex) reconcileKind(ctx context.Context, db *sql.DB, kind int, complete bool) (err error) {
	spec := metadataQueries[kind]
	// The existing bounded projection checks SQLite storage types before
	// driver allocation; limit the scan even if a malformed table exceeds
	// its normal archive capacity. Compare positive members exactly.
	rows, e := db.QueryContext(ctx, boundedArchiveQuery(spec.query, spec.types)+" LIMIT 262145")
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	expected := 0
	switch kind {
	case 0:
		expected = len(h.disposition)
	case 1:
		expected = len(h.exchange)
	case 2:
		expected = len(h.confirmed)
	case 4:
		expected = len(h.outbox)
	}
	seen := make(map[[2]string]struct{}, expected)
	n := 0
	for rows.Next() {
		if e = ctx.Err(); e != nil {
			return e
		}
		n++
		if n > 262144 {
			return ErrHistoryIndex
		}
		v := make([]any, len(spec.types))
		args := make([]any, len(v))
		for i := range v {
			args[i] = &v[i]
		}
		if e = rows.Scan(args...); e != nil {
			return e
		}
		for i, x := range v {
			if !archiveField(x, spec.types[i]) {
				return ErrHistoryIndex
			}
		}
		if !validMetadataArchiveRow(spec.name, v) {
			return ErrHistoryIndex
		}
		k := [2]string{v[0].(string), ""}
		if kind == 0 {
			k[1] = strconv.FormatInt(v[1].(int64), 10)
		} else {
			k[1] = v[1].(string)
		}
		var hit, match bool
		switch kind {
		case 0:
			value, ok := h.disposition[k]
			hit = ok
			if hit {
				sum, e := historyDispositionDigest(v)
				if e != nil {
					return e
				}
				match = sum == value
			}
		case 1:
			value, ok := h.exchange[k]
			hit = ok
			match = value == v[2].(int64)
		case 2:
			value, ok := h.confirmed[k]
			hit = ok
			match = value == confirmedEntry(v)
		case 4:
			value, ok := h.outbox[k]
			hit = ok
			match = value == outboxEntry(v)
		}
		if !hit {
			if complete {
				return ErrHistoryIndex
			}
			continue
		}
		if _, duplicate := seen[k]; duplicate || !match {
			return ErrHistoryIndex
		}
		seen[k] = struct{}{}
	}
	if e = rows.Err(); e != nil {
		return e
	}
	if len(seen) != expected {
		return ErrHistoryIndex
	}
	return nil
}
func historyDispositionDigest(v []any) ([32]byte, error) {
	raw, e := json.Marshal(v)
	if e != nil {
		return [32]byte{}, e
	}
	return sha256.Sum256(raw), nil
}
