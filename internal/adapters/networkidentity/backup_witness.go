package networkidentity

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/internal/adapters/sqlitefile"
)

const witnessFile = "witness.db"
const witnessPolicy = "witness-path"
const witnessSchema = `CREATE TABLE witness(
 id INTEGER PRIMARY KEY CHECK(id=1),
 binding TEXT NOT NULL,
 revision INTEGER NOT NULL CHECK(typeof(revision)='integer' AND revision>0),
 state TEXT NOT NULL CHECK(state IN ('clean','running')),
 digest TEXT NOT NULL
 );`

type witnessOwner struct {
	db          *sql.DB
	pinnedImage *os.File
	lease       *os.File
	rootInfo    os.FileInfo
	dirInfo     os.FileInfo
	fileInfo    os.FileInfo
	path        string
	record      wire.BackupWitnessStatus
	binding     string
}

// The policy is a sibling of the rollback target, not in either database.
// A present but incomplete policy always blocks. Deployment must preserve
// this policy and keep the witness outside any restored directory.
func witnessPolicyDir(root string) string { return filepath.Clean(root) + "-guard" }

func readWitnessPolicy(root string) (path string, err error) {
	dir := witnessPolicyDir(root)
	info, e := os.Lstat(dir)
	if errors.Is(e, os.ErrNotExist) {
		return "", nil
	}
	if e != nil {
		return "", e
	}
	if e = validatePrivate(dir, info, true); e != nil {
		return "", e
	}
	f, e := os.Open(dir)
	if e != nil {
		return "", e
	}
	defer f.Close()
	current, e := f.Stat()
	if e != nil || !os.SameFile(info, current) {
		return "", wire.ErrBackupWitness
	}
	if e = backupPolicyDirectoryHandle(f); e != nil {
		return "", e
	}
	p := filepath.Join(dir, witnessPolicy)
	info, e = os.Lstat(p)
	if e != nil {
		return "", e
	}
	if e = validatePrivate(p, info, false); e != nil {
		return "", e
	}
	if info.Size() <= 0 || info.Size() > 4096 {
		return "", wire.ErrBackupWitness
	}
	pf, e := os.Open(p)
	if e != nil {
		return "", e
	}
	defer pf.Close()
	current, e = pf.Stat()
	if e != nil || !sameBackupFile(info, current) {
		return "", wire.ErrBackupWitness
	}
	if e = backupPrivateHandle(pf, false); e != nil {
		return "", e
	}
	raw, e := io.ReadAll(io.LimitReader(pf, 4097))
	if e != nil {
		return "", e
	}
	path = string(raw)
	if int64(len(raw)) != info.Size() || !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsAny(path, "\x00\r\n") {
		return "", wire.ErrBackupWitness
	}
	return path, nil
}

// Both directories must already be private and distinct. A different path
// is not proof of an independent failure domain; the operator must arrange
// that. Canonical paths prevent an accidental alias or nesting.
func witnessLocations(root, path string) (binding, canonical string, err error) {
	if !filepath.IsAbs(root) || !filepath.IsAbs(path) || strings.ContainsAny(path, "\x00\r\n") {
		return "", "", wire.ErrBackupWitness
	}
	r, e := filepath.EvalSymlinks(root)
	if e != nil {
		return "", "", e
	}
	canonical, e = filepath.EvalSymlinks(path)
	if e != nil {
		return "", "", e
	}
	r = filepath.Clean(r)
	canonical = filepath.Clean(canonical)
	// The independent witness cannot be under the installation home,
	// nor contain the installation home. This also excludes the policy dir.
	home := filepath.Dir(r)
	related := func(a, b string) bool {
		rel, e := filepath.Rel(a, b)
		return e == nil && (rel == "." || rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
	}
	// Physical ancestry also detects case-insensitive aliases.
	ancestor := func(parent, child string) (bool, error) {
		a, e := os.Stat(parent)
		if e != nil {
			return false, e
		}
		for {
			b, e := os.Stat(child)
			if e != nil {
				return false, e
			}
			if os.SameFile(a, b) {
				return true, nil
			}
			up := filepath.Dir(child)
			if up == child {
				return false, nil
			}
			child = up
		}
	}
	one, e := ancestor(home, canonical)
	if e != nil {
		return "", "", e
	}
	two, e := ancestor(canonical, home)
	if e != nil {
		return "", "", e
	}
	if one || two || related(home, canonical) || related(canonical, home) {
		return "", "", wire.ErrBackupWitness
	}
	sum := sha256.Sum256([]byte("aih-network-backup-witness/1\x00" + r))
	return hex.EncodeToString(sum[:]), canonical, nil
}

func openWitness(ctx context.Context, root, path string, create bool) (result *witnessOwner, err error) {
	binding, canonical, e := witnessLocations(root, path)
	if e != nil {
		return nil, e
	}
	if canonical != path {
		return nil, wire.ErrBackupWitness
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
	w := &witnessOwner{lease: lease, binding: binding, path: path, dirInfo: info}
	defer func() {
		if result == nil {
			_ = w.close()
		}
	}()
	if e = backupPrivateHandle(lease, true); e != nil {
		return nil, e
	}
	p := filepath.Join(path, witnessFile)
	if e = backupNoSidecars(p); e != nil {
		return nil, e
	}
	if create {
		f, e := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return nil, e
		}
		if e = f.Close(); e != nil {
			return nil, e
		}
	}
	info, e = os.Lstat(p)
	if e != nil {
		return nil, e
	}
	if e = validatePrivate(p, info, false); e != nil {
		return nil, e
	}
	if e = checkBackupHandle(backupFile{path: p, info: info}); e != nil {
		return nil, e
	}
	w.fileInfo = info
	if info.Size() > 1<<20 {
		return nil, wire.ErrBackupWitness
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
		return nil, e
	}
	w.db.SetMaxOpenConns(1)
	w.db.SetMaxIdleConns(1)
	if e = verifyDurableSQLite(ctx, w.db); e != nil {
		return nil, e
	}
	if !create {
		var actual string
		e = w.db.QueryRowContext(ctx, "SELECT binding,revision,state,digest FROM witness WHERE id=1").Scan(&actual, &w.record.Revision, &w.record.State, &w.record.Digest)
		if e != nil {
			return nil, e
		}
		if actual != binding || w.record.Revision <= 0 || !wire.ValidBackupDigest(w.record.Digest) || (w.record.State != "clean" && w.record.State != "running") {
			return nil, wire.ErrBackupWitness
		}
	}
	if e = w.validate(); e != nil {
		return nil, e
	}
	return w, nil
}

func verifyDurableSQLite(ctx context.Context, q trustQuerier) error {
	var journal string
	if err := q.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journal); err != nil {
		return err
	}
	var synchronous int
	if err := q.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&synchronous); err != nil {
		return err
	}
	if journal != "delete" || synchronous != 2 {
		return wire.ErrBackupWitness
	}
	return nil
}

// Refuse to acknowledge a transaction against a detached witness.
func (w *witnessOwner) validate() error {
	info, e := os.Lstat(w.path)
	if e != nil {
		return e
	}
	if !os.SameFile(w.dirInfo, info) {
		return wire.ErrBackupWitness
	}
	if e = validatePrivate(w.path, info, true); e != nil {
		return e
	}
	if e = backupPrivateHandle(w.lease, true); e != nil {
		return e
	}
	p := filepath.Join(w.path, witnessFile)
	if e = backupNoSidecars(p); e != nil {
		return e
	}
	info, e = os.Lstat(p)
	if e != nil {
		return e
	}
	if !os.SameFile(w.fileInfo, info) || info.Size() > 1<<20 {
		return wire.ErrBackupWitness
	}
	if e = validatePrivate(p, info, false); e != nil {
		return e
	}
	return checkBackupHandle(backupFile{path: p, info: info})
}

func (w *witnessOwner) close() error {
	var e error
	if w.db != nil {
		e = w.db.Close()
	}
	if w.pinnedImage != nil {
		e = errors.Join(e, w.pinnedImage.Close())
		w.pinnedImage = nil
	}
	if w.lease != nil {
		e = errors.Join(e, w.lease.Close())
	}
	return e
}

func (w *witnessOwner) init(ctx context.Context, digest string) error {
	tx, e := w.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if _, e = tx.ExecContext(ctx, witnessSchema); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, "INSERT INTO witness(id,binding,revision,state,digest) VALUES(1,?,1,'running',?)", w.binding, digest); e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	w.record = wire.BackupWitnessStatus{Revision: 1, State: "running", Digest: digest}
	return w.validate()
}

// activateEnrollment publishes the first clean record only after the policy
// and witness directory are durable. Keep revision 1 for initial enrollment.
func (w *witnessOwner) activateEnrollment(ctx context.Context) error {
	if e := w.validate(); e != nil {
		return e
	}
	tx, e := w.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	r, e := tx.ExecContext(ctx, "UPDATE witness SET state='clean' WHERE id=1 AND binding=? AND revision=1 AND state='running' AND digest=?", w.binding, w.record.Digest)
	if e != nil {
		return e
	}
	n, e := r.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return wire.ErrBackupWitness
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	// FULL synchronous commit is the publication point. No fallible
	// filesystem checks after this point can undo the committed record.
	w.record.State = "clean"
	return nil
}

func (w *witnessOwner) transition(ctx context.Context, state, digest string, recoverAdmission bool) error {
	if e := w.validate(); e != nil {
		return e
	}
	// Admission must leave room for the subsequent clean transition.
	if w.record.Revision == 1<<63-1 || (state == "running" && w.record.Revision >= 1<<63-2) || !wire.ValidBackupDigest(digest) {
		return wire.ErrBackupWitness
	}
	tx, e := w.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if recoverAdmission {
		if e = rejectOfflineRecoveryMarkers(ctx, tx); e != nil {
			return e
		}
		if state != "clean" || w.record.State != "running" || digest != w.record.Digest {
			return wire.ErrBackupWitness
		}
		if e = w.consumeAdmissionTx(ctx, tx); e != nil {
			return e
		}
	}
	if e = w.updateRecordTx(ctx, tx, state, digest); e != nil {
		return e
	}
	if state == "running" {
		if e = w.prepareAdmissionTx(ctx, tx, digest); e != nil {
			return e
		}
	}
	if e = tx.Commit(); e != nil {
		// database/sql may already have rolled back a canceled transaction.
		// Preserve the cancellation classification, never report a commit.
		if errors.Is(e, sql.ErrTxDone) && ctx.Err() != nil {
			return ctx.Err()
		}
		return e
	}
	w.record = wire.BackupWitnessStatus{Revision: w.record.Revision + 1, State: state, Digest: digest}
	if state == "running" {
		// A failed admission check after committing running remains closed.
		return w.validate()
	}
	// The validated, FULL synchronous clean commit is the publication point.
	// A later path/lease cleanup failure is not a rollback of that commit.
	return nil
}

func (w *witnessOwner) updateRecordTx(ctx context.Context, tx *sql.Tx, state, digest string) error {
	r, err := tx.ExecContext(ctx, "UPDATE witness SET revision=revision+1,state=?,digest=? WHERE id=1 AND binding=? AND revision=? AND state=? AND digest=?", state, digest, w.binding, w.record.Revision, w.record.State, w.record.Digest)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return wire.ErrBackupWitness
	}
	return nil
}

func existingBackupLease(root string) (os.FileInfo, *os.File, error) {
	if !filepath.IsAbs(root) {
		return nil, nil, wire.ErrBackupWitness
	}
	info, e := os.Lstat(root)
	if e != nil {
		return nil, nil, e
	}
	if e = validatePrivate(root, info, true); e != nil {
		return nil, nil, e
	}
	lease, e := acquireLease(root, info)
	if e != nil {
		return nil, nil, e
	}
	if e = backupPrivateHandle(lease, true); e != nil {
		lease.Close()
		return nil, nil, e
	}
	return info, lease, nil
}

// EnrollBackupWitness is one-time, explicit enrollment against an externally
// verified digest. It never replaces an existing policy or witness. Partial
// enrollment leaves the policy directory present (fail closed).
func EnrollBackupWitness(ctx context.Context, root, path, expected string) (result wire.BackupWitnessStatus, err error) {
	defer func() {
		if err != nil {
			result = wire.BackupWitnessStatus{}
		}
	}()
	if !wire.ValidBackupDigest(expected) {
		return result, wire.ErrBackupWitness
	}
	info, lease, e := existingBackupLease(root)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, lease.Close()) }()
	if _, e = os.Lstat(witnessPolicyDir(root)); !errors.Is(e, os.ErrNotExist) {
		return result, wire.ErrBackupWitness
	}
	_, canonical, e := witnessLocations(root, path)
	if e != nil {
		return result, e
	}
	snap, e := checkpointWithLease(ctx, root, info, lease)
	if e != nil {
		return result, e
	}
	if snap.Digest != expected {
		return result, wire.ErrBackupMismatch
	}
	externalInfo, e := os.Lstat(canonical)
	if e != nil {
		return result, e
	}
	if e = validatePrivate(canonical, externalInfo, true); e != nil {
		return result, e
	}
	if _, e = os.Lstat(filepath.Join(canonical, witnessFile)); !errors.Is(e, os.ErrNotExist) {
		return result, wire.ErrBackupWitness
	}
	if e = backupNoSidecars(filepath.Join(canonical, witnessFile)); e != nil {
		return result, e
	}
	// Reserve the policy location before publishing the external witness.
	// Any interruption after this point blocks future cooperative Open calls.
	dir := witnessPolicyDir(root)
	if e = preparePrivateRoot(dir); e != nil {
		return result, e
	}
	if e = syncWitnessDirectory(filepath.Dir(dir)); e != nil {
		return result, e
	}
	w, e := openWitness(ctx, root, canonical, true)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, w.close()) }()
	if e = w.init(ctx, snap.Digest); e != nil {
		return result, e
	}
	if e = syncWitnessDirectory(canonical); e != nil {
		return result, e
	}
	f, e := os.OpenFile(filepath.Join(dir, witnessPolicy), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return result, e
	}
	_, e = f.WriteString(canonical)
	if e == nil {
		e = f.Sync()
	}
	if e = errors.Join(e, f.Close()); e != nil {
		return result, e
	}
	if e = syncWitnessDirectory(dir); e != nil {
		return result, e
	}
	if path, e = readWitnessPolicy(root); e != nil || path != canonical {
		return result, wire.ErrBackupWitness
	}
	if e = w.activateEnrollment(ctx); e != nil {
		return result, e
	}
	return w.record, nil
}

// WitnessStatus is only available with the installation offline. No
// database open, enrollment, or recovery takes place.
func WitnessStatus(ctx context.Context, root string) (result wire.BackupWitnessStatus, err error) {
	defer func() {
		if err != nil {
			result = wire.BackupWitnessStatus{}
		}
	}()
	info, lease, e := existingBackupLease(root)
	if e != nil {
		return result, e
	}
	_ = info
	defer func() { err = errors.Join(err, lease.Close()) }()
	path, e := readWitnessPolicy(root)
	if e != nil {
		return result, e
	}
	if path == "" {
		return wire.BackupWitnessStatus{State: "disabled"}, nil
	}
	w, e := openWitness(ctx, root, path, false)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, w.close()) }()
	return w.record, nil
}

func prepareGuardedOpen(ctx context.Context, root string, info os.FileInfo, lease *os.File, required *string) (result *witnessOwner, err error) {
	path, e := readWitnessPolicy(root)
	if e != nil {
		return nil, e
	}
	if required != nil {
		_, canonical, e := witnessLocations(root, *required)
		if e != nil || path == "" || canonical != path {
			return nil, wire.ErrBackupWitness
		}
	}
	if path == "" {
		return nil, nil
	}
	w, e := openWitness(ctx, root, path, false)
	if e != nil {
		return nil, e
	}
	defer func() {
		if result == nil {
			_ = w.close()
		}
	}()
	if w.record.State != "clean" {
		return nil, wire.ErrBackupWitnessRunning
	}
	snap, e := checkpointWithLease(ctx, root, info, lease)
	if e != nil {
		return nil, e
	}
	if snap.Digest != w.record.Digest {
		return nil, wire.ErrBackupMismatch
	}
	if e = rejectUnindexedBoundOpen(ctx, root); e != nil {
		return nil, e
	}
	if e = w.transition(ctx, "running", snap.Digest, false); e != nil {
		return nil, e
	}
	w.rootInfo = info
	return w, nil
}

func (w *witnessOwner) finish(root string, lease *os.File) error {
	return w.checkpointAndFinish(root, lease, false)
}

// abortOpen can release a controlled failed initialization only when every
// protected byte still matches the previously approved image. Never bless
// partially applied schema migrations or an unverified database.
func (w *witnessOwner) abortOpen(root string, lease *os.File) error {
	return w.checkpointAndFinish(root, lease, true)
}

func (w *witnessOwner) checkpointAndFinish(root string, lease *os.File, unchanged bool) error {
	// Checkpoint even when the initiating context was canceled. A failure
	// before the clean transaction commits leaves the durable running record.
	path, e := readWitnessPolicy(root)
	if e != nil || path != w.path {
		return wire.ErrBackupWitness
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	snap, e := checkpointWithLease(ctx, root, w.rootInfo, lease)
	if e != nil {
		return e
	}
	if unchanged && snap.Digest != w.record.Digest {
		return wire.ErrBackupWitnessRunning
	}
	return w.transition(ctx, "clean", snap.Digest, false)
}
