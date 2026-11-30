//go:build darwin || linux

package networkidentity

import (
	"errors"
	"golang.org/x/sys/unix"
	"os"
)

func acquireLease(root string, expected os.FileInfo) (*os.File, error) {
	f, err := os.Open(root)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !os.SameFile(info, expected) {
		f.Close()
		return nil, errors.New("network identity directory changed")
	}
	if err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("network identity directory already owned or unavailable")
	}
	return f, nil
}
