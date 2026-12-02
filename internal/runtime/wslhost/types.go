package wslhost

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
)

var (
	ErrUnsupported      = errors.New("WSL discovery is only available on Windows")
	ErrNotFound         = errors.New("WSL distribution not found")
	ErrInvalidOutput    = errors.New("invalid WSL command output")
	ErrPTYStateNotFound = errors.New("WSL PTY guest state not found")
)

type Distribution struct {
	Name    string `json:"name"`
	State   string `json:"state"`
	Version int    `json:"version"`
	Default bool   `json:"default"`
}

type SystemPath struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Target string `json:"target,omitempty"`
}

type RuntimeInfo struct {
	Distribution             Distribution `json:"distribution"`
	KernelRelease            string       `json:"kernelRelease"`
	Architecture             string       `json:"architecture"`
	Runtime                  string       `json:"runtime"`
	UserNamespaces           bool         `json:"userNamespaces"`
	BubblewrapPath           string       `json:"bubblewrapPath,omitempty"`
	BubblewrapTrusted        bool         `json:"bubblewrapTrusted"`
	BubblewrapSandbox        bool         `json:"bubblewrapSandbox"`
	ExecutionBoundaryReady   bool         `json:"executionBoundaryReady"`
	ExecutionBoundaryBlocker string       `json:"executionBoundaryBlocker,omitempty"`
	FUSEDeviceReady          bool         `json:"fuseDeviceReady"`
	InteropDisabled          bool         `json:"interopDisabled"`
	WSLGateway               string       `json:"wslGateway,omitempty"`
	ExecutionReady           bool         `json:"executionReady"`
	PTYReady                 bool         `json:"ptyReady"`
	PTYBlocker               string       `json:"ptyBlocker,omitempty"`
	StartedForInspection     bool         `json:"startedForInspection"`
	DrvFSVerified            bool         `json:"drvfsVerified"`
	WorkspaceRootLinux       string       `json:"workspaceRootLinux,omitempty"`
	StateDirLinux            string       `json:"stateDirLinux,omitempty"`
	WorkspaceFilesystem      string       `json:"workspaceFilesystem,omitempty"`
	WorkspaceBindProbe       bool         `json:"workspaceBindProbe"`
	SystemPaths              []SystemPath `json:"systemPaths,omitempty"`
	SystemLayoutTrusted      bool         `json:"systemLayoutTrusted"`
	ProcessGroupControl      bool         `json:"processGroupControl"`
	SupervisorRoot           string       `json:"supervisorRoot,omitempty"`
}

// WorkspacePaths are Linux-side names for the same Windows NTFS directories.
// They are execution mounts only; the Windows Connector remains the authority.
type WorkspacePaths struct {
	Root       string `json:"root"`
	State      string `json:"state"`
	Filesystem string `json:"filesystem"`
	Device     string `json:"device"`
}

// SystemLayoutArgs builds the read-only merged-/usr aliases inside bwrap.
// Only a layout previously accepted by Inspect is allowed.
func SystemLayoutArgs(info RuntimeInfo) ([]string, error) {
	if !info.SystemLayoutTrusted || len(info.SystemPaths) != 4 {
		return nil, ErrInvalidOutput
	}
	allowed := map[string]string{"/bin": "usr/bin", "/sbin": "usr/sbin", "/lib": "usr/lib", "/lib64": "usr/lib64"}
	seen := make(map[string]bool, len(allowed))
	out := make([]string, 0, 12)
	for _, item := range info.SystemPaths {
		expected, ok := allowed[item.Path]
		if !ok || seen[item.Path] {
			return nil, ErrInvalidOutput
		}
		seen[item.Path] = true
		target := item.Target
		if len(target) > 0 && target[0] == '/' {
			target = target[1:]
		}
		if item.Kind != "link" || target != expected {
			return nil, ErrInvalidOutput
		}
		out = append(out, "--symlink", target, item.Path)
	}
	if len(seen) != len(allowed) {
		return nil, ErrInvalidOutput
	}
	return out, nil
}

// PTYExecutionSpec binds one interactive WSL terminal to the Windows
// authority, its live FUSE mount, and private ext4 supervisor state.
// The type is platform-neutral so callers can compile with explicit stubs;
// only Windows implements the WSL2 transport.
type PTYExecutionSpec struct {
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
	AuthorityIdentity string
	Executable        string
	Args              []string
	TimeoutMS         int
	Rows              uint16
	Cols              uint16
}

type PTYSnapshot struct {
	ID             string "json:\"id\""
	Fingerprint    string "json:\"fingerprint\""
	State          string "json:\"state\""
	PID            int    "json:\"pid\""
	ExitCode       int    "json:\"exit_code\""
	StartedAt      int64  "json:\"started_at\""
	EndedAt        int64  "json:\"ended_at\""
	Confirmed      bool   "json:\"confirmed\""
	NoLaunch       bool   "json:\"no_launch\""
	OutputComplete bool   "json:\"output_complete\""
	RecoveryProof  string "json:\"recovery_proof,omitempty\""
}

// ExecutionSpec binds a guest command to the Windows-authorized workspace.
// StateRoot is private ext4 supervisor state. WorkspaceRoot is the live
// authority-backed FUSE mount; DrvFSRoot is used only to map a Windows cwd
// into a relative path. The command sandbox never binds DrvFSRoot.
type ExecutionSpec struct {
	ProtocolVersion   int
	Distribution      string
	ID                string
	Fingerprint       string
	StateRoot         string
	WorkspaceRoot     string
	DrvFSRoot         string
	WorkspaceID       string
	WindowsRoot       string
	WindowsState      string
	StateDirLinux     string
	WindowsCwd        string
	AuthorityIdentity string
	Cwd               string
	Executable        string
	Args              []string
	TimeoutMS         int
}

type MountProcess struct {
	Root    string
	closeFn func() error
}

func (m *MountProcess) Close() error {
	if m == nil || m.closeFn == nil {
		return nil
	}
	return m.closeFn()
}

type StartResult struct {
	ID          string
	Fingerprint string
	State       string
}

type ExecutionSnapshot struct {
	ID          string
	Fingerprint string
	State       string
	ExitCode    int
	StartedAt   int64
	EndedAt     int64
	Stdout      []byte
	Stderr      []byte
	StdoutNext  int64
	StderrNext  int64
	StdoutBytes int64
	StderrBytes int64
	Truncated   bool
	Confirmed   bool
}

func ExecutionFingerprint(spec ExecutionSpec, authorityIdentity string) (string, error) {
	if authorityIdentity == "" {
		return "", ErrInvalidOutput
	}
	protocolVersion := 0
	if spec.ProtocolVersion == 4 {
		protocolVersion = spec.ProtocolVersion
	}
	payload := struct {
		Distribution, ID, StateRoot, WorkspaceRoot, DrvFSRoot, WorkspaceID, WindowsRoot, WindowsState, StateDirLinux, WindowsCwd, Cwd, Executable, Authority string
		Args                                                                                                                                                 []string
		TimeoutMS                                                                                                                                            int
		ProtocolVersion                                                                                                                                      int `json:"ProtocolVersion,omitempty"`
	}{spec.Distribution, spec.ID, spec.StateRoot, spec.WorkspaceRoot, spec.DrvFSRoot, spec.WorkspaceID, spec.WindowsRoot, spec.WindowsState, spec.StateDirLinux, spec.WindowsCwd, spec.Cwd, spec.Executable, authorityIdentity, spec.Args, spec.TimeoutMS, protocolVersion}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}
