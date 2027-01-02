//go:build !windows

package switchhub

import "syscall"

func setFdNonblocking(fd int, nonblock bool) {
	_ = syscall.SetNonblock(fd, nonblock)
}
