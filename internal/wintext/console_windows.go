//go:build windows

package wintext

import (
	"syscall"
	"unsafe"
)

const (
	winStdOutputHandle               = ^uintptr(10) // STD_OUTPUT_HANDLE = (DWORD)-11
	winStdErrorHandle                = ^uintptr(11) // STD_ERROR_HANDLE  = (DWORD)-12
	winEnableVirtualTerminalProcess  = uint32(0x0004)
	winDisableNewlineAutoReturn      = uint32(0x0008)
)

// ConfigureConsoleUTF8 把当前控制台的输入/输出代码页切到 UTF-8，并为 stdout/stderr
// 开启 ENABLE_VIRTUAL_TERMINAL_PROCESSING，确保在 Windows Terminal 与传统 conhost.exe /
// PowerShell 5.1 下均可原生渲染 ANSI 真彩与光标控制序列；非控制台句柄（如管道）安全忽略。
func ConfigureConsoleUTF8() {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	if setOutput := kernel32.NewProc("SetConsoleOutputCP"); setOutput.Find() == nil {
		_, _, _ = setOutput.Call(65001)
	}
	if setInput := kernel32.NewProc("SetConsoleCP"); setInput.Find() == nil {
		_, _, _ = setInput.Call(65001)
	}
	getStdHandle := kernel32.NewProc("GetStdHandle")
	getMode := kernel32.NewProc("GetConsoleMode")
	setMode := kernel32.NewProc("SetConsoleMode")
	if getStdHandle.Find() != nil || getMode.Find() != nil || setMode.Find() != nil {
		return
	}
	for _, stdID := range []uintptr{winStdOutputHandle, winStdErrorHandle} {
		h, _, _ := getStdHandle.Call(stdID)
		if h == 0 || h == ^uintptr(0) {
			continue
		}
		var mode uint32
		if r1, _, _ := getMode.Call(h, uintptr(unsafe.Pointer(&mode))); r1 == 0 {
			continue
		}
		next := mode | winEnableVirtualTerminalProcess
		if next != mode {
			_, _, _ = setMode.Call(h, uintptr(next))
		}
	}
}
