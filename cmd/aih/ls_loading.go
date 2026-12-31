package main

import (
	"context"
	"time"
)

// loadLSInitial keeps slow Server reads cancellable and visibly alive. A nil
// result with no error means the user returned before the first snapshot.
func loadLSInitial(ctx context.Context, runtime commandRuntime, terminal *terminalSession, label string, back bool, load func(context.Context) (*lsData, error)) (*lsData, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		data *lsData
		err  error
	}
	ready := make(chan result, 1)
	go func() {
		data, err := load(ctx)
		ready <- result{data, err}
	}()
	ticker := time.NewTicker(lsTickInterval)
	defer ticker.Stop()
	frame := 0
	keys := "q / Esc 退出    Ctrl+C 中断"
	if back {
		keys = "q / Esc 返回    Ctrl+C 退出"
	}
	draw := func() error {
		width, height := terminalSize(runtime.stdout)
		p := newPickerPalette()
		lines := []string{
			"  " + ofTopBar(p, maxInt(1, width-5), "账号", nil),
			"  " + ofDimText(p, lsCleanLine(label)),
			"",
			"  " + ofSpinner(p, frame) + " 正在读取账号快照…",
			"",
			"  " + ofDimText(p, keys),
		}
		return terminal.screen.Draw(lines, width, height)
	}
	if err := draw(); err != nil {
		return nil, err
	}
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-terminal.signals:
			return nil, errTerminalInputClosed
		case next := <-ready:
			return next.data, next.err
		case ev, open := <-terminal.input:
			if !open || ev.err != nil {
				return nil, errTerminalInputClosed
			}
			if ev.pasted || ev.mouse != nil {
				continue
			}
			switch ev.key {
			case "ctrl-c":
				return nil, lsExitCode(130)
			case "q", "Q", "esc":
				return nil, nil
			}
		case <-ticker.C:
			if terminalMotionEnabled() {
				frame++
			}
			if err := draw(); err != nil {
				return nil, err
			}
		}
	}
}
