package networkidentity

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
	"modernc.org/sqlite/vfs"
)

var ErrReceiptIndex = errors.New("clipboard_external_receipt_index_invalid")

// ReceiptIndexConfig selects one registered, complete archived-receipt
// snapshot. It is a per-process opt-in, not a durable migration policy.
type ReceiptIndexConfig struct {
	Directory string
	Revision  int64
}

func (c ReceiptIndexConfig) Valid() bool {
	return filepath.IsAbs(c.Directory) && filepath.Clean(c.Directory) == c.Directory && c.Revision > 0 && len(c.Directory) <= 4096 && utf8.ValidString(c.Directory) && !strings.ContainsAny(c.Directory, "\x00\r\n")
}
func ParseReceiptIndexConfig(lookup func(string) (string, bool)) (*ReceiptIndexConfig, error) {
	dir, d := lookup("AIH_NETWORK_RECEIPT_INDEX_DIR")
	rev, r := lookup("AIH_NETWORK_RECEIPT_INDEX_REVISION")
	if !d && !r {
		return nil, nil
	}
	n, e := strconv.ParseInt(rev, 10, 64)
	cfg := ReceiptIndexConfig{dir, n}
	if !d || !r || e != nil || strconv.FormatInt(n, 10) != rev || !cfg.Valid() {
		return nil, ErrReceiptIndex
	}
	return &cfg, nil
}

type receiptIndexKey struct{ sender, id string }
type receiptIndexEntry struct {
	digest [32]byte
	expiry int64
}

// Only published after the entire catalog-bound byte stream passes
// validation and every archived local receipt matches it. Immutable for
// the lifetime of one Store; no external disk read on the import path.
type receiptIndex struct {
	entries  map[receiptIndexKey]receiptIndexEntry
	digest   string
	history  historyIndex
	complete bool
	migrated bool
}

func loadReceiptIndex(ctx context.Context, root string, w *witnessOwner, cfg ReceiptIndexConfig) (result *receiptIndex, err error) {
	if w.record.State != "clean" {
		return nil, ErrReceiptIndex
	}
	return loadReceiptIndexSnapshot(ctx, root, w, cfg)
}

// Shared parser only. Ordinary admission retains its clean-state gate;
// compaction may call this after authenticating its own running marker.
func loadReceiptIndexSnapshot(ctx context.Context, root string, w *witnessOwner, cfg ReceiptIndexConfig) (result *receiptIndex, err error) {
	if !cfg.Valid() {
		return nil, ErrReceiptIndex
	}
	var ddl string
	if e := w.db.QueryRowContext(ctx, "SELECT CASE WHEN length(sql)<=1024 THEN sql ELSE '' END FROM main.sqlite_schema WHERE name='metadata_archive_catalog' AND type='table'").Scan(&ddl); e != nil {
		return nil, e
	}
	want := strings.TrimSuffix(strings.TrimSpace(strings.Replace(metadataArchiveSchema, "CREATE TABLE IF NOT EXISTS ", "CREATE TABLE ", 1)), ";")
	if ddl != want {
		return nil, ErrReceiptIndex
	}
	record, e := findArchive(ctx, w, cfg.Revision)
	if e != nil {
		return nil, e
	}
	if record.Counts[3] > receiptArchiveTotal {
		return nil, ErrReceiptIndex
	}
	dir, e := openArchiveDirectory(root, w.path, cfg.Directory)
	if e != nil {
		return nil, e
	}
	defer func() {
		err = errors.Join(err, dir.lease.Close())
		if err != nil {
			result = nil
		}
	}()
	idx := &receiptIndex{entries: make(map[receiptIndexKey]receiptIndexEntry, int(record.Counts[3])), digest: record.Digest}
	parser := &archiveLookupParser{ctx: ctx, binding: w.binding, record: record, key: archiveLookupKey{kind: 3}}
	parser.historySink = idx.history.collect
	parser.receiptSink = func(sender, id string, digest []byte, expiry int64) error {
		k := receiptIndexKey{sender, id}
		if _, ok := idx.entries[k]; ok || len(idx.entries) >= receiptArchiveTotal {
			return ErrReceiptIndex
		}
		var v receiptIndexEntry
		copy(v.digest[:], digest)
		v.expiry = expiry
		idx.entries[k] = v
		return nil
	}
	if e = verifyArchiveFile(ctx, dir, record, parser); e != nil {
		return nil, e
	}
	if _, e = parser.finish(); e != nil {
		return nil, e
	}
	if int64(len(idx.entries)) != record.Counts[3] {
		return nil, ErrReceiptIndex
	}
	idx.history.exchange = parser.exchange
	return idx, nil
}

// The supported on-disk format is the actual original CREATE TABLE
// followed by the shipped archive-column migration. Structural PK checks
// alone cannot exclude UNIQUE ... ON CONFLICT REPLACE, foreign keys or
// other constraints that silently change permanent-membership semantics.
const indexedReceiptDDL = `CREATE TABLE clipboard_inbox_receipts (
 sender TEXT NOT NULL,
 message_id TEXT NOT NULL,
 digest BLOB NOT NULL CHECK(length(digest)=32),
 expires_at INTEGER NOT NULL,
 envelope BLOB, archived INTEGER NOT NULL DEFAULT 0 CHECK(typeof(archived)='integer' AND archived IN (0,1) AND (archived=0 OR envelope IS NULL)),
 PRIMARY KEY(sender,message_id)
) WITHOUT ROWID`

func verifyIndexedReceiptSchema(ctx context.Context, db *sql.DB, migrated bool) (err error) {
	ddl := indexedReceiptDDL
	if migrated {
		ddl = strings.Replace(ddl, ",\n PRIMARY KEY", ", "+migratedReceiptColumn+",\n PRIMARY KEY", 1)
	}
	expected := map[string]struct{ kind, ddl string }{
		"clipboard_inbox_receipts": {"table", ddl},
		"clipboard_inbox_expiry":   {"index", "CREATE INDEX clipboard_inbox_expiry ON clipboard_inbox_receipts(expires_at)"},
		"clipboard_inbox_receipt_active": {"index", `CREATE INDEX clipboard_inbox_receipt_active
 ON clipboard_inbox_receipts(sender,message_id) WHERE archived=0`},
	}
	rows, e := db.QueryContext(ctx, `SELECT type,name,tbl_name,CASE WHEN length(sql)<=2048 THEN sql ELSE '' END
 FROM main.sqlite_schema WHERE lower(tbl_name)='clipboard_inbox_receipts' LIMIT 4`)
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
		if !ok || kind != spec.kind || table != "clipboard_inbox_receipts" || ddl != spec.ddl {
			return ErrReceiptIndex
		}
		delete(expected, name)
	}
	if e = rows.Err(); e != nil {
		return e
	}
	if len(expected) != 0 {
		return ErrReceiptIndex
	}
	return nil
}

// Compare the complete archived receipt set, not just selected positive
// keys or counts. Active receipts remain under the original local ledger.
func (idx *receiptIndex) reconcile(ctx context.Context, source *os.File) error {
	return idx.reconcilePolicy(ctx, source, false)
}
func (idx *receiptIndex) reconcilePolicy(ctx context.Context, source *os.File, full bool) (err error) {
	info, e := source.Stat()
	if e != nil {
		return e
	}
	if info.Size() < 100 || info.Size() > backupMaxFileBytes {
		return ErrReceiptIndex
	}
	name, owner, e := vfs.New(archivePinnedFS{file: source, size: info.Size()})
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, owner.Close()) }()
	db, e := sql.Open("sqlite", "file:identity.db?mode=ro&immutable=1&_pragma=query_only(1)&vfs="+name)
	if e != nil {
		return e
	}
	db.SetMaxOpenConns(1)
	defer func() { err = errors.Join(err, db.Close()) }()
	fenced, _, e := verifyFenceTarget(ctx, db)
	if e != nil {
		return e
	}
	if !fenced {
		return ErrIdentitySchemaFence
	}
	if e = requireFenceIntegrity(ctx, db); e != nil {
		return e
	}
	// No unexpected executable schema may redefine receipt membership
	// or fabricate rows during the normal startup/transaction path.
	if e = verifyFenceLegacySchema(ctx, db); e != nil {
		return e
	}
	b, e := readReceiptBinding(ctx, db)
	if e != nil {
		return e
	}
	idx.history.segmented = b != nil && b.SegmentedHistory
	idx.migrated = b != nil && b.MigratedReceipts
	idx.history.migratedDispositions = b != nil && b.MigratedDispositions
	idx.history.migratedExchanges = b != nil && b.MigratedExchanges
	idx.history.migratedOutbox = b != nil && b.MigratedOutbox
	if idx.history.disk != nil && (!idx.history.segmented || !idx.migrated || !idx.history.migratedDispositions || !idx.history.migratedExchanges || !idx.history.migratedOutbox || b == nil || !b.FullHistory) {
		return ErrHistoryIndex
	}
	if e = verifyIndexedReceiptSchema(ctx, db, idx.migrated); e != nil {
		return e
	}
	if e = validateReceiptLookupTableVersion(ctx, db, idx.migrated); e != nil {
		return e
	}
	rows, e := db.QueryContext(ctx, `SELECT CASE WHEN typeof(sender)='text' AND octet_length(sender)=71 THEN sender ELSE '' END,
 CASE WHEN typeof(message_id)='text' AND octet_length(message_id)=32 THEN message_id ELSE '' END,
 CASE WHEN typeof(digest)='blob' AND length(digest)=32 THEN digest ELSE NULL END,
 CASE WHEN typeof(expires_at)='integer' THEN expires_at ELSE 0 END,
 CASE WHEN typeof(archived)='integer' THEN archived ELSE -1 END,
 typeof(expires_at)='integer' AND (envelope IS NULL OR typeof(envelope)='blob'),
 envelope IS NULL
 FROM main.clipboard_inbox_receipts ORDER BY sender,message_id LIMIT ?`, receiptArchiveTotal+inboxReceiptsTotal+1)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	count, active := 0, 0
	for rows.Next() {
		var k receiptIndexKey
		var digest []byte
		var expiry, archived int64
		var valid, empty bool
		if e = rows.Scan(&k.sender, &k.id, &digest, &expiry, &archived, &valid, &empty); e != nil {
			return e
		}
		if !valid || len(digest) != 32 || !network.ValidNodeID(network.NodeID(k.sender)) || !wire.ValidMessageID(k.id) {
			return ErrReceiptIndex
		}
		v, ok, e := idx.receipt(ctx, k.sender, k.id)
		if e != nil {
			return e
		}
		switch archived {
		case 0:
			if ok || active >= inboxReceiptsTotal {
				return ErrReceiptIndex
			}
			active++
		case 1:
			if idx.migrated || !empty || !ok || !bytes.Equal(digest, v.digest[:]) || expiry != v.expiry || count >= len(idx.entries) {
				return ErrReceiptIndex
			}
			count++
		default:
			return ErrReceiptIndex
		}
	}
	if e = rows.Err(); e != nil {
		return e
	}
	if (!idx.migrated && count != len(idx.entries)) || (idx.migrated && count != 0) {
		return ErrReceiptIndex
	}
	if e = rows.Close(); e != nil {
		return e
	}
	idx.complete = full || (b != nil && b.FullHistory)
	return idx.history.reconcile(ctx, db, idx.complete)
}

// A hit is a second replay authority, never a replacement for the local
// row. If local retention is contradicted, fail closed before cursor
// progress or ciphertext insertion. A miss is NOT permission to insert.
func (idx *receiptIndex) prior(ctx context.Context, tx identityTx, sender network.NodeID, id string) (digest []byte, exists bool, err error) {
	if idx == nil {
		e := tx.QueryRowContext(ctx, "SELECT digest FROM clipboard_inbox_receipts WHERE sender=? AND message_id=?", sender, id).Scan(&digest)
		if errors.Is(e, sql.ErrNoRows) {
			return nil, false, nil
		}
		return digest, e == nil, e
	}
	v, hit, lookupErr := idx.receipt(ctx, string(sender), id)
	if lookupErr != nil {
		return nil, false, lookupErr
	}
	// Use the original predicate to detect aliases too. Require exactly
	// one byte-exact physical row, even if an unexpected column collation
	// differs from its BINARY primary-key index. Never accept QueryRow's
	// first-match behavior as evidence of unique local membership.
	// The transaction interface intentionally exposes only QueryRow.
	// Aggregate at most two candidates in a single statement. All fields
	// are used only when exactly one row exists; no arbitrary first match.
	var count int
	var expiry, archived sql.NullInt64
	var valid, empty sql.NullBool
	e := tx.QueryRowContext(ctx, `WITH matches AS (
 SELECT CASE WHEN typeof(digest)='blob' AND length(digest)=32 THEN digest ELSE NULL END AS d,
 CASE WHEN typeof(expires_at)='integer' THEN expires_at ELSE 0 END AS expiry,
 CASE WHEN typeof(archived)='integer' THEN archived ELSE -1 END AS archived,
 typeof(sender)='text' AND CAST(sender AS BLOB)=CAST(? AS BLOB)
 AND typeof(message_id)='text' AND CAST(message_id AS BLOB)=CAST(? AS BLOB)
 AND typeof(expires_at)='integer' AND (envelope IS NULL OR typeof(envelope)='blob') AS valid,
 envelope IS NULL AS empty FROM main.clipboard_inbox_receipts WHERE sender=? AND message_id=? LIMIT 2)
 SELECT count(*),min(d),min(expiry),min(archived),min(valid),min(empty) FROM matches`, sender, id, sender, id).Scan(&count, &digest, &expiry, &archived, &valid, &empty)
	if e != nil {
		return nil, false, e
	}
	if count == 0 {
		if hit {
			if idx.migrated {
				return append([]byte(nil), v.digest[:]...), true, nil
			}
			return nil, false, ErrReceiptIndex
		}
		return nil, false, nil
	}
	if count != 1 || !expiry.Valid || !archived.Valid || !valid.Valid || !empty.Valid {
		return nil, false, ErrReceiptIndex
	}
	if !valid.Bool || len(digest) != 32 || (archived.Int64 != 0 && archived.Int64 != 1) || (archived.Int64 == 1 && !empty.Bool) {
		return nil, false, ErrReceiptIndex
	}
	if idx.migrated && (hit || archived.Int64 != 0) {
		return nil, false, ErrReceiptIndex
	}
	if hit && (archived.Int64 != 1 || !bytes.Equal(digest, v.digest[:]) || expiry.Int64 != v.expiry) {
		return nil, false, ErrReceiptIndex
	}
	return digest, true, nil
}
