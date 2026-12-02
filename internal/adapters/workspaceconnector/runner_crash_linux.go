//go:build linux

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
func terminateWindowsRunner(string) (bool, error) { return false, errCommandTerminationUnconfirmed }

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
	if status, ok := readJSONStatus(filepath.Join(dir, "status.json")); ok {
		if !confirmedRunnerJobStatus(meta, status) || syncOwnedJobDir(dir) != nil {
			return false, false, errors.New("Linux cgroup terminal receipt is not durable")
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
	claim, err := os.Lstat(filepath.Join(dir, runnerClaimName))
	if errors.Is(err, fs.ErrNotExist) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	if claim.IsDir() {
		return false, false, nil
	}
	identity, err := readLinuxRunnerIdentity(dir)
	if err != nil {
		return false, false, err
	}
	exited, err := linuxRunnerExited(identity)
	if err != nil {
		return false, false, err
	}
	if !exited {
		return false, true, nil
	}
	familyPath := filepath.Join(dir, "runner.family.json")
	info, err := os.Lstat(familyPath)
	launched := err == nil
	var record runnerFamilyRecord
	if errors.Is(err, fs.ErrNotExist) {
		// The runner publishes this record before creating or starting any command.
		// Its absence plus a retired exact runner proves that user code was not dispatched.
		for _, name := range []string{"stdout.log", "stderr.log"} {
			path := filepath.Join(dir, name)
			x, e := os.Lstat(path)
			if errors.Is(e, fs.ErrNotExist) {
				continue
			}
			if e != nil || x.Size() != 0 || journal.ValidatePrivateFile(path) != nil {
				return false, false, errors.New("runner has output without cgroup admission evidence")
			}
		}
	} else if err != nil {
		return false, false, err
	} else {
		if !info.Mode().IsRegular() || journal.ValidatePrivateFile(familyPath) != nil {
			return false, false, errors.New("invalid Linux cgroup family receipt")
		}
		raw, e := os.ReadFile(familyPath)
		if e != nil || len(raw) == 0 || len(raw) > 4096 || json.Unmarshal(raw, &record) != nil || record.Version != 2 || record.Backend != "cgroup-v2" || record.Policy != "cgroup-v2-kill" || record.Root == "" || record.Name == "" || record.BootID == "" {
			return false, false, errors.New("invalid Linux cgroup family identity")
		}
		currentBoot := linuxBootID()
		if currentBoot == "" {
			return false, false, errors.New("Linux boot identity unavailable during recovery")
		}
		prefix := "aih-" + meta.ID + "-"
		if !strings.HasPrefix(record.Name, prefix) || len(record.Name) != len(prefix)+32 {
			return false, false, errors.New("Linux cgroup name does not match job identity")
		}
		if record.BootID != currentBoot {
			// A different kernel boot proves every process from the old cgroup is gone.
		} else {
			path, e := linuxCgroupRecordPath(record)
			if e != nil {
				return false, false, e
			}
			if record.Phase == "reserved" {
				// A crash may occur after mkdir but before the cgroup inode is
				// durably recorded. Never remove that path based on its name or
				// emptiness alone: it may have been replaced by another cgroup.
				if _, e = os.Lstat(path); e == nil {
					return false, false, errors.New("reserved Linux cgroup has no durable inode identity")
				} else if !errors.Is(e, fs.ErrNotExist) {
					return false, false, e
				}
			} else if record.Phase == "prepared" || record.Phase == "armed" || record.Phase == "closed" {
				if record.Device == 0 || record.Inode == 0 {
					return false, false, errors.New("Linux cgroup identity is incomplete")
				}
				if record.Phase == "closed" {
					if _, e = os.Lstat(path); e == nil {
						if e = linuxVerifyCgroupIdentity(path, record); e != nil {
							return false, false, e
						}
						populated, e := linuxCgroupPopulated(path)
						if e != nil || populated {
							return false, false, errors.New("closed Linux cgroup is not empty")
						}
						if e = linuxVerifyCgroupIdentity(path, record); e != nil {
							return false, false, e
						}
						if e = os.Remove(path); e != nil {
							return false, false, e
						}
					} else if !errors.Is(e, fs.ErrNotExist) {
						return false, false, e
					}
				} else {
					if e = linuxVerifyCgroupIdentity(path, record); e != nil {
						return false, false, e
					}
					if e = linuxKillOwnedCgroup(path, record, commandKillGrace); e != nil {
						return false, false, errors.Join(errCommandTerminationUnconfirmed, e)
					}
					record.Phase = "closed"
					if e = replaceDurableRunnerJSON(dir, "runner.family.json", record); e != nil {
						return false, false, e
					}
					if e = linuxVerifyCgroupIdentity(path, record); e != nil {
						return false, false, e
					}
					if e = os.Remove(path); e != nil {
						return false, false, e
					}
				}
			} else {
				return false, false, errors.New("unknown Linux cgroup recovery phase")
			}
		}
	}
	stdoutBytes, err := syncLinuxRunnerOutput(filepath.Join(dir, "stdout.log"))
	if err != nil {
		return false, false, err
	}
	stderrBytes, err := syncLinuxRunnerOutput(filepath.Join(dir, "stderr.log"))
	if err != nil {
		return false, false, err
	}
	cancelled, cancelErr := structuredCancellation(dir)
	if cancelErr != nil {
		return false, false, cancelErr
	}
	state := p.JobFailed
	if cancelled {
		state = p.JobInterrupted
	}
	incomplete := launched && record.Phase != "reserved"
	status := jobStatus{FamilyConfirmed: true, State: state, ExitCode: -1, StartedAt: meta.CreatedAt, EndedAt: max(meta.CreatedAt, time.Now().UnixMilli()), StdoutBytes: stdoutBytes, StderrBytes: stderrBytes, StdoutTruncated: incomplete || stdoutBytes > 0, StderrTruncated: incomplete || stderrBytes > 0}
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

func syncLinuxRunnerOutput(path string) (int64, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() < 0 || info.Size() > jobSpoolBytes {
		return 0, errors.New("invalid Linux runner output spool")
	}
	if err = journal.ValidatePrivateFile(path); err != nil {
		return 0, err
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return 0, err
	}
	actual, e := f.Stat()
	if e != nil || !os.SameFile(info, actual) {
		_ = f.Close()
		return 0, errors.New("Linux runner output spool changed")
	}
	return info.Size(), errors.Join(f.Sync(), f.Close())
}

func terminateNativeRunnerFamily(meta jobMeta, dir string) (bool, error) {
	if meta.RunnerProtocolVersion != 2 || meta.Backend != "" {
		return false, nil
	}
	path := filepath.Join(dir, "runner.family.json")
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || journal.ValidatePrivateFile(path) != nil {
		return false, errors.New("invalid Linux process-family receipt")
	}
	raw, err := os.ReadFile(path)
	var record runnerFamilyRecord
	if err != nil || len(raw) == 0 || len(raw) > 4096 || json.Unmarshal(raw, &record) != nil || record.Version != 2 || record.Backend != "cgroup-v2" || record.Policy != "cgroup-v2-kill" {
		return false, errors.New("Linux process-family receipt is malformed")
	}
	if !validJobID(meta.ID) || !strings.HasPrefix(record.Name, "aih-"+meta.ID+"-") {
		return false, errors.New("Linux family receipt job mismatch")
	}
	boot := linuxBootID()
	if boot == "" || boot != record.BootID {
		return false, errors.New("Linux family receipt boot mismatch")
	}
	if record.Phase != "armed" {
		return false, nil
	}
	cgroupPath, err := linuxCgroupRecordPath(record)
	if err != nil {
		return false, err
	}
	if err = linuxVerifyCgroupIdentity(cgroupPath, record); err != nil {
		return false, err
	}
	return true, linuxKillOwnedCgroup(cgroupPath, record, commandKillGrace)
}
