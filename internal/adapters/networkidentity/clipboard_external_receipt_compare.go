package networkidentity

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"modernc.org/sqlite/vfs"
)

// CompareMetadataReceipt verifies a registered historical receipt and the
// current clean, exact witnessed receipt ledger under the same installation
// and witness leases. Source authority is NOT transferred. A positive
// historical match must still exist as an archived, payload-free identical
// local tombstone; any contradiction fails closed. A miss does not admit.
func CompareMetadataReceipt(ctx context.Context, root, required, dir string, rev int64, sender, id string) (result wire.MetadataReceiptComparison, err error) {
	key, e := newArchiveLookupKey("receipt", sender, id)
	if e != nil || rev <= 0 {
		return result, errMetadataArchive
	}
	err = withMetadataArchiveWitness(ctx, root, required, func(info os.FileInfo, lease *os.File, w *witnessOwner) (e error) {
		if w.record.State != "clean" {
			return errMetadataArchive
		}
		path := filepath.Join(root, "identity.db")
		i, e := os.Lstat(path)
		if e != nil {
			return e
		}
		source, e := openPrivateMetadataRead(path, i)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, source.Close()) }()
		before, e := checkpointWithImages(ctx, root, info, lease, source, nil)
		if e != nil || before.Digest != w.record.Digest {
			return errMetadataArchive
		}
		binding, e := bindingFromImage(ctx, source)
		if e != nil {
			return e
		}
		if binding != nil && binding.MigratedReceipts {
			return ErrReceiptIndexRequired
		}
		parser, archive, e := lookupRegisteredMetadata(ctx, root, dir, w, rev, key)
		if e != nil {
			return e
		}
		local, e := comparePinnedReceipt(ctx, source, key, parser)
		if e != nil {
			return e
		}
		after, e := checkpointWithImages(ctx, root, info, lease, source, nil)
		if e != nil || after != before {
			return errMetadataArchive
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		agreement := "neither"
		if archive.Found {
			agreement = "identical_archived_receipt"
		} else if local != "absent" {
			agreement = "local_only"
		}
		result = wire.MetadataReceiptComparison{Archive: archive, CurrentRevision: w.record.Revision, CurrentCheckpoint: before.Digest, LocalState: local, Agreement: agreement}
		return nil
	})
	if err != nil {
		return wire.MetadataReceiptComparison{}, err
	}
	return result, nil
}

func comparePinnedReceipt(ctx context.Context, source *os.File, key archiveLookupKey, p *archiveLookupParser) (state string, err error) {
	info, e := source.Stat()
	if e != nil {
		return "", e
	}
	if info.Size() < 100 || info.Size() > backupMaxFileBytes {
		return "", errMetadataArchive
	}
	name, owner, e := vfs.New(archivePinnedFS{file: source, size: info.Size()})
	if e != nil {
		return "", e
	}
	defer func() { err = errors.Join(err, owner.Close()) }()
	db, e := sql.Open("sqlite", "file:identity.db?mode=ro&immutable=1&_pragma=query_only(1)&vfs="+name)
	if e != nil {
		return "", e
	}
	db.SetMaxOpenConns(1)
	defer func() { err = errors.Join(err, db.Close()) }()
	// A checkpoint authenticates bytes, not a database schema. A view,
	// virtual table or generated column must not manufacture a tombstone.
	if e = validateReceiptLookupTable(ctx, db); e != nil {
		return "", e
	}
	var digest []byte
	var expiry, archived int64
	var typed, empty bool
	// Use the table's normal comparison to detect aliases too, then
	// require byte-exact keys and exactly one matching row. Never trust
	// collation or a presumed primary-key constraint on a witnessed image.
	rows, e := db.QueryContext(ctx, `SELECT CASE WHEN typeof(digest)='blob' AND length(digest)=32 THEN digest ELSE NULL END,
 CASE WHEN typeof(expires_at)='integer' THEN expires_at ELSE 0 END,
 CASE WHEN typeof(archived)='integer' THEN archived ELSE -1 END,
 typeof(sender)='text' AND typeof(message_id)='text' AND typeof(expires_at)='integer'
 AND CAST(sender AS BLOB)=CAST(? AS BLOB) AND CAST(message_id AS BLOB)=CAST(? AS BLOB),
 envelope IS NULL FROM main.clipboard_inbox_receipts WHERE sender=? AND message_id=? LIMIT 2`, key.node, key.id, key.node, key.id)
	if e != nil {
		return "", e
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	if !rows.Next() {
		if e = rows.Err(); e != nil {
			return "", e
		}
		if p.found {
			return "", errMetadataArchive
		}
		return "absent", nil
	}
	if e = rows.Scan(&digest, &expiry, &archived, &typed, &empty); e != nil {
		return "", e
	}
	if rows.Next() {
		return "", errMetadataArchive
	}
	if e = rows.Err(); e != nil {
		return "", e
	}
	if !typed || len(digest) != 32 || (archived != 0 && archived != 1) || (archived == 1 && !empty) {
		return "", errMetadataArchive
	}
	if p.found && (archived != 1 || expiry != p.receiptExpiry || !bytes.Equal(digest, p.receiptDigest[:])) {
		return "", errMetadataArchive
	}
	if archived == 1 {
		return "archived", nil
	}
	return "active", nil
}

// Both legacy migration and fresh installations preserve the same six
// columns and WITHOUT ROWID composite primary key. Validate structural
// properties, not SQLite's formatting of CREATE TABLE source text.
func validateReceiptLookupTable(ctx context.Context, db *sql.DB) error {
	return validateReceiptLookupTableVersion(ctx, db, false)
}
func validateReceiptLookupTableVersion(ctx context.Context, db *sql.DB, migrated bool) (err error) {
	var kind string
	var columns, withoutRowID int
	if e := db.QueryRowContext(ctx, `SELECT type,ncol,wr FROM pragma_table_list('clipboard_inbox_receipts')
 WHERE schema='main' AND name='clipboard_inbox_receipts'`).Scan(&kind, &columns, &withoutRowID); e != nil {
		return e
	}
	wantColumns := 6
	if migrated {
		wantColumns = 7
	}
	if kind != "table" || columns != wantColumns || withoutRowID != 1 {
		return errMetadataArchive
	}
	rows, e := db.QueryContext(ctx, `SELECT name,type,"notnull",pk,hidden,dflt_value FROM pragma_table_xinfo('clipboard_inbox_receipts','main') ORDER BY cid`)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	type column struct {
		name, kind  string
		notNull, pk int
	}
	expected := []column{
		{"sender", "TEXT", 1, 1}, {"message_id", "TEXT", 1, 2}, {"digest", "BLOB", 1, 0},
		{"expires_at", "INTEGER", 1, 0}, {"envelope", "BLOB", 0, 0}, {"archived", "INTEGER", 1, 0},
	}
	if migrated {
		expected = append(expected, column{"receipt_authority", "INTEGER", 1, 0})
	}
	for _, want := range expected {
		if !rows.Next() {
			if e = rows.Err(); e != nil {
				return e
			}
			return errMetadataArchive
		}
		var name, kind string
		var nn, pk, hidden int
		var defaultValue sql.NullString
		if e = rows.Scan(&name, &kind, &nn, &pk, &hidden, &defaultValue); e != nil {
			return e
		}
		if name != want.name || kind != want.kind || nn != want.notNull || pk != want.pk || hidden != 0 {
			return errMetadataArchive
		}
		if name == "archived" {
			if !defaultValue.Valid || defaultValue.String != "0" {
				return errMetadataArchive
			}
		} else if name == "receipt_authority" {
			if !defaultValue.Valid || defaultValue.String != "1" {
				return errMetadataArchive
			}
		} else if defaultValue.Valid {
			return errMetadataArchive
		}
	}
	if rows.Next() {
		return errMetadataArchive
	}
	if e = rows.Err(); e != nil {
		return e
	}
	if e = rows.Close(); e != nil {
		return e
	}
	// The canonical permanent key uses ascending BINARY collation.
	// A substituted collation must never redefine membership semantics.
	var pkCount int
	if e = db.QueryRowContext(ctx, `SELECT count(*) FROM pragma_index_list('clipboard_inbox_receipts','main') WHERE origin='pk' AND "unique"=1 AND partial=0`).Scan(&pkCount); e != nil {
		return e
	}
	if pkCount != 1 {
		return errMetadataArchive
	}
	var exact, keys int
	if e = db.QueryRowContext(ctx, `SELECT coalesce(sum(CASE WHEN (x.seqno=0 AND x.name='sender' OR x.seqno=1 AND x.name='message_id')
 AND x."desc"=0 AND x.coll='BINARY' THEN 1 ELSE 0 END),0),count(*)
 FROM pragma_index_list('clipboard_inbox_receipts','main') l,pragma_index_xinfo(l.name,'main') x
 WHERE l.origin='pk' AND x."key"=1`).Scan(&exact, &keys); e != nil {
		return e
	}
	if exact != 2 || keys != 2 {
		return errMetadataArchive
	}
	// A declared UNIQUE key does not prove the physical B-tree is sound.
	// Full table-scoped integrity checking (not quick_check) verifies
	// key order/uniqueness and its indexes before a point query can claim
	// a stored receipt. Bound diagnostic output and never expose its text.
	rows, e = db.QueryContext(ctx, "PRAGMA main.integrity_check('clipboard_inbox_receipts')")
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	if !rows.Next() {
		if e = rows.Err(); e != nil {
			return e
		}
		return errMetadataArchive
	}
	var integrity string
	if e = rows.Scan(&integrity); e != nil {
		return e
	}
	if integrity != "ok" || rows.Next() {
		return errMetadataArchive
	}
	return rows.Err()
}
