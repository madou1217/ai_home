package networkidentity

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"os"
	"strings"

	"modernc.org/sqlite/vfs"
)

// Hash only the exact original typed tables/schema. Normalize the one declared
// S0->S1 index change and omit exactly the two separately verified new control
// tables. No history row, identity key, sqlite_sequence or unknown table is
// silently omitted. This is a streaming preservation check, not authority.
func hierarchicalImportHistoryDigest(ctx context.Context, f *os.File, after bool) (sum [32]byte, err error) {
	i, e := f.Stat()
	if e != nil {
		return sum, e
	}
	if i.Size() < 100 || i.Size() > compactionIdentityLimit {
		return sum, ErrClipboardHierarchicalLimit
	}
	name, owner, e := vfs.New(archivePinnedFS{file: f, size: i.Size()})
	if e != nil {
		return sum, e
	}
	defer func() { err = errors.Join(err, owner.Close()) }()
	db, e := sql.Open("sqlite", "file:identity.db?mode=ro&immutable=1&_pragma=query_only(1)&_pragma=temp_store(MEMORY)&_pragma=mmap_size(0)&vfs="+name)
	if e != nil {
		return sum, e
	}
	db.SetMaxOpenConns(1)
	defer func() { err = errors.Join(err, db.Close()) }()
	var temp int
	if e = db.QueryRowContext(ctx, "PRAGMA temp_store").Scan(&temp); e != nil || temp != 2 {
		return sum, ErrClipboardHierarchicalImportSource
	}
	h := sha256.New()
	_, _ = h.Write([]byte("aih-clipboard-import-source-retained/1\x00"))
	for _, q := range []string{"PRAGMA user_version", "PRAGMA application_id"} {
		var n int64
		if e = db.QueryRowContext(ctx, q).Scan(&n); e != nil {
			return sum, e
		}
		if e = compactHashValue(h, n); e != nil {
			return sum, e
		}
	}
	rows, e := db.QueryContext(ctx, `SELECT type,name,tbl_name,CASE WHEN sql IS NULL THEN NULL WHEN octet_length(sql)<=65536 THEN sql ELSE '' END FROM main.sqlite_schema ORDER BY type COLLATE BINARY,name COLLATE BINARY`)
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
		if after && (table == hierarchicalImportLayoutName || table == hierarchicalImportBindingName) {
			if kind != "table" || name != table {
				rows.Close()
				return sum, ErrClipboardHierarchicalImportSource
			}
			continue
		}
		if !compactionTables[table] || (kind != "table" && kind != "index" && kind != "trigger") {
			rows.Close()
			return sum, ErrClipboardHierarchicalImportSource
		}
		if name == legacyIdentityTable && kind == "index" {
			expected := segmentedHistoryFenceIndexSQL
			if after {
				expected = hierarchicalImportS1IndexSQL
			}
			if table != fencedIdentityTable || ddl != expected {
				rows.Close()
				return sum, ErrClipboardHierarchicalImportSource
			}
			ddl = segmentedHistoryFenceIndexSQL
		}
		for _, v := range []any{kind, name, table, ddl} {
			if e = compactHashValue(h, v); e != nil {
				rows.Close()
				return sum, e
			}
		}
		if kind == "table" {
			tables = append(tables, name)
			if len(tables) > len(compactionTables) {
				rows.Close()
				return sum, ErrClipboardHierarchicalImportSource
			}
		}
	}
	if e = errors.Join(rows.Err(), rows.Close()); e != nil {
		return sum, e
	}
	for _, table := range tables {
		if e = ctx.Err(); e != nil {
			return sum, e
		}
		if e = compactHashValue(h, table); e != nil {
			return sum, e
		}
		r, e := db.QueryContext(ctx, "SELECT * FROM main."+compactQuote(table)+" LIMIT 0")
		if e != nil {
			return sum, e
		}
		cols, e := r.Columns()
		if e = errors.Join(e, r.Close()); e != nil {
			return sum, e
		}
		if len(cols) == 0 || len(cols) > 64 {
			return sum, ErrClipboardHierarchicalImportSource
		}
		order := make([]string, 0, 2*len(cols))
		for _, col := range cols {
			q := compactQuote(col)
			order = append(order, "typeof("+q+") COLLATE BINARY", q+" COLLATE BINARY")
			if e = compactHashValue(h, col); e != nil {
				return sum, e
			}
		}
		r, e = db.QueryContext(ctx, "SELECT * FROM main."+compactQuote(table)+" ORDER BY "+strings.Join(order, ","))
		if e != nil {
			return sum, e
		}
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for n := range values {
			ptrs[n] = &values[n]
		}
		for r.Next() {
			if e = ctx.Err(); e != nil {
				r.Close()
				return sum, e
			}
			if e = r.Scan(ptrs...); e != nil {
				r.Close()
				return sum, e
			}
			if e = compactHashValue(h, "row"); e != nil {
				r.Close()
				return sum, e
			}
			for _, v := range values {
				if e = compactHashValue(h, v); e != nil {
					r.Close()
					return sum, e
				}
			}
			clear(values)
		}
		if e = errors.Join(r.Err(), r.Close()); e != nil {
			return sum, e
		}
		if e = compactHashValue(h, "end-table"); e != nil {
			return sum, e
		}
	}
	copy(sum[:], h.Sum(nil))
	return sum, nil
}
