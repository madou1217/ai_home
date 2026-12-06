package drbackup

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/accountwriterlease"
)

type restoreMarker struct {
	Version int    `json:"version"`
	Digest  string `json:"manifestSHA256"`
	Backup  string `json:"backup"`
}

func manifestDigest(manifest Manifest) (string, error) {
	data, err := json.Marshal(manifest)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func readRestoreRecord(root, path string) ([]byte, error) {
	if err := ensureNoSymlinkPathWithin(root, path); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 4096 {
		return nil, accountwriterlease.ErrSnapshotRestorePending
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, accountwriterlease.ErrSnapshotRestorePending
	}
	data, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > 4096 {
		return nil, accountwriterlease.ErrSnapshotRestorePending
	}
	return data, nil
}

func readRestoreMarker(root string, manifest Manifest) (*restoreMarker, error) {
	data, err := readRestoreRecord(root, accountwriterlease.SnapshotRestoreMarker(root))
	if err != nil || data == nil {
		return nil, err
	}
	var m restoreMarker
	if json.Unmarshal(data, &m) != nil || m.Version != 1 {
		return nil, accountwriterlease.ErrSnapshotRestorePending
	}
	if decoded, err := hex.DecodeString(m.Digest); err != nil || len(decoded) != sha256.Size {
		return nil, accountwriterlease.ErrSnapshotRestorePending
	}
	suffix, ok := strings.CutPrefix(m.Backup, ".pre-restore-")
	if !ok || suffix == "" || len(suffix) > 20 || strings.Trim(suffix, "0123456789") != "" {
		return nil, accountwriterlease.ErrSnapshotRestorePending
	}
	digest, err := manifestDigest(manifest)
	if err != nil {
		return nil, err
	}
	if m.Digest != digest {
		return nil, fmt.Errorf("%w: resume using the original verified snapshot (manifest %s)", accountwriterlease.ErrSnapshotRestorePending, m.Digest)
	}
	backup, err := os.Lstat(filepath.Join(root, m.Backup))
	if err != nil || !backup.IsDir() {
		return nil, fmt.Errorf("%w: original backup directory unavailable: %s", accountwriterlease.ErrSnapshotRestorePending, m.Backup)
	}
	return &m, nil
}

func publishRestoreMarker(root string, manifest Manifest, backup string) error {
	digest, err := manifestDigest(manifest)
	if err != nil {
		return err
	}
	path := accountwriterlease.SnapshotRestoreMarker(root)
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".snapshot-restore-pending-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(restoreMarker{Version: 1, Digest: digest, Backup: filepath.Base(backup)})
	err = errors.Join(err, f.Sync(), f.Close())
	if err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncRestoreDir(dir)
}

func restoreGenerationPath(root string) string {
	return filepath.Join(root, "run", "snapshot-restore-generation.json")
}

// RestoreGeneration identifies the last completed offline restore. Its empty
// value also covers homes created before restore generations were recorded.
func RestoreGeneration(root string) (string, error) {
	if err := accountwriterlease.CheckSnapshotRestoreReady(root); err != nil {
		return "", err
	}
	data, err := readRestoreRecord(root, restoreGenerationPath(root))
	return string(data), err
}

// CheckRestoreGeneration also catches a restore that both started and ended
// between the caller's two observations of the home.
func CheckRestoreGeneration(root, expected string) error {
	current, err := RestoreGeneration(root)
	if err == nil && current != expected {
		return errors.New("backup_snapshot_source_restored: reopen the AIH home and retry")
	}
	return err
}

func finishRestore(root string) error {
	path := accountwriterlease.SnapshotRestoreMarker(root)
	if err := os.Rename(path, restoreGenerationPath(root)); err != nil {
		return err
	}
	return syncRestoreDir(filepath.Dir(path))
}
