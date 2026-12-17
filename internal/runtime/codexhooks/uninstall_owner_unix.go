//go:build !windows

package codexhooks

import (
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func privateHookFile(_ string, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid() && stat.Nlink == 1 && info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky|0022) == 0
}

// copyExecutableSnapshot publishes the original before writeWrapperFile. A
// replacement can preserve mtime (e.g. cp -p), but changes the inode ctime.
func backupPredatesHook(path string, original, wrapper os.FileInfo) bool {
	var stat unix.Stat_t
	if unix.Lstat(path, &stat) != nil {
		return false
	}
	changed := time.Unix(int64(stat.Ctim.Sec), int64(stat.Ctim.Nsec))
	return !original.ModTime().After(wrapper.ModTime()) && !changed.After(wrapper.ModTime())
}
