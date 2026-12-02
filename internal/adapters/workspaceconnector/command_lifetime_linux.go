//go:build linux

package workspaceconnector

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync"
	"syscall"
)

func runJobCommandProcess(ctx context.Context, cmd *exec.Cmd, jobID, dir string) commandCompletion {
	meta, err := readJSONMeta(dir + string(os.PathSeparator) + "meta.json")
	if err != nil {
		return commandCompletion{Confirmed: false, ExitCode: -1, Err: err}
	}
	if meta.RunnerProtocolVersion != 2 {
		return runPortableCommand(cmd)
	}
	return runLinuxCgroupCommand(ctx, cmd, jobID, dir)
}

func runLinuxCgroupCommand(ctx context.Context, cmd *exec.Cmd, jobID, dir string) commandCompletion {
	rejected := func(err error) commandCompletion {
		return commandCompletion{Confirmed: !errors.Is(err, errCommandTerminationUnconfirmed), ExitCode: -1, Err: err}
	}
	if err := ctx.Err(); err != nil {
		return rejected(err)
	}
	if cmd == nil || cmd.Stdin != nil || len(cmd.ExtraFiles) != 0 || cmd.Path == "" || len(cmd.Args) == 0 {
		return rejected(errors.New("unsupported Linux cgroup command launch configuration"))
	}
	cgroup, err := createLinuxJobCgroup(dir, jobID)
	if err != nil {
		return rejected(err)
	}
	failBeforeDispatch := func(cause error) commandCompletion {
		cleanupErr := finishLinuxJobCgroup(dir, cgroup)
		return commandCompletion{Confirmed: cleanupErr == nil, ExitCode: -1, Err: errors.Join(cause, cleanupErr)}
	}
	pinned, err := openLinuxOwnedCgroup(cgroup.path, cgroup.record)
	if err != nil {
		return failBeforeDispatch(err)
	}
	defer pinned.Close()
	gateRead, gateWrite, err := os.Pipe()
	if err != nil {
		return failBeforeDispatch(err)
	}
	originalArgs := append([]string(nil), cmd.Args...)
	originalArgs[0] = cmd.Path
	cmd.Path = "/bin/sh"
	cmd.Args = append([]string{"/bin/sh", "-c", "IFS= read -r _ <&3 || exit 125; exec \"$@\" 3<&-", "aih-cgroup-gate"}, originalArgs...)
	cmd.ExtraFiles = []*os.File{gateRead}
	attrs := &syscall.SysProcAttr{}
	if cmd.SysProcAttr != nil {
		*attrs = *cmd.SysProcAttr
	}
	attrs.Pdeathsig = syscall.SIGKILL
	attrs.UseCgroupFD = true
	attrs.CgroupFD = int(pinned.Fd())
	cmd.SysProcAttr = attrs
	var launchMu sync.Mutex
	armed, released, cancelled := false, false, false
	cmd.Cancel = func() error {
		launchMu.Lock()
		ready, dispatched := armed, released
		if !dispatched {
			cancelled = true
		}
		launchMu.Unlock()
		if !ready {
			if cmd.Process == nil {
				return nil
			}
			killErr := cmd.Process.Kill()
			if errors.Is(killErr, os.ErrProcessDone) {
				return nil
			}
			return killErr
		}
		return linuxKillPinnedCgroup(pinned, commandKillGrace)
	}
	if err = cmd.Start(); err != nil {
		_ = gateRead.Close()
		_ = gateWrite.Close()
		return failBeforeDispatch(err)
	}
	_ = gateRead.Close()
	if err = ctx.Err(); err != nil {
		_ = gateWrite.Close()
		_ = cmd.Process.Kill()
		waitErr := cmd.Wait()
		cleanup := finishLinuxJobCgroup(dir, cgroup)
		return commandCompletion{Started: false, Confirmed: cleanup == nil, ExitCode: -1, Err: errors.Join(err, waitErr, cleanup)}
	}
	// clone3(CLONE_INTO_CGROUP) placed the gate process into the pinned
	// cgroup before its first instruction. No numeric PID migration race.

	cgroup.record.Phase = "armed"
	if err = replaceDurableRunnerJSON(dir, "runner.family.json", cgroup.record); err != nil {
		_ = gateWrite.Close()
		cleanup := finishLinuxJobCgroup(dir, cgroup)
		waitErr := cmd.Wait()
		return commandCompletion{Started: false, Confirmed: cleanup == nil, ExitCode: -1, Err: errors.Join(err, cleanup, waitErr)}
	}
	launchMu.Lock()
	armed = true
	if cancelled || ctx.Err() != nil {
		cancelled = true
		launchMu.Unlock()
		_ = gateWrite.Close()
		killErr := linuxKillPinnedCgroup(pinned, commandKillGrace)
		waitErr := cmd.Wait()
		cleanup := finishLinuxJobCgroup(dir, cgroup)
		return commandCompletion{Started: false, Confirmed: killErr == nil && cleanup == nil, ExitCode: -1, Err: errors.Join(ctx.Err(), killErr, waitErr, cleanup)}
	}
	n, releaseErr := gateWrite.Write([]byte("\n"))
	if releaseErr == nil && n != 1 {
		releaseErr = errors.New("short Linux command gate release")
	}
	closeErr := gateWrite.Close()
	if n == 1 {
		released = true
	} else {
		cancelled = true
	}
	launchMu.Unlock()
	started := n == 1
	waitErr := cmd.Wait()
	cleanupErr := finishLinuxJobCgroup(dir, cgroup)
	if cleanupErr != nil {
		return commandCompletion{Started: started, Confirmed: false, ExitCode: -1, Err: errors.Join(releaseErr, closeErr, waitErr, cleanupErr, errCommandTerminationUnconfirmed)}
	}
	if releaseErr != nil || closeErr != nil {
		return commandCompletion{Started: started, Confirmed: true, ExitCode: -1, Err: errors.Join(releaseErr, closeErr, waitErr)}
	}
	result := commandCompletion{Started: true, Confirmed: true, ExitCode: 0}
	var exit *exec.ExitError
	if errors.As(waitErr, &exit) {
		// A non-zero command exit is still a completed execution; preserve its
		// code without turning an ordinary ExitError into a runner failure.
		result.ExitCode = exit.ExitCode()
	} else if waitErr != nil {
		result.ExitCode = -1
		result.Err = waitErr
	}
	return result
}

func writeRunnerClaim(dir string, protocol int) error {
	if protocol != 2 {
		return durableJobMarker(dir, runnerClaimName, false)
	}
	boot := linuxBootID()
	ticks, _, err := linuxStartTicks(os.Getpid())
	if err != nil || boot == "" {
		return errors.New("Linux runner identity unavailable")
	}
	return writeDurableRunnerJSON(dir, runnerClaimName, linuxRunnerIdentity{Version: 2, PID: os.Getpid(), StartTicks: ticks, BootID: boot})
}

const nativeCommandFamilyProof = false

func runCommandProcess(_ context.Context, cmd *exec.Cmd) commandCompletion {
	return runPortableCommand(cmd)
}
