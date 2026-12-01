//go:build darwin || linux

package clipboardstore

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// tryLockStage takes a nonblocking shared or exclusive advisory lock on the
// lock file. Closing the file releases it.
func tryLockStage(file *os.File, exclusive bool) error {
	how := unix.LOCK_SH
	if exclusive {
		how = unix.LOCK_EX
	}
	how |= unix.LOCK_NB
	err := unix.Flock(int(file.Fd()), how)
	if err == nil {
		return nil
	}
	if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EINTR) {
		return errStageLockBusy
	}
	return err
}
