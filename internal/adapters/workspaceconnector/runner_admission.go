package workspaceconnector

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

const runnerClaimName = "runner.claim"

type runnerFamilyRecord struct {
	Version      int
	Name         string
	Policy       string
	Backend      string
	Root         string
	BootID       string
	Device       uint64
	Inode        uint64
	Phase        string
	PID          int
	ProcessGroup int
	StartSec     int64
	StartUsec    int64
}

// A runner exclusively creates a regular file at runner.claim. Cancellation
// can instead exclusively create an empty directory at that SAME pathname.
// Neither operation replaces the other. A surviving private directory is
// positive no-dispatch evidence, even if cancellation crashed before receipt
// publication. Existing regular-file claims retain their original semantics.
func fenceUnclaimedRunner(meta jobMeta, dir string, create bool) (bool, error) {
	if meta.Executable == "" && meta.ControlVersion != 1 {
		return false, nil
	}
	if !validJobID(meta.ID) || !filepath.IsAbs(dir) || filepath.Base(dir) != meta.ID || meta.CreatedAt <= 0 {
		return false, fs.ErrInvalid
	}
	name := filepath.Join(dir, runnerClaimName)
	info, err := os.Lstat(name)
	// Ordinary watches of running/finished jobs do not need to reopen ACLs.
	if err == nil && info.Mode().IsRegular() {
		return false, nil
	}
	if errors.Is(err, fs.ErrNotExist) && !create {
		return false, nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if err := journal.ValidatePrivateDirectory(dir); err != nil {
		return false, err
	}
	if err := journal.ValidatePrivateFile(filepath.Join(dir, "meta.json")); err != nil {
		return false, err
	}
	if errors.Is(err, fs.ErrNotExist) && create {
		// Check for historical or conflicting execution evidence before claiming.
		for _, n := range []string{"runner.pid", "status.json", "stdout.log", "stderr.log"} {
			path := filepath.Join(dir, n)
			entry, e := os.Lstat(path)
			if errors.Is(e, fs.ErrNotExist) {
				continue
			}
			// A WSL watch can materialize empty local output spools even
			// before guest admission. They are not dispatch evidence.
			if meta.Backend == "wsl" && (n == "stdout.log" || n == "stderr.log") && e == nil && entry.Size() == 0 && journal.ValidatePrivateFile(path) == nil {
				continue
			}
			return false, nil
		}
		if err = os.Mkdir(name, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			return false, err
		}
		info, err = os.Lstat(name)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.Mode().IsRegular() {
		return false, nil
	}
	if !info.IsDir() {
		return false, errors.New("invalid runner claim")
	}
	if err = journal.ValidatePrivateDirectory(name); err != nil {
		return false, err
	}
	for _, evidence := range []string{"runner.family.json"} {
		if _, evidenceErr := os.Lstat(filepath.Join(dir, evidence)); !errors.Is(evidenceErr, fs.ErrNotExist) {
			return false, errors.New("no-launch claim conflicts with runner execution evidence")
		}
	}
	entries, err := os.ReadDir(name)
	if err != nil {
		return false, err
	}
	if len(entries) != 0 {
		return false, errors.New("nonempty cancellation claim")
	}
	if _, err = os.Lstat(filepath.Join(dir, "runner.pid")); !errors.Is(err, fs.ErrNotExist) {
		return false, errors.New("cancellation claim conflicts with runner evidence")
	}
	if err = errors.Join(syncOwnedJobDir(name), syncOwnedJobDir(dir)); err != nil {
		return false, err
	}
	return true, nil
}

// Native jobs can close locally after winning the no-runner claim. WSL jobs
// still obtain their canonical guest cancellation receipt; this avoids two
// terminal authorities competing to publish distinct timestamps.
func recoverNativeNoLaunch(meta jobMeta, dir string, create bool) (bool, error) {
	if meta.Backend != "" {
		return false, nil
	}
	fenced, err := fenceUnclaimedRunner(meta, dir, create)
	if err != nil || !fenced {
		return false, err
	}
	for _, n := range []string{"stdout.log", "stderr.log"} {
		name := filepath.Join(dir, n)
		info, e := os.Lstat(name)
		if errors.Is(e, fs.ErrNotExist) {
			continue
		}
		if e != nil || info.Size() != 0 || journal.ValidatePrivateFile(name) != nil {
			return false, errors.New("cancellation claim conflicts with output evidence")
		}
	}
	info, err := os.Lstat(filepath.Join(dir, runnerClaimName))
	if err != nil {
		return false, err
	}
	ended := max(meta.CreatedAt, info.ModTime().UnixMilli())
	status := jobStatus{FamilyConfirmed: true, State: p.JobInterrupted, ExitCode: -1, StartedAt: meta.CreatedAt, EndedAt: ended}
	path := filepath.Join(dir, "status.json")
	if _, err = os.Lstat(path); err == nil {
		if journal.ValidatePrivateFile(path) != nil {
			return false, errors.New("invalid terminal receipt")
		}
		existing, ok := readJSONStatus(path)
		if !ok || existing != status {
			return false, errors.New("conflicting no-launch terminal receipt")
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	} else if err = publishStructuredStatus(dir, status); err != nil {
		existing, ok := readJSONStatus(path)
		if !ok || existing != status || journal.ValidatePrivateFile(path) != nil {
			return false, err
		}
	}
	if err = syncOwnedJobDir(dir); err != nil {
		return false, err
	}
	return true, nil
}

func writeRunnerFamilyRecord(dir string, record runnerFamilyRecord) error {
	if record.Version != 1 || record.Name == "" || record.Policy != "kill-on-job-close" {
		return errors.New("invalid runner family record")
	}
	return writeDurableRunnerJSON(dir, "runner.family.json", record)
}

func writeDurableRunnerJSON(dir, name string, value any) error {
	if filepath.Base(name) != name || name == "." || name == ".." {
		return fs.ErrInvalid
	}
	if err := journal.ValidatePrivateDirectory(dir); err != nil {
		return err
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, name)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	n, writeErr := f.Write(raw)
	if writeErr != nil || n != len(raw) {
		return errors.Join(writeErr, f.Close(), errors.New("short runner record write"))
	}
	if err = errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = journal.ValidatePrivateFile(path); err != nil {
		return err
	}
	return syncOwnedJobDir(dir)
}
