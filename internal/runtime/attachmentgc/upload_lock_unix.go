//go:build darwin || linux

package attachmentgc

import (
	"golang.org/x/sys/unix"
	"os"
)

func lockUpload(f *os.File) error { return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) }
