package workspaceconnector

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

const cancellationFile = "interrupt.request"

// A structured runner is single-use even if somebody invokes the private
// runner entry point again. The marker is never automatically removed.
func claimStructuredRunner(dir string) error {
	if err := journal.ValidatePrivateDirectory(dir); err != nil {
		return err
	}
	meta, err := readJSONMeta(filepath.Join(dir, "meta.json"))
	if err != nil || !validJobID(meta.ID) || filepath.Base(dir) != meta.ID {
		return errors.New("runner claim metadata is invalid")
	}
	return writeRunnerClaim(dir, meta.RunnerProtocolVersion)
}
func durableJobMarker(dir, name string, allowExisting bool) error {
	file := filepath.Join(dir, name)
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, fs.ErrExist) && allowExisting {
		info, e := os.Lstat(file)
		if e != nil || !info.Mode().IsRegular() || info.Size() != 0 {
			return errors.New("invalid existing job marker")
		}
		f, err = os.OpenFile(file, os.O_RDWR, 0)
		if err != nil {
			return err
		}
		actual, e := f.Stat()
		if e != nil || !os.SameFile(info, actual) {
			f.Close()
			return errors.New("job marker changed")
		}
	} else if err != nil {
		return err
	}
	if err = errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	return syncOwnedJobDir(dir)
}
func structuredCancellation(dir string) (bool, error) {
	info, err := os.Lstat(filepath.Join(dir, cancellationFile))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() != 0 {
		return false, errors.New("invalid cancellation marker")
	}
	return true, nil
}
func publishStructuredStatus(dir string, status jobStatus) error {
	raw, err := json.Marshal(status)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "status-publish-*")
	if err != nil {
		return err
	}
	temp := f.Name()
	defer os.Remove(temp)
	n, e := f.Write(raw)
	if e != nil || n != len(raw) {
		f.Close()
		return errors.New("cannot persist terminal job state")
	}
	if err = errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	// Only the single-use runner publishes this path. The interrupt client
	// never fabricates a competing status.
	if err = publishOwnedJobStatus(temp, filepath.Join(dir, "status.json")); err != nil {
		return err
	}
	return syncOwnedJobDir(dir)
}

func (manager *jobManager) interruptStructured(meta jobMeta, dir string) (p.InterruptJobResult, error) {
	unresolved := func() (p.InterruptJobResult, error) {
		return p.InterruptJobResult{}, p.NewProtocolError(p.CodeRemoteExecUnresolved, "cancellation or runner termination not confirmed")
	}
	if err := journal.ValidatePrivateDirectory(dir); err != nil {
		return unresolved()
	}
	terminal := func() (p.InterruptJobResult, bool) {
		status, ok := readJSONStatus(filepath.Join(dir, "status.json"))
		if !ok || !confirmedRunnerJobStatus(meta, status) {
			return p.InterruptJobResult{}, false
		}
		// A rename can be visible before its directory barrier succeeds.
		// Complete that barrier before reporting durable terminal proof.
		if err := syncOwnedJobDir(dir); err != nil {
			return p.InterruptJobResult{}, false
		}
		return p.InterruptJobResult{JobID: meta.ID, State: status.State}, true
	}
	if meta.Backend == "wsl" {
		return manager.cancelWSL(meta, dir)
	}
	if recovered, err := recoverNativeNoLaunch(meta, dir, true); err != nil {
		return unresolved()
	} else if recovered {
		return p.InterruptJobResult{JobID: meta.ID, State: p.JobInterrupted}, nil
	}
	if meta.RunnerProtocolVersion >= 1 {
		recovered, _, err := recoverNativeRunnerCrash(meta, dir)
		if err != nil {
			return unresolved()
		}
		if recovered {
			if out, ok := terminal(); ok {
				return out, nil
			}
			return unresolved()
		}
	}
	if out, ok := terminal(); ok {
		return out, nil
	}
	// Record the request even if the runner is still booting. No process ID
	// from disk is ever signalled; only the runner owns the actual child.
	if err := durableJobMarker(dir, cancellationFile, true); err != nil {
		return unresolved()
	}
	forced := false
	deadline := time.Now().Add(jobInterruptWait)
	for {
		if meta.RunnerProtocolVersion >= 1 {
			recovered, _, recoverErr := recoverNativeRunnerCrash(meta, dir)
			if recoverErr != nil {
				return unresolved()
			}
			if recovered {
				if out, ok := terminal(); ok {
					return out, nil
				}
				return unresolved()
			}
		}
		if out, ok := terminal(); ok {
			out.Forced = forced
			return out, nil
		}
		if !time.Now().Before(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if meta.RunnerProtocolVersion == 1 && runtime.GOOS == "windows" {
		// Windows may terminate only the exact runner process identity. The
		// Job Object then owns descendant termination.
		var terminateErr error
		forced, terminateErr = terminateWindowsRunner(dir)
		if terminateErr != nil {
			return unresolved()
		}
		deadline = time.Now().Add(jobInterruptWait)
		for time.Now().Before(deadline) {
			recovered, _, err := recoverNativeRunnerCrash(meta, dir)
			if err != nil {
				return unresolved()
			}
			if recovered {
				if out, ok := terminal(); ok {
					out.Forced = forced
					return out, nil
				}
				return unresolved()
			}
			if out, ok := terminal(); ok {
				out.Forced = forced
				return out, nil
			}
			time.Sleep(100 * time.Millisecond)
		}
	} else if meta.RunnerProtocolVersion >= 2 {
		// Linux cgroup-v2 and macOS process-group receipts allow the caller to
		// stop the exact command family without signalling a reused PID.
		var terminateErr error
		forced, terminateErr = terminateNativeRunnerFamily(meta, dir)
		if terminateErr != nil {
			return unresolved()
		}
		deadline = time.Now().Add(jobInterruptWait)
		for time.Now().Before(deadline) {
			recovered, _, recoverErr := recoverNativeRunnerCrash(meta, dir)
			if recoverErr != nil {
				return unresolved()
			}
			if recovered {
				if out, ok := terminal(); ok {
					out.Forced = forced
					return out, nil
				}
				return unresolved()
			}
			if out, ok := terminal(); ok {
				out.Forced = forced
				return out, nil
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	return unresolved()
}

func confirmedJobStatus(status jobStatus) bool {
	// Windows has always required positive proof that the Job Object is empty.
	// A legacy spool cannot weaken that guarantee.
	if runtime.GOOS == "windows" && !status.FamilyConfirmed {
		return false
	}
	if status.EndedAt <= 0 {
		return false
	}
	switch status.State {
	case p.JobExited, p.JobFailed, p.JobTimedOut, p.JobInterrupted:
		return true
	default:
		return false
	}
}

// New native containment protocols require durable process-family proof.
// Protocol 1 predates the Darwin/Linux native family receipts. Windows
// requires family proof even for legacy spools via confirmedJobStatus.
func confirmedRunnerJobStatus(meta jobMeta, status jobStatus) bool {
	if !confirmedJobStatus(status) {
		return false
	}
	requiresFamilyProof := meta.RunnerProtocolVersion >= 2
	return !requiresFamilyProof || status.FamilyConfirmed
}
