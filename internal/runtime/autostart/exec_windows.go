//go:build windows

package autostart

import (
	"os/exec"
	"syscall"
)

// hideCommandWindow 让服务管理命令（schtasks/powershell 等）在 AIH 拉起时
// 不闪出控制台窗口；Windows 上所有终端必须静默。
func hideCommandWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
