//go:build windows

package wintext

import "syscall"

// ConfigureConsoleUTF8 把当前控制台的输入/输出代码页切到 UTF-8。
//
// Windows 控制台默认是 OEM/ANSI 代码页（936/1252 等），Go 写出的合法 UTF-8
// 中文会被控制台按旧代码页重新解释成乱码。每个会向控制台输出中文的入口都应
// 在写任何文本前调用一次；服务/计划任务没有控制台时调用是安全的空操作。
func ConfigureConsoleUTF8() {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	if setOutput := kernel32.NewProc("SetConsoleOutputCP"); setOutput.Find() == nil {
		_, _, _ = setOutput.Call(65001)
	}
	if setInput := kernel32.NewProc("SetConsoleCP"); setInput.Find() == nil {
		_, _, _ = setInput.Call(65001)
	}
}
