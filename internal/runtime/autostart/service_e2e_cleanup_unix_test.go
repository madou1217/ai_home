//go:build !windows

package autostart

import (
	"os/exec"
	"time"
)

// cleanupE2EStrayProcesses 只终止命令行包含本次测试临时目录路径的残留进程，绝不碰其它进程。
func cleanupE2EStrayProcesses(workRoot, _ string) {
	_ = exec.Command("pkill", "-f", workRoot).Run()
	time.Sleep(300 * time.Millisecond)
	_ = exec.Command("pkill", "-9", "-f", workRoot).Run()
}
