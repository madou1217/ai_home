//go:build windows

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	seeMaskNoCloseProcess = 0x00000040
	swShowNormal          = 1
)

// 提权安装需要保留的环境变量：UAC 子进程不会继承调用方环境，PATH 丢失会让
// 安装校验找不到 node（已启用插件依赖），AIH_* 丢失会让安装目标落到错误目录。
var elevationEnvNames = []string{
	"PATH",
	"AIH_HOME_DIR",
	"AIH_HOST_HOME",
	"AIH_PACKAGE_ROOT",
	"AIH_EXECUTABLE",
	"AIH_NODE_BIN",
}

// shellExecuteInfo 对应 Windows SHELLEXECUTEINFOW。
type shellExecuteInfo struct {
	size       uint32
	mask       uint32
	hwnd       windows.Handle
	verb       *uint16
	file       *uint16
	parameters *uint16
	directory  *uint16
	show       int32
	instApp    windows.Handle
	idList     uintptr
	class      *uint16
	classKey   windows.Handle
	hotKey     uint32
	icon       windows.Handle
	process    windows.Handle
}

var procShellExecuteExW = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")

// relaunchInstallElevated 让双击安装也走 UAC 提权：当前进程没有管理员令牌时，
// 用 runas 以同一可执行文件和参数重新启动自己，等待提权进程结束后返回其退出码。
// handled=true 表示安装已由子进程完成，本进程不需要再执行安装逻辑。
func relaunchInstallElevated(stderr io.Writer) (handled bool, code int, err error) {
	if windows.GetCurrentProcessToken().IsElevated() {
		return false, 0, nil
	}
	executable, err := os.Executable()
	if err != nil {
		return false, 0, err
	}
	// UAC 提权进程不继承调用方环境（PATH/AIH_NODE_BIN 等会丢），安装校验
	// 需要服务 PATH 能解析到 node，因此把当前环境写进临时脚本再提权执行。
	// 用 wscript 包一层隐藏启动：提权后的 cmd 不得弹出任何控制台窗口。
	wscript, directoryPath, cleanupPaths, err := writeElevationScript(executable)
	if err != nil {
		return false, 0, err
	}
	defer func() {
		for _, path := range cleanupPaths {
			_ = os.Remove(path)
		}
	}()
	if _, err := fmt.Fprintln(stderr, "[aih] 安装需要管理员权限，正在请求 UAC 确认…"); err != nil {
		return false, 0, err
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(wscript)
	parameters, _ := windows.UTF16PtrFromString(quoteInstallArguments([]string{"//nologo", cleanupPaths[len(cleanupPaths)-1]}))
	directory, _ := windows.UTF16PtrFromString(directoryPath)
	info := shellExecuteInfo{
		mask:       seeMaskNoCloseProcess,
		verb:       verb,
		file:       file,
		parameters: parameters,
		directory:  directory,
		show:       swShowNormal,
	}
	info.size = uint32(unsafe.Sizeof(info))
	result, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&info)))
	if result == 0 {
		if errors.Is(callErr, windows.ERROR_CANCELLED) {
			return false, 0, errors.New("安装需要管理员权限，UAC 确认被取消")
		}
		return false, 0, fmt.Errorf("请求管理员权限失败: %w", callErr)
	}
	if info.process == 0 {
		return false, 0, errors.New("提权安装进程未启动")
	}
	defer windows.CloseHandle(info.process)
	if _, err := windows.WaitForSingleObject(info.process, windows.INFINITE); err != nil {
		return false, 0, err
	}
	var exitCode uint32
	if err := windows.GetExitCodeProcess(info.process, &exitCode); err != nil {
		return false, 0, err
	}
	return true, int(exitCode), nil
}

// writeElevationScript 生成两个临时文件：写入当前环境的 cmd 批处理，以及用
// wscript 隐藏启动它的 VBS（提权后的 cmd 不显示控制台窗口）。
// 返回 wscript 路径、工作目录，以及需要清理的文件列表（cmd、vbs）。
func writeElevationScript(executable string) (wscript string, directory string, cleanupPaths []string, err error) {
	cmdPath := strings.TrimSpace(os.Getenv("ComSpec"))
	if cmdPath == "" {
		cmdPath = `C:\Windows\System32\cmd.exe`
	}
	wscript = filepath.Join(strings.TrimSpace(os.Getenv("WINDIR")), "System32", "wscript.exe")
	if _, statErr := os.Stat(wscript); statErr != nil {
		wscript = `C:\Windows\System32\wscript.exe`
	}
	directory = filepath.Dir(executable)
	base := fmt.Sprintf("aih-elevated-install-%d", os.Getpid())
	scriptPath := filepath.Join(os.TempDir(), base+".cmd")
	vbsPath := filepath.Join(os.TempDir(), base+".vbs")
	lines := []string{"@echo off"}
	for _, name := range elevationEnvNames {
		value := os.Getenv(name)
		if value == "" {
			continue
		}
		lines = append(lines, fmt.Sprintf("set \"%s=%s\"", name, value))
	}
	logPath := filepath.Join(os.TempDir(), "aih-elevated-install.log")
	lines = append(lines,
		syscall.EscapeArg(executable)+" "+quoteInstallArguments(os.Args[1:])+" >> "+syscall.EscapeArg(logPath)+" 2>&1",
		"set \"AIH_ELEVATED_EXIT=%ERRORLEVEL%\"",
		"echo install_exit=%AIH_ELEVATED_EXIT% >> "+syscall.EscapeArg(logPath),
		"exit /b %AIH_ELEVATED_EXIT%",
	)
	cmdBody := strings.Join(lines, "\r\n") + "\r\n"
	if err := os.WriteFile(scriptPath, []byte(cmdBody), 0o600); err != nil {
		return "", "", nil, fmt.Errorf("无法写入提权安装脚本: %w", err)
	}
	// VBS：用 Chr(34) 拼引号，隐藏窗口(0)等待结束并透传退出码。
	vbsEscaped := strings.ReplaceAll(scriptPath, `"`, `""`)
	vbsLines := []string{
		"On Error Resume Next",
		`Set sh = CreateObject("WScript.Shell")`,
		fmt.Sprintf(`cmdline = Chr(34) & sh.ExpandEnvironmentStrings("%%ComSpec%%") & Chr(34) & " /d /s /c " & Chr(34) & Chr(34) & "%s" & Chr(34) & Chr(34)`, vbsEscaped),
		"code = sh.Run(cmdline, 0, True)",
		"If Err.Number <> 0 Then WScript.Quit 1",
		"WScript.Quit code",
	}
	vbsBody := strings.Join(vbsLines, "\r\n") + "\r\n"
	if err := os.WriteFile(vbsPath, []byte(vbsBody), 0o600); err != nil {
		_ = os.Remove(scriptPath)
		return "", "", nil, fmt.Errorf("无法写入提权启动脚本: %w", err)
	}
	return wscript, directory, []string{scriptPath, vbsPath}, nil
}

// quoteInstallArguments 按 CommandLineToArgvW 规则拼接命令行参数。
func quoteInstallArguments(arguments []string) string {
	quoted := make([]string, 0, len(arguments))
	for _, argument := range arguments {
		quoted = append(quoted, syscall.EscapeArg(argument))
	}
	return strings.Join(quoted, " ")
}
