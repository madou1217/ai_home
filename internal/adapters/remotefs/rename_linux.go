//go:build linux

package remotefs

import "golang.org/x/sys/unix"

func renameExchange(from int, name string, to int, dest string) error {
	return unix.Renameat2(from, name, to, dest, unix.RENAME_EXCHANGE)
}

func renameExclusive(from int, name string, to int, destination string) error {
	return unix.Renameat2(from, name, to, destination, unix.RENAME_NOREPLACE)
}
