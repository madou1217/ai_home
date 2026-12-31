//go:build !windows

package clippicker

import (
	"io"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// probeBackground queries OSC 11 once after MakeRaw with a short poll timeout,
// falling back to COLORFGBG without blocking or changing O_NONBLOCK.
func probeBackground(file *os.File, out io.Writer) ([3]int, bool, []byte) {
	_, _ = io.WriteString(out, "\x1b]11;?\x1b\\")
	deadline := time.Now().Add(60 * time.Millisecond)
	buf := make([]byte, 0, 256)
	tmp := make([]byte, 256)
	fd := int32(file.Fd())

	for time.Now().Before(deadline) {
		remain := time.Until(deadline)
		ms := int((remain + time.Millisecond - 1) / time.Millisecond)
		if ms < 1 {
			ms = 1
		}
		if ms > 25 {
			ms = 25
		}
		pfds := []unix.PollFd{{Fd: fd, Events: unix.POLLIN}}
		nPoll, err := unix.Poll(pfds, ms)
		if err != nil {
			if err == unix.EINTR {
				continue
			}
			break
		}
		if nPoll <= 0 || pfds[0].Revents&(unix.POLLIN|unix.POLLHUP) == 0 {
			continue
		}
		n, rerr := unix.Read(int(fd), tmp)
		if n > 0 {
			buf = append(buf, tmp[:n]...)
			if rgb, ok, rest := extractOSC11RGB(buf); ok {
				return rgb, true, stripPartialOSCBytes(rest)
			}
		}
		if rerr != nil || n == 0 {
			break
		}
	}
	return [3]int{}, false, stripPartialOSCBytes(buf)
}
