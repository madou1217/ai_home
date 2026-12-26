//go:build windows

package distributioninstall

import (
	"os/exec"
	"syscall"
)

// hideCommandWindow 让安装期的服务管理命令不弹出控制台窗口。
func hideCommandWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
