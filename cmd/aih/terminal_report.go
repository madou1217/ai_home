package main

import (
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"
)

// Long human reports share one read-only viewport. This is not used by machine
// output or provider-owned terminals. The complete snapshot is printed after
// leaving the alternate screen so the result remains available in scrollback.
// AIH_PAGER=0 retains traditional non-blocking output for terminal workflows.
func writeTerminalReport(runtime commandRuntime, render func(int) string) (int, error) {
	width, height := terminalSize(runtime.stdout)
	snapshot := render(width)
	if !terminalInteractive(runtime.stdin, runtime.stdout) || os.Getenv("AIH_PAGER") == "0" || len(reportLines(snapshot)) <= height {
		return io.WriteString(runtime.stdout, snapshot)
	}
	runtime.activity.handoff()
	file := runtime.stdin.(*os.File)
	previous, err := term.MakeRaw(int(file.Fd()))
	if err != nil {
		return io.WriteString(runtime.stdout, snapshot)
	}
	screen := openTerminalScreen(runtime.stdout)
	input, stop := startPickerInput(file)
	defer func() { stop(); screen.Close(); _ = term.Restore(int(file.Fd()), previous) }()
	offset := 0
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(signals)
	ticker := time.NewTicker(120 * time.Millisecond)
	defer ticker.Stop()
	var paintErr error
	sections := []int{}
	draw := func() {
		body := reportLines(render(width))
		sections = sections[:0]
		for i, line := range body {
			if containsReportSection(line) {
				sections = append(sections, i)
			}
		}
		p := newPickerPalette()
		room := maxInt(1, height-2)
		window, next := ofWindow(body, room, offset, -1, -1)
		offset = next
		frame := append([]string(nil), window...)
		for len(frame) < room {
			frame = append(frame, "")
		}
		frame = append(frame, "", "  "+ofFoot(p, []ofKey{{"Tab", "分节"}, {"↑↓", "滚动"}, {"←→", "翻页"}, {"q", "退出"}}, lsPageLabel(offset, room, len(body)), maxInt(1, width-4)))
		paintErr = screen.Draw(frame, width, height)
	}
	draw()
	jump := func(back bool) {
		if len(sections) == 0 {
			return
		}
		if back {
			for i := len(sections) - 1; i >= 0; i-- {
				if sections[i] < offset {
					offset = sections[i]
					return
				}
			}
			offset = sections[len(sections)-1]
		} else {
			for _, at := range sections {
				if at > offset {
					offset = at
					return
				}
			}
			offset = 0
		}
	}
	finish := func() (int, error) {
		stop()
		screen.Close()
		_ = term.Restore(int(file.Fd()), previous)
		if paintErr != nil {
			return 0, paintErr
		}
		return io.WriteString(runtime.stdout, render(width))
	}
	for {
		if paintErr != nil {
			return finish()
		}
		select {
		case <-signals:
			return finish()
		case ev, ok := <-input:
			if !ok || ev.err != nil {
				return finish()
			}
			if ev.pasted {
				continue
			}
			if ev.mouse != nil {
				mouse := ev.mouse
				if mouse.release {
					continue
				}
				if mouse.wheel != 0 {
					offset += mouse.wheel * 3
				} else if mouse.button == 0 && mouse.y == height {
					if mouse.x > width/2 {
						offset += maxInt(1, height-2)
					} else {
						jump(false)
					}
				}
				draw()
				continue
			}
			switch ev.key {
			case "q", "Q", "esc", "ctrl-c":
				return finish()
			case "tab":
				jump(false)
			case "shift-tab":
				jump(true)
			case "up", "k":
				offset--
			case "down", "j", "enter":
				offset++
			case "pgup", "left":
				offset -= maxInt(1, height-2)
			case "pgdown", "right", " ":
				offset += maxInt(1, height-2)
			case "home":
				offset = 0
			case "end":
				offset = int(^uint(0) >> 1)
			}
			draw()
		case <-ticker.C:
			w, h := terminalSize(runtime.stdout)
			if w != width || h != height {
				width, height = w, h
				draw()
			}
		}
	}
}

func reportLines(text string) []string {
	// Split without a trailing phantom row.
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return nil
	}
	return lines
}

func containsReportSection(line string) bool {
	return strings.HasPrefix(strings.TrimSpace(stripANSI(line)), "╭")
}
