//go:build windows

package main

import (
	"io"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// queryTerminalBackground Windows 用 WaitForSingleObject 非阻塞探测控制台输入里的 OSC 11 应答，
// 不开后台阻塞读协程，避免超时后偷走选择器的按键。
func queryTerminalBackground(file *os.File, out io.Writer) ([3]int, bool, []byte) {
	if bg, ok := colorFGBGBackground(os.Getenv("COLORFGBG")); ok {
		return bg, true, nil
	}
	_, _ = io.WriteString(out, "\x1b]11;?\x1b\\")
	deadline := time.Now().Add(80 * time.Millisecond)
	buf := make([]byte, 0, 256)
	tmp := make([]byte, 256)
	handle := windows.Handle(file.Fd())

	for time.Now().Before(deadline) {
		remain := time.Until(deadline).Milliseconds()
		if remain < 1 {
			remain = 1
		}
		ev, err := windows.WaitForSingleObject(handle, uint32(remain))
		if err != nil || ev != windows.WAIT_OBJECT_0 {
			continue
		}
		n, rerr := file.Read(tmp)
		if n > 0 {
			buf = append(buf, tmp[:n]...)
			if rgb, ok, rest := extractOSC11(buf); ok {
				return rgb, true, stripPartialOSC(rest)
			}
		}
		if rerr != nil {
			break
		}
	}
	return [3]int{}, false, stripPartialOSC(buf)
}
