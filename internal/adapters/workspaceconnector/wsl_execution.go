package workspaceconnector

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	"github.com/madou1217/ai_home/internal/remoteconnector"
	"github.com/madou1217/ai_home/internal/runtime/wslhost"
)

type wslExecutionConfig struct {
	Distribution       string
	StateRoot          string
	WorkspaceRootLinux string
	ExecutionRootLinux string
	WorkspaceID        string
	StateDirLinux      string
	WindowsRoot        string
	WindowsState       string
	AuthorityIdentity  string
}

func wslSpecFromMeta(meta jobMeta) (wslhost.ExecutionSpec, error) {
	if meta.Backend != "wsl" {
		return wslhost.ExecutionSpec{}, errors.New("job is not assigned to the WSL backend")
	}
	return wslhost.ExecutionSpec{
		ProtocolVersion: meta.WSLProtocolVersion,
		Distribution:    meta.WSLDistribution, ID: meta.ID, Fingerprint: meta.WSLFingerprint,
		StateRoot: meta.WSLStateRoot, WorkspaceRoot: meta.WSLExecutionRoot, DrvFSRoot: meta.WSLWorkspaceRoot, WorkspaceID: meta.WSLWorkspaceID,
		WindowsRoot: meta.WSLWindowsRoot, WindowsState: meta.WSLWindowsState,
		StateDirLinux: meta.WSLStateDirLinux, WindowsCwd: meta.Cwd,
		AuthorityIdentity: meta.WSLAuthorityIdentity, Cwd: meta.WSLCwd,
		Executable: meta.WSLExecutable, Args: append([]string(nil), meta.Args...),
		TimeoutMS: int(remoteconnector.JobTimeout(meta.TimeoutMS).Milliseconds()),
	}, nil
}

// wslSpec is used only for current-protocol v4 guest operations. Legacy v3
// jobs use the separate read/cancel-only compatibility path below.
func (manager *jobManager) wslSpec(meta jobMeta) (wslhost.ExecutionSpec, error) {
	if manager.wsl == nil || meta.WSLProtocolVersion != wslReceiptVersion || meta.WSLDistribution != manager.wsl.Distribution || meta.WSLStateRoot != manager.wsl.StateRoot || meta.WSLWorkspaceRoot != manager.wsl.WorkspaceRootLinux || meta.WSLWorkspaceID != manager.wsl.WorkspaceID || meta.WSLStateDirLinux != manager.wsl.StateDirLinux || meta.WSLWindowsRoot != manager.wsl.WindowsRoot || meta.WSLWindowsState != manager.wsl.WindowsState || meta.WSLAuthorityIdentity != manager.wsl.AuthorityIdentity || meta.WSLAuthorityIdentity != manager.isolationIdentity {
		return wslhost.ExecutionSpec{}, errors.New("WSL job backend identity changed")
	}
	if path.Dir(meta.WSLExecutionRoot) != meta.WSLStateRoot || !strings.HasPrefix(path.Base(meta.WSLExecutionRoot), "mount-") || path.Clean(meta.WSLExecutionRoot) != meta.WSLExecutionRoot {
		return wslhost.ExecutionSpec{}, errors.New("WSL persisted mount generation is invalid")
	}
	spec, err := wslSpecFromMeta(meta)
	if err != nil {
		return spec, err
	}
	expected, err := wslhost.ExecutionFingerprint(spec, spec.AuthorityIdentity)
	if err != nil || expected != spec.Fingerprint {
		return wslhost.ExecutionSpec{}, errors.New("WSL persisted launch fingerprint mismatch")
	}
	return spec, nil
}

func (manager *jobManager) wslLegacySpec(meta jobMeta) (wslhost.ExecutionSpec, error) {
	// Use the persisted distribution and mount generation for legacy cleanup.
	// A changed or unavailable current WSL configuration must not prevent
	// cancellation of an older job under the same workspace authority.
	if manager.isolationIdentity == "" || (meta.WSLProtocolVersion != 0 && meta.WSLProtocolVersion != wslReceiptVersionLegacy) || meta.WSLAuthorityIdentity != manager.isolationIdentity {
		return wslhost.ExecutionSpec{}, errors.New("legacy WSL job backend identity changed")
	}
	if path.Dir(meta.WSLExecutionRoot) != meta.WSLStateRoot || !strings.HasPrefix(path.Base(meta.WSLExecutionRoot), "mount-") || path.Clean(meta.WSLExecutionRoot) != meta.WSLExecutionRoot {
		return wslhost.ExecutionSpec{}, errors.New("legacy WSL persisted mount generation is invalid")
	}
	spec, err := wslSpecFromMeta(meta)
	if err != nil {
		return spec, err
	}
	spec.ProtocolVersion = wslReceiptVersionLegacy
	expected, err := wslhost.ExecutionFingerprint(spec, spec.AuthorityIdentity)
	if err != nil || expected != spec.Fingerprint {
		return wslhost.ExecutionSpec{}, errors.New("legacy WSL persisted launch fingerprint mismatch")
	}
	return spec, nil
}

func (manager *jobManager) prepareWSLMeta(ctx context.Context, meta *jobMeta, cwd string) error {
	if manager.wsl == nil {
		return nil
	}
	config := manager.wsl
	if config.AuthorityIdentity == "" || config.AuthorityIdentity != manager.isolationIdentity {
		return errors.New("WSL execution authority identity changed")
	}
	linuxCwd, err := wslhost.MapWindowsPath(ctx, config.Distribution, cwd)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(linuxCwd, strings.TrimSuffix(config.WorkspaceRootLinux, "/")+"/") && linuxCwd != config.WorkspaceRootLinux {
		return errors.New("WSL working directory escaped the workspace")
	}
	executable, err := wslhost.ResolveExecutable(ctx, config.Distribution, meta.Executable)
	if err != nil {
		return err
	}
	meta.Backend = "wsl"
	meta.WSLProtocolVersion = wslReceiptVersion
	meta.WSLDistribution = config.Distribution
	meta.WSLStateRoot = config.StateRoot
	meta.WSLWorkspaceRoot = config.WorkspaceRootLinux
	meta.WSLExecutionRoot = config.ExecutionRootLinux
	meta.WSLWorkspaceID = config.WorkspaceID
	meta.WSLStateDirLinux = config.StateDirLinux
	meta.WSLWindowsRoot = config.WindowsRoot
	meta.WSLWindowsState = config.WindowsState
	meta.WSLAuthorityIdentity = config.AuthorityIdentity
	relative := strings.TrimPrefix(linuxCwd, strings.TrimSuffix(config.WorkspaceRootLinux, "/"))
	if relative != "" && !strings.HasPrefix(relative, "/") {
		return errors.New("invalid relative WSL working directory")
	}
	meta.WSLCwd = path.Join(config.ExecutionRootLinux, relative)
	meta.WSLExecutable = executable
	spec, err := wslSpecFromMeta(*meta)
	if err != nil {
		return err
	}
	// The launch fingerprint is sealed after every execution field is fixed.
	spec.Fingerprint = ""
	fingerprint, err := wslhost.ExecutionFingerprint(spec, config.AuthorityIdentity)
	if err != nil {
		return err
	}
	meta.WSLFingerprint = fingerprint
	return nil
}

func wslJobState(state string) string {
	switch state {
	case "starting", "running":
		return remoteconnector.JobRunning
	case "exited":
		return remoteconnector.JobExited
	case "interrupted":
		return remoteconnector.JobInterrupted
	case "timed_out":
		return remoteconnector.JobTimedOut
	case "failed":
		return remoteconnector.JobFailed
	case "lost":
		return remoteconnector.JobLost
	default:
		return remoteconnector.JobLost
	}
}

const (
	wslReceiptVersion       = 4
	wslReceiptVersionLegacy = 3
)

func wslReceiptVersionForMeta(meta jobMeta) int {
	if meta.WSLProtocolVersion == 0 || meta.WSLProtocolVersion == wslReceiptVersionLegacy {
		return wslReceiptVersionLegacy
	}
	if meta.WSLProtocolVersion == wslReceiptVersion {
		return wslReceiptVersion
	}
	return -1
}

func confirmedWSLStatus(meta jobMeta, status jobStatus) bool {
	expectedVersion := wslReceiptVersionForMeta(meta)
	if (expectedVersion != wslReceiptVersion && expectedVersion != wslReceiptVersionLegacy) ||
		meta.Backend != "wsl" || meta.WSLFingerprint == "" ||
		status.WSLProofVersion != expectedVersion ||
		status.WSLFingerprint != meta.WSLFingerprint ||
		!confirmedJobStatus(status) || !status.FamilyConfirmed || status.StartedAt <= 0 || status.EndedAt < status.StartedAt ||
		status.StdoutBytes < 0 || status.StdoutBytes > jobSpoolBytes || status.StderrBytes < 0 || status.StderrBytes > jobSpoolBytes {
		return false
	}
	if status.WSLNoLaunch {
		return (status.State == remoteconnector.JobInterrupted || status.State == remoteconnector.JobTimedOut) && status.ExitCode == -1 && status.StdoutBytes == 0 && status.StderrBytes == 0
	}
	return true
}

func validWSLReceiptAuthority(meta jobMeta, isolationIdentity string) bool {
	if isolationIdentity == "" || meta.WSLAuthorityIdentity != isolationIdentity || meta.WSLFingerprint == "" || wslReceiptVersionForMeta(meta) < wslReceiptVersionLegacy {
		return false
	}
	spec, err := wslSpecFromMeta(meta)
	if err != nil {
		return false
	}
	expected, err := wslhost.ExecutionFingerprint(spec, isolationIdentity)
	return err == nil && expected == meta.WSLFingerprint
}

func (manager *jobManager) snapshotWSLLocalTerminal(meta jobMeta, dir string, request remoteconnector.WatchJobRequest) (remoteconnector.WatchJobResult, bool, bool, error) {
	var out remoteconnector.WatchJobResult
	if !validWSLReceiptAuthority(meta, manager.isolationIdentity) {
		return out, false, false, nil
	}
	if err := journal.ValidatePrivateDirectory(dir); err != nil {
		return out, false, true, err
	}
	manager.wslOutputMu.Lock()
	defer manager.wslOutputMu.Unlock()
	stdoutPath, stderrPath := filepath.Join(dir, "stdout.log"), filepath.Join(dir, "stderr.log")
	stdoutSize, err := ensureSpoolSize(stdoutPath)
	if err != nil {
		return out, false, true, err
	}
	stderrSize, err := ensureSpoolSize(stderrPath)
	if err != nil {
		return out, false, true, err
	}
	status, found := readJSONStatus(filepath.Join(dir, "status.json"))
	if !found || !confirmedWSLStatus(meta, status) || stdoutSize != status.StdoutBytes || stderrSize != status.StderrBytes {
		return out, false, false, nil
	}
	if err = syncOwnedJobDir(dir); err != nil {
		return out, false, true, err
	}
	stdout, stdoutNext, err := readSpool(stdoutPath, request.StdoutOffset, jobChunkBytes)
	if err != nil {
		return out, false, true, err
	}
	stderr, stderrNext, err := readSpool(stderrPath, request.StderrOffset, jobChunkBytes)
	if err != nil {
		return out, false, true, err
	}
	state, exitCode, ended := remoteconnector.JobRunning, 0, int64(0)
	if stdoutNext == status.StdoutBytes && stderrNext == status.StderrBytes {
		state, exitCode, ended = status.State, status.ExitCode, status.EndedAt
	}
	duration := time.Duration(0)
	if ended > 0 {
		duration = time.Duration(ended-status.StartedAt) * time.Millisecond
	} else if status.StartedAt > 0 {
		duration = time.Since(time.UnixMilli(status.StartedAt))
	}
	out = remoteconnector.WatchJobResult{
		JobID: meta.ID, State: state, ExitCode: exitCode,
		Stdout: base64.StdEncoding.EncodeToString(stdout), Stderr: base64.StdEncoding.EncodeToString(stderr),
		Encoding: "base64", StdoutOffset: stdoutNext, StderrOffset: stderrNext,
		Truncated: status.StdoutTruncated || status.StderrTruncated,
		StartedAt: status.StartedAt, EndedAt: ended, DurationMS: duration.Milliseconds(),
	}
	return out, len(stdout) > 0 || len(stderr) > 0, true, nil
}

func wslTerminalStatus(meta jobMeta, snapshot wslhost.ExecutionSnapshot) jobStatus {
	return jobStatus{FamilyConfirmed: snapshot.Confirmed && snapshot.ID == meta.ID && snapshot.Fingerprint == meta.WSLFingerprint, State: wslJobState(snapshot.State), ExitCode: snapshot.ExitCode, StartedAt: snapshot.StartedAt, EndedAt: snapshot.EndedAt, StdoutBytes: snapshot.StdoutBytes, StderrBytes: snapshot.StderrBytes, StdoutTruncated: snapshot.Truncated, StderrTruncated: snapshot.Truncated, WSLProofVersion: wslReceiptVersionForMeta(meta), WSLFingerprint: meta.WSLFingerprint}
}

func publishWSLTerminal(meta jobMeta, dir string, status jobStatus) error {
	if !confirmedWSLStatus(meta, status) {
		return errCommandTerminationUnconfirmed
	}
	name := filepath.Join(dir, "status.json")
	if existing, ok := readJSONStatus(name); ok {
		if existing != status {
			return errCommandTerminationUnconfirmed
		}
		return syncOwnedJobDir(dir)
	}
	if err := publishStructuredStatus(dir, status); err != nil {
		existing, ok := readJSONStatus(name)
		if !ok || existing != status {
			return errors.Join(errCommandTerminationUnconfirmed, err)
		}
	}
	return syncOwnedJobDir(dir)
}

func (manager *jobManager) snapshotWSL(meta jobMeta, dir string, request remoteconnector.WatchJobRequest) (remoteconnector.WatchJobResult, bool, error) {
	var out remoteconnector.WatchJobResult
	unresolved := func(msg string) (remoteconnector.WatchJobResult, bool, error) {
		return out, false, remoteconnector.NewProtocolError(remoteconnector.CodeRemoteExecUnresolved, msg)
	}
	if local, more, handled, localErr := manager.snapshotWSLLocalTerminal(meta, dir, request); handled || localErr != nil {
		if localErr != nil {
			return unresolved("WSL terminal receipt or local spool is invalid")
		}
		return local, more, nil
	}
	spec, err := manager.wslSpec(meta)
	if err != nil {
		spec, err = manager.wslLegacySpec(meta)
		if err != nil {
			return unresolved("WSL job authority identity changed")
		}
	}
	if err = journal.ValidatePrivateDirectory(dir); err != nil {
		return unresolved("WSL job spool authority changed")
	}
	manager.wslOutputMu.Lock()
	defer manager.wslOutputMu.Unlock()
	stdoutPath, stderrPath := filepath.Join(dir, "stdout.log"), filepath.Join(dir, "stderr.log")
	stdoutSize, err := ensureSpoolSize(stdoutPath)
	if err != nil {
		return unresolved("WSL stdout spool unavailable")
	}
	stderrSize, err := ensureSpoolSize(stderrPath)
	if err != nil {
		return unresolved("WSL stderr spool unavailable")
	}
	statusPath := filepath.Join(dir, "status.json")
	status, statusFound := readJSONStatus(statusPath)
	if statusFound && (!confirmedWSLStatus(meta, status) || syncOwnedJobDir(dir) != nil) {
		return unresolved("WSL terminal receipt is invalid")
	}
	if statusFound && (stdoutSize > status.StdoutBytes || stderrSize > status.StderrBytes) {
		return unresolved("WSL local output exceeds terminal receipt")
	}
	needGuest := !statusFound || stdoutSize != status.StdoutBytes || stderrSize != status.StderrBytes
	var snapshot wslhost.ExecutionSnapshot
	if needGuest {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		snapshot, err = wslhost.Snapshot(ctx, spec, stdoutSize, stderrSize, jobChunkBytes)
		cancel()
		if err != nil {
			return unresolved("WSL supervisor state is unavailable")
		}
		if snapshot.StdoutNext < stdoutSize || snapshot.StderrNext < stderrSize || snapshot.StdoutNext > jobSpoolBytes || snapshot.StderrNext > jobSpoolBytes {
			return unresolved("WSL output cursor regressed or exceeded the NTFS spool bound")
		}
		if err = appendSpool(stdoutPath, snapshot.Stdout); err != nil {
			return unresolved("WSL stdout could not be committed to NTFS")
		}
		if err = appendSpool(stderrPath, snapshot.Stderr); err != nil {
			return unresolved("WSL stderr could not be committed to NTFS")
		}
		if err = syncOwnedJobDir(dir); err != nil {
			return unresolved("WSL output durability unavailable")
		}
		stdoutSize = snapshot.StdoutNext
		stderrSize = snapshot.StderrNext
		if snapshot.Confirmed {
			terminal := wslTerminalStatus(meta, snapshot)
			if err = publishWSLTerminal(meta, dir, terminal); err != nil {
				return unresolved("WSL terminal receipt conflicts with NTFS")
			}
			status = terminal
			statusFound = true
		} else if statusFound {
			return unresolved("guest regressed after terminal receipt")
		}
	}
	stdout, stdoutNext, err := readSpool(stdoutPath, request.StdoutOffset, jobChunkBytes)
	if err != nil {
		return out, false, err
	}
	stderr, stderrNext, err := readSpool(stderrPath, request.StderrOffset, jobChunkBytes)
	if err != nil {
		return out, false, err
	}
	state, exitCode, started, ended, truncated := remoteconnector.JobRunning, 0, meta.CreatedAt, int64(0), false
	if statusFound {
		started = status.StartedAt
		truncated = status.StdoutTruncated || status.StderrTruncated
		// Report terminal only once both caller cursors have drained the receipt.
		if stdoutNext == status.StdoutBytes && stderrNext == status.StderrBytes {
			state = status.State
			exitCode = status.ExitCode
			ended = status.EndedAt
		}
	} else if snapshot.StartedAt > 0 {
		started = snapshot.StartedAt
		truncated = snapshot.Truncated
	}
	duration := time.Duration(0)
	if ended > 0 {
		duration = time.Duration(ended-started) * time.Millisecond
	} else if started > 0 {
		duration = time.Since(time.UnixMilli(started))
	}
	out = remoteconnector.WatchJobResult{JobID: meta.ID, State: state, ExitCode: exitCode, Stdout: base64.StdEncoding.EncodeToString(stdout), Stderr: base64.StdEncoding.EncodeToString(stderr), Encoding: "base64", StdoutOffset: stdoutNext, StderrOffset: stderrNext, Truncated: truncated, StartedAt: started, EndedAt: ended, DurationMS: duration.Milliseconds()}
	return out, len(stdout) > 0 || len(stderr) > 0, nil
}

func ensureSpoolSize(name string) (int64, error) {
	file, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return 0, err
	}
	info, statErr := file.Stat()
	closeErr := errors.Join(file.Sync(), file.Close())
	if statErr != nil || closeErr != nil {
		return 0, errors.Join(statErr, closeErr)
	}
	if journal.ValidatePrivateFile(name) != nil || !info.Mode().IsRegular() || info.Size() < 0 || info.Size() > jobSpoolBytes {
		return 0, errors.New("invalid WSL output spool")
	}
	return info.Size(), nil
}

func appendSpool(name string, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	file, err := os.OpenFile(name, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	n, writeErr := file.Write(data)
	if n != len(data) && writeErr == nil {
		writeErr = os.ErrInvalid
	}
	return errors.Join(writeErr, file.Sync(), file.Close())
}

func (manager *jobManager) cancelWSL(meta jobMeta, dir string) (remoteconnector.InterruptJobResult, error) {
	unresolved := func() (remoteconnector.InterruptJobResult, error) {
		return remoteconnector.InterruptJobResult{}, remoteconnector.NewProtocolError(remoteconnector.CodeRemoteExecUnresolved, "WSL namespace termination not confirmed")
	}
	if err := journal.ValidatePrivateDirectory(dir); err != nil {
		return unresolved()
	}
	terminal := func() (remoteconnector.InterruptJobResult, bool) {
		if !validWSLReceiptAuthority(meta, manager.isolationIdentity) {
			return remoteconnector.InterruptJobResult{}, false
		}
		status, ok := readJSONStatus(filepath.Join(dir, "status.json"))
		if !ok || !confirmedWSLStatus(meta, status) || syncOwnedJobDir(dir) != nil {
			return remoteconnector.InterruptJobResult{}, false
		}
		return remoteconnector.InterruptJobResult{JobID: meta.ID, State: status.State}, true
	}
	if out, ok := terminal(); ok {
		return out, nil
	}
	spec, err := manager.wslSpec(meta)
	if err != nil {
		spec, err = manager.wslLegacySpec(meta)
		if err != nil {
			return unresolved()
		}
	}
	// Block a delayed runner before sending the canonical guest cancellation.
	// An existing regular-file runner claim simply means it won admission.
	if _, err = fenceUnclaimedRunner(meta, dir, true); err != nil {
		return unresolved()
	}
	// Persist host intent even before the guest directory exists.
	if err = durableJobMarker(dir, cancellationFile, true); err != nil {
		return unresolved()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	snapshot, err := wslhost.Cancel(ctx, spec)
	cancel()
	if err == nil && snapshot.Confirmed {
		if err = publishWSLTerminal(meta, dir, wslTerminalStatus(meta, snapshot)); err != nil {
			return unresolved()
		}
	}
	if out, ok := terminal(); ok {
		return out, nil
	}
	return unresolved()
}

// retireWSLJobs closes durable structured jobs before the authority mount
// disappears, including jobs left behind by a prior connector process.
// An unreadable spool is unresolved, never evidence of process termination.
func (manager *jobManager) retireWSLJobs() error {
	if manager == nil || manager.wsl == nil {
		return nil
	}
	manager.admissionMu.Lock()
	defer manager.admissionMu.Unlock()
	entries, err := os.ReadDir(manager.stateDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = journal.ValidatePrivateDirectory(manager.stateDir); err != nil {
		return err
	}
	var unresolved error
	for _, entry := range entries {
		if !validJobID(entry.Name()) {
			continue
		}
		dir := filepath.Join(manager.stateDir, entry.Name())
		if err = journal.ValidatePrivateDirectory(dir); err != nil {
			unresolved = errors.Join(unresolved, err)
			continue
		}
		meta, err := readJSONMeta(filepath.Join(dir, "meta.json"))
		if err != nil || meta.ID != entry.Name() || meta.Backend != "wsl" {
			unresolved = errors.Join(unresolved, errors.New("unresolved WSL job spool identity: "+entry.Name()), err)
			continue
		}
		if _, err = manager.cancelWSL(meta, dir); err != nil {
			unresolved = errors.Join(unresolved, errors.New("WSL job retirement: "+entry.Name()), err)
		}
	}
	return unresolved
}
