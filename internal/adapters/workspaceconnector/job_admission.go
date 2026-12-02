package workspaceconnector

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
)

const (
	stagedSpoolAdmission   = "private-stage-v1"
	reservedSpoolAdmission = "private-stage-before-intent-v2"
)

func stagedJobDir(root, id string) string   { return filepath.Join(root, ".creating-"+id) }
func reservedJobDir(root, id string) string { return filepath.Join(root, ".reserved-"+id) }

// reserveStructuredSpool runs under admission and journal ownership, before
// BeginWithEvidence. An empty reservation may be reused only after Lookup
// confirmed that there is no admitted launch. No runner can use this name.
func (manager *jobManager) reserveStructuredSpool(id string) (string, error) {
	if !validJobID(id) || !filepath.IsAbs(manager.stateDir) {
		return "", fs.ErrInvalid
	}
	if err := journal.ValidatePrivateDirectory(manager.stateDir); err != nil {
		return "", err
	}
	for _, name := range []string{filepath.Join(manager.stateDir, id), stagedJobDir(manager.stateDir, id)} {
		if _, err := os.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
			return "", errors.Join(err, fs.ErrExist)
		}
	}
	stage := reservedJobDir(manager.stateDir, id)
	if err := os.Mkdir(stage, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	if err := manager.validateEmptyReservation(id); err != nil {
		return "", err
	}
	return stage, nil
}

func (manager *jobManager) validateEmptyReservation(id string) error {
	if !validJobID(id) || !filepath.IsAbs(manager.stateDir) {
		return fs.ErrInvalid
	}
	if err := journal.ValidatePrivateDirectory(manager.stateDir); err != nil {
		return err
	}
	stage := reservedJobDir(manager.stateDir, id)
	if err := journal.ValidatePrivateDirectory(stage); err != nil {
		return err
	}
	entries, err := os.ReadDir(stage)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return errors.New("pre-intent reservation contains unexpected job evidence")
	}
	for _, name := range []string{filepath.Join(manager.stateDir, id), stagedJobDir(manager.stateDir, id)} {
		if _, err = os.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
			return errors.Join(err, fs.ErrExist)
		}
	}
	return errors.Join(syncOwnedJobDir(stage), syncOwnedJobDir(manager.stateDir))
}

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
	if _, err := os.Lstat(reservedJobDir(manager.stateDir, meta.ID)); !errors.Is(err, fs.ErrNotExist) {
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
	return manager.publishPreparedJobSpool(meta, stage)
}

// Only a caller holding an execution ticket may initialize a v2 reservation.
// Legacy owned shell jobs use the v1 staging path under admissionMu.
func (manager *jobManager) publishPreparedJobSpool(meta jobMeta, stage string) (string, error) {
	if !validJobID(meta.ID) || !filepath.IsAbs(manager.stateDir) {
		return "", fs.ErrInvalid
	}
	if stage != stagedJobDir(manager.stateDir, meta.ID) && stage != reservedJobDir(manager.stateDir, meta.ID) {
		return "", fs.ErrInvalid
	}
	other := reservedJobDir(manager.stateDir, meta.ID)
	if stage == other {
		other = stagedJobDir(manager.stateDir, meta.ID)
	}
	if _, err := os.Lstat(other); !errors.Is(err, fs.ErrNotExist) {
		return "", errors.Join(err, fs.ErrExist)
	}
	if err := journal.ValidatePrivateDirectory(manager.stateDir); err != nil {
		return "", err
	}
	if err := journal.ValidatePrivateDirectory(stage); err != nil {
		return "", err
	}
	dir := filepath.Join(manager.stateDir, meta.ID)
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		return "", errors.Join(err, fs.ErrExist)
	}
	entries, err := os.ReadDir(stage)
	if err != nil {
		return "", err
	}
	if len(entries) != 0 {
		return "", errors.New("job spool reservation is not empty")
	}
	meta.RunnerProtocolVersion = runnerProtocolVersionForBackend(meta.Backend)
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
	if err = durableJobMarker(stage, runnerLeaseName, false); err != nil {
		return "", err
	}
	if err = journal.ValidatePrivateFile(filepath.Join(stage, runnerLeaseName)); err != nil {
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
	return manager.jobStageNeverPublished(id, stagedSpoolAdmission)
}

func (manager *jobManager) jobStageNeverPublished(id, contract string) (bool, error) {
	if !validJobID(id) || !filepath.IsAbs(manager.stateDir) {
		return false, fs.ErrInvalid
	}
	if err := journal.ValidatePrivateDirectory(manager.stateDir); err != nil {
		return false, err
	}
	stage, other := stagedJobDir(manager.stateDir, id), reservedJobDir(manager.stateDir, id)
	switch contract {
	case stagedSpoolAdmission:
	case reservedSpoolAdmission:
		stage, other = other, stage
	default:
		return false, fs.ErrInvalid
	}
	if _, err := os.Lstat(other); !errors.Is(err, fs.ErrNotExist) {
		return false, errors.Join(err, errors.New("conflicting job reservation"))
	}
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
		if entry.Name() != "meta.json" && entry.Name() != "heartbeat" && entry.Name() != runnerLeaseName {
			return false, errors.New("unexpected staged job evidence")
		}
		entryPath := filepath.Join(stage, entry.Name())
		if err = journal.ValidatePrivateFile(entryPath); err != nil {
			return false, err
		}
		if entry.Name() == runnerLeaseName {
			info, statErr := os.Lstat(entryPath)
			if statErr != nil || info.Size() != 0 {
				return false, errors.New("invalid staged runner lease")
			}
		}
	}
	if err = errors.Join(syncOwnedJobDir(stage), syncOwnedJobDir(manager.stateDir)); err != nil {
		return false, err
	}
	return true, nil
}
