package networkidentity

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"modernc.org/sqlite/vfs"
)

// The retained WB is secret-bearing private material, not an ordinary AIH
// witness home. It is never opened with generic RW/recovery/DDL helpers.
func verifyHierarchicalImportWitnessSnapshot(ctx context.Context, f *hierarchicalImportReservedFile, before hierarchicalImportWitnessBefore) (err error) {
	if f == nil || before.owner == nil {
		return ErrClipboardHierarchicalImportWitnessBefore
	}
	if e := f.validate(); e != nil {
		return e
	}
	info, e := f.file.Stat()
	if e != nil || info.Size() != before.file.Size() {
		return errors.Join(ErrClipboardHierarchicalImportWitnessBefore, e)
	}
	h := sha256.New()
	if e = hashBackupHandle(ctx, h, backupFile{f.file.Name(), info}, f.file); e != nil {
		return e
	}
	if hex.EncodeToString(h.Sum(nil)) != hex.EncodeToString(before.physical[:]) {
		return ErrClipboardHierarchicalImportWitnessBefore
	}
	name, owner, e := vfs.New(archivePinnedFS{file: f.file, size: info.Size()})
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, owner.Close()) }()
	db, e := sql.Open("sqlite", "file:identity.db?mode=ro&immutable=1&_pragma=query_only(1)&_pragma=temp_store(MEMORY)&_pragma=mmap_size(0)&vfs="+name)
	if e != nil {
		return e
	}
	db.SetMaxOpenConns(1)
	defer func() { err = errors.Join(err, db.Close()) }()
	schema, tables, e := hierarchicalImportWitnessD0(ctx, db)
	if e != nil {
		return e
	}
	rows, e := hierarchicalImportWitnessL0(ctx, db, tables, info.Size())
	if e != nil {
		return e
	}
	var binding string
	var actual wire.BackupWitnessStatus
	if e = db.QueryRowContext(ctx, "SELECT binding,revision,state,digest FROM main.witness WHERE id=1").Scan(&binding, &actual.Revision, &actual.State, &actual.Digest); e != nil {
		return e
	}
	if binding != before.binding || actual != before.record || schema != before.schema || rows != before.rows {
		return ErrClipboardHierarchicalImportWitnessBefore
	}
	return ctx.Err()
}

func captureHierarchicalImportWitnessSnapshot(ctx context.Context, dst *hierarchicalImportReservedFile, before hierarchicalImportWitnessBefore, w *fenceWitness) error {
	if e := before.verify(ctx, w); e != nil {
		return e
	}
	sum, e := copyHierarchicalImportReserved(ctx, dst, before.image, before.file.Size())
	if e != nil {
		return e
	}
	if sum != before.physical {
		return ErrClipboardHierarchicalImportWitnessBefore
	}
	// Independently stream the copied D0/R0/L0. Do not accept merely the same
	// source-provided hash or a caller-supplied clean/checkpoint assertion.
	return errors.Join(verifyHierarchicalImportWitnessSnapshot(ctx, dst, before), before.verify(ctx, w))
}
