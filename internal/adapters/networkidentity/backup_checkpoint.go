package networkidentity

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"os"
	"path/filepath"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

const backupMaxFileBytes int64 = 1 << 30

type backupFile struct {
	path string
	info os.FileInfo // nil only for the optional absent mailbox
}

// ExactBackupCheckpoint takes the same exclusive installation lease as
// Store.Open, without creating/migrating/opening either SQLite database.
// It supports quiescent exact copies only, not concurrent/raw WAL backups.
// Noncooperating writers or a malicious local owner are outside this boundary.
func ExactBackupCheckpoint(ctx context.Context, root string) (result wire.BackupCheckpoint, err error) {
	defer func() {
		if err != nil {
			result = wire.BackupCheckpoint{}
		}
	}()
	if err = ctx.Err(); err != nil {
		return result, err
	}
	if !filepath.IsAbs(root) {
		return result, wire.ErrBackupCheckpoint
	}
	info, e := os.Lstat(root)
	if e != nil {
		return result, e
	}
	if e = validatePrivate(root, info, true); e != nil {
		return result, e
	}
	lease, e := acquireLease(root, info)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, lease.Close()) }()
	return checkpointWithLease(ctx, root, info, lease)
}

// checkpointWithLease never releases the installation lease; the caller
// must hold it until any associated witness transition is durable.
func checkpointWithLease(ctx context.Context, root string, info os.FileInfo, lease *os.File) (result wire.BackupCheckpoint, err error) {
	return checkpointWithImages(ctx, root, info, lease, nil, nil)
}

// A live Store supplies pinned image descriptors for every open database.
// Never open and close another descriptor on a live SQLite inode.
func checkpointWithImages(ctx context.Context, root string, info os.FileInfo, lease, identity, mailbox *os.File) (wire.BackupCheckpoint, error) {
	return checkpointWithImageLimits(ctx, root, info, lease, identity, mailbox, backupMaxFileBytes, 2*backupMaxFileBytes)
}

// The physical compaction path has stricter bounds than generic backup.
// Validate actual file sizes before any content hashing.
func checkpointWithImageLimits(ctx context.Context, root string, info os.FileInfo, lease, identity, mailbox *os.File, identityLimit, totalLimit int64) (result wire.BackupCheckpoint, err error) {
	defer func() {
		if err != nil {
			result = wire.BackupCheckpoint{}
		}
	}()
	if e := ctx.Err(); e != nil {
		return result, e
	}
	var e error
	if e = backupPrivateHandle(lease, true); e != nil {
		return result, e
	}
	handles := []*os.File{identity, mailbox}
	paths := []backupFile{{path: filepath.Join(root, "identity.db")}, {path: filepath.Join(root, "clipboard-mailbox.db")}}
	for i := range paths {
		f := &paths[i]
		if e = backupNoSidecars(f.path); e != nil {
			return result, e
		}
		f.info, e = os.Lstat(f.path)
		if i == 1 && errors.Is(e, os.ErrNotExist) && handles[i] == nil {
			f.info = nil
			continue
		}
		if e != nil {
			return result, e
		}
		if e = validatePrivate(f.path, f.info, false); e != nil {
			return result, e
		}
		if f.info.Size() < 100 || f.info.Size() > backupMaxFileBytes {
			return result, wire.ErrBackupCheckpoint
		}
	}
	if paths[0].info.Size() > identityLimit || (paths[1].info != nil && paths[1].info.Size() > totalLimit-paths[0].info.Size()) {
		return result, wire.ErrBackupCheckpoint
	}
	h := sha256.New()
	_, _ = h.Write([]byte("aih-clipboard-backup-exact/1\x00"))
	for i, f := range paths {
		if e = ctx.Err(); e != nil {
			return result, e
		}
		if f.info == nil {
			_, _ = h.Write([]byte{0})
			continue
		}
		_, _ = h.Write([]byte{1})
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(f.info.Size()))
		_, _ = h.Write(size[:])
		if handles[i] != nil {
			e = hashBackupHandle(ctx, h, f, handles[i])
		} else {
			e = hashBackupFile(ctx, h, f)
		}
		if e != nil {
			return result, e
		}
	}
	// Recheck both files and directory after hashing, including absence.
	// The cooperative owner lease remains held through the last check.
	current, e := os.Lstat(root)
	if e != nil || !os.SameFile(info, current) {
		return result, wire.ErrBackupCheckpoint
	}
	if e = validatePrivate(root, current, true); e != nil {
		return result, e
	}
	for i, f := range paths {
		if e = backupNoSidecars(f.path); e != nil {
			return result, e
		}
		current, e = os.Lstat(f.path)
		if f.info == nil && errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil || f.info == nil || !sameBackupFile(f.info, current) {
			return result, wire.ErrBackupCheckpoint
		}
		if e = validatePrivate(f.path, current, false); e != nil {
			return result, e
		}
		if handles[i] != nil {
			e = validateBackupHandle(f, handles[i])
		} else {
			e = checkBackupHandle(f)
		}
		if e != nil {
			return result, e
		}
	}
	// Revalidate the directory after the last optional-file lookup too.
	current, e = os.Lstat(root)
	if e != nil || !os.SameFile(info, current) {
		return result, wire.ErrBackupCheckpoint
	}
	if e = validatePrivate(root, current, true); e != nil {
		return result, e
	}
	if e = backupPrivateHandle(lease, true); e != nil {
		return result, e
	}
	if e = ctx.Err(); e != nil {
		return result, e
	}
	result = wire.BackupCheckpoint{Version: wire.BackupCheckpointVersion, Digest: hex.EncodeToString(h.Sum(nil)), IdentityBytes: paths[0].info.Size()}
	if paths[1].info != nil {
		result.MailboxPresent = true
		result.MailboxBytes = paths[1].info.Size()
	}
	return result, nil
}

func backupNoSidecars(path string) error {
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		if _, e := os.Lstat(path + suffix); !errors.Is(e, os.ErrNotExist) {
			if e != nil {
				return e
			}
			return wire.ErrBackupCheckpoint
		}
	}
	return nil
}

func sameBackupFile(expected, current os.FileInfo) bool {
	return current.Mode().IsRegular() && os.SameFile(expected, current) && expected.Size() == current.Size() && expected.ModTime().Equal(current.ModTime())
}

func checkBackupHandle(record backupFile) (err error) {
	f, e := os.Open(record.path)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return validateBackupHandle(record, f)
}

func validateBackupHandle(record backupFile, f *os.File) error {
	info, e := f.Stat()
	if e != nil || !sameBackupFile(record.info, info) {
		return wire.ErrBackupCheckpoint
	}
	return backupPrivateHandle(f, false)
}

func hashBackupFile(ctx context.Context, h hash.Hash, record backupFile) (err error) {
	f, e := os.Open(record.path)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return hashBackupHandle(ctx, h, record, f)
}

func hashBackupHandle(ctx context.Context, h hash.Hash, record backupFile, f *os.File) error {
	if e := validateBackupHandle(record, f); e != nil {
		return e
	}
	reader := io.NewSectionReader(f, 0, record.info.Size()+1)
	// Check SQLite file signature, without interpreting or exporting keys.
	var header [16]byte
	if _, e := io.ReadFull(reader, header[:]); e != nil || string(header[:]) != "SQLite format 3\x00" {
		return wire.ErrBackupCheckpoint
	}
	_, _ = h.Write(header[:])
	remaining := record.info.Size() - int64(len(header))
	buf := make([]byte, 64<<10)
	defer clear(buf)
	for remaining > 0 {
		if e := ctx.Err(); e != nil {
			return e
		}
		n := int64(len(buf))
		if remaining < n {
			n = remaining
		}
		if _, e := io.ReadFull(reader, buf[:n]); e != nil {
			return e
		}
		_, _ = h.Write(buf[:n])
		remaining -= n
	}
	var extra [1]byte
	if n, e := reader.Read(extra[:]); n != 0 || !errors.Is(e, io.EOF) {
		return wire.ErrBackupCheckpoint
	}
	if e := validateBackupHandle(record, f); e != nil {
		return e
	}
	return ctx.Err()
}
