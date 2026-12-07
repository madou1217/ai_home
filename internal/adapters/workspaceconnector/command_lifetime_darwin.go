//go:build darwin

package workspaceconnector

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	"golang.org/x/sys/unix"
)

// macOS has no Job Objects or cgroup-v2. Native jobs therefore use a dedicated
// process group with a durable leader identity and a gate that prevents user
// code from running until the family receipt is on disk.
// Structured macOS jobs set FamilyConfirmed from runner protocol v2.
// Legacy v0 jobs still use the portable runner and must not claim this proof.
const nativeCommandFamilyProof = false

func runCommandProcess(ctx context.Context, cmd *exec.Cmd) commandCompletion {
	return runDarwinProcessGroupCommand(ctx, cmd, "", "")
}

func runJobCommandProcess(ctx context.Context, cmd *exec.Cmd, jobID, dir string) commandCompletion {
	meta, err := readJSONMeta(filepath.Join(dir, "meta.json"))
	if err != nil {
		return commandCompletion{Confirmed: false, ExitCode: -1, Err: err}
	}
	if meta.RunnerProtocolVersion != 2 {
		return runPortableCommand(cmd)
	}
	return runDarwinProcessGroupCommand(ctx, cmd, jobID, dir)
}

func runnerProtocolVersionForBackend(backend string) int {
	if backend == "" {
		return 2
	}
	return 1
}

func writeRunnerClaim(dir string, _ int) error {
	return durableJobMarker(dir, runnerClaimName, false)
}

func preflightLinuxRunnerCgroup() error {
	return errors.New("Linux cgroup backend is unavailable on macOS")
}

const darwinFamilyBackend = "darwin-process-group"
const darwinFamilyPolicy = "process-group-kill"

func darwinBootSessionID() (string, error) {
	value, err := unix.Sysctl("kern.bootsessionuuid")
	if err != nil {
		return "", err
	}
	value = strings.TrimSpace(value)
	if len(value) != 36 {
		return "", errors.New("macOS boot session identity is unavailable")
	}
	return value, nil
}

func darwinProcessStart(pid, pgid int) (int64, int64, string, error) {
	boot, err := darwinBootSessionID()
	if err != nil {
		return 0, 0, "", err
	}
	deadline := time.Now().Add(time.Second)
	for {
		proc, queryErr := unix.SysctlKinfoProc("kern.proc.pid", pid)
		if queryErr == nil {
			if proc.Proc.P_pid != int32(pid) || proc.Eproc.Pgid != int32(pgid) {
				return 0, 0, "", errors.New("macOS process group identity does not match its leader")
			}
			start := proc.Proc.P_starttime
			if start.Sec <= 0 || start.Usec < 0 || start.Usec >= 1_000_000 {
				return 0, 0, "", errors.New("macOS process start identity is invalid")
			}
			return start.Sec, int64(start.Usec), boot, nil
		}
		if !errors.Is(queryErr, unix.ESRCH) || !time.Now().Before(deadline) {
			return 0, 0, "", queryErr
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func darwinProcessGroupMembers(pgid int) ([]unix.KinfoProc, error) {
	if pgid <= 0 {
		return nil, errors.New("invalid macOS process group")
	}
	members, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", pgid)
	if errors.Is(err, unix.ESRCH) || errors.Is(err, unix.ENOENT) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	filtered := make([]unix.KinfoProc, 0, len(members))
	for _, member := range members {
		if member.Eproc.Pgid == int32(pgid) {
			filtered = append(filtered, member)
		}
	}
	return filtered, nil
}

func darwinProcessGroupEmpty(pgid int) (bool, error) {
	members, err := darwinProcessGroupMembers(pgid)
	if err != nil {
		return false, err
	}
	for _, member := range members {
		if member.Proc.P_stat != 5 { // SZOMB
			return false, nil
		}
	}
	return true, nil
}

func darwinStartedAtOrAfter(start unix.Timeval, sec, usec int64) bool {
	if start.Sec <= 0 || start.Usec < 0 || start.Usec >= 1_000_000 {
		return false
	}
	return start.Sec > sec || (start.Sec == sec && int64(start.Usec) >= usec)
}

func darwinStartedAtOrBefore(start unix.Timeval, limit time.Time) bool {
	if start.Sec <= 0 || start.Usec < 0 || start.Usec >= 1_000_000 {
		return false
	}
	procStart := time.Unix(start.Sec, int64(start.Usec)*int64(time.Microsecond))
	return !procStart.After(limit)
}

func darwinFamilyEmpty(record runnerFamilyRecord) (bool, error) {
	boot, err := darwinBootSessionID()
	if err != nil {
		return false, err
	}
	if boot != record.BootID {
		return true, nil
	}
	members, err := darwinProcessGroupMembers(record.ProcessGroup)
	if err != nil {
		return false, err
	}
	active := 0
	leaderFound := false
	for _, member := range members {
		if int(member.Proc.P_pid) == record.PID {
			leaderFound = true
			start := member.Proc.P_starttime
			if start.Sec != record.StartSec || int64(start.Usec) != record.StartUsec {
				return false, errors.New("macOS process group leader identity was reused")
			}
		}
		if member.Proc.P_stat != 5 { // SZOMB
			active++
		}
	}
	if active == 0 {
		return true, nil
	}
	if !leaderFound {
		return false, errors.New("macOS process group leader is absent; family identity cannot be proven")
	}
	return false, nil
}

// darwinSweepExitedProcessGroup is strictly for immediate post-Wait() cleanup
// of the exact live process group we just reaped. Because the gate shell leader
// exited seconds/milliseconds ago, it verifies every remaining active member
// belongs to our UID, matches the recorded PGID, and started strictly within
// [record.Start, leaderReapedAt+1s] before issuing a single SIGKILL.
func darwinSweepExitedProcessGroup(record runnerFamilyRecord, leaderReapedAt time.Time, timeout time.Duration) error {
	boot, err := darwinBootSessionID()
	if err != nil {
		return err
	}
	if boot != record.BootID {
		return nil
	}
	members, err := darwinProcessGroupMembers(record.ProcessGroup)
	if err != nil {
		return err
	}
	uid := uint32(os.Getuid())
	upperBound := leaderReapedAt.Add(time.Second)
	active := 0
	for _, member := range members {
		if int(member.Proc.P_pid) == record.PID {
			start := member.Proc.P_starttime
			if start.Sec != record.StartSec || int64(start.Usec) != record.StartUsec {
				return errors.New("macOS process group leader identity was reused")
			}
		}
		if member.Proc.P_stat != 5 { // SZOMB
			active++
			if member.Eproc.Pgid != int32(record.ProcessGroup) ||
				member.Eproc.Pcred.P_ruid != uid ||
				!darwinStartedAtOrAfter(member.Proc.P_starttime, record.StartSec, record.StartUsec) ||
				!darwinStartedAtOrBefore(member.Proc.P_starttime, upperBound) {
				return errors.New("macOS process group member outside live leader window; refusing to kill")
			}
		}
	}
	if active == 0 {
		return nil
	}
	if err = syscall.Kill(-record.ProcessGroup, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	deadline := time.Now().Add(timeout)
	for {
		empty, err := darwinProcessGroupEmpty(record.ProcessGroup)
		if err != nil {
			return err
		}
		if empty {
			return nil
		}
		if !time.Now().Before(deadline) {
			return errCommandTerminationUnconfirmed
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func darwinKillProcessGroup(record runnerFamilyRecord, timeout time.Duration) error {
	empty, err := darwinFamilyEmpty(record)
	if err != nil || empty {
		return err
	}
	// The recorded leader was present and matched immediately before this
	// signal. After the signal, never signal the numeric PGID again: the
	// original leader may exit before its descendants have been reaped.
	if err = syscall.Kill(-record.ProcessGroup, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	deadline := time.Now().Add(timeout)
	for {
		empty, err = darwinProcessGroupEmpty(record.ProcessGroup)
		if err != nil {
			return err
		}
		if empty {
			return nil
		}
		if !time.Now().Before(deadline) {
			return errCommandTerminationUnconfirmed
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func darwinFamilyName(jobID string) (string, error) {
	if !validJobID(jobID) {
		return "", errors.New("invalid macOS job identity")
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	return "aih-darwin-" + jobID + "-" + hex.EncodeToString(nonce[:]), nil
}

func replaceDarwinFamilyRecord(dir string, record runnerFamilyRecord) error {
	path := filepath.Join(dir, "runner.family.json")
	if err := journal.ValidatePrivateFile(path); err != nil {
		return err
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".runner-family-")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer os.Remove(temp)
	if err = file.Chmod(0600); err != nil {
		return errors.Join(err, file.Close())
	}
	n, writeErr := file.Write(raw)
	if writeErr != nil || n != len(raw) {
		return errors.Join(writeErr, file.Close(), errors.New("short macOS family receipt write"))
	}
	if err = errors.Join(file.Sync(), file.Close()); err != nil {
		return err
	}
	if err = os.Rename(temp, path); err != nil {
		return err
	}
	if err = syncOwnedJobDir(dir); err != nil {
		return err
	}
	return journal.ValidatePrivateFile(path)
}

func runDarwinProcessGroupCommand(ctx context.Context, cmd *exec.Cmd, jobID, dir string) commandCompletion {
	rejected := func(err error) commandCompletion {
		return commandCompletion{Confirmed: true, ExitCode: -1, Err: err}
	}
	if err := ctx.Err(); err != nil {
		return rejected(err)
	}
	if cmd == nil || cmd.Stdin != nil || len(cmd.ExtraFiles) != 0 || cmd.Path == "" || len(cmd.Args) == 0 {
		return rejected(errors.New("unsupported macOS process-group launch configuration"))
	}

	persist := jobID != ""
	record := runnerFamilyRecord{}
	if persist {
		name, err := darwinFamilyName(jobID)
		if err != nil {
			return rejected(err)
		}
		boot, err := darwinBootSessionID()
		if err != nil {
			return rejected(err)
		}
		record = runnerFamilyRecord{Version: 2, Name: name, Policy: darwinFamilyPolicy, Backend: darwinFamilyBackend, BootID: boot, Phase: "reserved"}
		if err = writeDurableRunnerJSON(dir, "runner.family.json", record); err != nil {
			return rejected(err)
		}
	}

	gateRead, gateWrite, err := os.Pipe()
	if err != nil {
		return rejected(err)
	}
	resultRead, resultWrite, err := os.Pipe()
	if err != nil {
		_ = gateRead.Close()
		_ = gateWrite.Close()
		return rejected(err)
	}
	originalArgs := append([]string(nil), cmd.Args...)
	// The launch gate must execute the resolved executable, not re-resolve argv[0].
	originalArgs[0] = cmd.Path
	cmd.Path = "/bin/sh"
	cmd.Args = append([]string{"/bin/sh", "-c", "IFS= read -r _ <&3 || exit 125; \"$@\" 3<&- 4>&- & child=$!; wait \"$child\"; rc=$?; printf '%s\\n' \"$rc\" >&4; kill -KILL -- -$$ 2>/dev/null; exit 137", "aih-darwin-gate"}, originalArgs...)
	cmd.ExtraFiles = []*os.File{gateRead, resultWrite}
	attrs := &syscall.SysProcAttr{}
	if cmd.SysProcAttr != nil {
		*attrs = *cmd.SysProcAttr
	}
	if attrs.Setsid || attrs.Pgid != 0 {
		_ = gateRead.Close()
		_ = gateWrite.Close()
		_ = resultRead.Close()
		_ = resultWrite.Close()
		return rejected(errors.New("macOS process-group launch conflicts with an existing session boundary"))
	}
	attrs.Setpgid = true
	cmd.SysProcAttr = attrs
	if cmd.WaitDelay <= 0 {
		cmd.WaitDelay = commandKillGrace
	}

	var familyMu sync.Mutex
	armed, released, cancelled := false, false, false
	cmd.Cancel = func() error {
		familyMu.Lock()
		ready, dispatched, current := armed, released, record
		if !dispatched {
			cancelled = true
		}
		familyMu.Unlock()
		if !ready {
			if cmd.Process == nil {
				return nil
			}
			err := cmd.Process.Kill()
			if errors.Is(err, os.ErrProcessDone) {
				return nil
			}
			return err
		}
		return darwinKillProcessGroup(current, commandKillGrace)
	}

	if err = cmd.Start(); err != nil {
		_ = gateRead.Close()
		_ = gateWrite.Close()
		_ = resultRead.Close()
		_ = resultWrite.Close()
		return rejected(err)
	}
	_ = gateRead.Close()
	_ = resultWrite.Close()

	abortBeforeDispatch := func(cause error) commandCompletion {
		familyMu.Lock()
		cancelled = true
		familyMu.Unlock()
		_ = gateWrite.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		waitErr := cmd.Wait()
		_ = resultRead.Close()
		return commandCompletion{Started: false, Confirmed: waitErr == nil || isProcessKilled(waitErr), ExitCode: -1, Err: errors.Join(cause, waitErr)}
	}
	if err = ctx.Err(); err != nil {
		return abortBeforeDispatch(err)
	}

	pid := cmd.Process.Pid
	startSec, startUsec, boot, identityErr := darwinProcessStart(pid, pid)
	if identityErr != nil {
		return abortBeforeDispatch(identityErr)
	}
	familyMu.Lock()
	record.PID, record.ProcessGroup = pid, pid
	record.StartSec, record.StartUsec, record.BootID, record.Phase = startSec, startUsec, boot, "armed"
	familyMu.Unlock()
	if persist {
		if err = replaceDarwinFamilyRecord(dir, record); err != nil {
			return abortBeforeDispatch(err)
		}
	}
	familyMu.Lock()
	armed = true
	if cancelled || ctx.Err() != nil {
		cancelled = true
		familyMu.Unlock()
		_ = gateWrite.Close()
		killErr := darwinKillProcessGroup(record, commandKillGrace)
		waitErr := cmd.Wait()
		_ = resultRead.Close()
		return commandCompletion{Started: false, Confirmed: killErr == nil && (waitErr == nil || isProcessKilled(waitErr)), ExitCode: -1, Err: errors.Join(ctx.Err(), killErr, waitErr)}
	}
	n, releaseErr := gateWrite.Write([]byte("\n"))
	closeErr := gateWrite.Close()
	started := n == 1
	if started {
		released = true
	} else {
		cancelled = true
	}
	familyMu.Unlock()
	if releaseErr != nil || n != 1 {
		killErr := darwinKillProcessGroup(record, commandKillGrace)
		waitErr := cmd.Wait()
		_ = resultRead.Close()
		return commandCompletion{Started: started, Confirmed: killErr == nil && (waitErr == nil || isProcessKilled(waitErr)), ExitCode: -1, Err: errors.Join(releaseErr, closeErr, killErr, waitErr)}
	}

	waitErr := cmd.Wait()
	leaderReapedAt := time.Now()
	resultBytes, resultErr := io.ReadAll(resultRead)
	readCloseErr := resultRead.Close()
	familyErr := darwinSweepExitedProcessGroup(record, leaderReapedAt, commandKillGrace)
	if errors.Is(waitErr, exec.ErrWaitDelay) || familyErr != nil {
		return commandCompletion{Started: true, Confirmed: false, ExitCode: -1, Err: errors.Join(waitErr, resultErr, readCloseErr, familyErr, errCommandTerminationUnconfirmed)}
	}
	var wrapperExit *exec.ExitError
	if waitErr != nil && !errors.As(waitErr, &wrapperExit) {
		return commandCompletion{Started: true, Confirmed: true, ExitCode: -1, Err: errors.Join(waitErr, resultErr, readCloseErr)}
	}
	if ctx.Err() != nil {
		return commandCompletion{Started: true, Confirmed: true, ExitCode: -1, Err: ctx.Err()}
	}
	if resultErr != nil || readCloseErr != nil {
		return commandCompletion{Started: true, Confirmed: true, ExitCode: -1, Err: errors.Join(resultErr, readCloseErr, waitErr)}
	}
	exitText := strings.TrimSpace(string(resultBytes))
	exitCode, parseErr := strconv.Atoi(exitText)
	if parseErr != nil || exitCode < 0 || exitCode > 255 {
		return commandCompletion{Started: true, Confirmed: true, ExitCode: -1, Err: errors.Join(errors.New("macOS command exit receipt is invalid"), parseErr, waitErr)}
	}
	return commandCompletion{Started: true, Confirmed: true, ExitCode: exitCode}
}

func isProcessKilled(err error) bool {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return false
	}
	status, ok := exit.Sys().(syscall.WaitStatus)
	return ok && status.Signaled() && status.Signal() == syscall.SIGKILL
}
