package clipboardstore

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

const (
	// streamStageLockName is a fixed, permanent regular file that carries the
	// OS advisory lock. It is never created with O_TRUNC and never unlinked.
	streamStageLockName = ".fabric-stage.lock"
	// streamStageV2Prefix matches the MkdirTemp pattern for private v2 stages.
	streamStageV2Prefix = ".fabric-stage-v2-"
)

var (
	errStageLockBusy        = errors.New("clipboard_stream_stage_lock_busy")
	errStageLockUnsafe      = errors.New("clipboard_stream_stage_lock_unsafe")
	errStageLockUnsupported = errors.New("clipboard_stream_stage_lock_unsupported")
	errStageRootUnsafe      = errors.New("clipboard_stream_stage_root_unsafe")
	// streamStageV2Pattern is the exact MkdirTemp naming contract: the v2
	// prefix followed by a nonempty run of decimal digits.
	streamStageV2Pattern = regexp.MustCompile(`^\.fabric-stage-v2-[0-9]+$`)
)

// stageLease holds an OS shared or exclusive lock on the root's stage lock
// file. Closing the file releases the lock; release is idempotent.
type stageLease struct {
	file *os.File
	once sync.Once
}

func (l *stageLease) release() {
	if l == nil {
		return
	}
	l.once.Do(func() {
		if l.file != nil {
			_ = l.file.Close()
		}
	})
}

// acquireStageLease opens and locks the fixed lock file. It retries
// nonblocking lock attempts with bounded backoff until the context ends.
func acquireStageLease(ctx context.Context, root string, exclusive bool) (*stageLease, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	file, err := openStageLock(root)
	if err != nil {
		return nil, err
	}
	delay := 10 * time.Millisecond
	for {
		if err := ctx.Err(); err != nil {
			_ = file.Close()
			return nil, err
		}
		err := tryLockStage(file, exclusive)
		if err == nil {
			break
		}
		if !errors.Is(err, errStageLockBusy) {
			_ = file.Close()
			return nil, err
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			_ = file.Close()
			return nil, ctx.Err()
		case <-timer.C:
		}
		if delay < time.Second {
			delay *= 2
			if delay > time.Second {
				delay = time.Second
			}
		}
	}
	if err := validateStageLock(root, filepath.Join(root, streamStageLockName), file); err != nil {
		_ = file.Close()
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = file.Close()
		return nil, err
	}
	return &stageLease{file: file}, nil
}

// tryAcquireStageLease attempts the lock exactly once and reports contention
// as errStageLockBusy so callers can skip harmlessly.
func tryAcquireStageLease(root string, exclusive bool) (*stageLease, error) {
	file, err := openStageLock(root)
	if err != nil {
		return nil, err
	}
	if err := tryLockStage(file, exclusive); err != nil {
		_ = file.Close()
		return nil, err
	}
	if err := validateStageLock(root, filepath.Join(root, streamStageLockName), file); err != nil {
		_ = file.Close()
		return nil, err
	}
	return &stageLease{file: file}, nil
}

// openStageLock creates or opens the permanent stage lock file without
// truncating it, then validates it is a private regular file before locking.
func openStageLock(root string) (*os.File, error) {
	if err := validateStageRoot(root); err != nil {
		return nil, err
	}
	path := filepath.Join(root, streamStageLockName)
	if info, err := os.Lstat(path); err == nil {
		if !streamPrivateObject(path, info, false) {
			return nil, errStageLockUnsafe
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := validateStageLock(root, path, file); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

// validateStageLock verifies the lock path and the opened handle refer to the
// same private regular file. It also revalidates the private root.
func validateStageLock(root, path string, file *os.File) error {
	if err := validateStageRoot(root); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !streamPrivateObject(path, info, false) {
		return errStageLockUnsafe
	}
	actual, err := file.Stat()
	if err != nil {
		return err
	}
	if !streamPrivateObject(path, actual, false) || !os.SameFile(info, actual) {
		return errStageLockUnsafe
	}
	return nil
}

// validateStageRoot ensures the pipeline root is a private real directory and
// that the path has not been swapped between Lstat and open.
func validateStageRoot(root string) error {
	if err := privateStreamDir(root); err != nil {
		return err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return err
	}
	dir, err := os.Open(root)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	actual, err := dir.Stat()
	if err != nil {
		return err
	}
	if !streamPrivateRoot(root, actual) || !os.SameFile(info, actual) {
		return errStageRootUnsafe
	}
	return nil
}

// recoverStreamStages removes crash-orphaned private v2 stages. It never
// creates the root, never touches legacy stages or final identity
// directories, and skips harmlessly when a publisher holds the shared lock.
func (b *BlobStore) recoverStreamStages(ctx context.Context) error {
	if b == nil {
		return nil
	}
	root := filepath.Join(b.aiHomeDir, "clipboard", "materialized")
	if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		slog.Warn("clipboard_stream_stage_recovery_root_stat_failed", "error", err)
		return nil
	}
	if err := validateStageRoot(root); err != nil {
		slog.Warn("clipboard_stream_stage_recovery_root_invalid", "error", err)
		return nil
	}
	lease, err := tryAcquireStageLease(root, true)
	if errors.Is(err, errStageLockBusy) {
		// A live publisher still holds a shared lease; nothing is safe to remove.
		return nil
	}
	if err != nil {
		slog.Warn("clipboard_stream_stage_recovery_lock_unavailable", "error", err)
		return nil
	}
	defer lease.release()

	// Keep at most one bounded batch of stage candidates. Finish the
	// directory traversal before removing entries, so readdir offsets are
	// not affected by our own mutations.
	type candidate struct {
		name string
		info os.FileInfo
	}
	candidates := make([]candidate, 0, streamReadDirBatch)
	if err := walkStreamDirectory(ctx, root, func(entry os.DirEntry) error {
		if len(candidates) >= streamReadDirBatch || !streamStageV2Pattern.MatchString(entry.Name()) {
			return nil
		}
		info, err := os.Lstat(filepath.Join(root, entry.Name()))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return nil
		}
		if !streamPrivateObject(filepath.Join(root, entry.Name()), info, true) {
			slog.Warn("clipboard_stream_stage_recovery_skip_insecure", "path", filepath.Join(root, entry.Name()))
			return nil
		}
		candidates = append(candidates, candidate{entry.Name(), info})
		return nil
	}); err != nil {
		return err
	}
	for _, candidate := range candidates {
		name := candidate.name
		if err := ctx.Err(); err != nil {
			return err
		}
		path := filepath.Join(root, name)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() || !os.SameFile(candidate.info, info) {
			continue
		}
		if !streamPrivateObject(path, info, true) {
			slog.Warn("clipboard_stream_stage_recovery_skip_insecure", "path", path)
			continue
		}
		if err := os.RemoveAll(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// AcquireLegacyPublication holds an exclusive namespace lease through the
// service's legacy materialization AND history commit. It prevents old-style
// overwrites from racing prepared stream verification or recovery. It does not
// establish exclusive ownership of any final directory after release.
func (b *BlobStore) AcquireLegacyPublication(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root := filepath.Join(b.aiHomeDir, "clipboard", "materialized")
	if err := makePrivateStreamRoot(root); err != nil {
		return nil, err
	}
	if err := privateStreamDir(root); err != nil {
		return nil, err
	}
	lease, err := acquireStageLease(ctx, root, true)
	if err != nil {
		return nil, err
	}
	return lease.release, nil
}
