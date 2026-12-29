// Package sysbin 解析操作系统自带命令的绝对路径。
//
// 由 launchd / systemd / 桌面 App 托管的 server 进程 PATH 往往只包含
// /usr/bin:/bin（不含 /usr/sbin），直接 exec "scutil" / "networksetup" / "lsof"
// 会报 executable file not found in $PATH。ResolveSystemCommand 先尊重 PATH
// 查找（保留测试注入的临时目录 shim），找不到时再回退到标准系统目录。
package sysbin

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// ResolveSystemCommand 返回可直接传给 exec.Command 的命令名或绝对路径。
// 已带路径分隔符或能在当前 PATH 中找到时原样返回 name；否则在标准系统目录
// （/usr/sbin、/usr/bin、/sbin、/bin）中查找可执行普通文件。找不到则原样返回
// name，由 exec 返回原有错误。
func ResolveSystemCommand(name string) string {
	if name == "" || strings.ContainsRune(name, '/') || strings.ContainsRune(name, '\\') {
		return name
	}
	if resolved, err := exec.LookPath(name); err == nil && resolved != "" {
		return name
	}
	if runtime.GOOS == "windows" {
		return name
	}
	for _, dir := range []string{"/usr/sbin", "/usr/bin", "/sbin", "/bin"} {
		candidate := filepath.Join(dir, name)
		info, err := os.Stat(candidate)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if info.Mode().Perm()&0o111 != 0 {
			return candidate
		}
	}
	return name
}
