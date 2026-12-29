//go:build !windows

package main

import (
	"io"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// queryTerminalBackground 在 MakeRaw 之后、读键协程启动之前探测终端 OSC 11 底色。
// 使用 poll 带超时读取，不设置 O_NONBLOCK（避免影响共享同一 open file description 的 stdout）。
// 探测期间若用户提前按键，非 OSC 字节原样留给读键解码器，绝不丢键。
func queryTerminalBackground(file *os.File, out io.Writer) ([3]int, bool, []byte) {
	_, _ = io.WriteString(out, "\x1b]11;?\x1b\\")
	deadline := time.Now().Add(90 * time.Millisecond)
	buf := make([]byte, 0, 256)
	tmp := make([]byte, 256)
	fd := int32(file.Fd())

	for time.Now().Before(deadline) {
		remain := time.Until(deadline)
		ms := int((remain + time.Millisecond - 1) / time.Millisecond)
		if ms < 1 {
			ms = 1
		}
		if ms > 30 {
			ms = 30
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
			if rgb, ok, rest := extractOSC11(buf); ok {
				return rgb, true, stripPartialOSC(rest)
			}
		}
		if rerr != nil || n == 0 {
			break
		}
	}
	return [3]int{}, false, stripPartialOSC(buf)
}
