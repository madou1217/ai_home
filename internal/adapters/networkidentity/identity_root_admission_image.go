package networkidentity

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"

	"modernc.org/sqlite/vfs"
)

// The VFS has only the retained source descriptor, never a directory capable
// of creating sidecars. immutable is used ONLY after checking the real source
// has no journal/WAL/SHM and has DELETE-format header bytes; not to hide WAL.
// Query only critical schema and bounded singleton/type/length metadata;
// never project a private-key value out of SQLite.
func inspectIdentityLayoutImage(ctx context.Context, root string) (result os.FileInfo, fenced bool, err error) {
	path := filepath.Join(root, "identity.db")
	if e := backupNoSidecars(path); e != nil {
		return nil, false, errors.Join(ErrIdentityRootRecoveryRequired, e)
	}
	info, e := os.Lstat(path)
	if e != nil || info.Size() < 100 || info.Size() > backupMaxFileBytes {
		return nil, false, ErrIdentityRootRecoveryRequired
	}
	f, e := openPrivateMetadataRead(path, info)
	if e != nil {
		return nil, false, e
	}
	defer func() {
		err = errors.Join(err, f.Close(), ctx.Err())
		if err != nil {
			result, fenced = nil, false
		}
	}()
	var header [20]byte
	if _, e = f.ReadAt(header[:], 0); e != nil || string(header[:16]) != "SQLite format 3\x00" {
		return nil, false, ErrIdentityRootUnsupported
	}
	if header[18] != 1 || header[19] != 1 {
		return nil, false, ErrIdentityRootRecoveryRequired
	}
	name, owner, e := vfs.New(archivePinnedFS{file: f, size: info.Size()})
	if e != nil {
		return nil, false, e
	}
	defer func() { err = errors.Join(err, owner.Close()) }()
	db, e := sql.Open("sqlite", "file:identity.db?mode=ro&immutable=1&_pragma=query_only(1)&vfs="+name)
	if e != nil {
		return nil, false, e
	}
	db.SetMaxOpenConns(1)
	defer func() { err = errors.Join(err, db.Close()) }()
	fenced, legacy, e := identitySchemaLayout(ctx, db)
	if e != nil || !fenced && !legacy {
		return nil, false, errors.Join(ErrIdentityRootUnsupported, e)
	}
	if e = inspectIdentityRowEnvelope(ctx, db, fenced); e != nil {
		return nil, false, e
	}
	if e = validateBackupHandle(backupFile{path, info}, f); e != nil {
		return nil, false, e
	}
	if e = validateArchiveFileHandle(f); e != nil {
		return nil, false, e
	}
	current, e := os.Lstat(path)
	if e != nil || !sameBackupFile(info, current) {
		return nil, false, ErrIdentityRootRecoveryRequired
	}
	if e = backupNoSidecars(path); e != nil {
		return nil, false, errors.Join(ErrIdentityRootRecoveryRequired, e)
	}
	return info, fenced, nil
}

// A recognized table name alone is not an existing identity. Legacy Identity
// creates a key when its row is absent, so an interrupted or partial existing
// installation must be rejected before the writable open can reach it. Only
// canonical metadata and a bounded scalar shape escape this reader; no
// private-key value crosses the query boundary.
func inspectIdentityRowEnvelope(ctx context.Context, q schemaFenceQueryer, fenced bool) (err error) {
	if !fenced {
		var ddl string
		if e := q.QueryRowContext(ctx, "SELECT CASE WHEN octet_length(sql)<=1024 THEN sql ELSE '' END FROM main.sqlite_schema WHERE name='device_identity' AND type='table'").Scan(&ddl); e != nil {
			return errors.Join(ErrIdentityRootUnsupported, e)
		}
		if ddl != legacyIdentitySQL {
			return ErrIdentityRootUnsupported
		}
	}
	rows, e := q.QueryContext(ctx, "SELECT CASE WHEN typeof(id)='integer' AND id=1 AND typeof(private_key)='blob' AND length(private_key) BETWEEN 1 AND 4096 THEN 1 ELSE 0 END FROM main."+identityTable(fenced)+" LIMIT 2")
	if e != nil {
		return errors.Join(ErrIdentityRootUnsupported, e)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	if !rows.Next() {
		return errors.Join(ErrIdentityRootRecoveryRequired, rows.Err())
	}
	var valid int
	if e = rows.Scan(&valid); e != nil {
		return errors.Join(ErrIdentityRootUnsupported, e)
	}
	if valid != 1 || rows.Next() {
		return ErrIdentityRootRecoveryRequired
	}
	return rows.Err()
}
