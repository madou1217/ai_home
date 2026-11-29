//go:build unix

package remotefs

import (
	"os"
	"syscall"
)

func openRegular(root *os.Root, path string) (*os.File, error) {
	// Never block on a FIFO substituted between Stat and Open.
	return root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
