//go:build darwin || linux

package networkidentity

import (
	"golang.org/x/sys/unix"
	"os"
)

func createPrivateArchiveFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
}

func validateArchiveFileHandle(f *os.File) error {
	i, e := f.Stat()
	if e != nil {
		return e
	}
	if e = validatePrivate(f.Name(), i, false); e != nil {
		return e
	}
	return backupPrivateHandle(f, false)
}

// O_NONBLOCK fences FIFO substitution before descriptor validation.
func openArchiveReadHandle(path string) (*os.File, error) {
	fd, e := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if e != nil {
		return nil, e
	}
	return os.NewFile(uintptr(fd), path), nil
}

func openArchiveSyncHandle(path string) (*os.File, error) {
	fd, e := unix.Open(path, unix.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if e != nil {
		return nil, e
	}
	return os.NewFile(uintptr(fd), path), nil
}
