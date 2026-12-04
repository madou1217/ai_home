package networkidentity

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Exact schemas shipped by the current CREATE statements and the historical
// revision/archive ALTER migrations. Reject altered collations, generated
// columns, foreign keys, implicit replacement policies and extra indexes.
func verifyHistorySchema(ctx context.Context, db *sql.DB, migratedDispositions, migratedExchanges, migratedOutbox bool) (err error) {
	type object struct{ kind, table, ddl, legacy string }
	expected := map[string]object{
		"clipboard_exchange_history": {"table", "clipboard_exchange_history", `CREATE TABLE clipboard_exchange_history (
 node_id TEXT NOT NULL,
 exchange_id TEXT NOT NULL,
 aborted_epoch INTEGER NOT NULL DEFAULT 0 CHECK(aborted_epoch>=0), archived INTEGER NOT NULL DEFAULT 0 CHECK(typeof(archived)='integer' AND archived IN (0,1)),
 PRIMARY KEY(node_id,exchange_id)
) WITHOUT ROWID`, ""},
		"clipboard_confirmed_history": {"table", "clipboard_confirmed_history", `CREATE TABLE clipboard_confirmed_history (
 node_id TEXT NOT NULL,
 exchange_id TEXT NOT NULL,
 local_epoch INTEGER NOT NULL,
 peer_epoch INTEGER NOT NULL,
 local_generation INTEGER NOT NULL,
 peer_generation INTEGER NOT NULL,
 expires_at INTEGER NOT NULL,
 PRIMARY KEY(node_id,exchange_id)
) WITHOUT ROWID`, ""},
		"clipboard_inbox_disposition_archive": {"table", "clipboard_inbox_disposition_archive", `CREATE TABLE clipboard_inbox_disposition_archive (
 issuer TEXT NOT NULL,
 cursor INTEGER NOT NULL CHECK(cursor>0),
 digest BLOB NOT NULL CHECK(length(digest)=32),
 approval BLOB NOT NULL,
 retired_at INTEGER NOT NULL,
 archived_at INTEGER NOT NULL CHECK(archived_at>=retired_at),
 PRIMARY KEY(issuer,cursor)
) WITHOUT ROWID`, ""},
		"clipboard_inbox_dispositions": {"table", "clipboard_inbox_dispositions", `CREATE TABLE clipboard_inbox_dispositions (
 issuer TEXT NOT NULL,
 cursor INTEGER NOT NULL CHECK(cursor>0),
 digest BLOB NOT NULL CHECK(length(digest)=32),
 approval BLOB NOT NULL,
 retired_at INTEGER NOT NULL,
 PRIMARY KEY(issuer,cursor)
) WITHOUT ROWID`, ""},
		"clipboard_inbox_cursors": {"table", "clipboard_inbox_cursors", `CREATE TABLE clipboard_inbox_cursors (
 issuer TEXT PRIMARY KEY,
 cursor INTEGER NOT NULL CHECK(cursor>0),
 digest BLOB NOT NULL CHECK(length(digest)=32)
)`, ""},
		"clipboard_outbox": {"table", "clipboard_outbox", `CREATE TABLE clipboard_outbox (
 seq INTEGER PRIMARY KEY AUTOINCREMENT,
 issuer TEXT NOT NULL,
 message_id TEXT NOT NULL,
 issuer_epoch INTEGER NOT NULL CHECK(issuer_epoch>0),
 expires_at INTEGER NOT NULL,
 digest BLOB NOT NULL CHECK(length(digest)=32),
 envelope BLOB,
 state TEXT NOT NULL CHECK(state IN ('pending','accepted','blocked','expired','retired')),
 attempts INTEGER NOT NULL DEFAULT 0 CHECK(attempts>=0 AND attempts<=8),
 revision INTEGER NOT NULL DEFAULT 1 CHECK(typeof(revision)='integer' AND revision>=1),
 next_attempt INTEGER NOT NULL DEFAULT 0,
 cursor INTEGER NOT NULL DEFAULT 0,
 reason TEXT NOT NULL DEFAULT '',
 lease TEXT NOT NULL DEFAULT '',
 lease_until INTEGER NOT NULL DEFAULT 0, archived INTEGER NOT NULL DEFAULT 0 CHECK(typeof(archived)='integer' AND archived IN (0,1) AND (archived=0 OR (state IN ('accepted','expired','retired') AND envelope IS NULL AND lease='' AND lease_until=0 AND next_attempt=0))),
 UNIQUE(issuer,message_id)
)`, `CREATE TABLE clipboard_outbox (
 seq INTEGER PRIMARY KEY AUTOINCREMENT,
 issuer TEXT NOT NULL,
 message_id TEXT NOT NULL,
 issuer_epoch INTEGER NOT NULL CHECK(issuer_epoch>0),
 expires_at INTEGER NOT NULL,
 digest BLOB NOT NULL CHECK(length(digest)=32),
 envelope BLOB,
 state TEXT NOT NULL CHECK(state IN ('pending','accepted','blocked','expired','retired')),
 attempts INTEGER NOT NULL DEFAULT 0 CHECK(attempts>=0 AND attempts<=8),
 next_attempt INTEGER NOT NULL DEFAULT 0,
 cursor INTEGER NOT NULL DEFAULT 0,
 reason TEXT NOT NULL DEFAULT '',
 lease TEXT NOT NULL DEFAULT '',
 lease_until INTEGER NOT NULL DEFAULT 0, revision INTEGER NOT NULL DEFAULT 1 CHECK(typeof(revision)='integer' AND revision>=1), archived INTEGER NOT NULL DEFAULT 0 CHECK(typeof(archived)='integer' AND archived IN (0,1) AND (archived=0 OR (state IN ('accepted','expired','retired') AND envelope IS NULL AND lease='' AND lease_until=0 AND next_attempt=0))),
 UNIQUE(issuer,message_id)
)`},
		"clipboard_exchange_active": {"index", "clipboard_exchange_history", `CREATE INDEX clipboard_exchange_active
 ON clipboard_exchange_history(node_id,exchange_id) WHERE archived=0`, ""},
		"clipboard_outbox_active": {"index", "clipboard_outbox", `CREATE INDEX clipboard_outbox_active
 ON clipboard_outbox(issuer,seq) WHERE archived=0`, ""},
		"clipboard_outbox_head":                      {"index", "clipboard_outbox", "CREATE INDEX clipboard_outbox_head ON clipboard_outbox(issuer,state,seq)", ""},
		"sqlite_autoindex_clipboard_outbox_1":        {"index", "clipboard_outbox", "", ""},
		"sqlite_autoindex_clipboard_inbox_cursors_1": {"index", "clipboard_inbox_cursors", "", ""},
		"clipboard_outbox_revision_guard":            {"trigger", "clipboard_outbox", schemaFenceTriggers["clipboard_outbox_revision_guard"].sql, ""},
	}
	if migratedDispositions {
		x := expected["clipboard_inbox_disposition_archive"]
		x.ddl = strings.Replace(x.ddl, ",\n PRIMARY KEY(issuer,cursor)", ", "+migratedDispositionColumn+",\n PRIMARY KEY(issuer,cursor)", 1)
		expected["clipboard_inbox_disposition_archive"] = x
	}
	if migratedExchanges {
		for table, column := range map[string]string{"clipboard_exchange_history": migratedExchangeColumn, "clipboard_confirmed_history": migratedConfirmedColumn} {
			x := expected[table]
			x.ddl = strings.Replace(x.ddl, ",\n PRIMARY KEY(node_id,exchange_id)", ", "+column+",\n PRIMARY KEY(node_id,exchange_id)", 1)
			expected[table] = x
		}
	}
	if migratedOutbox {
		x := expected["clipboard_outbox"]
		x.ddl = strings.Replace(x.ddl, ",\n UNIQUE(issuer,message_id)", ", "+migratedOutboxColumn+",\n UNIQUE(issuer,message_id)", 1)
		x.legacy = strings.Replace(x.legacy, ",\n UNIQUE(issuer,message_id)", ", "+migratedOutboxColumn+",\n UNIQUE(issuer,message_id)", 1)
		expected["clipboard_outbox"] = x
	}
	rows, e := db.QueryContext(ctx, `SELECT type,name,tbl_name,CASE WHEN sql IS NULL THEN '' WHEN typeof(sql)='text' AND octet_length(sql)<=4096 THEN sql ELSE 'invalid' END
 FROM main.sqlite_schema WHERE lower(tbl_name) IN ('clipboard_exchange_history','clipboard_confirmed_history','clipboard_inbox_disposition_archive','clipboard_inbox_dispositions','clipboard_inbox_cursors','clipboard_outbox') LIMIT 13`)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var kind, name, table, ddl string
		if e = rows.Scan(&kind, &name, &table, &ddl); e != nil {
			return e
		}
		spec, ok := expected[name]
		if !ok || kind != spec.kind || table != spec.table || (ddl != spec.ddl && (spec.legacy == "" || ddl != spec.legacy)) {
			return ErrHistoryIndex
		}
		delete(expected, name)
	}
	if e = rows.Err(); e != nil {
		return e
	}
	if len(expected) != 0 {
		return ErrHistoryIndex
	}
	return nil
}
