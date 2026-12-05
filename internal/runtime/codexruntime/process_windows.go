//go:build windows

package codexruntime

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func generationInUse(path string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	needle := strings.ToLower(filepath.Clean(path)) + `\`
	if output, err := exec.CommandContext(ctx, "wmic", "process", "get", "CommandLine,ExecutablePath", "/format:list").Output(); err == nil {
		return strings.Contains(strings.ToLower(string(output)), needle), nil
	}
	output, err := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
		"Get-CimInstance Win32_Process | ForEach-Object { $_.ExecutablePath; $_.CommandLine }").Output()
	if err != nil {
		return false, err
	}
	return strings.Contains(strings.ToLower(string(output)), needle), nil
}
