//go:build windows

package clipboardstore

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// tryLockStage takes a nonblocking shared or exclusive byte-range lock on the
// lock file. The exclusive flag is only added for exclusive leases, so live
// publishers can share the file. Closing the handle releases the lock.
func tryLockStage(file *os.File, exclusive bool) error {
	flags := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if exclusive {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	overlapped := new(windows.Overlapped)
	err := windows.LockFileEx(
		windows.Handle(file.Fd()),
		flags,
		0,
		1,
		0,
		overlapped,
	)
	if err == nil {
		return nil
	}
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return errStageLockBusy
	}
	return err
}
