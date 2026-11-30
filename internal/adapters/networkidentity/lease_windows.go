//go:build windows

package networkidentity

import (
	"errors"
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
)

func acquireLease(root string, expected os.FileInfo) (*os.File, error) {
	path := filepath.Join(root, "owner.lock")
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE|windows.READ_CONTROL, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_ALWAYS, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			windows.CloseHandle(h)
		}
	}()
	if err = validateHandle(h, false); err != nil {
		return nil, err
	}
	if err = windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{}); err != nil {
		return nil, errors.New("network identity directory already owned or unavailable")
	}
	current, err := os.Lstat(root)
	if err != nil || !os.SameFile(current, expected) {
		return nil, errors.New("identity directory changed")
	}
	keep = true
	return os.NewFile(uintptr(h), path), nil
}
