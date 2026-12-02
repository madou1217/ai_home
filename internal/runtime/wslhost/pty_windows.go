//go:build windows

package wslhost

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/runtime/pty"
	"golang.org/x/sys/windows"
)

type guestPTYRequest struct {
	Fingerprint    string   "json:\"fingerprint\""
	Root           string   "json:\"root\""
	WorkspaceID    string   "json:\"workspace_id\""
	Cwd            string   "json:\"cwd\""
	Executable     string   "json:\"executable\""
	Args           []string "json:\"args\""
	Rows           int      "json:\"rows\""
	Cols           int      "json:\"cols\""
	TimeoutSeconds int      "json:\"timeout_seconds\""
}

type ptyFingerprintPayload struct {
	Version           int
	Distribution      string
	ID                string
	StateRoot         string
	WorkspaceRoot     string
	DrvFSRoot         string
	WorkspaceID       string
	WindowsRoot       string
	WindowsState      string
	StateDirLinux     string
	WindowsCwd        string
	Cwd               string
	AuthorityIdentity string
	Executable        string
	Args              []string
	TimeoutMS         int
	Rows              uint16
	Cols              uint16
}

type guestPTYManagement struct {
	Action      string          "json:\"action\""
	Base        string          "json:\"base\""
	ID          string          "json:\"id\""
	Fingerprint string          "json:\"fingerprint\""
	Request     guestPTYRequest "json:\"request,omitempty\""
}

const ptySupervisorBaseName = "pty-supervisor-v1"

//go:embed pty_supervisor_guest.py
var ptySupervisorGuestSource string

var encodedPTYGuest = sync.OnceValues(func() (string, error) { return encodeGuestSource(ptySupervisorGuestSource) })

func validPTYExecutionSpec(s PTYExecutionSpec) error {
	id, err := uuid.Parse(s.ID)
	if err != nil || id == uuid.Nil || id.String() != s.ID ||
		strings.TrimSpace(s.Distribution) == "" ||
		!path.IsAbs(s.StateRoot) || path.Clean(s.StateRoot) != s.StateRoot ||
		!path.IsAbs(s.WorkspaceRoot) || path.Clean(s.WorkspaceRoot) != s.WorkspaceRoot ||
		!path.IsAbs(s.DrvFSRoot) || path.Clean(s.DrvFSRoot) != s.DrvFSRoot ||
		!path.IsAbs(s.StateDirLinux) || path.Clean(s.StateDirLinux) != s.StateDirLinux ||
		!filepath.IsAbs(s.WindowsRoot) || filepath.Clean(s.WindowsRoot) != s.WindowsRoot ||
		!filepath.IsAbs(s.WindowsState) || filepath.Clean(s.WindowsState) != s.WindowsState ||
		!filepath.IsAbs(s.WindowsCwd) || filepath.Clean(s.WindowsCwd) != s.WindowsCwd ||
		strings.ContainsAny(s.WindowsRoot+s.WindowsState+s.WindowsCwd, "\x00\r\n") || s.WorkspaceID == "" ||
		s.AuthorityIdentity == "" || s.Executable == "" ||
		strings.ContainsAny(s.Executable, "/\\ ") || strings.ContainsRune(s.Executable, 0) ||
		strings.ContainsAny(s.Distribution, "\r\n") || strings.ContainsRune(s.Distribution, 0) ||
		len(s.Args) > 256 || s.Rows < 1 || s.Rows > 200 || s.Cols < 2 || s.Cols > 500 ||
		s.TimeoutMS < 0 || s.TimeoutMS > int((2*time.Hour).Milliseconds()) {
		return errors.New("invalid WSL PTY execution specification")
	}
	size := len(s.Executable)
	for _, arg := range s.Args {
		if strings.ContainsRune(arg, 0) {
			return errors.New("invalid WSL PTY argv")
		}
		size += len(arg)
	}
	if size > 64*1024 {
		return errors.New("WSL PTY argv exceeds limit")
	}
	if path.Dir(s.WorkspaceRoot) != s.StateRoot || !strings.HasPrefix(path.Base(s.WorkspaceRoot), "mount-") {
		return errors.New("WSL PTY requires the current private authority FUSE mount")
	}
	return nil
}

func preparePTYExecution(ctx context.Context, s PTYExecutionSpec) (string, guestPTYRequest, error) {
	if ctx == nil {
		return "", guestPTYRequest{}, errors.New("WSL PTY requires context")
	}
	if err := validPTYExecutionSpec(s); err != nil {
		return "", guestPTYRequest{}, err
	}
	stateRoot, err := Prepare(ctx, s.Distribution)
	if err != nil || stateRoot != s.StateRoot {
		return "", guestPTYRequest{}, errors.New("WSL private ext4 supervisor state changed")
	}
	info, err := InspectWorkspace(ctx, s.Distribution, s.WindowsRoot, s.WindowsState)
	if err != nil || !info.ExecutionBoundaryReady || !info.PTYReady || !info.DrvFSVerified ||
		!info.WorkspaceBindProbe || info.WorkspaceRootLinux != s.DrvFSRoot ||
		info.StateDirLinux != s.StateDirLinux {
		return "", guestPTYRequest{}, errors.New("WSL PTY execution boundary or DrvFS mapping is not ready")
	}
	mapped, err := MapWindowsPath(ctx, s.Distribution, s.WindowsCwd)
	if err != nil || !path.IsAbs(mapped) || path.Clean(mapped) != mapped {
		return "", guestPTYRequest{}, errors.New("WSL PTY working directory mapping failed")
	}
	root := strings.TrimSuffix(s.DrvFSRoot, "/")
	relative := ""
	switch {
	case mapped == root:
		relative = "."
	case strings.HasPrefix(mapped, root+"/"):
		relative = strings.TrimPrefix(mapped, root+"/")
	default:
		return "", guestPTYRequest{}, errors.New("WSL PTY working directory is outside the enrolled workspace")
	}
	cwd := path.Join(s.WorkspaceRoot, relative)
	if cwd != s.WorkspaceRoot && !strings.HasPrefix(cwd, s.WorkspaceRoot+"/") {
		return "", guestPTYRequest{}, errors.New("WSL PTY working directory escaped the authority mount")
	}
	executable, err := ResolveExecutable(ctx, s.Distribution, s.Executable)
	if err != nil {
		return "", guestPTYRequest{}, errors.New("WSL PTY executable is not trusted")
	}
	timeout := s.TimeoutMS
	if timeout == 0 {
		timeout = int((30 * time.Minute).Milliseconds())
	}
	timeoutSeconds := (timeout + 999) / 1000
	if timeoutSeconds < 1 {
		timeoutSeconds = 1
	}
	payload := ptyFingerprintPayload{
		Version: 1, Distribution: s.Distribution, ID: s.ID,
		StateRoot: s.StateRoot, WorkspaceRoot: s.WorkspaceRoot, DrvFSRoot: s.DrvFSRoot,
		WorkspaceID: s.WorkspaceID, WindowsRoot: s.WindowsRoot, WindowsState: s.WindowsState,
		StateDirLinux: s.StateDirLinux, WindowsCwd: s.WindowsCwd, Cwd: cwd,
		AuthorityIdentity: s.AuthorityIdentity, Executable: executable,
		Args: append([]string(nil), s.Args...), TimeoutMS: timeout,
		Rows: s.Rows, Cols: s.Cols,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", guestPTYRequest{}, err
	}
	sum := sha256.Sum256(raw)
	fingerprint := hex.EncodeToString(sum[:])
	request := guestPTYRequest{
		Fingerprint: fingerprint, Root: s.WorkspaceRoot, WorkspaceID: s.WorkspaceID,
		Cwd: path.Join("/workspace", relative), Executable: executable, Args: append([]string{}, s.Args...),
		Rows: int(s.Rows), Cols: int(s.Cols), TimeoutSeconds: timeoutSeconds,
	}
	return fingerprint, request, nil
}

func ptyGuestCall(ctx context.Context, s PTYExecutionSpec, input guestPTYManagement) ([]byte, error) {
	raw, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	script, err := encodedPTYGuest()
	if err != nil {
		return nil, err
	}
	return runInputTimeout(ctx, raw, 15*time.Second,
		"--distribution", s.Distribution, "--exec", "/usr/bin/python3", "-I", "-S", "-c", script)
}

type ptyManagementResult struct {
	State       string "json:\"state\""
	Fingerprint string "json:\"fingerprint\""
}

func parsePTYManagement(raw []byte) (string, error) {
	var result ptyManagementResult
	if json.Unmarshal(raw, &result) != nil || result.State == "" {
		return "", ErrInvalidOutput
	}
	return result.State, nil
}

func preparePTY(ctx context.Context, s PTYExecutionSpec) (string, string, error) {
	fingerprint, request, err := preparePTYExecution(ctx, s)
	if err != nil {
		return "", "", err
	}
	base := path.Join(s.StateRoot, ptySupervisorBaseName)
	raw, err := ptyGuestCall(ctx, s, guestPTYManagement{
		Action: "prepare", Base: base, ID: s.ID, Fingerprint: fingerprint, Request: request,
	})
	if err != nil {
		return "", "", err
	}
	state, err := parsePTYManagement(raw)
	if err != nil || state != "prepared" {
		return "", "", errors.New("WSL PTY identity already dispatched or unresolved")
	}
	return fingerprint, base, nil
}

func snapshotPTY(ctx context.Context, s PTYExecutionSpec, fingerprint string) (PTYSnapshot, error) {
	var out PTYSnapshot
	base := path.Join(s.StateRoot, ptySupervisorBaseName)
	raw, err := ptyGuestCall(ctx, s, guestPTYManagement{
		Action: "snapshot", Base: base, ID: s.ID, Fingerprint: fingerprint,
	})
	if err != nil {
		return out, err
	}
	// Require the version and all proof flags to be present, not their Go
	// zero values. A malformed terminal receipt must never release ownership.
	var wire struct {
		Version        int    `json:"version"`
		Confirmed      *bool  `json:"confirmed"`
		NoLaunch       *bool  `json:"no_launch"`
		OutputComplete *bool  `json:"output_complete"`
		ExitCode       *int   `json:"exit_code"`
		PID            *int   `json:"pid"`
		StartedAt      *int64 `json:"started_at"`
		EndedAt        *int64 `json:"ended_at"`
	}
	if json.Unmarshal(raw, &wire) != nil || wire.Version != 1 || wire.Confirmed == nil || wire.NoLaunch == nil || wire.OutputComplete == nil || wire.ExitCode == nil || wire.PID == nil || wire.StartedAt == nil || wire.EndedAt == nil ||
		json.Unmarshal(raw, &out) != nil || !validPTYFingerprint(fingerprint) || out.Fingerprint != fingerprint ||
		out.StartedAt < 0 || out.EndedAt < 0 {
		return PTYSnapshot{}, ErrInvalidOutput
	}
	switch out.State {
	case "prepared", "starting", "running":
		if out.RecoveryProof != "" || out.Confirmed || out.NoLaunch || out.EndedAt != 0 || out.ExitCode != -1 ||
			(out.State == "prepared" && (out.StartedAt != 0 || out.PID != 0)) ||
			(out.State == "starting" && (out.StartedAt <= 0 || out.PID != 0)) ||
			(out.State == "running" && (out.StartedAt <= 0 || out.PID <= 1)) {
			return PTYSnapshot{}, ErrInvalidOutput
		}
	case "exited", "interrupted", "timed_out", "failed":
		if out.RecoveryProof != "" {
			validProof := out.RecoveryProof == "kernel-restarted" || out.RecoveryProof == "never-dispatched" || out.RecoveryProof == "launcher-retired" || out.RecoveryProof == "sandbox-not-admitted"
			if !validProof || (out.NoLaunch && (out.State != "interrupted" || (out.RecoveryProof == "launcher-retired" || out.RecoveryProof == "sandbox-not-admitted"))) ||
				(!out.NoLaunch && (out.State != "failed" || out.OutputComplete || out.RecoveryProof == "never-dispatched")) {
				return PTYSnapshot{}, ErrInvalidOutput
			}
		}
		if !out.Confirmed || out.PID < 0 || out.EndedAt <= 0 || out.EndedAt < out.StartedAt ||
			(!out.NoLaunch && (out.StartedAt <= 0 ||
				(out.PID <= 1 && !(out.PID == 0 && out.RecoveryProof != "")))) ||
			(out.NoLaunch && (out.PID != 0 || out.State == "exited" || out.State == "timed_out" || !out.OutputComplete)) ||
			(out.State == "exited" && (out.ExitCode < 0 || out.ExitCode > 255)) ||
			(out.State != "exited" && out.ExitCode != -1) {
			return PTYSnapshot{}, ErrInvalidOutput
		}
	default:
		return PTYSnapshot{}, ErrInvalidOutput
	}
	out.ID, out.Fingerprint = s.ID, fingerprint
	return out, nil
}

// SnapshotPTY returns only a fingerprint-bound guest receipt. A missing or
// stale receipt is never interpreted as process termination.
func SnapshotPTY(ctx context.Context, s PTYExecutionSpec) (PTYSnapshot, error) {
	fingerprint, _, err := preparePTYExecution(ctx, s)
	if err != nil {
		return PTYSnapshot{}, err
	}
	return snapshotPTY(ctx, s, fingerprint)
}

func cancelPTYByFingerprint(ctx context.Context, s PTYExecutionSpec, fingerprint string) (PTYSnapshot, error) {
	if ctx == nil || fingerprint == "" {
		return PTYSnapshot{}, errors.New("WSL PTY cancellation requires identity and context")
	}
	base := path.Join(s.StateRoot, ptySupervisorBaseName)
	raw, err := ptyGuestCall(ctx, s, guestPTYManagement{
		Action: "cancel", Base: base, ID: s.ID, Fingerprint: fingerprint,
	})
	if err != nil {
		return PTYSnapshot{}, err
	}
	state, err := parsePTYManagement(raw)
	if err != nil {
		return PTYSnapshot{}, err
	}
	if state != "requested" {
		snap, snapErr := snapshotPTY(ctx, s, fingerprint)
		if snapErr != nil {
			return PTYSnapshot{}, snapErr
		}
		if snap.Confirmed {
			return confirmPTYBridge(s.ID, snap)
		}
	}
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		snap, snapErr := snapshotPTY(ctx, s, fingerprint)
		if snapErr == nil && snap.Confirmed {
			return confirmPTYBridge(s.ID, snap)
		}
		select {
		case <-ctx.Done():
			return PTYSnapshot{}, errors.Join(pty.ErrTerminationUnconfirmed, ctx.Err(), snapErr)
		case <-ticker.C:
		}
	}
}

var pendingPTYBridges sync.Map // map[terminal UUID]pty.Session

// Both the direct cancellation and restart reconciliation must prove that
// a retained Windows bridge has exited before acknowledging the guest receipt.
func confirmPTYBridge(id string, snap PTYSnapshot) (PTYSnapshot, error) {
	if !snap.Confirmed || snap.ID != id {
		return PTYSnapshot{}, pty.ErrTerminationUnconfirmed
	}
	if bridge, ok := pendingPTYBridges.Load(id); ok {
		if err := reapPTYBridge(bridge.(pty.Session)); err != nil {
			return PTYSnapshot{}, errors.Join(pty.ErrTerminationUnconfirmed, err)
		}
		pendingPTYBridges.Delete(id)
	}
	return snap, nil
}

// CancelPTYByID cancels a persisted WSL PTY using its immutable guest
// identity. It deliberately does not need the original cwd to still exist,
// which makes cleanup possible after a failed launch or workspace rename.
func CancelPTYByID(ctx context.Context, distribution, stateRoot, id string) (PTYSnapshot, error) {
	var out PTYSnapshot
	parsed, err := uuid.Parse(id)
	if ctx == nil || strings.TrimSpace(distribution) == "" || strings.ContainsAny(distribution, "\x00\r\n") ||
		!path.IsAbs(stateRoot) || path.Clean(stateRoot) != stateRoot || strings.ContainsRune(stateRoot, 0) ||
		err != nil || parsed == uuid.Nil || parsed.String() != id {
		return out, errors.New("invalid WSL PTY cancellation identity")
	}
	base := path.Join(stateRoot, ptySupervisorBaseName)
	raw, err := ptyGuestCall(ctx, PTYExecutionSpec{Distribution: distribution}, guestPTYManagement{
		Action: "cancel-by-id", Base: base, ID: id,
	})
	if err != nil {
		return out, err
	}
	var result ptyManagementResult
	if json.Unmarshal(raw, &result) != nil || result.State == "" {
		return out, ErrInvalidOutput
	}
	if result.State == "absent" && result.Fingerprint == "" {
		if bridge, ok := pendingPTYBridges.Load(id); ok {
			if reapErr := reapPTYBridge(bridge.(pty.Session)); reapErr != nil {
				return out, errors.Join(pty.ErrTerminationUnconfirmed, reapErr)
			}
			pendingPTYBridges.Delete(id)
		}
		return out, ErrPTYStateNotFound
	}
	if !validPTYFingerprint(result.Fingerprint) {
		return out, ErrInvalidOutput
	}
	spec := PTYExecutionSpec{Distribution: distribution, StateRoot: stateRoot, ID: id}
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		snap, snapErr := snapshotPTY(ctx, spec, result.Fingerprint)
		if snapErr == nil && snap.Confirmed {
			return confirmPTYBridge(id, snap)
		}
		select {
		case <-ctx.Done():
			return PTYSnapshot{}, errors.Join(pty.ErrTerminationUnconfirmed, ctx.Err(), snapErr)
		case <-ticker.C:
		}
	}
}

func validPTYFingerprint(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, c := range value {
		if !(c >= '0' && c <= '9') && !(c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// CancelPTY writes a guest-side cancellation intent and waits for the
// namespace-init pidfd and bwrap launcher receipt. Closing wsl.exe alone is
// deliberately not accepted as proof that the Linux process family exited.
func CancelPTY(ctx context.Context, s PTYExecutionSpec) (PTYSnapshot, error) {
	fingerprint, _, err := preparePTYExecution(ctx, s)
	if err != nil {
		return PTYSnapshot{}, err
	}
	return cancelPTYByFingerprint(ctx, s, fingerprint)
}

type wslPTYExitCode int

func (e wslPTYExitCode) Error() string { return fmt.Sprintf("WSL PTY exited with code %d", int(e)) }
func (e wslPTYExitCode) ExitCode() int { return int(e) }

type wslPTYProcess struct {
	session     pty.Session
	spec        PTYExecutionSpec
	fingerprint string
	guestPID    int
	waitOnce    sync.Once
	waitErr     error
}

func (s *wslPTYProcess) Read(b []byte) (int, error)  { return s.session.Read(b) }
func (s *wslPTYProcess) Write(b []byte) (int, error) { return s.session.Write(b) }
func (s *wslPTYProcess) Resize(size pty.Size) error  { return s.session.Resize(size) }
func (s *wslPTYProcess) Close() error                { return s.session.Close() }

func (s *wslPTYProcess) ProcessID() int { return s.guestPID }

func (s *wslPTYProcess) Kill() error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	snap, err := cancelPTYByFingerprint(ctx, s.spec, s.fingerprint)
	if err != nil || !snap.Confirmed {
		return errors.Join(pty.ErrTerminationUnconfirmed, err)
	}
	// The guest PID namespace has already been confirmed dead. Now terminate
	// only the Windows wsl.exe bridge family and let its Job Object prove the
	// host-side handles have drained.
	if killer, ok := s.session.(interface{ Kill() error }); ok {
		return killer.Kill()
	}
	return nil
}

func (s *wslPTYProcess) Wait() error {
	s.waitOnce.Do(func() {
		hostErr := s.session.Wait()
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		snap, err := snapshotPTY(ctx, s.spec, s.fingerprint)
		if err != nil || !snap.Confirmed || errors.Is(hostErr, pty.ErrTerminationUnconfirmed) {
			s.waitErr = errors.Join(pty.ErrTerminationUnconfirmed, hostErr, err)
			return
		}
		if !snap.OutputComplete || errors.Is(hostErr, pty.ErrOutputIncomplete) {
			s.waitErr = errors.Join(pty.ErrOutputIncomplete, hostErr)
			return
		}
		switch snap.State {
		case "exited":
			if snap.ExitCode == 0 {
				s.waitErr = nil
			} else {
				s.waitErr = wslPTYExitCode(snap.ExitCode)
			}
		case "interrupted", "timed_out", "failed":
			s.waitErr = pty.ErrOutputIncomplete
		default:
			s.waitErr = pty.ErrTerminationUnconfirmed
		}
	})
	return s.waitErr
}

// reapPTYBridge closes the ConPTY after the guest supervisor has confirmed
// termination, then waits for the Windows wsl.exe process handle to be reaped.
// A non-zero wsl.exe exit code is not itself a cleanup failure: the guest
// supervisor's fingerprint-bound receipt is the authority for Linux status.
func reapPTYBridge(session pty.Session) error {
	if session == nil {
		return nil
	}
	_ = session.Close()
	done := make(chan error, 1)
	go func() { done <- session.Wait() }()
	wait := func(duration time.Duration) (error, bool) {
		timer := time.NewTimer(duration)
		defer timer.Stop()
		select {
		case err := <-done:
			if errors.Is(err, pty.ErrTerminationUnconfirmed) {
				return err, true
			}
			return nil, true
		case <-timer.C:
			return pty.ErrTerminationUnconfirmed, false
		}
	}
	if err, finished := wait(15 * time.Second); finished {
		return err
	}
	if killer, ok := session.(interface{ Kill() error }); ok {
		_ = killer.Kill()
	}
	if err, finished := wait(5 * time.Second); finished {
		return err
	}
	return pty.ErrTerminationUnconfirmed
}

// StartPTY creates an isolated Linux PTY behind Windows ConPTY. The guest
// supervisor owns the Linux PID namespace and writes its own termination
// receipt; the Windows Job Object only accounts for the wsl.exe bridge.
func StartPTY(ctx context.Context, spec PTYExecutionSpec) (pty.Session, error) {
	if ctx == nil {
		return nil, errors.New("WSL PTY requires context")
	}
	fingerprint, base, err := preparePTY(ctx, spec)
	if err != nil {
		return nil, err
	}
	cleanupPrepared := func() error {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cleanupCancel()
		_, cleanupErr := cancelPTYByFingerprint(cleanupCtx, spec, fingerprint)
		return cleanupErr
	}
	executable, err := wslExecutable()
	if err != nil {
		return nil, errors.Join(err, cleanupPrepared())
	}
	windowsDir, err := windows.GetWindowsDirectory()
	if err != nil {
		return nil, errors.Join(err, cleanupPrepared())
	}
	script, err := encodedPTYGuest()
	if err != nil {
		return nil, errors.Join(err, cleanupPrepared())
	}
	args := []string{
		"--distribution", spec.Distribution, "--exec", "/usr/bin/python3", "-I", "-S",
		"-c", script, "run-pty", base, spec.ID, fingerprint,
	}
	if err = validateWSLCommandLine(executable, args); err != nil {
		return nil, errors.Join(err, cleanupPrepared())
	}
	starter := pty.NewNativeStarter()
	session, err := starter.Start(ctx, pty.Spec{
		Path: executable, Args: args,
		Env: []string{"SystemRoot=" + windowsDir, "WINDIR=" + windowsDir,
			"PATH=" + filepath.Join(windowsDir, "System32"),
			"TEMP=" + os.TempDir(), "TMP=" + os.TempDir()},
		Dir: windowsDir, Size: pty.Size{Rows: spec.Rows, Cols: spec.Cols},
	})
	if err != nil {
		return nil, errors.Join(err, cleanupPrepared())
	}

	process := &wslPTYProcess{session: session, spec: spec, fingerprint: fingerprint}
	readyCtx, readyCancel := context.WithTimeout(ctx, 30*time.Second)
	defer readyCancel()
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for {
		snap, snapErr := snapshotPTY(readyCtx, spec, fingerprint)
		if snapErr == nil {
			if snap.PID > 1 {
				process.guestPID = snap.PID
			}
			if snap.Confirmed {
				if snap.NoLaunch {
					reapErr := reapPTYBridge(session)
					if reapErr != nil {
						pendingPTYBridges.Store(spec.ID, session)
					}
					return nil, errors.Join(pty.ErrTerminationUnconfirmed, errors.New("WSL PTY launch was rejected before process creation"), reapErr)
				}
				return process, nil
			}
			if snap.State == "running" {
				return process, nil
			}
		}
		select {
		case <-readyCtx.Done():
			cleanupErr := cleanupPrepared()
			reapErr := reapPTYBridge(session)
			if reapErr != nil {
				pendingPTYBridges.Store(spec.ID, session)
			}
			return nil, errors.Join(pty.ErrTerminationUnconfirmed, readyCtx.Err(), snapErr, cleanupErr, reapErr)
		case <-ticker.C:
		}
	}
}
