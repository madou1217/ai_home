//go:build windows

package wslhost

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const prepareSupervisorScript = `set -eu
uid=$(/usr/bin/id -u)
home=${HOME:?}
[ -d "$home" ] && [ ! -L "$home" ] || exit 71
home=$(/usr/bin/realpath -e -- "$home")
fs=$(/usr/bin/stat -f -c %T -- "$home")
case "$fs" in ext2/ext3|ext2|ext3|ext4) ;; *) exit 72;; esac
for p in "$home/.local" "$home/.local/state" "$home/.local/state/aih-wsl-supervisor-v3"; do
  [ ! -L "$p" ] || exit 73
  if [ ! -e "$p" ]; then /usr/bin/mkdir -- "$p"; fi
  [ -d "$p" ] || exit 74
  [ "$(/usr/bin/stat -c %u -- "$p")" = "$uid" ] || exit 75
done
base="$home/.local/state/aih-wsl-supervisor-v3"
/usr/bin/chmod 700 -- "$base"
[ "$(/usr/bin/stat -c %a -- "$base")" = 700 ] || exit 76
[ "$(/usr/bin/stat -f -c %T -- "$base")" = "$fs" ] || exit 77
/usr/bin/sync -f "$base"
# Keep the shared supervisor root stable for the independent PTY v1
# controller; isolate the v4 non-interactive execution protocol below it.
execbase="$base/execution-v4"
[ ! -L "$execbase" ] || exit 78
if [ ! -e "$execbase" ]; then /usr/bin/mkdir -- "$execbase"; fi
[ -d "$execbase" ] || exit 79
[ "$(/usr/bin/stat -c %u -- "$execbase")" = "$uid" ] || exit 80
/usr/bin/chmod 700 -- "$execbase"
[ "$(/usr/bin/stat -c %a -- "$execbase")" = 700 ] || exit 81
[ "$(/usr/bin/stat -f -c %T -- "$execbase")" = "$fs" ] || exit 82
[ "$(/usr/bin/stat -c %d -- "$execbase")" = "$(/usr/bin/stat -c %d -- "$base")" ] || exit 83
/usr/bin/sync -f "$execbase"
/usr/bin/sync -f "$base"
printf '%s\n' "$base"
`

//go:embed supervisor_guest.py
var guestSupervisorSource string

var encodedExecutionGuest = sync.OnceValues(func() (string, error) { return encodeGuestSource(guestSupervisorSource) })

// Versioned state prevents older shell supervisor receipts from being trusted.
const (
	guestProtocolVersion       = 4
	guestLegacyProtocolVersion = 3
)

type guestRequest struct {
	Action          string   `json:"action"`
	ProtocolVersion int      `json:"protocol_version"`
	Base            string   `json:"base"`
	ID              string   `json:"id"`
	Fingerprint     string   `json:"fingerprint"`
	Root            string   `json:"root,omitempty"`
	WorkspaceID     string   `json:"workspace_id,omitempty"`
	Cwd             string   `json:"cwd,omitempty"`
	Executable      string   `json:"executable,omitempty"`
	Args            []string `json:"args"`
	TimeoutSeconds  int      `json:"timeout_seconds,omitempty"`
	StdoutOffset    int64    `json:"stdout_offset"`
	StderrOffset    int64    `json:"stderr_offset"`
	Limit           int      `json:"limit,omitempty"`
}

func guestCall(ctx context.Context, spec ExecutionSpec, request guestRequest) ([]byte, error) {
	request.ProtocolVersion = spec.ProtocolVersion
	if spec.ProtocolVersion == guestLegacyProtocolVersion {
		request.Base = spec.StateRoot
	} else {
		request.Base = path.Join(spec.StateRoot, "execution-v4")
	}
	request.ID = spec.ID
	request.Fingerprint = spec.Fingerprint
	raw, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	script, err := encodedExecutionGuest()
	if err != nil {
		return nil, err
	}
	return runInput(ctx, raw, "--distribution", spec.Distribution, "--exec", "/usr/bin/python3", "-I", "-S", "-c", script)
}

func validateExecutionSpec(spec ExecutionSpec) error {
	if spec.ProtocolVersion != guestProtocolVersion && spec.ProtocolVersion != guestLegacyProtocolVersion {
		return errors.New("unsupported WSL execution protocol version")
	}
	if spec.ProtocolVersion == guestLegacyProtocolVersion &&
		(path.Clean(spec.StateRoot) != spec.StateRoot || !strings.HasSuffix(spec.StateRoot, "/.local/state/aih-wsl-supervisor-v3")) {
		return errors.New("invalid legacy WSL supervisor state root")
	}
	if strings.TrimSpace(spec.Distribution) == "" || !validGuestJobID(spec.ID) || len(spec.Fingerprint) != 64 || strings.ToLower(spec.Fingerprint) != spec.Fingerprint || spec.AuthorityIdentity == "" {
		return ErrInvalidOutput
	}
	expected, err := ExecutionFingerprint(spec, spec.AuthorityIdentity)
	if err != nil || expected != spec.Fingerprint {
		return errors.New("WSL execution fingerprint mismatch")
	}
	if spec.StateRoot == "" || !linuxAbsolute(spec.StateRoot) || spec.WorkspaceRoot == "" || !linuxAbsolute(spec.WorkspaceRoot) || spec.WorkspaceRoot == spec.StateRoot || !linuxWithin(spec.StateRoot, spec.WorkspaceRoot) || spec.DrvFSRoot == "" || !linuxAbsolute(spec.DrvFSRoot) || spec.WorkspaceID == "" || spec.Cwd == "" || !linuxAbsolute(spec.Cwd) || !linuxWithin(spec.WorkspaceRoot, spec.Cwd) || spec.StateDirLinux == "" || !linuxAbsolute(spec.StateDirLinux) || !linuxDisjoint(spec.StateDirLinux, spec.DrvFSRoot) || spec.WindowsRoot == "" || spec.WindowsState == "" || spec.WindowsCwd == "" || !filepath.IsAbs(spec.WindowsRoot) || !filepath.IsAbs(spec.WindowsState) || !filepath.IsAbs(spec.WindowsCwd) || strings.ContainsAny(spec.WindowsRoot+spec.WindowsState+spec.WindowsCwd, "\x00\r\n") {
		return errors.New("invalid WSL workspace or supervisor path")
	}
	if spec.Executable == "" || (!strings.HasPrefix(spec.Executable, "/usr/bin/") && !strings.HasPrefix(spec.Executable, "/usr/sbin/")) || strings.ContainsAny(spec.Executable, "\x00\r\n|") {
		return errors.New("invalid trusted WSL executable")
	}
	if len(spec.Args) > 256 || spec.TimeoutMS < 0 || spec.TimeoutMS > 24*60*60*1000 {
		return ErrInvalidOutput
	}
	size := len(spec.Executable)
	for _, arg := range spec.Args {
		if strings.ContainsRune(arg, 0) {
			return ErrInvalidOutput
		}
		size += len(arg)
	}
	if size > 64*1024 {
		return ErrInvalidOutput
	}
	return nil
}

func validGuestJobID(id string) bool {
	if !strings.HasPrefix(id, "job-") || len(id) != 36 {
		return false
	}
	for _, c := range id[4:] {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func Prepare(ctx context.Context, distribution string) (string, error) {
	distributions, err := List(ctx)
	if err != nil {
		return "", err
	}
	found := false
	for _, item := range distributions {
		if item.Name == distribution && item.Version == 2 {
			found = true
			break
		}
	}
	if !found {
		return "", errors.New("WSL supervisor requires an installed WSL2 distribution")
	}
	raw, err := run(ctx, "--distribution", distribution, "--exec", "/bin/sh", "-c", prepareSupervisorScript)
	if err != nil {
		return "", err
	}
	root := strings.TrimRight(decodeOutput(raw), "\r\n")
	if !linuxAbsolute(root) || !strings.HasSuffix(root, "/.local/state/aih-wsl-supervisor-v3") {
		return "", ErrInvalidOutput
	}
	return root, nil
}

func Start(ctx context.Context, spec ExecutionSpec) (StartResult, error) {
	if spec.ProtocolVersion != guestProtocolVersion {
		return StartResult{}, errors.New("legacy WSL execution protocol cannot start new jobs")
	}
	if err := validateExecutionSpec(spec); err != nil {
		return StartResult{}, err
	}
	root, err := Prepare(ctx, spec.Distribution)
	if err != nil {
		return StartResult{}, err
	}
	if root != spec.StateRoot {
		return StartResult{}, errors.New("WSL supervisor state root changed")
	}
	info, err := InspectWorkspace(ctx, spec.Distribution, spec.WindowsRoot, spec.WindowsState)
	if err != nil {
		return StartResult{}, err
	}
	if !info.ExecutionReady || !info.ExecutionBoundaryReady || !info.DrvFSVerified || !info.WorkspaceBindProbe || info.WorkspaceRootLinux != spec.DrvFSRoot || info.StateDirLinux != spec.StateDirLinux {
		return StartResult{}, errors.New("WSL execution preflight changed")
	}
	if !info.ExecutionBoundaryReady {
		return StartResult{}, errors.New("WSL authority execution boundary is not ready")
	}
	mappedCwd, err := MapWindowsPath(ctx, spec.Distribution, spec.WindowsCwd)
	if err != nil || !linuxWithin(spec.DrvFSRoot, mappedCwd) {
		return StartResult{}, errors.New("WSL working directory mapping changed")
	}
	relative := strings.TrimPrefix(mappedCwd, strings.TrimSuffix(spec.DrvFSRoot, "/"))
	expectedCwd := path.Join(spec.WorkspaceRoot, relative)
	if expectedCwd != spec.Cwd {
		return StartResult{}, errors.New("WSL authority mount cwd identity changed")
	}
	resolved, err := ResolveExecutable(ctx, spec.Distribution, path.Base(spec.Executable))
	if err != nil || resolved != spec.Executable {
		return StartResult{}, errors.New("WSL executable identity changed")
	}
	seconds := (spec.TimeoutMS + 999) / 1000
	if seconds < 1 {
		seconds = 1
	}
	sandboxCwd := "/workspace"
	if spec.Cwd != spec.WorkspaceRoot {
		sandboxCwd = path.Join(sandboxCwd, strings.TrimPrefix(spec.Cwd, strings.TrimSuffix(spec.WorkspaceRoot, "/")+"/"))
	}
	raw, err := guestCall(ctx, spec, guestRequest{Action: "start", Root: spec.WorkspaceRoot, WorkspaceID: spec.WorkspaceID, Cwd: sandboxCwd, Executable: spec.Executable, Args: append([]string{}, spec.Args...), TimeoutSeconds: seconds})
	if err != nil {
		return StartResult{}, err
	}
	var reply struct {
		State string `json:"state"`
	}
	if json.Unmarshal(raw, &reply) != nil || (reply.State != "started" && reply.State != "existing") {
		return StartResult{}, ErrInvalidOutput
	}
	return StartResult{ID: spec.ID, Fingerprint: spec.Fingerprint, State: reply.State}, nil
}

func Snapshot(ctx context.Context, spec ExecutionSpec, stdoutOffset, stderrOffset int64, limit int) (ExecutionSnapshot, error) {
	if err := validateExecutionSpec(spec); err != nil {
		return ExecutionSnapshot{}, err
	}
	if stdoutOffset < 0 || stderrOffset < 0 || limit < 1 || limit > 256*1024 {
		return ExecutionSnapshot{}, ErrInvalidOutput
	}
	raw, err := guestCall(ctx, spec, guestRequest{Action: "snapshot", StdoutOffset: stdoutOffset, StderrOffset: stderrOffset, Limit: limit})
	if err != nil {
		return ExecutionSnapshot{}, err
	}
	return parseSupervisorSnapshot(raw, spec, stdoutOffset, stderrOffset, limit)
}

type guestSnapshot struct {
	Version     int    `json:"version"`
	Fingerprint string `json:"fingerprint"`
	State       string `json:"state"`
	ExitCode    *int   `json:"exit_code"`
	StartedAt   *int64 `json:"started_at"`
	EndedAt     *int64 `json:"ended_at"`
	Confirmed   *bool  `json:"confirmed"`
	Truncated   *bool  `json:"truncated"`
	Stdout      []byte `json:"stdout"`
	Stderr      []byte `json:"stderr"`
	StdoutSize  *int64 `json:"stdout_size"`
	StderrSize  *int64 `json:"stderr_size"`
	StdoutNext  *int64 `json:"stdout_next"`
	StderrNext  *int64 `json:"stderr_next"`
}

func parseSupervisorSnapshot(raw []byte, spec ExecutionSpec, stdoutOffset, stderrOffset int64, limit int) (ExecutionSnapshot, error) {
	var out ExecutionSnapshot
	var reply guestSnapshot
	if json.Unmarshal(raw, &reply) != nil || reply.Version != spec.ProtocolVersion || reply.Fingerprint != spec.Fingerprint || reply.Confirmed == nil || reply.Truncated == nil || reply.ExitCode == nil || reply.StartedAt == nil || reply.EndedAt == nil || reply.StdoutSize == nil || reply.StderrSize == nil || reply.StdoutNext == nil || reply.StderrNext == nil {
		return out, ErrInvalidOutput
	}
	terminal := false
	switch reply.State {
	case "starting", "running":
	case "exited", "interrupted", "timed_out", "failed":
		terminal = true
	default:
		return out, ErrInvalidOutput
	}
	if terminal != *reply.Confirmed || *reply.StartedAt < 0 || *reply.EndedAt < 0 ||
		(terminal && (*reply.StartedAt <= 0 || *reply.EndedAt < *reply.StartedAt)) || (!terminal && *reply.EndedAt != 0) ||
		*reply.ExitCode < -1 || *reply.ExitCode > 255 || (terminal && reply.State == "exited" && *reply.ExitCode < 0) ||
		(terminal && reply.State != "exited" && *reply.ExitCode != -1) {
		return out, ErrInvalidOutput
	}
	validStream := func(data []byte, offset, next, size int64) bool {
		const maxSpool = 8 * 1024 * 1024
		return offset >= 0 && next >= offset && next <= size && size <= maxSpool && int64(len(data)) == next-offset && len(data) <= limit
	}
	if !validStream(reply.Stdout, stdoutOffset, *reply.StdoutNext, *reply.StdoutSize) || !validStream(reply.Stderr, stderrOffset, *reply.StderrNext, *reply.StderrSize) {
		return out, ErrInvalidOutput
	}
	return ExecutionSnapshot{ID: spec.ID, Fingerprint: spec.Fingerprint, State: reply.State, ExitCode: *reply.ExitCode, StartedAt: *reply.StartedAt, EndedAt: *reply.EndedAt, Stdout: reply.Stdout, Stderr: reply.Stderr, StdoutNext: *reply.StdoutNext, StderrNext: *reply.StderrNext, StdoutBytes: *reply.StdoutSize, StderrBytes: *reply.StderrSize, Truncated: *reply.Truncated, Confirmed: *reply.Confirmed}, nil
}

func Cancel(ctx context.Context, spec ExecutionSpec) (ExecutionSnapshot, error) {
	if err := validateExecutionSpec(spec); err != nil {
		return ExecutionSnapshot{}, err
	}
	raw, err := guestCall(ctx, spec, guestRequest{Action: "cancel"})
	if err != nil {
		return ExecutionSnapshot{}, err
	}
	var reply struct {
		State string `json:"state"`
	}
	if json.Unmarshal(raw, &reply) != nil || reply.State != "requested" {
		return ExecutionSnapshot{}, ErrInvalidOutput
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		snapshot, e := Snapshot(ctx, spec, 0, 0, 1)
		if e == nil && snapshot.Confirmed {
			return snapshot, nil
		}
		select {
		case <-ctx.Done():
			return ExecutionSnapshot{}, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return ExecutionSnapshot{}, errors.New("WSL process group termination not confirmed")
}
