//go:build !windows

package main

import (
	"bytes"
	"io"
	"os"
	"sync"

	"golang.org/x/sys/unix"
)

// of_transition_drain_unix.go：跨 Tab 过渡加载期间的 stdin 静默吸收协程。
//
// 为什么必须存在：
//   当旧视图退出、新视图尚在拉取数据（如 models / usage / proxy / doctor 耗时 300ms~2s）期间，
//   如果用户点击鼠标任意区域，SGR 鼠标协议会向 stdin 写入 `\x1b[<0;x;yM`。
//   本协程在 Raw 模式持续锁定下用 unix.Poll(15ms) 无阻塞轮询并静默吞掉过渡期的点击与按键，
//   彻底消除：
//     1. 鼠标序列堆积并在新视图打开瞬间重放误触；
//     2. 过渡期点击触发的画面抖动；
//   同时一旦检测到 Ctrl+C (0x03) 立即回调 onInterrupt 取消慢加载，保证终端随时可控。
var (
	ofDrainMu   sync.Mutex
	ofDrainStop chan struct{}
	ofDrainDone chan struct{}
)

func ofStartTransitionDrain(stdin io.Reader, onInterrupt func()) {
	file, ok := stdin.(*os.File)
	if !ok || file == nil {
		return
	}
	ofStopTransitionDrain()

	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	ofDrainMu.Lock()
	ofDrainStop = stopCh
	ofDrainDone = doneCh
	ofDrainMu.Unlock()

	fd := int32(file.Fd())
	go func() {
		defer close(doneCh)
		buf := make([]byte, 512)
		for {
			select {
			case <-stopCh:
				return
			default:
			}
			pfds := []unix.PollFd{{Fd: fd, Events: unix.POLLIN}}
			_, err := unix.Poll(pfds, 15)
			if err != nil {
				if err == unix.EINTR {
					continue
				}
				return
			}
			if pfds[0].Revents&(unix.POLLIN|unix.POLLHUP|unix.POLLERR) == 0 {
				continue
			}
			n, rerr := unix.Read(int(fd), buf)
			if n > 0 && onInterrupt != nil && bytes.IndexByte(buf[:n], 0x03) >= 0 {
				onInterrupt()
				return
			}
			if rerr != nil {
				if rerr == unix.EAGAIN || rerr == unix.EWOULDBLOCK || rerr == unix.EINTR {
					continue
				}
				return
			}
			if n == 0 && pfds[0].Revents&(unix.POLLIN|unix.POLLHUP) != 0 {
				return
			}
		}
	}()
}

func ofStopTransitionDrain() {
	ofDrainMu.Lock()
	stopCh := ofDrainStop
	doneCh := ofDrainDone
	ofDrainStop = nil
	ofDrainDone = nil
	ofDrainMu.Unlock()
	if stopCh != nil {
		close(stopCh)
	}
	if doneCh != nil {
		<-doneCh
	}
}
