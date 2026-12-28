//go:build !windows

package main

import (
	"io"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// pumpPickerInput 用 poll 超时等待 stdin 可读后再做阻塞读（raw 模式 VMIN=1 有数据即返回），
// 绝不设置 O_NONBLOCK——终端 stdin/stdout 共享同一个 open file description，
// 给 stdin 置 O_NONBLOCK 会让 stdout 也变非阻塞并在满缓冲时丢帧/半行。
func pumpPickerInput(file *os.File, stop <-chan struct{}, dec *pickerInputDecoder, emit func(pickerInputEvent) bool) {
	fd := int32(file.Fd())
	raw := make([]byte, 512)

	for {
		select {
		case <-stop:
			return
		default:
		}

		now := time.Now()
		for _, ev := range dec.flushTimeouts(now) {
			if !emit(ev) {
				return
			}
		}
		// 兜底 15ms 唤醒一次检查 stop；解码超时更短时按解码超时精度等待。
		wait := 15 * time.Millisecond
		if d, ok := dec.nextTimeout(now); ok && d < wait {
			if d < 0 {
				d = 0
			}
			wait = d
		}
		ms := int((wait + time.Millisecond - 1) / time.Millisecond)
		if ms < 1 {
			ms = 1
		}

		pfds := []unix.PollFd{{Fd: fd, Events: unix.POLLIN}}
		_, err := unix.Poll(pfds, ms)
		if err != nil {
			if err == unix.EINTR {
				continue
			}
			emit(pickerInputEvent{err: err})
			return
		}
		revents := pfds[0].Revents
		if revents&(unix.POLLIN|unix.POLLHUP|unix.POLLERR) == 0 {
			continue
		}

		n, rerr := unix.Read(int(fd), raw)
		if n > 0 {
			for _, ev := range dec.feed(raw[:n], time.Now()) {
				if !emit(ev) {
					return
				}
			}
		}
		if rerr != nil {
			if rerr == unix.EAGAIN || rerr == unix.EWOULDBLOCK || rerr == unix.EINTR {
				continue
			}
			// Linux PTY 对端关闭常返回 EIO，按正常输入结束退出。
			emit(pickerInputEvent{err: rerr})
			return
		}
		if n == 0 && revents&(unix.POLLIN|unix.POLLHUP) != 0 {
			// 挂断/EOF 后 poll 会持续立即返回可读，必须退出防止忙转。
			emit(pickerInputEvent{err: io.EOF})
			return
		}
	}
}
