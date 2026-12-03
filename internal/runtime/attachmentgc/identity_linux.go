//go:build linux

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
		return fmt.Sprintf("%d:%d:%d:%d", s.Dev, s.Ino, s.Ctim.Sec, s.Ctim.Nsec), nil
	}
	return fmt.Sprintf("%d:%d", s.Dev, s.Ino), nil
}

func removeEmptyDirectory(path string) error { return syscall.Rmdir(path) }
