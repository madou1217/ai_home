//go:build darwin

package remotefs

import "golang.org/x/sys/unix"

func renameExclusive(from int, name string, to int, destination string) error {
	return unix.RenameatxNp(from, name, to, destination, unix.RENAME_EXCL)
}
