package workspaceconnector

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
)

const stagedSpoolAdmission = "private-stage-v1"

func stagedJobDir(root, id string) string { return filepath.Join(root, ".creating-"+id) }

// publishJobSpool prepares a private, non-runnable directory before exposing
// the final job identity. The caller holds admissionMu (and, for structured
// launches, the execution journal lock). Failed staging is retained as
// evidence, never replayed or treated as a live job.
func (manager *jobManager) publishJobSpool(meta jobMeta) (string, error) {
	if !validJobID(meta.ID) || !filepath.IsAbs(manager.stateDir) {
		return "", fs.ErrInvalid
	}
	if err := journal.ValidatePrivateDirectory(manager.stateDir); err != nil {
		return "", err
	}
	dir := filepath.Join(manager.stateDir, meta.ID)
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		return "", errors.Join(err, fs.ErrExist)
	}
	stage := stagedJobDir(manager.stateDir, meta.ID)
	if err := os.Mkdir(stage, 0700); err != nil {
		return "", err
	}
	if err := journal.ValidatePrivateDirectory(stage); err != nil {
		return "", err
	}
	if err := syncOwnedJobDir(manager.stateDir); err != nil {
		return "", err
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		return "", err
	}
	name := filepath.Join(stage, "meta.json")
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	n, writeErr := f.Write(raw)
	if writeErr != nil || n != len(raw) {
		return "", errors.Join(writeErr, f.Close(), errors.New("short job metadata write"))
	}
	if err = errors.Join(f.Sync(), f.Close()); err != nil {
		return "", err
	}
	if err = journal.ValidatePrivateFile(name); err != nil {
		return "", err
	}
	if err = durableJobMarker(stage, "heartbeat", false); err != nil {
		return "", err
	}
	if err = syncOwnedJobDir(stage); err != nil {
		return "", err
	}
	// The private root and serialized admission exclude competing publishers.
	// Windows uses MoveFileEx without replacement and with WRITE_THROUGH.
	if _, err = os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		return "", errors.Join(err, fs.ErrExist)
	}
	if err = publishOwnedJobStatus(stage, dir); err != nil {
		return "", err
	}
	if err = errors.Join(journal.ValidatePrivateDirectory(dir), syncOwnedJobDir(manager.stateDir)); err != nil {
		return "", err
	}
	return dir, nil
}

// stagedJobNeverPublished is positive evidence, not a missing-spool guess.
// Only the versioned journal contract permits this check. The caller holds
// both admission and execution journal ownership. A stage cannot coexist with
// its final name after our single namespace publication.
func (manager *jobManager) stagedJobNeverPublished(id string) (bool, error) {
	if !validJobID(id) || !filepath.IsAbs(manager.stateDir) {
		return false, fs.ErrInvalid
	}
	if err := journal.ValidatePrivateDirectory(manager.stateDir); err != nil {
		return false, err
	}
	stage := stagedJobDir(manager.stateDir, id)
	if err := journal.ValidatePrivateDirectory(stage); err != nil {
		return false, err
	}
	if _, err := os.Lstat(filepath.Join(manager.stateDir, id)); !errors.Is(err, fs.ErrNotExist) {
		return false, errors.Join(err, errors.New("published job may exist"))
	}
	// Reject unexpected files, reparse points, links, and any runner evidence.
	entries, err := os.ReadDir(stage)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if entry.Name() != "meta.json" && entry.Name() != "heartbeat" {
			return false, errors.New("unexpected staged job evidence")
		}
		if err = journal.ValidatePrivateFile(filepath.Join(stage, entry.Name())); err != nil {
			return false, err
		}
	}
	if err = errors.Join(syncOwnedJobDir(stage), syncOwnedJobDir(manager.stateDir)); err != nil {
		return false, err
	}
	return true, nil
}
