//go:build windows

package doctor

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

func checkPlatformWorkspaceReadiness(ctx context.Context, _ string) CheckResult {
	res := CheckResult{
		ID:       "workspace.fuse_sandbox",
		Category: "workspace",
		Name:     "Workspace Connector / WinFsp & WSL2",
		Status:   StatusPass,
	}
	winfspDLL := ""
	for _, candidate := range []string{
		`C:\Program Files (x86)\WinFsp\bin\winfsp-x64.dll`,
		`C:\Program Files\WinFsp\bin\winfsp-x64.dll`,
	} {
		if _, err := os.Stat(candidate); err == nil {
			winfspDLL = candidate
			break
		}
	}
	launcherRunning := false
	opCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(opCtx, "sc", "query", "WinFsp.Launcher").CombinedOutput(); err == nil {
		if strings.Contains(strings.ToUpper(string(out)), "RUNNING") {
			launcherRunning = true
		}
	}
	wslPath, wslErr := exec.LookPath("wsl.exe")

	res.Details = map[string]any{
		"winfspDll":             winfspDLL,
		"winfspLauncherRunning": launcherRunning,
		"wslPath":               wslPath,
	}
	var notes []string
	var hints []string
	if winfspDLL == "" && !launcherRunning {
		notes = append(notes, "WinFsp.Launcher not installed")
		hints = append(hints, "install WinFsp (winget install WinFsp.WinFsp) for Windows FUSE mounts")
	} else if !launcherRunning {
		notes = append(notes, "WinFsp.Launcher service not running")
		hints = append(hints, "start WinFsp.Launcher service (sc start WinFsp.Launcher)")
	}
	if wslErr != nil {
		notes = append(notes, "wsl.exe unavailable")
		hints = append(hints, "enable WSL2 (wsl --install) for isolated RemoteExec/RemotePTY")
	}
	if len(notes) > 0 {
		res.Status = StatusWarn
		res.Summary = strings.Join(notes, ", ")
		res.Remediation = strings.Join(hints, "; ")
		return res
	}
	res.Summary = fmt.Sprintf("WinFsp.Launcher running, wsl.exe ready (%s)", wslPath)
	return res
}
