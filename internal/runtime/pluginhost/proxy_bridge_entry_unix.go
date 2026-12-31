//go:build darwin || linux

package pluginhost

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func processBridgeEntryReadSupported() bool { return true }

func processBridgeEntryOpenFD(directory *os.File) (int, error) {
	fd, err := unix.Openat(int(directory.Fd()), "entry.json", unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	return fd, nil
}

func processBridgeEntryCloseFD(fd int) error { return unix.Close(fd) }

func processBridgeEntryPrivate(info os.FileInfo, file bool) bool {
	if info == nil || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Geteuid()) {
		return false
	}
	if file {
		return info.Mode().IsRegular() && info.Mode().Perm()&0077 == 0 && stat.Nlink == 1
	}
	return info.IsDir() && info.Mode().Perm()&0022 == 0
}
