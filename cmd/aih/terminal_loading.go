package main

import (
	"context"
	"time"
)

// loadTerminalRead shares one cancellable, resize-aware loading state. No fake
// percentages: animation indicates an outstanding real read, not invented work.
func loadTerminalRead[T any](ctx context.Context, runtime commandRuntime, terminal *terminalSession, title, label, message string, back bool, load func(context.Context) (T, error)) (T, bool, error) {
	var zero T
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type result struct {
		data T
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
	width, height := terminalSize(runtime.stdout)
	var hits []terminalActionHit
	keys := "q / Esc 退出    Ctrl+C 中断"
	if back {
		keys = "q / Esc 返回    Ctrl+C 退出"
	}
	draw := func() error {
		p := newPickerPalette()
		lines := []string{
			"  " + ofTopBar(p, maxInt(1, width-5), title, nil),
			"  " + ofDimText(p, lsCleanLine(label)),
			"",
			"  " + ofSpinner(p, frame) + " " + message,
			"",
			"  " + ofDimText(p, keys),
		}
		hits = nil
		if back {
			prefix := ofInk(p, "‹ Server", ofPink)
			lines[1] = "  " + prefix + "  " + ofDimText(p, lsCleanLine(label))
			hits = append(hits, terminalActionHit{3, 2, displayWidth(prefix), "back"})
		}
		for i := range lines {
			lines[i] = ofCut(lines[i], maxInt(1, width-1))
		}
		return terminal.screen.Draw(lines, width, height)
	}
	if err := draw(); err != nil {
		return zero, false, err
	}
	for {
		select {
		case <-ctx.Done():
			return zero, false, ctx.Err()
		case <-terminal.signals:
			return zero, false, errTerminalInputClosed
		case next := <-ready:
			return next.data, next.err == nil, next.err
		case ev, open := <-terminal.input:
			if !open || ev.err != nil {
				return zero, false, errTerminalInputClosed
			}
			if ev.pasted {
				continue
			}
			if ev.mouse != nil {
				if terminalHitAction(hits, *ev.mouse) == "back" {
					return zero, false, nil
				}
				continue
			}
			switch ev.key {
			case "ctrl-c":
				return zero, false, lsExitCode(130)
			case "q", "Q", "esc":
				return zero, false, nil
			}
		case <-ticker.C:
			nextWidth, nextHeight := terminalSize(runtime.stdout)
			if !terminalMotionEnabled() && nextWidth == width && nextHeight == height {
				continue
			}
			width, height = nextWidth, nextHeight
			if terminalMotionEnabled() {
				frame++
			}
			if err := draw(); err != nil {
				return zero, false, err
			}
		}
	}
}
