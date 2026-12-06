package drbackup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/accountwriterlease"
)

// RestoreResult distinguishes the read-only plan from the list of committed replacements.
type RestoreResult struct {
	OK                  bool     `json:"ok"`
	DryRun              bool     `json:"dryRun,omitempty"`
	SnapshotDir         string   `json:"snapshotDir"`
	TargetAIHome        string   `json:"targetAiHome"`
	PreRestoreBackupDir string   `json:"preRestoreBackupDir,omitempty"`
	PlannedFiles        []string `json:"plannedFiles,omitempty"`
	RestoredFiles       []string `json:"restoredFiles"`
	Manifest            Manifest `json:"manifest"`
}

// A sidecar has no source. If present, it is backed up and removed with its database.
type restoreFile struct {
	logical, dst, source, staged string
	entry                        *SnapshotFile
	prior                        os.FileInfo
}

func RestoreSnapshot(ctx context.Context, snapshotDir, targetAIHome string) (RestoreResult, error) {
	return restoreSnapshot(ctx, snapshotDir, targetAIHome, false)
}

// PreviewSnapshotRestore verifies the snapshot and inspects the destination without a write lease.
func PreviewSnapshotRestore(ctx context.Context, snapshotDir, targetAIHome string) (RestoreResult, error) {
	return restoreSnapshot(ctx, snapshotDir, targetAIHome, true)
}

func restoreSnapshot(ctx context.Context, snapshotDir, targetAIHome string, dryRun bool) (RestoreResult, error) {
	verified, err := VerifySnapshot(snapshotDir)
	if err != nil {
		return RestoreResult{}, err
	}
	if strings.TrimSpace(targetAIHome) == "" {
		return RestoreResult{}, errors.New("target AIH home directory is required")
	}
	root, err := resolveRestoreTarget(targetAIHome)
	if err != nil {
		return RestoreResult{}, err
	}
	snapshotRoot, err := os.Stat(verified.SnapshotDir)
	if err != nil {
		return RestoreResult{}, err
	}
	if err := checkDestination(root, filepath.Join(root, "run", "canonical-account-writer.lock"), snapshotRoot); err != nil {
		return RestoreResult{}, err
	}

	res := RestoreResult{SnapshotDir: verified.SnapshotDir, TargetAIHome: root, Manifest: verified.Manifest, RestoredFiles: []string{}}
	var files []restoreFile
	var planned []string
	for i := range verified.Manifest.Files {
		entry := &verified.Manifest.Files[i]
		logical := entry.LogicalPath
		dst := filepath.Join(root, filepath.FromSlash(logical))
		source := filepath.Join(verified.SnapshotDir, filepath.FromSlash(entry.SnapshotPath))
		if err := checkDestination(root, dst, snapshotRoot); err != nil {
			return RestoreResult{}, err
		}
		// Removing and syncing old SQLite sidecars first prevents replay against
		// the new main file. Rollback restores the original database first.
		if entry.Kind == "sqlite" {
			for _, suffix := range []string{"-wal", "-shm", "-journal"} {
				files = append(files, restoreFile{logical: logical + suffix, dst: dst + suffix})
			}
		}
		files = append(files, restoreFile{logical: logical, dst: dst, source: source, entry: entry})
		planned = append(planned, logical)
	}
	if err := ctx.Err(); err != nil {
		return RestoreResult{}, err
	}
	if !dryRun {
		lease, err := accountwriterlease.Acquire(root)
		if err != nil {
			return RestoreResult{}, fmt.Errorf("acquire target writer lease: %w", err)
		}
		defer lease.Close()
	}
	for i := range files {
		file := &files[i]
		if err := ensureNoSymlinkPathWithin(root, file.dst); err != nil {
			return RestoreResult{}, fmt.Errorf("invalid restore destination %s: %w", file.logical, err)
		}
		file.prior, err = os.Lstat(file.dst)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return RestoreResult{}, err
		}
		if !file.prior.Mode().IsRegular() {
			return RestoreResult{}, fmt.Errorf("refusing to overwrite non-regular target file: %s", file.dst)
		}
	}
	if dryRun {
		res.OK, res.DryRun, res.PlannedFiles = true, true, planned
		return res, nil
	}

	backup, err := os.MkdirTemp(root, ".pre-restore-*")
	if err != nil {
		return RestoreResult{}, err
	}
	res.PreRestoreBackupDir = backup
	defer func() {
		for _, file := range files {
			if file.staged != "" {
				_ = os.Remove(file.staged)
			}
		}
	}()
	if err := prepareRestore(ctx, root, backup, files); err != nil {
		if cleanupErr := os.RemoveAll(backup); cleanupErr != nil {
			return res, errors.Join(err, fmt.Errorf("remove incomplete backup %s: %w", backup, cleanupErr))
		}
		res.PreRestoreBackupDir = ""
		return res, err
	}

	var changed []restoreFile
	for i := range files {
		file := &files[i]
		err := ctx.Err()
		if err == nil {
			err = file.checkPrior(root)
		}
		if err == nil {
			switch {
			case file.staged != "":
				err = os.Rename(file.staged, file.dst)
			case file.prior != nil:
				err = os.Remove(file.dst)
			default:
				continue
			}
			if err == nil {
				file.staged = ""
				changed = append(changed, *file)
				err = syncRestoreDir(filepath.Dir(file.dst))
			}
		}
		if err != nil {
			return res, errors.Join(fmt.Errorf("restore %s: %w", file.logical, err), rollbackRestore(changed, backup))
		}
	}
	res.OK, res.RestoredFiles = true, planned
	return res, nil
}

// Resolve the existing part of a new destination before any mkdir or lease.
func resolveRestoreTarget(path string) (string, error) {
	root, err := filepath.Abs(strings.TrimSpace(path))
	if err != nil {
		return "", err
	}
	for dir := root; ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(dir); err != nil {
			if errors.Is(err, os.ErrNotExist) && dir != filepath.Dir(dir) {
				continue
			}
			return "", err
		}
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return "", err
		}
		info, err := os.Stat(resolved)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", fmt.Errorf("target AIH home requires a directory: %s", dir)
		}
		suffix, err := filepath.Rel(dir, root)
		if err != nil {
			return "", err
		}
		return filepath.Join(resolved, suffix), nil
	}
}

func checkDestination(root, dst string, snapshotRoot os.FileInfo) error {
	if err := ensureNoSymlinkPathWithin(root, dst); err != nil {
		return err
	}
	for dir := filepath.Dir(dst); ; dir = filepath.Dir(dir) {
		info, err := os.Stat(dir)
		if err == nil && os.SameFile(info, snapshotRoot) {
			return errors.New("restore target is inside the source snapshot")
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if dir == filepath.Dir(dir) {
			return nil
		}
	}
}

func (file *restoreFile) checkPrior(root string) error {
	if err := ensureNoSymlinkPathWithin(root, file.dst); err != nil {
		return err
	}
	now, err := os.Lstat(file.dst)
	if errors.Is(err, os.ErrNotExist) && file.prior == nil {
		return nil
	}
	if err != nil {
		return err
	}
	if file.prior == nil || !now.Mode().IsRegular() || !os.SameFile(now, file.prior) ||
		now.Size() != file.prior.Size() || !now.ModTime().Equal(file.prior.ModTime()) {
		return fmt.Errorf("destination changed during offline restore: %s", file.logical)
	}
	return nil
}

func prepareRestore(ctx context.Context, root, backup string, files []restoreFile) error {
	for i := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := files[i].prepare(root, backup); err != nil {
			return fmt.Errorf("prepare %s: %w", files[i].logical, err)
		}
	}
	return errors.Join(syncRestoreDir(backup), syncRestoreDir(root))
}

// Prepare all backups and verified sibling replacements before changing the first destination.
func (file *restoreFile) prepare(root, backup string) error {
	if file.prior != nil {
		path := filepath.Join(backup, filepath.FromSlash(file.logical))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := copyFileSynced(file.dst, path, 0o600); err != nil {
			return err
		}
		if err := syncRestoreDir(filepath.Dir(path)); err != nil {
			return err
		}
	}
	if file.entry == nil {
		return nil
	}
	dir := filepath.Dir(file.dst)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := ensureNoSymlinkPathWithin(root, file.dst); err != nil {
		return err
	}
	var err error
	file.staged, err = stageRestoreFile(file.source, dir, 0o600)
	if err != nil {
		return err
	}
	size, hash, err := fileSizeAndSHA256(file.staged)
	if err != nil {
		return err
	}
	if size != file.entry.Size || !strings.EqualFold(hash, file.entry.SHA256) {
		return fmt.Errorf("staged snapshot digest mismatch for %s", file.logical)
	}
	return nil
}

func stageRestoreFile(src, dir string, mode os.FileMode) (string, error) {
	tmp, err := os.CreateTemp(dir, ".aih-dr-restore-*")
	if err != nil {
		return "", err
	}
	name := tmp.Name()
	in, err := os.Open(src)
	if err == nil {
		_, err = io.Copy(tmp, in)
		err = errors.Join(err, in.Close())
	}
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

func rollbackRestore(changed []restoreFile, backup string) error {
	for i := len(changed) - 1; i >= 0; i-- {
		file := changed[i]
		var err error
		if file.prior != nil {
			src := filepath.Join(backup, filepath.FromSlash(file.logical))
			var staged string
			staged, err = stageRestoreFile(src, filepath.Dir(file.dst), file.prior.Mode().Perm())
			if err == nil {
				err = os.Rename(staged, file.dst)
				if err != nil {
					_ = os.Remove(staged)
				}
			}
		} else if file.entry != nil {
			err = os.Remove(file.dst)
		}
		if err == nil {
			err = syncRestoreDir(filepath.Dir(file.dst))
		}
		if err != nil {
			// A failed database rollback must never attach its old WAL to the new DB.
			return fmt.Errorf("rollback %s using backup %s: %w", file.logical, backup, err)
		}
	}
	return nil
}
