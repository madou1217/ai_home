//go:build darwin

package attachmentgc

import (
	"fmt"
	"os"
	"syscall"
)

func identity(_ *os.Root, _ string, info os.FileInfo) (string, error) {
	s, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", errChanged
	}
	if info.Mode().IsRegular() {
		return fmt.Sprintf("%d:%d:%d:%d:%d:%d", s.Dev, s.Ino, s.Birthtimespec.Sec, s.Birthtimespec.Nsec, s.Ctimespec.Sec, s.Ctimespec.Nsec), nil
	}
	return fmt.Sprintf("%d:%d:%d:%d", s.Dev, s.Ino, s.Birthtimespec.Sec, s.Birthtimespec.Nsec), nil
}

func removeEmptyDirectory(path string) error { return syscall.Rmdir(path) }
