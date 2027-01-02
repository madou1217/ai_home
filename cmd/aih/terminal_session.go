package main

import (
	"os"
	"os/signal"
	"sync"
	"syscall"
)

const errTerminalInputClosed = lsExitCode(0)

// terminalSession owns one input pump and one alternate screen across views.
// Child views borrow it; they must not reopen raw mode or restore the screen.
type terminalSession struct {
	signals <-chan os.Signal
	screen  *terminalScreen
	input   <-chan pickerInputEvent
	close   func()
}

func openTerminalSession(runtime commandRuntime) (*terminalSession, error) {
	return openTerminalSessionInput(runtime, pickerInputOptions{includePaste: true})
}

func openTerminalSessionInput(runtime commandRuntime, inputOptions pickerInputOptions) (*terminalSession, error) {
	stdin, ok := runtime.stdin.(*os.File)
	if !ok || !terminalInteractive(runtime.stdin, runtime.stdout) {
		return nil, nil
	}
	// 先同步停止过渡期的 stdin 吸收协程，保证全进程同一时刻最多只有一个 reader 读取 stdin。
	ofStopTransitionDrain()
	runtime.activity.handoff()
	releaseRaw, err := ofTerminalRawAcquire(stdin)
	if err != nil {
		return nil, err
	}
	var earlyKeys []byte
	if detectPickerDepth() != depthNone && !pickerBackgroundResolved() {
		bg, known, keys := queryTerminalBackground(stdin, runtime.stdout)
		setPickerTerminalBackground(bg, known)
		earlyKeys = keys
	}
	screen := openTerminalScreen(runtime.stdout)
	input, stop := startPickerInputOptions(stdin, earlyKeys, inputOptions)
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGHUP)
	var once sync.Once
	return &terminalSession{signals: signals, screen: screen, input: input, close: func() {
		once.Do(func() {
			stop()
			signal.Stop(signals)
			screen.Close()
			releaseRaw()
		})
	}}, nil
}
