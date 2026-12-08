//go:build !windows

package ptyhost

import (
	"io"
	"os"

	"golang.org/x/sys/unix"
)

func inputPumpCanStop(source io.Reader) bool {
	_, ok := source.(*os.File)
	return ok
}

// copyInputUntilStopped forwards terminal input without leaving a blocking
// read behind after the child exits. A plain io.Copy on the caller's tty can
// consume the next shell command forever because closing the child PTY does
// not interrupt the tty read.
//
// It returns true only when the input descriptor itself closed or hung up
// before stop was signaled (for example, when an outer tmux pane or SSH PTY
// is destroyed).
func copyInputUntilStopped(destination io.Writer, source io.Reader, stop <-chan struct{}) bool {
	file, ok := source.(*os.File)
	if !ok || file == nil {
		_, _ = io.Copy(destination, source)
		return false
	}
	return copyFileInputUntilStopped(destination, file, stop)
}

func copyFileInputUntilStopped(destination io.Writer, source *os.File, stop <-chan struct{}) bool {
	buffer := make([]byte, 32*1024)
	fd := int(source.Fd())
	for {
		select {
		case <-stop:
			return false
		default:
		}
		pollFD := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		ready, err := unix.Poll(pollFD, 100)
		if err == unix.EINTR {
			continue
		}
		if err != nil || ready == 0 {
			if err != nil {
				return !isStopped(stop)
			}
			// Optional transport writers can release a partially matched
			// control prefix on idle; ordinary PTY writers are unchanged.
			if flusher, ok := destination.(interface{ FlushInputIdle() error }); ok {
				if flusher.FlushInputIdle() != nil {
					return false
				}
			}
			continue
		}
		revents := pollFD[0].Revents
		if revents&unix.POLLNVAL != 0 {
			return !isStopped(stop)
		}
		if revents&(unix.POLLIN|unix.POLLHUP|unix.POLLERR) == 0 {
			continue
		}
		if revents&unix.POLLIN == 0 && revents&(unix.POLLHUP|unix.POLLERR) != 0 {
			return !isStopped(stop)
		}
		count, readErr := unix.Read(fd, buffer)
		if count > 0 {
			if _, writeErr := destination.Write(buffer[:count]); writeErr != nil {
				return false
			}
		}
		if readErr == unix.EINTR || readErr == unix.EAGAIN {
			continue
		}
		if readErr != nil || count == 0 {
			return !isStopped(stop)
		}
	}
}

func isStopped(stop <-chan struct{}) bool {
	select {
	case <-stop:
		return true
	default:
		return false
	}
}
