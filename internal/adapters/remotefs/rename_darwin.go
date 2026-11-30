//go:build darwin

package remotefs

import "golang.org/x/sys/unix"

func renameExchange(from int, name string, to int, dest string) error {
	return unix.RenameatxNp(from, name, to, dest, unix.RENAME_SWAP)
}

func renameExclusive(from int, name string, to int, destination string) error {
	return unix.RenameatxNp(from, name, to, destination, unix.RENAME_EXCL)
}
