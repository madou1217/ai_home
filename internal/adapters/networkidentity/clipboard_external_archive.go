package networkidentity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

const metadataArchiveLimit = 512
const metadataArchiveMaxBytes int64 = 1 << 30
const metadataArchiveSchema = `CREATE TABLE IF NOT EXISTS metadata_archive_catalog(
 revision INTEGER PRIMARY KEY CHECK(typeof(revision)='integer' AND revision>0),
 record BLOB NOT NULL CHECK(typeof(record)='blob' AND length(record)<=4096)
 ) WITHOUT ROWID;`

var (
	errMetadataArchive                     = errors.New("clipboard_metadata_archive_invalid")
	errMetadataArchivePublicationUncertain = errors.New("clipboard_metadata_archive_publication_uncertain: reconcile with metadata-archive-list and metadata-archive-verify")
	errMetadataArchivePublished            = errors.New("clipboard_metadata_archive_published_cleanup_failed: reconcile with metadata-archive-list and metadata-archive-verify")
)

// No startup admission, source mutation, key export or restoration of the
// protected DB is possible through these operations. Catalog authority lives
// in the separately retained witness, not in a candidate archive.
func withMetadataArchiveWitness(ctx context.Context, root, required string, work func(os.FileInfo, *os.File, *witnessOwner) error) (err error) {
	defer func() {
		if err != nil {
			switch {
			case errors.Is(err, errMetadataArchivePublicationUncertain):
				err = errMetadataArchivePublicationUncertain
			case errors.Is(err, context.Canceled):
				err = context.Canceled
			case errors.Is(err, context.DeadlineExceeded):
				err = context.DeadlineExceeded
			default:
				err = errMetadataArchive
			}
		}
	}()
	info, lease, e := existingBackupLease(root)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, lease.Close()) }()
	path, e := readWitnessPolicy(root)
	if e != nil {
		return e
	}
	_, canonical, e := witnessLocations(root, required)
	if e != nil || path == "" || canonical != path || required != canonical {
		return errMetadataArchive
	}
	w, e := openWitness(ctx, root, path, false)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, w.close()) }()
	if e = work(info, lease, w); e != nil {
		return e
	}
	current, e := readWitnessPolicy(root)
	if e != nil || current != path {
		return errMetadataArchive
	}
	return w.validate()
}

type archiveDirectory struct {
	path  string
	info  os.FileInfo
	lease *os.File
}

func openArchiveDirectory(root, witness, path string) (*archiveDirectory, error) {
	_, canonical, e := witnessLocations(root, path)
	if e != nil || canonical != path {
		return nil, errMetadataArchive
	}
	// Reject physical ancestry with the witness (including case aliases).
	for _, pair := range [][2]string{{witness, path}, {path, witness}} {
		a, e := os.Stat(pair[0])
		if e != nil {
			return nil, e
		}
		for child := pair[1]; ; child = filepath.Dir(child) {
			b, e := os.Stat(child)
			if e != nil {
				return nil, e
			}
			if os.SameFile(a, b) {
				return nil, errMetadataArchive
			}
			if filepath.Dir(child) == child {
				break
			}
		}
	}
	info, lease, e := existingBackupLease(path)
	if e != nil {
		return nil, e
	}
	return &archiveDirectory{path, info, lease}, nil
}
func (d *archiveDirectory) validate() error {
	i, e := os.Lstat(d.path)
	if e != nil || !os.SameFile(i, d.info) {
		return errMetadataArchive
	}
	if e = validatePrivate(d.path, i, true); e != nil {
		return e
	}
	return backupPrivateHandle(d.lease, true)
}
func (d *archiveDirectory) filename(rev int64) string {
	return filepath.Join(d.path, fmt.Sprintf("metadata-%d.jsonl", rev))
}

// PublicationMode describes the actual durability mechanism, not proof
// of hardware power-loss atomicity. The Windows SQLite VFS ignores syncDir.
func metadataPublicationMode() string {
	if runtime.GOOS == "windows" {
		return "sqlite-extra-windows-directory-sync-unproven"
	}
	return "sqlite-extra-unix-directory-sync"
}

func validArchiveRecord(r wire.MetadataArchiveRecord) bool {
	if r.Version != 1 || r.Revision <= 0 || !wire.ValidBackupDigest(r.CheckpointDigest) || !wire.ValidBackupDigest(r.Digest) || r.Bytes <= 0 || r.Bytes > metadataArchiveMaxBytes {
		return false
	}
	for _, n := range r.Counts {
		if n < 0 || n > 262144 {
			return false
		}
	}
	return r.Counts[2] <= r.Counts[1] && (r.PublicationMode == "sqlite-extra-unix-directory-sync" || r.PublicationMode == "sqlite-extra-windows-directory-sync-unproven")
}

func archiveCatalog(ctx context.Context, w *witnessOwner) ([]wire.MetadataArchiveRecord, error) {
	var exists int
	if e := w.db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name='metadata_archive_catalog'").Scan(&exists); e != nil {
		return nil, e
	}
	result := make([]wire.MetadataArchiveRecord, 0)
	if exists == 0 {
		return result, nil
	}
	rows, e := w.db.QueryContext(ctx, "SELECT CASE WHEN typeof(revision)='integer' THEN revision ELSE 0 END,CASE WHEN typeof(record)='blob' AND length(record)<=4096 THEN record ELSE NULL END FROM metadata_archive_catalog ORDER BY revision LIMIT ?", metadataArchiveLimit+1)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var rev int64
		var raw []byte
		if e = rows.Scan(&rev, &raw); e != nil {
			return nil, e
		}
		var r wire.MetadataArchiveRecord
		if len(raw) > 4096 || json.Unmarshal(raw, &r) != nil || !validArchiveRecord(r) || r.Revision != rev || rev > w.record.Revision {
			return nil, errMetadataArchive
		}
		canon, e := json.Marshal(r)
		if e != nil || string(canon) != string(raw) {
			return nil, errMetadataArchive
		}
		if rev == w.record.Revision && (w.record.State != "clean" || r.CheckpointDigest != w.record.Digest) {
			return nil, errMetadataArchive
		}
		result = append(result, r)
		if len(result) > metadataArchiveLimit {
			return nil, errMetadataArchive
		}
	}
	return result, rows.Err()
}

func MetadataArchiveList(ctx context.Context, root, required string) (result []wire.MetadataArchiveRecord, err error) {
	err = withMetadataArchiveWitness(ctx, root, required, func(_ os.FileInfo, _ *os.File, w *witnessOwner) error {
		var e error
		result, e = archiveCatalog(ctx, w)
		return e
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func findArchive(ctx context.Context, w *witnessOwner, rev int64) (wire.MetadataArchiveRecord, error) {
	all, e := archiveCatalog(ctx, w)
	if e != nil {
		return wire.MetadataArchiveRecord{}, e
	}
	for _, r := range all {
		if r.Revision == rev {
			return r, nil
		}
	}
	return wire.MetadataArchiveRecord{}, errMetadataArchive
}

// The registered record is published ONLY after the external file is synced
// and verified. Failure or interruption before this commit leaves an orphan
// file, never a trusted archive. Never delete or replace a registered entry.
func registerArchive(ctx context.Context, w *witnessOwner, r wire.MetadataArchiveRecord) (err error) {
	if e := w.validate(); e != nil {
		return e
	}
	if !validArchiveRecord(r) || w.record.State != "clean" || r.Revision != w.record.Revision || r.CheckpointDigest != w.record.Digest {
		return errMetadataArchive
	}
	raw, e := json.Marshal(r)
	if e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	// The ordinary witness uses FULL. Catalog publication is append-only
	// and uses EXTRA on one dedicated connection. On Unix also explicitly
	// fsync the witness directory after commit. Windows' directory sync is
	// not guaranteed by its VFS; record that limitation in the catalog.
	conn, e := w.db.Conn(ctx)
	if e != nil {
		return e
	}
	defer func() {
		if e := conn.Close(); e != nil {
			err = errors.Join(err, errMetadataArchivePublicationUncertain)
		}
	}()
	if _, e = conn.ExecContext(ctx, "PRAGMA synchronous=EXTRA"); e != nil {
		return e
	}
	tx, e := conn.BeginTx(context.WithoutCancel(ctx), nil)
	if e != nil {
		return e
	}
	commitAttempted := false
	defer func() {
		if !commitAttempted {
			if e := tx.Rollback(); e != nil {
				err = errors.Join(err, errMetadataArchivePublicationUncertain)
			}
		}
	}()
	var journal string
	var synchronous int
	if e = tx.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journal); e != nil {
		return e
	}
	if e = tx.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&synchronous); e != nil {
		return e
	}
	if journal != "delete" || synchronous != 3 {
		return errMetadataArchive
	}
	if _, e = tx.ExecContext(ctx, metadataArchiveSchema); e != nil {
		return e
	}
	var n int
	if e = tx.QueryRowContext(ctx, "SELECT count(*) FROM metadata_archive_catalog").Scan(&n); e != nil {
		return e
	}
	if n >= metadataArchiveLimit {
		return errMetadataArchive
	}
	res, e := tx.ExecContext(ctx, `INSERT INTO metadata_archive_catalog(revision,record)
 SELECT revision,? FROM witness WHERE id=1 AND binding=? AND state='clean' AND revision=? AND digest=?`, raw, w.binding, r.Revision, r.CheckpointDigest)
	if e != nil {
		return e
	}
	changed, e := res.RowsAffected()
	if e != nil || changed != 1 {
		return errMetadataArchive
	}
	// Keep the existing witness size contract even after catalog insertion.
	var pages, pageSize int64
	if e = tx.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pages); e != nil {
		return e
	}
	if e = tx.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize); e != nil {
		return e
	}
	if pages <= 0 || pageSize <= 0 || pages > (1<<20)/pageSize {
		return errMetadataArchive
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	commitAttempted = true
	if e = tx.Commit(); e != nil {
		return errMetadataArchivePublicationUncertain
	}
	if e = syncWitnessDirectory(w.path); e != nil {
		return errMetadataArchivePublicationUncertain
	}
	return nil
}

// Open a pinned private regular file and recheck the path after streaming.
// The digest is from the independent catalog, never the file's own header.
// Validate the directory entry before open and the actual regular inode
// afterward. Unix no-follow/nonblocking open rejects FIFO/symlink races.
func openPrivateMetadataRead(path string, expected os.FileInfo) (*os.File, error) {
	if expected == nil || !expected.Mode().IsRegular() {
		return nil, errMetadataArchive
	}
	if e := validatePrivate(path, expected, false); e != nil {
		return nil, e
	}
	f, e := openArchiveReadHandle(path)
	if e != nil {
		return nil, e
	}
	if e = validateBackupHandle(backupFile{path, expected}, f); e != nil {
		f.Close()
		return nil, e
	}
	if e = validateArchiveFileHandle(f); e != nil {
		f.Close()
		return nil, e
	}
	return f, nil
}

func verifyArchiveFile(ctx context.Context, d *archiveDirectory, r wire.MetadataArchiveRecord, dst io.Writer) (err error) {
	path := d.filename(r.Revision)
	i, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if i.Size() != r.Bytes {
		return errMetadataArchive
	}
	if e = validatePrivate(path, i, false); e != nil {
		return e
	}
	f, e := openPrivateMetadataRead(path, i)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return verifyArchiveHandle(ctx, d, r, i, f, dst)
}

// Verify the actual pinned descriptor. Caller owns it and the directory
// lease, allowing the migration path to sync exactly what was verified.
func verifyArchiveHandle(ctx context.Context, d *archiveDirectory, r wire.MetadataArchiveRecord, i os.FileInfo, f *os.File, dst io.Writer) error {
	path := d.filename(r.Revision)
	if i.Size() != r.Bytes {
		return errMetadataArchive
	}
	if _, e := f.Seek(0, io.SeekStart); e != nil {
		return e
	}
	var e error
	if e = validateBackupHandle(backupFile{path, i}, f); e != nil {
		return e
	}
	if e = validateArchiveFileHandle(f); e != nil {
		return e
	}
	h := sha256.New()
	target := io.Writer(h)
	if dst != nil {
		target = io.MultiWriter(h, dst)
	}
	buf := make([]byte, 64<<10)
	defer clear(buf)
	remaining := r.Bytes
	for remaining > 0 {
		if e = ctx.Err(); e != nil {
			return e
		}
		n := min(remaining, int64(len(buf)))
		if _, e = io.ReadFull(f, buf[:n]); e != nil {
			return e
		}
		if _, e = target.Write(buf[:n]); e != nil {
			return e
		}
		remaining -= n
	}
	var extra [1]byte
	if n, e := f.Read(extra[:]); n != 0 || !errors.Is(e, io.EOF) {
		return errMetadataArchive
	}
	if hex.EncodeToString(h.Sum(nil)) != r.Digest {
		return errMetadataArchive
	}
	if e = validateBackupHandle(backupFile{path, i}, f); e != nil {
		return e
	}
	if e = validateArchiveFileHandle(f); e != nil {
		return e
	}
	current, e := os.Lstat(path)
	if e != nil || !sameBackupFile(i, current) {
		return errMetadataArchive
	}
	return d.validate()
}

// Verify/replicate deliberately do not require current protected DB bytes:
// they certify a historical copy against a trusted catalog, not freshness.
func VerifyMetadataArchive(ctx context.Context, root, required, dir string, rev int64) (result wire.MetadataArchiveRecord, err error) {
	err = withMetadataArchiveWitness(ctx, root, required, func(_ os.FileInfo, _ *os.File, w *witnessOwner) (e error) {
		result, e = findArchive(ctx, w, rev)
		if e != nil {
			return e
		}
		d, e := openArchiveDirectory(root, w.path, dir)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, d.lease.Close()) }()
		return verifyArchiveFile(ctx, d, result, nil)
	})
	if err != nil {
		return wire.MetadataArchiveRecord{}, err
	}
	return result, nil
}

// The destination is never overwritten. An interrupted, unverified copy
// may remain; verify before use, retry to a fresh private directory.
func writeArchiveFile(d *archiveDirectory, rev int64, write func(*os.File) error) (err error) {
	return writeArchiveFileAt(d, d.filename(rev), write)
}

// path is a caller-generated fixed basename in the leased directory.
func writeArchiveFileAt(d *archiveDirectory, path string, write func(*os.File) error) (err error) {
	if filepath.Dir(path) != d.path {
		return errMetadataArchive
	}

	if err = d.validate(); err != nil {
		return err
	}
	f, e := createPrivateArchiveFile(path)
	if e != nil {
		return e
	}
	defer func() {
		if f != nil {
			err = errors.Join(err, f.Close())
		}
	}()
	i, e := f.Stat()
	if e != nil {
		return e
	}
	if e = validatePrivate(path, i, false); e != nil {
		return e
	}
	if e = validateArchiveFileHandle(f); e != nil {
		return e
	}
	if e = write(f); e != nil {
		return e
	}
	if e = validateArchiveFileHandle(f); e != nil {
		return e
	}
	if e = f.Sync(); e != nil {
		return e
	}
	if e = f.Close(); e != nil {
		f = nil
		return e
	}
	f = nil
	current, e := os.Lstat(path)
	if e != nil || !os.SameFile(i, current) {
		return errMetadataArchive
	}
	if e = d.validate(); e != nil {
		return e
	}
	return syncWitnessDirectory(d.path)
}

func ReplicateMetadataArchive(ctx context.Context, root, required, source, destination string, rev int64) (result wire.MetadataArchiveRecord, err error) {
	err = withMetadataArchiveWitness(ctx, root, required, func(_ os.FileInfo, _ *os.File, w *witnessOwner) (e error) {
		result, e = findArchive(ctx, w, rev)
		if e != nil {
			return e
		}
		src, e := openArchiveDirectory(root, w.path, source)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, src.lease.Close()) }()
		dst, e := openArchiveDirectory(root, w.path, destination)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, dst.lease.Close()) }()
		if os.SameFile(src.info, dst.info) {
			return errMetadataArchive
		}
		// Verify source before creating anything, and verify during copy too.
		if e = verifyArchiveFile(ctx, src, result, nil); e != nil {
			return e
		}
		if e = writeArchiveFile(dst, rev, func(f *os.File) error { return verifyArchiveFile(ctx, src, result, f) }); e != nil {
			return e
		}
		return verifyArchiveFile(ctx, dst, result, nil)
	})
	if err != nil {
		return wire.MetadataArchiveRecord{}, err
	}
	return result, nil
}

func ExportMetadataArchive(ctx context.Context, root, required, dir string) (result wire.MetadataArchiveRecord, err error) {
	published := false
	err = withMetadataArchiveWitness(ctx, root, required, func(info os.FileInfo, lease *os.File, w *witnessOwner) (e error) {
		if w.record.State != "clean" {
			return errMetadataArchive
		}
		// Pin the actual identity inode before the witnessed fingerprint.
		// The read-only VFS below never resolves a source pathname again.
		sourcePath := filepath.Join(root, "identity.db")
		sourceInfo, e := os.Lstat(sourcePath)
		if e != nil {
			return e
		}
		source, e := openPrivateMetadataRead(sourcePath, sourceInfo)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, source.Close()) }()
		if e = validateArchiveFileHandle(source); e != nil {
			return e
		}
		before, e := checkpointWithImages(ctx, root, info, lease, source, nil)
		if e != nil || before.Digest != w.record.Digest {
			return errMetadataArchive
		}
		present, e := receiptPublicationFenced(ctx, w.db)
		if e != nil || present {
			return ErrReceiptIndexRequired
		}
		binding, e := bindingFromImage(ctx, source)
		if e != nil {
			return e
		}
		if binding != nil && binding.MigratedReceipts {
			return ErrReceiptIndexRequired
		}
		all, e := archiveCatalog(ctx, w)
		if e != nil {
			return e
		}
		if len(all) >= metadataArchiveLimit {
			return errMetadataArchive
		}
		for _, r := range all {
			if r.Revision == w.record.Revision {
				return errMetadataArchive
			}
		}
		d, e := openArchiveDirectory(root, w.path, dir)
		if e != nil {
			return e
		}
		defer func() { e = errors.Join(e, d.lease.Close()) }()
		result = wire.MetadataArchiveRecord{Version: 1, Revision: w.record.Revision, CheckpointDigest: before.Digest, PublicationMode: metadataPublicationMode()}
		if e = writeArchiveFile(d, result.Revision, func(f *os.File) error {
			return exportMetadataRows(ctx, source, w.binding, &result, f)
		}); e != nil {
			return e
		}
		if e = verifyArchiveFile(ctx, d, result, nil); e != nil {
			return e
		}
		after, e := checkpointWithImages(ctx, root, info, lease, source, nil)
		if e != nil || after != before {
			return errMetadataArchive
		}
		current, e := readWitnessPolicy(root)
		if e != nil || current != w.path {
			return errMetadataArchive
		}
		if e = registerArchive(ctx, w, result); e != nil {
			return e
		}
		published = true
		return nil
	})
	if err != nil {
		if published {
			return wire.MetadataArchiveRecord{}, errMetadataArchivePublished
		}
		return wire.MetadataArchiveRecord{}, err
	}
	return result, nil
}
