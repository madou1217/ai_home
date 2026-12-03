//go:build darwin || linux

package attachmentruntime

import (
	"golang.org/x/sys/unix"
	"os"
)

// Refuse a symlink or FIFO swapped in between pathname inspection and open.
func openStoredImage(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}
