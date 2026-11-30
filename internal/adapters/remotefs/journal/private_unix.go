//go:build !windows

package journal

import (
	"errors"
	"os"
	"syscall"
)

func validatePrivate(path string, dir bool) error {
	i, e := os.Lstat(path)
	if e != nil {
		return e
	}
	stat, ok := i.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Geteuid()) || (!dir && stat.Nlink != 1) || i.Mode().Perm()&0077 != 0 || (dir && !i.IsDir()) || (!dir && !i.Mode().IsRegular()) {
		return errors.New("mutation journal path must be private")
	}
	return nil
}
func ValidatePrivateDirectory(path string) error { return validatePrivate(path, true) }

func ValidatePrivateFile(path string) error { return validatePrivate(path, false) }
