package networkidentity

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"modernc.org/sqlite/vfs"
)

var ErrReceiptIndexRequired = errors.New("clipboard_external_receipt_index_required: use the bound archive directory and revision with runtime witness")

const boundFenceIndexSQL = "CREATE UNIQUE INDEX device_identity ON device_identity_v2(id DESC)"
const migratedReceiptFenceIndexSQL = "CREATE UNIQUE INDEX device_identity ON device_identity_v2(id COLLATE BINARY ASC)"
const segmentedHistoryFenceIndexSQL = "CREATE UNIQUE INDEX device_identity ON device_identity_v2(id COLLATE BINARY ASC /* v10 */)"
const rolledHistoryFenceIndexSQL = "CREATE UNIQUE INDEX device_identity ON device_identity_v2(id COLLATE BINARY ASC /* v9 */)"
const migratedOutboxFenceIndexSQL = "CREATE UNIQUE INDEX device_identity ON device_identity_v2(id COLLATE BINARY ASC /* v8 */)"
const migratedExchangeFenceIndexSQL = "CREATE UNIQUE INDEX device_identity ON device_identity_v2(id COLLATE BINARY)"
const migratedDispositionFenceIndexSQL = "CREATE UNIQUE INDEX device_identity ON device_identity_v2(id COLLATE BINARY DESC)"
const fullHistoryFenceIndexSQL = "CREATE UNIQUE INDEX device_identity ON device_identity_v2(id ASC)"
const receiptBindingDDL = `CREATE TABLE clipboard_receipt_index_binding (
 id INTEGER PRIMARY KEY CHECK(id=1),
 directory TEXT NOT NULL CHECK(typeof(directory)='text' AND length(directory) BETWEEN 1 AND 4096),
 revision INTEGER NOT NULL CHECK(typeof(revision)='integer' AND revision>0),
 digest TEXT NOT NULL CHECK(typeof(digest)='text' AND length(digest)=64)
)`

func readReceiptBinding(ctx context.Context, q schemaFenceQueryer) (result *wire.ReceiptIndexBinding, err error) {
	rows, e := q.QueryContext(ctx, `SELECT type,name,tbl_name,CASE WHEN typeof(sql)='text' AND octet_length(sql)<=2048 THEN sql ELSE '' END
 FROM main.sqlite_schema WHERE lower(name)='clipboard_receipt_index_binding' OR lower(tbl_name)='clipboard_receipt_index_binding' LIMIT 2`)
	if e != nil {
		return nil, e
	}
	defer func() {
		err = errors.Join(err, rows.Close())
		if err != nil {
			result = nil
		}
	}()
	if !rows.Next() {
		return nil, rows.Err()
	}
	var kind, name, target, ddl string
	if e = rows.Scan(&kind, &name, &target, &ddl); e != nil {
		return nil, e
	}
	if kind != "table" || name != "clipboard_receipt_index_binding" || target != name || ddl != receiptBindingDDL || rows.Next() {
		return nil, ErrReceiptIndexRequired
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	if e = rows.Close(); e != nil {
		return nil, e
	}
	rows, e = q.QueryContext(ctx, `SELECT CASE WHEN typeof(id)='integer' THEN id ELSE 0 END,
 CASE WHEN typeof(directory)='text' AND octet_length(directory)<=4096 THEN directory ELSE '' END,
 CASE WHEN typeof(revision)='integer' THEN revision ELSE 0 END,
 CASE WHEN typeof(digest)='text' AND octet_length(digest)=64 THEN digest ELSE '' END
 FROM main.clipboard_receipt_index_binding LIMIT 2`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var id int
	var b wire.ReceiptIndexBinding
	if !rows.Next() {
		if e = rows.Err(); e != nil {
			return nil, e
		}
		return nil, ErrReceiptIndexRequired
	}
	if e = rows.Scan(&id, &b.Directory, &b.Revision, &b.Digest); e != nil {
		return nil, e
	}
	if id != 1 || !(ReceiptIndexConfig{b.Directory, b.Revision}).Valid() || !wire.ValidBackupDigest(b.Digest) || rows.Next() {
		return nil, ErrReceiptIndexRequired
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	if e = rows.Close(); e != nil {
		return nil, e
	}
	if e = q.QueryRowContext(ctx, "SELECT sql FROM main.sqlite_schema WHERE name='device_identity' AND type='index'").Scan(&ddl); e != nil {
		return nil, e
	}
	switch ddl {
	case boundFenceIndexSQL:
	case fullHistoryFenceIndexSQL:
		b.FullHistory = true
	case migratedReceiptFenceIndexSQL, migratedDispositionFenceIndexSQL, migratedExchangeFenceIndexSQL, migratedOutboxFenceIndexSQL, rolledHistoryFenceIndexSQL, segmentedHistoryFenceIndexSQL:
		b.FullHistory = true
		b.MigratedReceipts = true
		b.MigratedDispositions = ddl != migratedReceiptFenceIndexSQL
		b.MigratedExchanges = ddl == migratedExchangeFenceIndexSQL || ddl == migratedOutboxFenceIndexSQL || ddl == rolledHistoryFenceIndexSQL || ddl == segmentedHistoryFenceIndexSQL
		b.MigratedOutbox = ddl == migratedOutboxFenceIndexSQL || ddl == rolledHistoryFenceIndexSQL || ddl == segmentedHistoryFenceIndexSQL
		b.RolledHistory = ddl == rolledHistoryFenceIndexSQL || ddl == segmentedHistoryFenceIndexSQL
		b.SegmentedHistory = ddl == segmentedHistoryFenceIndexSQL
	default:
		return nil, ErrReceiptIndexRequired
	}
	return &b, nil
}

func matchesReceiptBinding(b *wire.ReceiptIndexBinding, cfg *ReceiptIndexConfig, idx *receiptIndex) bool {
	return b == nil || (cfg != nil && idx != nil && cfg.Directory == b.Directory && cfg.Revision == b.Revision && idx.digest == b.Digest)
}

// Read only the pinned rollback-format image; no SQLite sidecars or
// startup admission. Used for the mandatory policy gate under the lease.
func bindingFromImage(ctx context.Context, source *os.File) (result *wire.ReceiptIndexBinding, err error) {
	info, e := source.Stat()
	if e != nil {
		return nil, e
	}
	if info.Size() < 100 || info.Size() > backupMaxFileBytes {
		return nil, ErrReceiptIndexRequired
	}
	name, owner, e := vfs.New(archivePinnedFS{file: source, size: info.Size()})
	if e != nil {
		return nil, e
	}
	defer func() {
		err = errors.Join(err, owner.Close())
		if err != nil {
			result = nil
		}
	}()
	db, e := sql.Open("sqlite", "file:identity.db?mode=ro&immutable=1&_pragma=query_only(1)&vfs="+name)
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	defer func() {
		err = errors.Join(err, db.Close())
		if err != nil {
			result = nil
		}
	}()
	if _, _, e = identitySchemaLayout(ctx, db); e != nil {
		return nil, e
	}
	return readReceiptBinding(ctx, db)
}

func rejectUnindexedBoundOpen(ctx context.Context, root string) (err error) {
	// Ordinary non-runtime witnessed v1/v2 opens historically accept a
	// checkpointed WAL-format image with no sidecars. Immutable VFS sees
	// exactly those main-file bytes; it does not open or create a WAL.
	// Binding/recovery itself still requires DELETE format.
	path := filepath.Join(root, "identity.db")
	if e := backupNoSidecars(path); e != nil {
		return e
	}
	info, e := os.Lstat(path)
	if e != nil {
		return e
	}
	source, e := openPrivateMetadataRead(path, info)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, source.Close()) }()
	var versions [2]byte
	if _, e = source.ReadAt(versions[:], 18); e != nil || (versions != [2]byte{1, 1} && versions != [2]byte{2, 2}) {
		return ErrReceiptIndexRequired
	}
	b, e := bindingFromImage(ctx, source)
	if e != nil {
		return e
	}
	if b != nil {
		return ErrReceiptIndexRequired
	}
	return nil
}

// Bind only a fully validated v2 image to a single catalog-certified
// archive. The v3 index is intentionally unknown to the old v2 reader.
// The policy row and compatibility barrier commit in ONE SQLite tx.
func enableReceiptBindingTx(ctx context.Context, conn *sql.Conn, expected fenceIdentityProof, b wire.ReceiptIndexBinding) (err error) {
	if e := ctx.Err(); e != nil {
		return e
	}
	tx, e := conn.BeginTx(context.WithoutCancel(ctx), nil)
	if e != nil {
		return e
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, tx.Rollback())
		}
	}()
	var journal string
	var sync int
	if e = tx.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journal); e != nil {
		return e
	}
	if e = tx.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&sync); e != nil {
		return e
	}
	if journal != "delete" || sync != 3 {
		return ErrReceiptIndexRequired
	}
	pages, e := fencePageBudget(ctx, tx, backupMaxFileBytes, schemaFenceGrowthReserve)
	if e != nil {
		return e
	}
	if e = setFencePageCap(ctx, tx, pages); e != nil {
		return e
	}
	f, proof, e := verifyFenceTarget(ctx, tx)
	if e != nil {
		return e
	}
	if !f || proof != expected {
		return ErrReceiptIndexRequired
	}
	prior, e := readReceiptBinding(ctx, tx)
	if e != nil {
		return e
	}
	if b.MigratedOutbox {
		if prior == nil || !prior.MigratedExchanges || prior.MigratedOutbox {
			return ErrHistoryIndex
		}
		prior.MigratedOutbox = true
		if *prior != b {
			return ErrHistoryIndex
		}
		if e = deleteMigratedOutbox(ctx, tx); e != nil {
			return e
		}
	} else if b.MigratedExchanges {
		if prior == nil || !prior.MigratedDispositions || prior.MigratedExchanges {
			return ErrHistoryIndex
		}
		prior.MigratedExchanges = true
		if *prior != b {
			return ErrHistoryIndex
		}
		if e = deleteMigratedExchanges(ctx, tx); e != nil {
			return e
		}
	} else if b.MigratedDispositions {
		if prior == nil || !prior.MigratedReceipts || prior.MigratedDispositions {
			return ErrHistoryIndex
		}
		prior.MigratedDispositions = true
		if *prior != b {
			return ErrHistoryIndex
		}
		if e = deleteMigratedDispositions(ctx, tx); e != nil {
			return e
		}
	} else if b.MigratedReceipts {
		if prior == nil || !prior.FullHistory || prior.MigratedReceipts {
			return ErrReceiptIndexRequired
		}
		prior.MigratedReceipts = true
		if *prior != b {
			return ErrReceiptIndexRequired
		}
		if e = deleteMigratedReceipts(ctx, tx); e != nil {
			return e
		}
	} else if b.FullHistory {
		if prior == nil || prior.MigratedReceipts {
			return ErrReceiptIndexRequired
		}
		if b.Revision > prior.Revision {
			// Rotation is admitted only after BOTH archives have been
			// reconciled against the same exact witnessed preimage.
			// Compare the complete previous row, never replace it.
			r, e := tx.ExecContext(ctx, "UPDATE main.clipboard_receipt_index_binding SET directory=?,revision=?,digest=? WHERE id=1 AND directory=? AND revision=? AND digest=?", b.Directory, b.Revision, b.Digest, prior.Directory, prior.Revision, prior.Digest)
			if e != nil {
				return e
			}
			n, e := r.RowsAffected()
			if e != nil || n != 1 {
				return ErrReceiptIndexRequired
			}
		} else {
			if prior.FullHistory {
				return ErrReceiptIndexRequired
			}
			prior.FullHistory = true
			if *prior != b {
				return ErrReceiptIndexRequired
			}
		}
	} else {
		if prior != nil {
			return ErrReceiptIndexRequired
		}
		if _, e = tx.ExecContext(ctx, receiptBindingDDL); e != nil {
			return e
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO main.clipboard_receipt_index_binding(id,directory,revision,digest) VALUES(1,?,?,?)", b.Directory, b.Revision, b.Digest); e != nil {
			return e
		}
	}
	if _, e = tx.ExecContext(ctx, "DROP INDEX main.device_identity"); e != nil {
		return e
	}
	ddl := boundFenceIndexSQL
	if b.FullHistory {
		ddl = fullHistoryFenceIndexSQL
	}
	if b.MigratedReceipts {
		ddl = migratedReceiptFenceIndexSQL
	}
	if b.MigratedDispositions {
		ddl = migratedDispositionFenceIndexSQL
	}
	if b.MigratedExchanges {
		ddl = migratedExchangeFenceIndexSQL
	}
	if b.MigratedOutbox {
		ddl = migratedOutboxFenceIndexSQL
	}
	if _, e = tx.ExecContext(ctx, ddl); e != nil {
		return e
	}
	f, proof, e = verifyFenceTarget(ctx, tx)
	if e != nil {
		return e
	}
	actual, e := readReceiptBinding(ctx, tx)
	if e != nil {
		return e
	}
	if !f || proof != expected || actual == nil || *actual != b {
		return ErrReceiptIndexRequired
	}
	if _, e = fencePageBudget(ctx, tx, backupMaxFileBytes, 0); e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	return tx.Commit()
}

// Explicit binding, never implicit enable during startup. No unbind or
// rotation in this version; all original permanent receipts stay local.
func BindReceiptIndex(ctx context.Context, root, required, expected string, cfg ReceiptIndexConfig) (wire.IdentitySchemaFenceStatus, error) {
	if !cfg.Valid() {
		return wire.IdentitySchemaFenceStatus{}, ErrReceiptIndexRequired
	}
	return enableIdentitySchemaFence(ctx, root, required, expected, &cfg, false, false, "")
}

// EnforceHistoryIndex makes the complete five-class archive mandatory.
// The current binding must already cover every archived row; no rotation.
func EnforceHistoryIndex(ctx context.Context, root, required, expected string, cfg ReceiptIndexConfig) (wire.IdentitySchemaFenceStatus, error) {
	if !cfg.Valid() {
		return wire.IdentitySchemaFenceStatus{}, ErrReceiptIndexRequired
	}
	return enableIdentitySchemaFence(ctx, root, required, expected, &cfg, true, false, "")
}

func verifyRotationPreimage(ctx context.Context, root string, w *witnessOwner, source *os.File, b wire.ReceiptIndexBinding) error {
	cfg := ReceiptIndexConfig{Directory: b.Directory, Revision: b.Revision}
	idx, e := loadReceiptIndex(ctx, root, w, cfg)
	if e != nil {
		return errors.Join(ErrReceiptIndex, e)
	}
	if !matchesReceiptBinding(&b, &cfg, idx) {
		return ErrReceiptIndexRequired
	}
	return idx.reconcile(ctx, source)
}

// RotateHistoryIndex requires a strictly newer registered complete archive,
// preserves every previous member, and atomically enforces v4. No source
// history is removed and no old catalog entry or file is modified.
func RotateHistoryIndex(ctx context.Context, root, required, expected string, cfg ReceiptIndexConfig) (wire.IdentitySchemaFenceStatus, error) {
	if !cfg.Valid() {
		return wire.IdentitySchemaFenceStatus{}, ErrReceiptIndexRequired
	}
	return enableIdentitySchemaFence(ctx, root, required, expected, &cfg, true, true, "")
}

// Ensure new config cannot turn the bound policy into an optional index.
func verifyReceiptBindingConfig(ctx context.Context, source *os.File, cfg ReceiptIndexConfig, idx *receiptIndex) error {
	b, e := bindingFromImage(ctx, source)
	if e != nil {
		return e
	}
	if !matchesReceiptBinding(b, &cfg, idx) {
		return ErrReceiptIndexRequired
	}
	return nil
}
