package networkidentity

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"hash"
	"os"
	"strings"

	"modernc.org/sqlite/vfs"
)

// All shipped identity tables use named application keys, not implicit
// rowids. Reject other tables rather than silently renumber their rowids.
var compactionTables = map[string]bool{
	"device_identity_v2": true, "peer_trust": true, "path_candidates": true,
	"path_versions": true, "path_versions_migration": true, "sqlite_sequence": true,
	"clipboard_peer_keys": true, "clipboard_key_stages": true, "clipboard_key_commits": true,
	"clipboard_exchange_history": true, "clipboard_exchange_history_migration": true,
	"clipboard_key_recoveries": true, "clipboard_service_tokens": true,
	"clipboard_confirmed_history": true, "clipboard_inbox_dispositions": true,
	"clipboard_inbox_disposition_archive": true, "clipboard_inbox_receipts": true,
	"clipboard_outbox": true, "clipboard_resident_approval": true, "clipboard_inbox_cursors": true,
	"clipboard_receipt_index_binding": true,
}

func compactQuote(s string) string { return "\"" + strings.ReplaceAll(s, "\"", "\"\"") + "\"" }

func compactHashValue(h hash.Hash, v any) error {
	var t byte
	var raw []byte
	var n [8]byte
	switch x := v.(type) {
	case nil:
		t = 0
	case int64:
		t = 1
		binary.BigEndian.PutUint64(n[:], uint64(x))
		raw = n[:]
	case string:
		t = 2
		raw = []byte(x)
	case []byte:
		t = 3
		raw = x
	default:
		return ErrIdentityCompaction
	}
	h.Write([]byte{t})
	var l [8]byte
	binary.BigEndian.PutUint64(l[:], uint64(len(raw)))
	h.Write(l[:])
	h.Write(raw)
	return nil
}

// Exact schema text, user/application version and the typed logical
// multiset of each shipped table (including sqlite_sequence). ORDER BY
// storage type and binary value makes the stream independent of rowids.
func compactionLogicalDigest(ctx context.Context, f *os.File) (sum [32]byte, err error) {
	i, e := f.Stat()
	if e != nil {
		return sum, e
	}
	if i.Size() < 100 || i.Size() > compactionIdentityLimit {
		return sum, ErrIdentityCompaction
	}
	name, owner, e := vfs.New(archivePinnedFS{file: f, size: i.Size()})
	if e != nil {
		return sum, e
	}
	defer func() { err = errors.Join(err, owner.Close()) }()
	db, e := sql.Open("sqlite", "file:identity.db?mode=ro&immutable=1&_pragma=query_only(1)&_pragma=temp_store(MEMORY)&vfs="+name)
	if e != nil {
		return sum, e
	}
	db.SetMaxOpenConns(1)
	defer func() { err = errors.Join(err, db.Close()) }()
	var temp int
	if e = db.QueryRowContext(ctx, "PRAGMA temp_store").Scan(&temp); e != nil || temp != 2 {
		return sum, ErrIdentityCompaction
	}
	h := sha256.New()
	for _, q := range []string{"PRAGMA user_version", "PRAGMA application_id"} {
		var n int64
		if e = db.QueryRowContext(ctx, q).Scan(&n); e != nil {
			return sum, e
		}
		if e = compactHashValue(h, n); e != nil {
			return sum, e
		}
	}
	rows, e := db.QueryContext(ctx, "SELECT type,name,tbl_name,sql FROM main.sqlite_schema ORDER BY type COLLATE BINARY,name COLLATE BINARY")
	if e != nil {
		return sum, e
	}
	var tables []string
	for rows.Next() {
		var kind, name, table string
		var ddl any
		if e = rows.Scan(&kind, &name, &table, &ddl); e != nil {
			rows.Close()
			return sum, e
		}
		if !compactionTables[table] || (kind != "table" && kind != "index" && kind != "trigger") {
			rows.Close()
			return sum, ErrIdentityCompaction
		}
		for _, v := range []any{kind, name, table, ddl} {
			if e = compactHashValue(h, v); e != nil {
				rows.Close()
				return sum, e
			}
		}
		if kind == "table" {
			tables = append(tables, name)
		}
	}
	if e = errors.Join(rows.Err(), rows.Close()); e != nil {
		return sum, e
	}
	// sqlite_sequence has no UNIQUE constraint. Duplicate names make the
	// allocator's choice depend on physical row ordering, so reject ambiguity.
	var sequenceTables int
	if e = db.QueryRowContext(ctx, "SELECT count(*) FROM main.sqlite_schema WHERE type='table' AND name='sqlite_sequence' AND sql='CREATE TABLE sqlite_sequence(name,seq)'").Scan(&sequenceTables); e != nil || sequenceTables != 1 {
		return sum, ErrIdentityCompaction
	}
	var invalid int
	if e = db.QueryRowContext(ctx, `SELECT count(*) FROM main.sqlite_sequence WHERE typeof(name)!='text' OR name NOT IN ('path_versions','clipboard_outbox') OR typeof(seq)!='integer' OR seq<0`).Scan(&invalid); e != nil || invalid != 0 {
		return sum, ErrIdentityCompaction
	}
	if e = db.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT name FROM main.sqlite_sequence GROUP BY name COLLATE BINARY HAVING count(*)!=1)`).Scan(&invalid); e != nil || invalid != 0 {
		return sum, ErrIdentityCompaction
	}
	for _, t := range tables {
		if e = ctx.Err(); e != nil {
			return sum, e
		}
		if e = compactHashValue(h, t); e != nil {
			return sum, e
		}
		r, e := db.QueryContext(ctx, "SELECT * FROM main."+compactQuote(t)+" LIMIT 0")
		if e != nil {
			return sum, e
		}
		cols, e := r.Columns()
		if e = errors.Join(e, r.Close()); e != nil {
			return sum, e
		}
		if len(cols) == 0 || len(cols) > 64 {
			return sum, ErrIdentityCompaction
		}
		var order []string
		for _, c := range cols {
			q := compactQuote(c)
			order = append(order, "typeof("+q+") COLLATE BINARY", q+" COLLATE BINARY")
		}
		r, e = db.QueryContext(ctx, "SELECT * FROM main."+compactQuote(t)+" ORDER BY "+strings.Join(order, ","))
		if e != nil {
			return sum, e
		}
		values := make([]any, len(cols))
		ptr := make([]any, len(cols))
		for j := range values {
			ptr[j] = &values[j]
		}
		for r.Next() {
			if e = r.Scan(ptr...); e != nil {
				r.Close()
				return sum, e
			}
			h.Write([]byte{0xff})
			for _, v := range values {
				if e = compactHashValue(h, v); e != nil {
					r.Close()
					return sum, e
				}
			}
		}
		if e = errors.Join(r.Err(), r.Close()); e != nil {
			return sum, e
		}
		h.Write([]byte{0xfe})
	}
	copy(sum[:], h.Sum(nil))
	return sum, nil
}
