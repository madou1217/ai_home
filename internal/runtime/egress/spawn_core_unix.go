//go:build !windows

package egress

import (
	"os/exec"
	"syscall"
)

// detachPoolCore 让出口池内核进入独立会话，脱离 aih-server 所在的
// launchd/终端作业进程组。服务重启（kickstart -k / 进程组信号）不会连带
// 杀死内核，运行中的账号车道监听得以保留给新服务接管。
func detachPoolCore(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
