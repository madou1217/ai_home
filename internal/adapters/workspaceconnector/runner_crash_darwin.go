//go:build darwin

package workspaceconnector

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

func recoverWindowsRunnerCrash(meta jobMeta, dir string) (bool, bool, error) {
	return false, false, nil
}
func terminateWindowsRunner(string) (bool, error) {
	return false, errCommandTerminationUnconfirmed
}

func readDarwinFamilyRecord(meta jobMeta, dir string) (runnerFamilyRecord, error) {
	path := filepath.Join(dir, "runner.family.json")
	info, err := os.Lstat(path)
	if err != nil {
		return runnerFamilyRecord{}, err
	}
	if !info.Mode().IsRegular() || journal.ValidatePrivateFile(path) != nil {
		return runnerFamilyRecord{}, errors.New("invalid macOS process-family receipt")
	}
	raw, err := os.ReadFile(path)
	var record runnerFamilyRecord
	if err != nil || len(raw) == 0 || len(raw) > 4096 || json.Unmarshal(raw, &record) != nil {
		return runnerFamilyRecord{}, errors.New("macOS process-family receipt is malformed")
	}
	prefix := "aih-darwin-" + meta.ID + "-"
	if record.Version != 2 || record.Backend != darwinFamilyBackend || record.Policy != darwinFamilyPolicy ||
		!strings.HasPrefix(record.Name, prefix) || len(record.Name) != len(prefix)+32 || len(record.BootID) != 36 {
		return runnerFamilyRecord{}, errors.New("macOS process-family identity is invalid")
	}
	for _, c := range strings.TrimPrefix(record.Name, prefix) {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return runnerFamilyRecord{}, errors.New("macOS process-family nonce is invalid")
		}
	}
	switch record.Phase {
	case "reserved":
		if record.PID != 0 || record.ProcessGroup != 0 || record.StartSec != 0 || record.StartUsec != 0 {
			return runnerFamilyRecord{}, errors.New("reserved macOS family receipt contains process identity")
		}
	case "armed", "closed":
		if record.PID <= 0 || record.ProcessGroup != record.PID || record.StartSec <= 0 || record.StartUsec < 0 || record.StartUsec >= 1_000_000 {
			return runnerFamilyRecord{}, errors.New("macOS process-family leader identity is incomplete")
		}
	default:
		return runnerFamilyRecord{}, errors.New("unknown macOS process-family phase")
	}
	return record, nil
}

func recoverNativeRunnerCrash(meta jobMeta, dir string) (bool, bool, error) {
	if meta.Backend != "" || !validJobID(meta.ID) {
		return false, false, nil
	}
	if meta.RunnerProtocolVersion == 1 {
		alive, err := runnerLeaseHeld(dir)
		return false, alive, err
	}
	if meta.RunnerProtocolVersion != 2 {
		return false, false, nil
	}
	if status, found := readJSONStatus(filepath.Join(dir, "status.json")); found {
		if !confirmedRunnerJobStatus(meta, status) || syncOwnedJobDir(dir) != nil {
			return false, false, errors.New("macOS process-family terminal receipt is not durable")
		}
		return false, false, nil
	}
	release, err := acquireRunnerLease(dir, true)
	if errors.Is(err, errRunnerLeaseHeld) {
		return false, true, nil
	}
	if err != nil {
		return false, false, err
	}
	defer release()

	claimPath := filepath.Join(dir, runnerClaimName)
	claim, err := os.Lstat(claimPath)
	if errors.Is(err, fs.ErrNotExist) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	if claim.IsDir() {
		return false, false, nil // The durable no-launch cancellation fence owns this path.
	}
	if !claim.Mode().IsRegular() || journal.ValidatePrivateFile(claimPath) != nil {
		return false, false, errors.New("invalid macOS runner admission claim")
	}

	record, familyErr := readDarwinFamilyRecord(meta, dir)
	noFamily := errors.Is(familyErr, fs.ErrNotExist)
	if familyErr != nil && !noFamily {
		return false, false, familyErr
	}
	launched := false
	if !noFamily {
		switch record.Phase {
		case "reserved":
			// The command gate is never released until the armed receipt is durable.
		case "armed":
			launched = true
			if err = darwinKillProcessGroup(record, commandKillGrace); err != nil {
				return false, false, errors.Join(errCommandTerminationUnconfirmed, err)
			}
		case "closed":
			launched = true
			empty, emptyErr := darwinFamilyEmpty(record)
			if emptyErr != nil || !empty {
				return false, false, errors.Join(errors.New("closed macOS process group is not empty"), emptyErr)
			}
		}
	}

	stdoutBytes, err := syncDarwinRunnerOutput(filepath.Join(dir, "stdout.log"))
	if err != nil {
		return false, false, err
	}
	stderrBytes, err := syncDarwinRunnerOutput(filepath.Join(dir, "stderr.log"))
	if err != nil {
		return false, false, err
	}
	if (!launched || noFamily || record.Phase == "reserved") && (stdoutBytes != 0 || stderrBytes != 0) {
		return false, false, errors.New("macOS runner output exists without an armed family receipt")
	}
	cancelled, cancelErr := structuredCancellation(dir)
	if cancelErr != nil {
		return false, false, cancelErr
	}
	state := p.JobFailed
	if cancelled {
		state = p.JobInterrupted
	}
	incomplete := launched
	status := jobStatus{
		FamilyConfirmed: true, State: state, ExitCode: -1,
		StartedAt: meta.CreatedAt, EndedAt: max(meta.CreatedAt, time.Now().UnixMilli()),
		StdoutBytes: stdoutBytes, StderrBytes: stderrBytes,
		StdoutTruncated: incomplete || stdoutBytes > 0, StderrTruncated: incomplete || stderrBytes > 0,
	}
	if err = publishStructuredStatus(dir, status); err != nil {
		existing, ok := readJSONStatus(filepath.Join(dir, "status.json"))
		if !ok || existing != status || !confirmedRunnerJobStatus(meta, existing) {
			return false, false, err
		}
	}
	if err = syncOwnedJobDir(dir); err != nil {
		return false, false, err
	}
	return true, false, nil
}

func syncDarwinRunnerOutput(path string) (int64, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() < 0 || info.Size() > jobSpoolBytes {
		return 0, errors.New("invalid macOS runner output spool")
	}
	if err = journal.ValidatePrivateFile(path); err != nil {
		return 0, err
	}
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return 0, err
	}
	actual, statErr := file.Stat()
	if statErr != nil || !os.SameFile(info, actual) {
		_ = file.Close()
		return 0, errors.New("macOS runner output spool changed")
	}
	return info.Size(), errors.Join(file.Sync(), file.Close())
}

func terminateNativeRunnerFamily(meta jobMeta, dir string) (bool, error) {
	if meta.RunnerProtocolVersion != 2 || meta.Backend != "" {
		return false, nil
	}
	record, err := readDarwinFamilyRecord(meta, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if record.Phase != "armed" {
		return false, nil
	}
	return true, darwinKillProcessGroup(record, commandKillGrace)
}
