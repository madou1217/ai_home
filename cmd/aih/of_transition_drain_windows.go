//go:build windows

package main

import (
	"io"
	"os"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// of_transition_drain_windows.go：Windows 控制台过渡期输入吸收器。
// 在跨 Tab 切换的短暂过渡阶段持续消费控制台输入队列里的鼠标点击与抖动按键，
// 防止点击堆积并在目标视图打开瞬间误触发点击；收到 Ctrl+C (0x03) 时触发优雅退出回调。

var (
	ofWinDrainMu   sync.Mutex
	ofWinDrainStop chan struct{}
	ofWinDrainDone chan struct{}
)

func ofStartTransitionDrain(r io.Reader, onInterrupt func()) {
	ofStopTransitionDrain()
	file, ok := r.(*os.File)
	if !ok || file == nil {
		return
	}
	if err := peekConsoleInput.Find(); err != nil {
		return
	}
	if err := readConsoleInput.Find(); err != nil {
		return
	}

	stop := make(chan struct{})
	done := make(chan struct{})

	ofWinDrainMu.Lock()
	ofWinDrainStop = stop
	ofWinDrainDone = done
	ofWinDrainMu.Unlock()

	go func() {
		defer close(done)
		handle := windows.Handle(file.Fd())
		records := make([]pickerConsoleRecord, 64)
		var dec pickerConsoleDecoder
		for {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := windows.WaitForSingleObject(handle, 12); err != nil {
				return
			}
			var count uint32
			res, _, _ := peekConsoleInput.Call(
				uintptr(handle),
				uintptr(unsafe.Pointer(&records[0])),
				uintptr(len(records)),
				uintptr(unsafe.Pointer(&count)),
			)
			if res == 0 || count == 0 {
				continue
			}
			res, _, _ = readConsoleInput.Call(
				uintptr(handle),
				uintptr(unsafe.Pointer(&records[0])),
				uintptr(count),
				uintptr(unsafe.Pointer(&count)),
			)
			if res == 0 {
				return
			}
			for i := uint32(0); i < count; i++ {
				txt := dec.text(records[i])
				for j := 0; j < len(txt); j++ {
					if txt[j] == 0x03 && onInterrupt != nil {
						onInterrupt()
						return
					}
				}
			}
		}
	}()
}

func ofStopTransitionDrain() {
	ofWinDrainMu.Lock()
	stop := ofWinDrainStop
	done := ofWinDrainDone
	ofWinDrainStop = nil
	ofWinDrainDone = nil
	ofWinDrainMu.Unlock()

	if stop != nil {
		close(stop)
		<-done
	}
}
