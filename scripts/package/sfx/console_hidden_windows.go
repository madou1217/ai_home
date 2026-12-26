//go:build windows

package main

import "syscall"

// hiddenProcessAttr 让安装器拉起的子进程不显示控制台窗口（AIH 在 Windows 上
// 要求所有终端静默）。
func hiddenProcessAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{HideWindow: true} }
