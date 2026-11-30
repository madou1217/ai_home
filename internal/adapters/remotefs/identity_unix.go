//go:build unix

package remotefs

import (
	"fmt"
	"os"
	"runtime"
	"syscall"
)

func MountSupported() bool { return runtime.GOOS == "darwin" || runtime.GOOS == "linux" }
func fileIdentity(info os.FileInfo) string {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return fmt.Sprintf("%x:%x", stat.Dev, stat.Ino)
	}
	return ""
}
