// Package appguard starts and tracks the platform NetGuard process for one
// app instance.
//
// The guard is a separate privileged process (aih-netguard). This package owns
// only its lifecycle: locate the binary, start it with the instance's root PID
// and resolved proxy URL, and report enough identity for the desk to show and
// stop it. Enforcement itself stays in internal/runtime/netguard.
package appguard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/guardserve"
	"github.com/madou1217/ai_home/internal/runtime/netguard"
)

// ErrUnsupported means this platform cannot enforce strict GUI networking yet.
var ErrUnsupported = errors.New("当前平台暂不支持桌面应用的严格网络隔离")

// ErrUnavailable means the guard binary or its kernel component is missing.
var ErrUnavailable = errors.New("NetGuard 组件不可用")

// Spec describes one guard launch.
type Spec struct {
	// Binary overrides the discovered aih-netguard path (AIH_NETGUARD_BIN wins).
	Binary     string
	AIHomeDir  string
	RootPID    int
	ProxyURL   string
	InstanceID string
	// DNS selects the guard's DNS policy ("proxy" or "doh_bridge"); empty
	// keeps the default proxy-side resolution.
	DNS netguard.DNSMode
	// ExtraPIDs are sibling processes that must be protected together with the
	// root (UWP apps are not a single parent-child tree).
	ExtraPIDs []int
	// SiblingImage keeps same-image processes (UWP siblings) protected.
	SiblingImage string
	LogPath      string
	// StatusPath asks the guard to publish its startup status JSON there; the
	// launcher reads it back for DNS/backend audit.
	StatusPath string
}

// StartResult is what a successful guard launch observed.
type StartResult struct {
	PID     int
	Backend string
	Status  netguard.GuardStatus
	// Serve marks a resident-guard attachment; InstanceID is the detach key.
	Serve      bool
	InstanceID string
}

// Available reports whether the guard can run on this platform right now.
// It checks the binary and platform component but does not inspect a target
// process.
func Available(spec Spec) error {
	binary, err := FindBinary(spec)
	if err != nil {
		return err
	}
	_, err = backendFor(binary)
	return err
}

// Start launches the guard and returns its process ID and backend label.
//
// The caller must keep the returned PID in the instance ledger and terminate
// it when the instance exits. Start does not wait for the app: the guard
// attaches to the already-running root PID.
func Start(spec Spec) (int, string, error) {
	result, err := StartWithStatus(spec)
	if err != nil {
		return 0, "", err
	}
	return result.PID, result.Backend, nil
}

// StartWithStatus launches the guard and reads back the status file it
// publishes, so callers can record backend/DNS facts instead of guessing.
func StartWithStatus(spec Spec) (StartResult, error) {
	if spec.RootPID <= 0 {
		return StartResult{}, errors.New("NetGuard 需要实例根进程 PID")
	}
	if strings.TrimSpace(spec.ProxyURL) == "" {
		return StartResult{}, errors.New("严格模式需要已解析的代理入口")
	}
	binary, err := FindBinary(spec)
	if err != nil {
		return StartResult{}, err
	}
	backend, err := backendFor(binary)
	if err != nil {
		return StartResult{}, err
	}
	args := []string{
		"--root-pid", fmt.Sprintf("%d", spec.RootPID),
		"--proxy-url", strings.TrimSpace(spec.ProxyURL),
	}
	if id := strings.TrimSpace(spec.InstanceID); id != "" {
		args = append(args, "--instance-id", id)
	}
	if spec.DNS != "" && spec.DNS != netguard.DNSProxy {
		args = append(args, "--dns", string(spec.DNS))
	}
	if len(spec.ExtraPIDs) > 0 {
		values := make([]string, 0, len(spec.ExtraPIDs))
		for _, pid := range spec.ExtraPIDs {
			values = append(values, fmt.Sprintf("%d", pid))
		}
		args = append(args, "--pids", strings.Join(values, ","))
	}
	statusPath := strings.TrimSpace(spec.StatusPath)
	if statusPath != "" {
		args = append(args, "--status-file", statusPath)
	}
	// A resident guard is shared by every instance of this AIH home. It is the
	// default for drivers that support multi-owner attachments; set
	// AIH_NETGUARD_SERVE=0 to fall back to one process per launch.
	if (backend == "wfp" || backend == "cgroup") && os.Getenv("AIH_NETGUARD_SERVE") != "0" {
		env := append(os.Environ(), "AIH_NETGUARD_BACKEND="+backend)
		if state, ensureErr := guardserve.Ensure(context.Background(), spec.AIHomeDir, binary, env); ensureErr == nil {
			instanceID := strings.TrimSpace(spec.InstanceID)
			if instanceID == "" {
				instanceID = fmt.Sprintf("pid-%d-%d", spec.RootPID, time.Now().UnixNano())
			}
			if status, attachErr := guardserve.Attach(context.Background(), state, instanceID, spec.RootPID, strings.TrimSpace(spec.ProxyURL), string(spec.DNS), spec.ExtraPIDs, spec.SiblingImage); attachErr == nil {
				return StartResult{PID: state.PID, Backend: status.Backend, Status: status, Serve: true, InstanceID: instanceID}, nil
			}
		}
	}
	command := exec.Command(binary, args...)
	command.Env = append(os.Environ(), "AIH_NETGUARD_BACKEND="+backend)
	if backend == "wfp" || backend == "cgroup" {
		// Strict desktop apps rarely accept proxy flags; let the platform guard
		// redirect their TCP transparently to this instance's proxy.
		command.Env = append(command.Env, "AIH_NETGUARD_TRANSPARENT=1")
	}
	if logPath := strings.TrimSpace(spec.LogPath); logPath != "" {
		if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
			return StartResult{}, err
		}
		logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return StartResult{}, err
		}
		command.Stdout = logFile
		command.Stderr = logFile
		// The file stays open for the child's lifetime; the OS closes it when
		// the child exits, and the parent's copy is released when Start returns.
		defer logFile.Close()
	}
	if err := command.Start(); err != nil {
		return StartResult{}, fmt.Errorf("启动 NetGuard 失败: %w", err)
	}
	pid := command.Process.Pid
	// Release the child from this process; the ledger owns its lifetime.
	go func() {
		_ = command.Wait()
	}()
	result := StartResult{PID: pid, Backend: backend}
	if statusPath != "" {
		if status, ok := readGuardStatus(statusPath, 2*time.Second); ok {
			result.Status = status
			if status.Backend != "" {
				result.Backend = status.Backend
			}
		}
	}
	return result, nil
}

// readGuardStatus waits briefly for the guard to publish its status file.
func readGuardStatus(path string, timeout time.Duration) (netguard.GuardStatus, bool) {
	deadline := time.Now().Add(timeout)
	for {
		payload, err := os.ReadFile(path)
		if err == nil {
			var status netguard.GuardStatus
			if json.Unmarshal(payload, &status) == nil {
				return status, true
			}
		}
		if time.Now().After(deadline) {
			return netguard.GuardStatus{}, false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// FindBinary resolves the guard executable.
//
// Resolution order: AIH_NETGUARD_BIN, a sibling of the current executable,
// <aiHome>/bin, then PATH. The WinDivert DLL must sit next to the binary (or
// AIH_WINDIVERT_DLL must point at it) on Windows.
func FindBinary(spec Spec) (string, error) {
	if override := strings.TrimSpace(os.Getenv("AIH_NETGUARD_BIN")); override != "" {
		if _, err := os.Stat(override); err != nil {
			return "", fmt.Errorf("%w: %s", ErrUnavailable, override)
		}
		return override, nil
	}
	if override := strings.TrimSpace(spec.Binary); override != "" {
		if _, err := os.Stat(override); err == nil {
			return override, nil
		}
	}
	name := "aih-netguard"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	var candidates []string
	if executable, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(executable), name))
	}
	if home := strings.TrimSpace(spec.AIHomeDir); home != "" {
		candidates = append(candidates, filepath.Join(home, "bin", name))
	}
	for _, candidate := range candidates {
		if _, err := os.Stat(candidate); err == nil {
			return candidate, nil
		}
	}
	if resolved, err := exec.LookPath(name); err == nil {
		return resolved, nil
	}
	return "", fmt.Errorf("%w: 找不到 %s", ErrUnavailable, name)
}

// backendFor validates the platform prerequisites and returns the backend.
func backendFor(binary string) (string, error) {
	switch runtime.GOOS {
	case "windows":
		if override := strings.TrimSpace(os.Getenv("AIH_NETGUARD_BACKEND")); override != "" {
			return override, nil
		}
		dll := strings.TrimSpace(os.Getenv("AIH_WINDIVERT_DLL"))
		if dll == "" {
			dll = filepath.Join(filepath.Dir(binary), "WinDivert.dll")
		}
		if netguard.WFPDeviceAvailable() {
			return "wfp", nil
		}
		if _, err := os.Stat(dll); err != nil {
			return "", fmt.Errorf("%w: 找不到 WinDivert.dll 且 WFP 驱动不可用", ErrUnavailable)
		}
		return "windivert", nil
	case "linux":
		if os.Getenv("AIH_NETGUARD_ALLOW_UNSUPPORTED") == "1" {
			return "test", nil
		}
		// The Linux guard needs passwordless sudo for the cgroup/nftables
		// setup; probe it before launching the app.
		if err := exec.Command("sudo", "-n", "true").Run(); err != nil {
			return "", fmt.Errorf("%w: Linux 严格模式需要免密 sudo（cgroup/nftables）", ErrUnavailable)
		}
		return "cgroup", nil
	case "darwin":
		if os.Getenv("AIH_NETGUARD_ALLOW_UNSUPPORTED") == "1" {
			return "test", nil
		}
		return "", ErrUnsupported
	default:
		return "", ErrUnsupported
	}
}

// StopInstance detaches one instance from a resident guard, or terminates a
// per-launch guard process. Callers that know the instance id should prefer
// this over Stop so a shared serve process is not killed for one instance.
func StopInstance(homeDir, instanceID string, guardPID int) {
	if guardPID <= 0 {
		return
	}
	if state, ok := guardserve.Read(homeDir); ok && state.PID == guardPID && strings.TrimSpace(instanceID) != "" {
		_ = guardserve.Detach(context.Background(), state, instanceID)
		return
	}
	Stop(guardPID)
}

// Stop terminates a guard process started by Start. It is a no-op for 0.
func Stop(pid int) {
	if pid <= 0 {
		return
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return
	}
	_ = process.Kill()
	time.Sleep(200 * time.Millisecond)
}
