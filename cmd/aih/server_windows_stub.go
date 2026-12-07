//go:build !windows

package main

import (
	"context"
	"time"
)

// 非 Windows 平台由服务管理器负责进程生命周期，这里的 Windows 专用钩子是空实现。
func windowsServicePID(string) int               { return 0 }
func windowsProcessAlive(int) bool               { return false }
func windowsKillPID(int)                         {}
func windowsWaitPIDGone(int, time.Duration) bool { return true }

func windowsStopServerGracefully(context.Context, string, int, time.Duration) error {
	return nil
}
