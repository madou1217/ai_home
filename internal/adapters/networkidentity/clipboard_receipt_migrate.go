package networkidentity

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

// MigrateReceiptIndex transfers archived payload-free receipt authority to
// the exact v4 bound snapshot. It deliberately does not compact the file,
// migrate other classes, rotate, or enable new archival classification.
func MigrateReceiptIndex(ctx context.Context, root, required, expected string, cfg ReceiptIndexConfig, replica string) (wire.IdentitySchemaFenceStatus, error) {
	if !cfg.Valid() || !(ReceiptIndexConfig{Directory: replica, Revision: cfg.Revision}).Valid() || replica == cfg.Directory {
		return wire.IdentitySchemaFenceStatus{}, ErrReceiptIndexRequired
	}
	return enableIdentitySchemaFence(ctx, root, required, expected, &cfg, true, false, replica)
}

// Both immutable copies must be validated and synced on distinct pinned
// file handles. A fully written but interrupted replica is not itself
// durable evidence; finish the publication protocol before admission.
func verifyMigrationReplica(ctx context.Context, root string, w *witnessOwner, b wire.ReceiptIndexBinding, replica string) (err error) {
	record, e := findArchive(ctx, w, b.Revision)
	if e != nil || record.Digest != b.Digest {
		return ErrReceiptIndexRequired
	}
	primary, e := openArchiveDirectory(root, w.path, b.Directory)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, primary.lease.Close()) }()
	backup, e := openArchiveDirectory(root, w.path, replica)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, backup.lease.Close()) }()
	if os.SameFile(primary.info, backup.info) {
		return ErrReceiptIndexRequired
	}
	a, ai, e := openMigrationArchive(primary, record)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, a.Close()) }()
	c, ci, e := openMigrationArchive(backup, record)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, c.Close()) }()
	if os.SameFile(ai, ci) {
		return ErrReceiptIndexRequired
	}
	for _, entry := range []struct {
		dir  *archiveDirectory
		info os.FileInfo
		file *os.File
	}{{primary, ai, a}, {backup, ci, c}} {
		if e = verifyArchiveHandle(ctx, entry.dir, record, entry.info, entry.file, nil); e != nil {
			return e
		}
		if e = syncMigrationArchive(ctx, entry.dir, record, entry.info, entry.file); e != nil {
			return e
		}
	}
	// Both files remain pinned through the final identity checks.
	if e = validateBackupHandle(backupFile{primary.filename(record.Revision), ai}, a); e != nil {
		return e
	}
	if e = validateBackupHandle(backupFile{backup.filename(record.Revision), ci}, c); e != nil {
		return e
	}
	for _, entry := range []struct {
		dir  *archiveDirectory
		info os.FileInfo
	}{{primary, ai}, {backup, ci}} {
		current, e := os.Lstat(entry.dir.filename(record.Revision))
		if e != nil || !sameBackupFile(entry.info, current) {
			return ErrReceiptIndexRequired
		}
		if e = entry.dir.validate(); e != nil {
			return e
		}
	}
	return ctx.Err()
}

func openMigrationArchive(d *archiveDirectory, r wire.MetadataArchiveRecord) (f *os.File, info os.FileInfo, err error) {
	path := d.filename(r.Revision)
	i, e := os.Lstat(path)
	if e != nil || !i.Mode().IsRegular() || i.Size() != r.Bytes {
		return nil, nil, ErrReceiptIndexRequired
	}
	if e = validatePrivate(path, i, false); e != nil {
		return nil, nil, e
	}
	file, e := openArchiveSyncHandle(path)
	if e != nil {
		return nil, nil, e
	}
	defer func() {
		if f == nil {
			err = errors.Join(err, file.Close())
		}
	}()
	if e = validateBackupHandle(backupFile{path, i}, file); e != nil {
		return nil, nil, e
	}
	if e = validateArchiveFileHandle(file); e != nil {
		return nil, nil, e
	}
	actual, e := file.Stat()
	if e != nil {
		return nil, nil, e
	}
	return file, actual, nil
}

func syncMigrationArchive(ctx context.Context, d *archiveDirectory, r wire.MetadataArchiveRecord, i os.FileInfo, f *os.File) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if e := f.Sync(); e != nil {
		return e
	}
	if e := d.validate(); e != nil {
		return e
	}
	if e := syncWitnessDirectory(d.path); e != nil {
		return e
	}
	// Persist directory entries as well as archive contents. A freshly
	// created hierarchy is not durable just because its leaf was synced.
	if e := syncMigrationParents(ctx, d.path); e != nil {
		return e
	}

	if e := validateBackupHandle(backupFile{d.filename(r.Revision), i}, f); e != nil {
		return e
	}
	return d.validate()
}

func syncMigrationParents(ctx context.Context, path string) error {
	for parent := filepath.Dir(path); parent != path; parent = filepath.Dir(path) {
		if e := ctx.Err(); e != nil {
			return e
		}
		before, e := os.Stat(parent)
		if e != nil {
			return e
		}
		if !before.IsDir() {
			return ErrReceiptIndexRequired
		}
		if e = syncWitnessDirectory(parent); e != nil {
			return e
		}
		after, e := os.Stat(parent)
		if e != nil || !os.SameFile(before, after) {
			return ErrReceiptIndexRequired
		}
		path = parent
	}
	return nil
}

// Called only from the existing exact preimage/preview binding transaction
// after full five-class reconciliation and distinct replica verification.
// Both the preview and actual transaction use this identical operation.
// Any non-archived row, ciphertext or cursor is outside the DELETE.
const migratedReceiptColumn = "receipt_authority INTEGER NOT NULL DEFAULT 1 CHECK(typeof(receipt_authority)='integer' AND receipt_authority=1)"

func deleteMigratedReceipts(ctx context.Context, tx *sql.Tx) error {
	// Legacy offline comparison strictly accepts the old six-column
	// receipt table. Change its actual shape atomically with deletion
	// so an older diagnostic cannot report a false negative.
	if _, e := tx.ExecContext(ctx, "ALTER TABLE main.clipboard_inbox_receipts ADD COLUMN "+migratedReceiptColumn); e != nil {
		return e
	}
	var n int64
	if e := tx.QueryRowContext(ctx, "SELECT count(*) FROM main.clipboard_inbox_receipts WHERE archived=1 AND envelope IS NULL").Scan(&n); e != nil {
		return e
	}
	if n <= 0 || n > receiptArchiveTotal {
		return ErrReceiptIndexRequired
	}
	r, e := tx.ExecContext(ctx, "DELETE FROM main.clipboard_inbox_receipts WHERE archived=1 AND envelope IS NULL")
	if e != nil {
		return e
	}
	removed, e := r.RowsAffected()
	if e != nil || removed != n {
		return ErrReceiptIndexRequired
	}
	if e = tx.QueryRowContext(ctx, "SELECT count(*) FROM main.clipboard_inbox_receipts WHERE archived!=0 OR typeof(archived)!='integer'").Scan(&n); e != nil || n != 0 {
		return ErrReceiptIndexRequired
	}
	return nil
}

// This independent witness trigger is installed atomically with the
// migration running marker BEFORE the protected write. Even an old
// offline exporter attempting the original INSERT cannot publish a
// partial local-only archive after migration. Registered reads remain
// available, including when the source image has been lost.
const receiptPublicationFenceDDL = `CREATE TRIGGER receipt_migration_catalog_fence
 BEFORE INSERT ON metadata_archive_catalog
 BEGIN SELECT RAISE(ABORT,'receipt migration catalog frozen'); END`

func receiptPublicationFenced(ctx context.Context, q schemaFenceQueryer) (present bool, err error) {
	rows, e := q.QueryContext(ctx, `SELECT type,name,tbl_name,CASE WHEN typeof(sql)='text' AND octet_length(sql)<=1024 THEN sql ELSE '' END
 FROM main.sqlite_schema WHERE lower(name)='receipt_migration_catalog_fence' LIMIT 2`)
	if e != nil {
		return false, e
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	if !rows.Next() {
		return false, rows.Err()
	}
	var kind, name, target, ddl string
	if e = rows.Scan(&kind, &name, &target, &ddl); e != nil {
		return false, e
	}
	if kind != "trigger" || name != "receipt_migration_catalog_fence" || target != "metadata_archive_catalog" || ddl != receiptPublicationFenceDDL || rows.Next() {
		return false, ErrReceiptIndexRequired
	}
	if e = rows.Err(); e != nil {
		return false, e
	}
	return true, nil
}

func checkReceiptPublicationPolicy(ctx context.Context, w *witnessOwner, b *wire.ReceiptIndexBinding) error {
	present, e := receiptPublicationFenced(ctx, w.db)
	if e != nil {
		return e
	}
	if present != (b != nil && b.MigratedReceipts) {
		return ErrReceiptIndexRequired
	}
	return nil
}
