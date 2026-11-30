//go:build darwin || linux

package remotefs

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// ErrAuthorityBusy means another cooperating write plane owns this directory.
// The lease is on the pinned directory inode itself, not a lockfile in the
// exported tree or a particular connector's state directory. Kernel cleanup
// releases it on process exit. This is advisory, not a lock on local editors.
var ErrAuthorityBusy = errors.New("remote filesystem authority already has a writer")

func acquireAuthorityLease(root *os.Root, expected os.FileInfo) (*os.File, error) {
	f, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.IsDir() || !os.SameFile(info, expected) {
		_ = f.Close()
		return nil, fmt.Errorf("cannot pin authority lease directory")
	}
	if err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return nil, ErrAuthorityBusy
		}
		return nil, fmt.Errorf("acquire authority lease: %w", err)
	}
	return f, nil
}
