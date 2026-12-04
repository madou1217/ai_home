package networkidentity

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"os"
	"path/filepath"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/internal/adapters/sqlitefile"
	"modernc.org/sqlite/vfs"
)

// Keep the independent lease across read-only preflight, promotion, and
// finalization. A pinned immutable VFS cannot create sidecars or replay a
// journal. Never ask SQLite to inspect an unsupported witness header.
type fenceWitness struct {
	*witnessOwner
	image    *os.File
	closeVFS func() error
	original [32]byte
}

func (w *fenceWitness) closeSQL() (err error) {
	if w.db != nil {
		err = w.db.Close()
		w.db = nil
	}
	if w.closeVFS != nil {
		err = errors.Join(err, w.closeVFS())
		w.closeVFS = nil
	}
	if w.image != nil {
		err = errors.Join(err, w.image.Close())
		w.image = nil
	}
	return err
}

func (w *fenceWitness) close() error {
	return errors.Join(w.closeSQL(), w.witnessOwner.close())
}

func (w *fenceWitness) fingerprint(ctx context.Context) (sum [32]byte, err error) {
	p := filepath.Join(w.path, witnessFile)
	if e := backupNoSidecars(p); e != nil {
		return sum, e
	}
	i, e := os.Lstat(p)
	if e != nil {
		return sum, e
	}
	if !sameBackupFile(w.fileInfo, i) || i.Size() < 100 || i.Size() > schemaFenceWitnessLimit {
		return sum, ErrIdentitySchemaFence
	}
	h := sha256.New()
	if e = hashBackupHandle(ctx, h, backupFile{p, i}, w.image); e != nil {
		return sum, e
	}
	copy(sum[:], h.Sum(nil))
	return sum, nil
}

func readFenceWitnessRecord(ctx context.Context, w *witnessOwner) (record wire.BackupWitnessStatus, err error) {
	var binding string
	if e := w.db.QueryRowContext(ctx, "SELECT binding,revision,state,digest FROM main.witness WHERE id=1").Scan(&binding, &record.Revision, &record.State, &record.Digest); e != nil {
		return record, e
	}
	if binding != w.binding || record.Revision <= 0 || !wire.ValidBackupDigest(record.Digest) || (record.State != "clean" && record.State != "running") {
		return wire.BackupWitnessStatus{}, ErrIdentitySchemaFence
	}
	return record, nil
}

func openFenceWitness(ctx context.Context, root, path string) (*fenceWitness, error) {
	return openFenceWitnessState(ctx, root, path, false)
}
func openFenceWitnessState(ctx context.Context, root, path string, recoverBinding bool) (result *fenceWitness, err error) {
	binding, canonical, e := witnessLocations(root, path)
	if e != nil || canonical != path {
		return nil, ErrIdentitySchemaFence
	}
	info, e := os.Lstat(path)
	if e != nil {
		return nil, e
	}
	if e = validatePrivate(path, info, true); e != nil {
		return nil, e
	}
	lease, e := acquireLease(path, info)
	if e != nil {
		return nil, e
	}
	w := &fenceWitness{witnessOwner: &witnessOwner{lease: lease, binding: binding, path: path, dirInfo: info}}
	defer func() {
		if result == nil {
			err = errors.Join(err, w.close())
		}
	}()
	if e = backupPrivateHandle(lease, true); e != nil {
		return nil, e
	}
	p := filepath.Join(path, witnessFile)
	if e = backupNoSidecars(p); e != nil {
		return nil, e
	}
	i, e := os.Lstat(p)
	if e != nil {
		return nil, e
	}
	if i.Size() < 100 || i.Size() > schemaFenceWitnessLimit {
		return nil, ErrIdentitySchemaFence
	}
	w.fileInfo = i
	w.image, e = openPrivateMetadataRead(p, i)
	if e != nil {
		return nil, e
	}
	var versions [2]byte
	if _, e = w.image.ReadAt(versions[:], 18); e != nil || versions != [2]byte{1, 1} {
		return nil, ErrIdentitySchemaFence
	}
	w.original, e = w.fingerprint(ctx)
	if e != nil {
		return nil, e
	}
	name, owner, e := vfs.New(archivePinnedFS{file: w.image, size: i.Size()})
	if e != nil {
		return nil, e
	}
	w.closeVFS = owner.Close
	w.db, e = sql.Open("sqlite", "file:identity.db?mode=ro&immutable=1&_pragma=query_only(1)&vfs="+name)
	if e != nil {
		return nil, e
	}
	w.db.SetMaxOpenConns(1)
	if e = requireFenceIntegrity(ctx, w.db); e != nil {
		return nil, e
	}
	w.record, e = readFenceWitnessRecord(ctx, w.witnessOwner)
	if e != nil {
		return nil, e
	}
	if (w.record.State == "running") != recoverBinding {
		return nil, wire.ErrBackupWitnessRunning
	}
	if e = verifyFenceWitnessSchema(ctx, w.witnessOwner); e != nil {
		return nil, e
	}
	sum, e := w.fingerprint(ctx)
	if e != nil || sum != w.original {
		return nil, ErrIdentitySchemaFence
	}
	if e = w.validate(); e != nil {
		return nil, e
	}
	return w, nil
}

// Only unfenced enable calls promotion. Verify the original exact bytes
// and write access before closing read handles. The same lease is held
// throughout. The writable descriptor remains pinned until SQL closes.
func (w *fenceWitness) promote(ctx context.Context, maxPages int64) (err error) {
	sum, e := w.fingerprint(ctx)
	if e != nil || sum != w.original {
		return ErrIdentitySchemaFence
	}
	p := filepath.Join(w.path, witnessFile)
	writable, e := openFenceWritable(p, w.fileInfo)
	if e != nil {
		return e
	}
	if e = w.closeSQL(); e != nil {
		return errors.Join(e, writable.Close())
	}
	w.image = writable
	sum, e = w.fingerprint(ctx)
	if e != nil || sum != w.original {
		return ErrIdentitySchemaFence
	}
	var versions [2]byte
	if _, e = w.image.ReadAt(versions[:], 18); e != nil || versions != [2]byte{1, 1} {
		return ErrIdentitySchemaFence
	}
	u := sqlitefile.URL(p)
	q := u.Query()
	q.Set("mode", "rw")
	q.Set("_txlock", "immediate")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "synchronous(FULL)")
	u.RawQuery = q.Encode()
	w.db, e = sql.Open("sqlite", u.String())
	if e != nil {
		return e
	}
	w.db.SetMaxOpenConns(1)
	w.db.SetMaxIdleConns(1)
	if e = verifyDurableSQLite(ctx, w.db); e != nil {
		return e
	}
	record, e := readFenceWitnessRecord(ctx, w.witnessOwner)
	if e != nil || record != w.record {
		return ErrIdentitySchemaFence
	}
	if e = verifyFenceWitnessSchema(ctx, w.witnessOwner); e != nil {
		return e
	}
	if e = setFencePageCap(ctx, w.db, maxPages); e != nil {
		return e
	}
	sum, e = w.fingerprint(ctx)
	if e != nil || sum != w.original {
		return ErrIdentitySchemaFence
	}
	return w.validate()
}
