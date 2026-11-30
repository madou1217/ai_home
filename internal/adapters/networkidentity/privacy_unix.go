//go:build darwin || linux

package networkidentity

import (
	"errors"
	"os"
)

func preparePrivateRoot(root string) error { return os.MkdirAll(root, 0700) }
func validatePrivate(_ string, i os.FileInfo, dir bool) error {
	if i.Mode().Perm()&0077 != 0 || (dir && !i.IsDir()) || (!dir && !i.Mode().IsRegular()) {
		return errors.New("network identity object must be private")
	}
	return nil
}
func protectKey(k []byte) ([]byte, error)   { return k, nil }
func unprotectKey(k []byte) ([]byte, error) { return k, nil }
