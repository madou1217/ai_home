//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

var (
	kernel32           = syscall.NewLazyDLL("kernel32.dll")
	setConsoleOutputCP = kernel32.NewProc("SetConsoleOutputCP")
	setConsoleCP       = kernel32.NewProc("SetConsoleCP")
	getConsoleWindow   = kernel32.NewProc("GetConsoleWindow")
)

// Windows 控制台默认是本地代码页（中文系统为 936）。Node 输出 UTF-8，
// 不切到 65001 时中文帮助/日志会显示成 U+FFFD 加问号这类乱码。
// hiddenProcessAttr 让安装器拉起的子进程不显示控制台窗口（Windows 上所有终端静默）。
func hiddenProcessAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{HideWindow: true} }

func prepareConsole() {
	if handle, _, _ := getConsoleWindow.Call(); handle == 0 {
		// 安装器以 GUI 子系统构建：双击时不弹控制台，输出统一写入静默日志。
		logPath := filepath.Join(os.TempDir(), "aih-install.log")
		if file, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
			os.Stdout = file
			os.Stderr = file
		}
		return
	}
	_, _, _ = setConsoleOutputCP.Call(65001)
	_, _, _ = setConsoleCP.Call(65001)
}

func launch(dest string) error {
	// CLI 入口是 Go 原生实现（Node 只留给 codex hooks / DSH 等外部运行时）。
	cli := filepath.Join(dest, "bin", "native", bundleTarget, "aih-go.exe")
	command := exec.Command(cli, os.Args[1:]...)
	command.SysProcAttr = hiddenProcessAttr()
	command.Stdin = os.Stdin
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	command.Env = packageEnv(dest)
	if err := command.Run(); err != nil {
		if exitError, ok := err.(*exec.ExitError); ok {
			os.Exit(exitError.ExitCode())
		}
		return err
	}
	return nil
}
