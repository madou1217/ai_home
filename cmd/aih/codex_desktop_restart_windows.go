//go:build windows

package main

import (
	"context"
	"fmt"
	"github.com/madou1217/ai_home/internal/wintext"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func findRunningHostDesktop(ctx context.Context, spec hostDesktopTargetSpec) []runningDesktopApp {
	if len(spec.WindowsProcs) == 0 {
		return nil
	}
	wanted := make(map[string]bool, len(spec.WindowsProcs))
	for _, name := range spec.WindowsProcs {
		trimmed := strings.ToLower(strings.TrimSpace(name))
		if trimmed != "" {
			wanted[trimmed] = true
			if !strings.HasSuffix(trimmed, ".exe") {
				wanted[trimmed+".exe"] = true
			}
		}
	}
	scanCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	script := `Get-CimInstance Win32_Process | Where-Object { $_.ExecutablePath -and $_.CommandLine -notlike '*--type=*' } | ForEach-Object { "$($_.ProcessId)|$($_.Name)|$($_.ExecutablePath)" }`
	out, err := exec.CommandContext(scanCtx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", wintext.PowerShell(script)).Output()
	if err != nil {
		return nil
	}
	var found []runningDesktopApp
	for _, line := range strings.Split(wintext.Decode(out), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		parts := strings.SplitN(trimmed, "|", 3)
		if len(parts) != 3 {
			continue
		}
		pid, convErr := strconv.Atoi(strings.TrimSpace(parts[0]))
		if convErr != nil || pid <= 0 {
			continue
		}
		procName := strings.ToLower(strings.TrimSpace(parts[1]))
		execPath := strings.TrimSpace(parts[2])
		if !wanted[procName] && !wanted[strings.ToLower(filepath.Base(execPath))] {
			continue
		}
		found = append(found, runningDesktopApp{
			PID:            pid,
			ExecutablePath: execPath,
		})
	}
	return found
}

func stopRunningCodexDesktop(ctx context.Context, apps []runningDesktopApp, force bool) error {
	pids := make([]int, 0, len(apps))
	for _, app := range apps {
		pids = append(pids, app.PID)
		args := []string{"/PID", strconv.Itoa(app.PID), "/T"}
		if force {
			args = append(args, "/F")
		}
		_ = exec.CommandContext(ctx, "taskkill", args...).Run()
	}
	if waitDesktopPIDsExit(pids, 6*time.Second) {
		return nil
	}
	if !force {
		for _, pid := range pids {
			_ = exec.CommandContext(ctx, "taskkill", "/PID", strconv.Itoa(pid), "/T", "/F").Run()
		}
		if waitDesktopPIDsExit(pids, 5*time.Second) {
			return nil
		}
	}
	return fmt.Errorf("stop_timeout")
}
