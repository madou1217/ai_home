//go:build windows

package main

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func findRunningCodexDesktop(ctx context.Context) []runningDesktopApp {
	scanCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	script := `Get-CimInstance Win32_Process | Where-Object { $_.Name -in @('ChatGPT.exe','Codex.exe') -and $_.ExecutablePath } | ForEach-Object { "$($_.ProcessId)|$($_.ExecutablePath)" }`
	out, err := exec.CommandContext(scanCtx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script).Output()
	if err != nil {
		return nil
	}
	var found []runningDesktopApp
	for _, line := range strings.Split(string(out), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		pidStr, execPath, ok := strings.Cut(trimmed, "|")
		if !ok {
			continue
		}
		pid, convErr := strconv.Atoi(strings.TrimSpace(pidStr))
		if convErr != nil || pid <= 0 {
			continue
		}
		found = append(found, runningDesktopApp{
			PID:            pid,
			ExecutablePath: strings.TrimSpace(execPath),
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
