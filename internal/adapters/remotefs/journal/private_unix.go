//go:build !windows

package journal

import (
	"errors"
	"os"
)

func validatePrivate(path string, dir bool) error {
	i, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if i.Mode().Perm()&0077 != 0 || (dir && !i.IsDir()) || (!dir && !i.Mode().IsRegular()) {
		return errors.New("mutation journal path must be private")
	}
	return nil
}
func ValidatePrivateDirectory(path string) error { return validatePrivate(path, true) }
