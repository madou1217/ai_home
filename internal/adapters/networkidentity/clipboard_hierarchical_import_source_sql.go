package networkidentity

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"

	"github.com/madou1217/ai_home/internal/adapters/sqlitefile"
	"modernc.org/sqlite/vfs"
)

// A fixed target, not a registration in the legacy reader or an arbitrary DDL
// callback. Called only with the fresh, already exact-B private image owner.
func writeHierarchicalImportSource(ctx context.Context, image *hierarchicalImportImage, target hierarchicalImportSourceBinding, limit int64) (err error) {
	if image == nil || !target.valid() || image.after {
		return ErrClipboardHierarchicalImportSource
	}
	if e := image.validate(); e != nil {
		return e
	}
	path := filepath.Join(image.dir.path, "identity.db")
	info, e := image.file.Stat()
	if e != nil {
		return e
	}
	writable, e := openFenceWritable(path, info)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, writable.Close()) }()
	u := sqlitefile.URL(path)
	q := u.Query()
	q.Set("mode", "rw")
	q.Set("_txlock", "immediate")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "synchronous(EXTRA)")
	q.Add("_pragma", "secure_delete(ON)")
	q.Add("_pragma", "mmap_size(0)")
	u.RawQuery = q.Encode()
	db, e := sql.Open("sqlite", u.String())
	if e != nil {
		return e
	}
	db.SetMaxOpenConns(1)
	defer func() { err = errors.Join(err, db.Close()) }()
	conn, e := db.Conn(ctx)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	// The witness helper intentionally requires synchronous=FULL(2). This
	// private source writer uses the existing source EXTRA(3) profile instead;
	// do not weaken the witness helper or pretend the two profiles are equal.
	var journal string
	var synchronous, secure int
	if e = conn.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journal); e != nil || journal != "delete" {
		return ErrClipboardHierarchicalImportSource
	}
	if e = conn.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&synchronous); e != nil || synchronous != 3 {
		return ErrClipboardHierarchicalImportSource
	}
	if e = conn.QueryRowContext(ctx, "PRAGMA secure_delete").Scan(&secure); e != nil || secure != 1 {
		return ErrClipboardHierarchicalImportSource
	}
	tx, e := conn.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer func() {
		if e := tx.Rollback(); e != nil && !errors.Is(e, sql.ErrTxDone) {
			err = errors.Join(err, e)
		}
	}()
	if e = applyHierarchicalImportSourceTx(ctx, tx, target, limit); e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	// One attempt. A failed/unknown Commit or any later close/barrier error is
	// retained private material, never a reason to replay the source mutation.
	if e = tx.Commit(); e != nil {
		return e
	}
	if e = writable.Sync(); e != nil {
		return e
	}
	return nil
}

func applyHierarchicalImportSourceTx(ctx context.Context, tx *sql.Tx, target hierarchicalImportSourceBinding, limit int64) error {
	if !target.valid() {
		return ErrClipboardHierarchicalImportSource
	}
	fenced, proof, e := verifyFenceTarget(ctx, tx)
	if e != nil || !fenced {
		return ErrClipboardHierarchicalImportSource
	}
	var indexSQL string
	if e = tx.QueryRowContext(ctx, `SELECT sql FROM main.sqlite_schema WHERE type='index' AND name='device_identity' AND tbl_name='device_identity_v2'`).Scan(&indexSQL); e != nil || indexSQL != segmentedHistoryFenceIndexSQL {
		return ErrClipboardHierarchicalImportSource
	}
	var existing int
	if e = tx.QueryRowContext(ctx, `SELECT count(*) FROM main.sqlite_schema WHERE lower(name) IN ('clipboard_archive_layout','clipboard_archive_root_binding')`).Scan(&existing); e != nil || existing != 0 {
		return ErrClipboardHierarchicalImportSource
	}
	if e = requireFenceIntegrity(ctx, tx); e != nil {
		return e
	}
	pages, e := fencePageBudget(ctx, tx, limit, 32<<10)
	if e != nil {
		return e
	}
	if e = setFencePageCap(ctx, tx, pages); e != nil {
		return e
	}
	for _, ddl := range []string{"DROP INDEX device_identity", hierarchicalImportS1IndexSQL, hierarchicalImportLayoutSQL, hierarchicalImportBindingSQL} {
		if _, e = tx.ExecContext(ctx, ddl); e != nil {
			return e
		}
	}
	raw, e := encodeHierarchicalImportBinding(target)
	if e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, `INSERT INTO clipboard_archive_layout(id,format,role,source_schema_tag,witness_codec_tag,binding,object_format,commit_protocol,required_features,source_binding_schema_ref) VALUES(1,'w7-q6-layout/1','source','S1','W1',?,'w7-pc1','w7-q5-plan/1',?,?)`, target.Archive.Binding, hierarchicalImportRequiredFeatures, hierarchicalImportBindingSchemaRef()); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, `INSERT INTO clipboard_archive_root_binding(id,binding,archive_binding,last_root_op_id,op_seq) VALUES(1,?,?,?,?)`, target.Archive.Binding, string(raw), target.OpID, target.OpSeq); e != nil {
		return e
	}
	if e = verifyHierarchicalImportSource(ctx, tx, target); e != nil {
		return e
	}
	// No replacement identity/key generation: independently recheck the same
	// original identity envelope after changing only the declared critical index.
	got, e := validatedFenceIdentity(ctx, tx, true)
	if e != nil || got != proof {
		return ErrClipboardHierarchicalImportSource
	}
	return requireFenceIntegrity(ctx, tx)
}

func verifyHierarchicalImportSource(ctx context.Context, q schemaFenceQueryer, target hierarchicalImportSourceBinding) (err error) {
	if !target.valid() {
		return ErrClipboardHierarchicalImportSource
	}
	expected := map[string]struct{ kind, table, ddl string }{
		legacyIdentityTable:           {"index", fencedIdentityTable, hierarchicalImportS1IndexSQL},
		fencedIdentityTable:           {"table", fencedIdentityTable, fencedIdentitySQL},
		hierarchicalImportLayoutName:  {"table", hierarchicalImportLayoutName, hierarchicalImportLayoutSQL},
		hierarchicalImportBindingName: {"table", hierarchicalImportBindingName, hierarchicalImportBindingSQL},
	}
	rows, e := q.QueryContext(ctx, `SELECT type,name,tbl_name,CASE WHEN typeof(sql)='text' AND octet_length(sql)<=4096 THEN sql ELSE '' END FROM main.sqlite_schema WHERE lower(name) IN ('device_identity','device_identity_v2','clipboard_archive_layout','clipboard_archive_root_binding') LIMIT 5`)
	if e != nil {
		return e
	}
	for rows.Next() {
		var kind, name, table, ddl string
		if e = rows.Scan(&kind, &name, &table, &ddl); e != nil {
			rows.Close()
			return e
		}
		v, ok := expected[name]
		if !ok || v.kind != kind || v.table != table || v.ddl != ddl {
			rows.Close()
			return ErrClipboardHierarchicalImportSource
		}
		delete(expected, name)
	}
	if e = errors.Join(rows.Err(), rows.Close()); e != nil {
		return e
	}
	if len(expected) != 0 {
		return ErrClipboardHierarchicalImportSource
	}
	for _, table := range []string{hierarchicalImportLayoutName, hierarchicalImportBindingName} {
		var n int
		if e = q.QueryRowContext(ctx, "SELECT count(*) FROM main."+table).Scan(&n); e != nil || n != 1 {
			return ErrClipboardHierarchicalImportSource
		}
	}
	var format, role, sourceTag, witnessTag, binding, objects, protocol, features, schema string
	if e = q.QueryRowContext(ctx, `SELECT format,role,source_schema_tag,witness_codec_tag,binding,object_format,commit_protocol,required_features,source_binding_schema_ref FROM main.clipboard_archive_layout WHERE id=1`).Scan(&format, &role, &sourceTag, &witnessTag, &binding, &objects, &protocol, &features, &schema); e != nil {
		return e
	}
	if format != "w7-q6-layout/1" || role != "source" || sourceTag != "S1" || witnessTag != "W1" || binding != target.Archive.Binding || objects != clipboardHierarchicalFormat || protocol != "w7-q5-plan/1" || features != hierarchicalImportRequiredFeatures || schema != hierarchicalImportBindingSchemaRef() {
		return ErrClipboardHierarchicalImportSource
	}
	var rowBinding, raw, opID string
	var seq int64
	if e = q.QueryRowContext(ctx, `SELECT binding,archive_binding,last_root_op_id,op_seq FROM main.clipboard_archive_root_binding WHERE id=1`).Scan(&rowBinding, &raw, &opID, &seq); e != nil {
		return e
	}
	got, e := decodeHierarchicalImportBinding([]byte(raw), opID, seq)
	if e != nil || got != target || rowBinding != target.Archive.Binding {
		return ErrClipboardHierarchicalImportSource
	}
	return ctx.Err()
}

// Avoid accepting another file after a pathname swap around the SQL owner.
func validateHierarchicalImportFile(path string, f *os.File) error {
	info, e := os.Lstat(path)
	if e != nil {
		return e
	}
	return validateBackupHandle(backupFile{path, info}, f)
}

// Independent post-Commit, post-SQL-close readback from the pinned new A image.
// This legacy selector negative is not an old-artifact/entrypoint matrix PASS.
func inspectHierarchicalImportSource(ctx context.Context, f *os.File, target hierarchicalImportSourceBinding) (err error) {
	info, e := f.Stat()
	if e != nil {
		return e
	}
	name, owner, e := vfs.New(archivePinnedFS{file: f, size: info.Size()})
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
	if e = verifyHierarchicalImportSource(ctx, db, target); e != nil {
		return e
	}
	if e = requireFenceIntegrity(ctx, db); e != nil {
		return e
	}
	_, _, e = identitySchemaLayout(ctx, db)
	if !errors.Is(e, ErrIdentitySchemaFence) {
		return ErrClipboardHierarchicalImportSource
	}
	return nil
}
