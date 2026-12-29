//go:build windows

package autostart

import (
	"os/exec"
	"strings"
	"time"
)

// cleanupE2EStrayProcesses 只终止命令行包含本次测试临时目录或 serveScript 的残留进程。
func cleanupE2EStrayProcesses(workRoot, serveScript string) {
	script := "Get-CimInstance Win32_Process | Where-Object { $_.ProcessId -ne $PID -and $_.CommandLine -and ($_.CommandLine.Contains('" +
		strings.ReplaceAll(workRoot, "'", "''") + "') -or $_.CommandLine.Contains('" +
		strings.ReplaceAll(serveScript, "'", "''") + "')) } | ForEach-Object { taskkill.exe /PID $_.ProcessId /T /F 2>$null }"
	_ = exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script).Run()
	time.Sleep(300 * time.Millisecond)
}
