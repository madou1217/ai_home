package networkidentity

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
)

// Prepare an exact target from an identical private copy using the same
// SQLite version and transaction as the real writer. No staged copy is
// needed after the witness transition. Only these exact two checkpoints
// can be recovered; a differing real commit stays blocked.
func predictReceiptBinding(ctx context.Context, root string, source *os.File, before wire.BackupCheckpoint, proof fenceIdentityProof, b wire.ReceiptIndexBinding) (result wire.BackupCheckpoint, err error) {
	result, err = predictIdentityMutation(ctx, root, source, before, func(dir string, f *os.File) error {
		return writeSchemaFence(ctx, dir, f, proof, &b)
	})
	if err == nil && result.Digest == before.Digest {
		return wire.BackupCheckpoint{}, ErrReceiptIndexRequired
	}
	return result, err
}

// The callback only receives the private verified copy, never the live image.
func predictIdentityMutation(ctx context.Context, root string, source *os.File, before wire.BackupCheckpoint, mutate func(string, *os.File) error) (result wire.BackupCheckpoint, err error) {
	var token [16]byte
	if _, e := rand.Read(token[:]); e != nil {
		return result, e
	}
	dir := filepath.Join(root, ".receipt-binding-preview-"+hex.EncodeToString(token[:]))
	if _, e := os.Lstat(dir); !errors.Is(e, os.ErrNotExist) {
		return result, ErrReceiptIndexRequired
	}
	if e := preparePrivateRoot(dir); e != nil {
		return result, e
	}
	// Only our private random directory and known files are removed. A
	// process killed during preview can leave a private copy; no admission
	// has occurred and it must be removed offline after inspection.
	defer func() {
		for _, name := range []string{"identity.db", "clipboard-mailbox.db", "identity.db-journal", "identity.db-wal", "identity.db-shm", "owner.lock"} {
			if e := os.Remove(filepath.Join(dir, name)); e != nil && !errors.Is(e, os.ErrNotExist) {
				err = errors.Join(err, e)
			}
		}
		err = errors.Join(err, os.Remove(dir))
		if err != nil {
			result = wire.BackupCheckpoint{}
		}
	}()
	info, lease, e := existingBackupLease(dir)
	if e != nil {
		return result, e
	}
	defer func() { err = errors.Join(err, lease.Close()) }()
	if e = copyBindingPreview(ctx, source, filepath.Join(dir, "identity.db"), before.IdentityBytes); e != nil {
		return result, e
	}
	if before.MailboxPresent {
		path := filepath.Join(root, "clipboard-mailbox.db")
		i, e := os.Lstat(path)
		if e != nil {
			return result, e
		}
		f, e := openPrivateMetadataRead(path, i)
		if e != nil {
			return result, e
		}
		e = copyBindingPreview(ctx, f, filepath.Join(dir, "clipboard-mailbox.db"), before.MailboxBytes)
		if e = errors.Join(e, f.Close()); e != nil {
			return result, e
		}
	}
	copied, e := checkpointWithLease(ctx, dir, info, lease)
	if e != nil || copied != before {
		return result, ErrReceiptIndexRequired
	}
	f, e := openFenceImage(dir)
	if e != nil {
		return result, e
	}
	e = mutate(dir, f)
	if e = errors.Join(e, f.Close()); e != nil {
		return result, e
	}
	after, e := checkpointWithLease(ctx, dir, info, lease)
	if e != nil {
		return result, ErrReceiptIndexRequired
	}
	return after, nil
}

func copyBindingPreview(ctx context.Context, src *os.File, dest string, size int64) (err error) {
	if size < 100 || size > backupMaxFileBytes {
		return ErrReceiptIndexRequired
	}
	f, e := createPrivateArchiveFile(dest)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	r := io.NewSectionReader(src, 0, size)
	buf := make([]byte, 64<<10)
	defer clear(buf)
	var copied int64
	for copied < size {
		if e = ctx.Err(); e != nil {
			return e
		}
		n, e := r.Read(buf)
		if e != nil && e != io.EOF {
			return e
		}
		if n == 0 {
			return io.ErrUnexpectedEOF
		}
		written, e := f.Write(buf[:n])
		if e != nil {
			return e
		}
		if written != n {
			return io.ErrShortWrite
		}
		copied += int64(n)
	}
	return f.Sync()
}
