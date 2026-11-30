//go:build windows

package main

import (
	"errors"
	"golang.org/x/sys/windows"
	"os"
)

func publishNativeEnrollmentReceipt(temp, name string) error {
	from, err := windows.UTF16PtrFromString(temp)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	// Same directory, write-through, without REPLACE_EXISTING.
	err = windows.MoveFileEx(from, to, windows.MOVEFILE_WRITE_THROUGH)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) || errors.Is(err, windows.ERROR_FILE_EXISTS) {
		return os.ErrExist
	}
	return err
}
func syncNativeEnrollmentReceipt(state, name string) error {
	// NTFS publication uses MoveFileEx WRITE_THROUGH. Flush the exact
	// private file again; do not claim POSIX directory-fsync equivalence.
	f, err := os.OpenFile(name, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
