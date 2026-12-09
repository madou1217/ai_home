package providercli

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const sigkillExitCode = 137

type exitCodeCarrier interface {
	ExitCode() int
}

// DiagnoseKilledLaunch inspects a SIGKILL (exit code 137 / "signal: killed")
// launch failure and returns an actionable diagnostic message. On macOS it
// checks Mach-O code-signature integrity so users immediately learn when AMFI
// killed a truncated/corrupted binary instead of seeing a bare code=137.
func DiagnoseKilledLaunch(ctx context.Context, providerID, binaryName, hostHomeDir string, runErr error) string {
	if runErr == nil || !isKilledLaunchError(runErr) {
		return ""
	}
	provider := strings.TrimSpace(providerID)
	if provider == "" {
		provider = strings.TrimSpace(binaryName)
	}
	if runtime.GOOS == "darwin" {
		if resolved := resolveInspectableBinary(providerID, binaryName, hostHomeDir); resolved != "" && isMachOBinary(resolved) {
			if sigErr := checkMacOSCodeSign(ctx, resolved); sigErr != nil {
				return fmt.Sprintf(
					"[aih] %s CLI 可执行文件（%s）代码签名无效或文件已损坏，启动时被 macOS 拦截终止（SIGKILL / code=137）。请执行「aih %s install」重新安装修复。",
					provider,
					resolved,
					provider,
				)
			}
		}
	}
	return fmt.Sprintf(
		"[aih] %s CLI 进程被系统强制终止（SIGKILL / code=137），可能由于代码签名异常、内存不足或外部终止；若反复出现请执行「aih %s install」重新安装。",
		provider,
		provider,
	)
}

func isKilledLaunchError(err error) bool {
	var coded exitCodeCarrier
	if errors.As(err, &coded) && coded.ExitCode() == sigkillExitCode {
		return true
	}
	var execErr *exec.ExitError
	if errors.As(err, &execErr) {
		if execErr.ExitCode() == sigkillExitCode {
			return true
		}
		if strings.Contains(strings.ToLower(execErr.Error()), "signal: killed") {
			return true
		}
	}
	return strings.Contains(strings.ToLower(err.Error()), "signal: killed")
}

func resolveInspectableBinary(providerID, binaryName, hostHomeDir string) string {
	path, err := ResolveBinaryForHost(providerID, binaryName, hostHomeDir)
	if err != nil || strings.TrimSpace(path) == "" {
		return ""
	}
	if real, symErr := filepath.EvalSymlinks(path); symErr == nil && real != "" {
		return real
	}
	return path
}

func isMachOBinary(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var hdr [4]byte
	if n, err := f.Read(hdr[:]); err != nil || n < 4 {
		return false
	}
	magic := binary.BigEndian.Uint32(hdr[:])
	switch magic {
	case 0xfeedface, 0xcefaedfe,
		0xfeedfacf, 0xcffaedfe,
		0xcafebabe, 0xbebafeca:
		return true
	default:
		return false
	}
}

func checkMacOSCodeSign(ctx context.Context, resolvedPath string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	verifyCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return exec.CommandContext(verifyCtx, "codesign", "--verify", "--strict", resolvedPath).Run()
}
