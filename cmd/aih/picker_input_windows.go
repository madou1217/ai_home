//go:build windows

package main

import (
	"os"
	"runtime"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

var cancelPickerRead = windows.NewLazySystemDLL("kernel32.dll").NewProc("CancelSynchronousIo")

// A console ReadFile can stay blocked after the viewport exits. Keep that read
// on a dedicated OS thread and cancel/join it before handing stdin to a child.
// CancelSynchronousIo targets only our reader thread, never a provider's IO.
func consoleInputChunks(file *os.File) (<-chan []byte, <-chan error, func()) {
	stop := make(chan struct{})
	threadReady := make(chan windows.Handle, 1)
	chunks := make(chan []byte, 32)
	errors := make(chan error, 1)
	readDone := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(readDone)
		thread, err := windows.OpenThread(windows.THREAD_TERMINATE, false, windows.GetCurrentThreadId())
		if err != nil {
			threadReady <- 0
			errors <- err
			return
		}
		threadReady <- thread
		buffer := make([]byte, 512)
		for {
			select {
			case <-stop:
				return
			default:
			}
			var n uint32
			err = windows.ReadFile(windows.Handle(file.Fd()), buffer, &n, nil)
			if n > 0 {
				chunk := append([]byte(nil), buffer[:n]...)
				select {
				case chunks <- chunk:
				case <-stop:
					return
				}
			}
			if err != nil {
				select {
				case errors <- err:
				case <-stop:
				}
				return
			}
		}
	}()
	thread := <-threadReady
	var once sync.Once
	closeInput := func() {
		once.Do(func() {
			close(stop)
			if thread == 0 {
				<-readDone
				return
			}
			// A stop may race just before ReadFile starts; retry until the reader has
			// actually exited instead of relying on a single ERROR_NOT_FOUND result.
			cancelTicker := time.NewTicker(5 * time.Millisecond)
			defer cancelTicker.Stop()
			defer windows.CloseHandle(thread)
			for {
				select {
				case <-readDone:
					return
				default:
				}
				_, _, _ = cancelPickerRead.Call(uintptr(thread))
				select {
				case <-readDone:
					return
				case <-cancelTicker.C:
				}
			}
		})
	}
	return chunks, errors, closeInput
}

func pumpPickerInput(file *os.File, stop <-chan struct{}, dec *pickerInputDecoder, emit func(pickerInputEvent) bool) {
	if err := cancelPickerRead.Find(); err != nil {
		emit(pickerInputEvent{err: err})
		return
	}
	chunks, errors, closeInput := consoleInputChunks(file)
	defer closeInput()

	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()
	for {
		for _, ev := range dec.flushTimeouts(time.Now()) {
			if !emit(ev) {
				return
			}
		}
		select {
		case <-stop:
			return
		case chunk := <-chunks:
			for _, ev := range dec.feed(chunk, time.Now()) {
				if !emit(ev) {
					return
				}
			}
		case err := <-errors:
			if err == syscall.ERROR_OPERATION_ABORTED {
				return
			}
			emit(pickerInputEvent{err: err})
			return
		case <-ticker.C:
		}
	}
}
