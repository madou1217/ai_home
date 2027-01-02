package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// Shared read-only reports: search, section navigation, exact mouse actions and
// bounded motion. A normal exit preserves the full snapshot in scrollback.
// Pipe/JSON/native I/O do not enter this owner; AIH_PAGER=0 opts out entirely.
func writeTerminalReport(runtime commandRuntime, render func(int) string) (int, error) {
	width, height := terminalSize(runtime.stdout)
	snapshot := render(width)
	if !terminalInteractive(runtime.stdin, runtime.stdout) || os.Getenv("AIH_PAGER") == "0" ||
		(os.Getenv("AIH_PAGER") != "1" && len(reportLines(snapshot)) <= height) {
		clearTerminalActivityLine()
		return io.WriteString(runtime.stdout, snapshot)
	}
	terminal, err := openTerminalSession(runtime)
	if err != nil || terminal == nil {
		clearTerminalActivityLine()
		return io.WriteString(runtime.stdout, snapshot)
	}
	defer terminal.close()
	err = runTerminalReport(context.Background(), runtime, terminal, render, terminalReportOptions{})
	terminal.close()
	clearTerminalActivityLine()
	n := 0
	if os.Getenv("AIH_KEEP_REPORT") == "1" {
		width, _ = terminalSize(runtime.stdout)
		var writeErr error
		n, writeErr = io.WriteString(runtime.stdout, render(width))
		if writeErr != nil {
			return n, writeErr
		}
	}
	if errors.Is(err, errTerminalInputClosed) {
		err = nil
	}
	return n, err
}

type terminalReportOptions struct {
	backLabel     string
	interruptExit bool
}

// A borrowed report never opens/closes a screen, starts another reader, or
// prints into scrollback. Its owner chooses when and whether to retain a snapshot.
func runTerminalReport(ctx context.Context, runtime commandRuntime, terminal *terminalSession, render func(int) string, options terminalReportOptions) error {
	width, height := terminalSize(runtime.stdout)
	model := &terminalReportModel{render: render, backLabel: options.backLabel}
	model.rebuild(width, height)
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()
	draw := func() error { return terminal.screen.Draw(model.frame(time.Now()), model.width, model.height) }
	if err := draw(); err != nil {
		return err
	}
	for {
		key := ""
		select {
		case <-ctx.Done():
			return ctx.Err()
		case sig := <-signals:
			if options.interruptExit {
				if sig == syscall.SIGTERM {
					return lsExitCode(143)
				}
				return lsExitCode(130)
			}
			return nil
		case <-terminal.signals:
			return errTerminalInputClosed
		case ev, open := <-terminal.input:
			if !open || ev.err != nil {
				return errTerminalInputClosed
			}
			if ev.pasted {
				if !model.editing {
					continue
				}
				model.query = terminalAppendQuery(model.query, ev.text)
				model.findMatches(true)
			} else if ev.mouse != nil {
				mouse := *ev.mouse
				if mouse.release {
					continue
				}
				railWidth := ofLayoutAvailWidth(model.width)
				if mouse.wheel != 0 {
					model.moveView(model.viewOffset()+mouse.wheel*3, time.Now())
				} else if mouse.button == 0 && mouse.y == model.height-1 && mouse.x >= 3 && mouse.x <= 2+railWidth {
					fraction := maxInt(0, minInt(mouse.x-3, maxInt(0, railWidth-1)))
					model.moveView(fraction*maxInt(0, model.viewTotal()-model.room)/maxInt(1, railWidth-1), time.Now())
				} else {
					action := terminalHitAction(model.hits, mouse)
					if action == "section:overview" {
						model.help = false
						model.jumpToOverview(time.Now())
						if err := draw(); err != nil {
							return err
						}
						continue
					}
					if strings.HasPrefix(action, "section:") {
						if idx, convErr := strconv.Atoi(strings.TrimPrefix(action, "section:")); convErr == nil {
							model.help = false
							model.jumpToSectionIndex(idx, time.Now())
							if err := draw(); err != nil {
								return err
							}
							continue
						}
					}
					key = terminalReportActionKey(action)
				}
			} else {
				key = ev.key
			}
		case <-ticker.C:
			nextWidth, nextHeight := terminalSize(runtime.stdout)
			if nextWidth != model.width || nextHeight != model.height {
				model.rebuild(nextWidth, nextHeight)
			} else if at, _ := model.motion.position(time.Now()); model.help || at == model.paintOffset {
				continue // no output or render work while the view is at rest
			}
		}
		if key == "ctrl-c" {
			if options.interruptExit {
				return lsExitCode(130)
			}
			return nil
		}
		if key == "quit" || key == "back" || (key == "q" || key == "Q") && !model.editing {
			return nil
		}
		if model.editing {
			switch key {
			case "enter":
				model.editing = false
				model.findMatches(true)
			case "esc":
				model.editing, model.query = false, ""
				model.findMatches(false)
			case "ctrl-u":
				model.query = ""
				model.findMatches(false)
			case "backspace":
				if model.query != "" {
					_, size := utf8.DecodeLastRuneInString(model.query)
					model.query = model.query[:len(model.query)-size]
					model.findMatches(true)
				}
			default:
				if len([]rune(key)) == 1 {
					model.query = terminalAppendQuery(model.query, key)
					model.findMatches(true)
				}
			}
		} else {
			now := time.Now()
			switch key {
			case "esc":
				if model.help {
					model.help = false
				} else if model.query != "" {
					model.query = ""
					model.findMatches(false)
				} else {
					return nil
				}
			case "/":
				model.help, model.editing = false, true
			case "?":
				model.help = !model.help
				model.helpOffset = 0
				model.motion.snap(model.offset)
			case "ctrl-u":
				model.query = ""
				model.findMatches(false)
			case "n":
				model.nextMatch(1, now)
			case "N":
				model.nextMatch(-1, now)
			case "tab", "shift-tab":
				model.help = false
				model.jumpSection(key == "shift-tab", now)
			case "up", "k":
				model.moveView(model.viewOffset()-1, now)
			case "down", "j", "enter":
				model.moveView(model.viewOffset()+1, now)
			case "pgup", "left":
				model.moveView(model.viewOffset()-model.room, now)
			case "pgdown", "right", " ":
				model.moveView(model.viewOffset()+model.room, now)
			case "home":
				model.moveView(0, now)
			case "end":
				model.moveView(model.viewTotal(), now)
			}
		}
		if err := draw(); err != nil {
			return err
		}
	}
}

func terminalReportActionKey(action string) string {
	return map[string]string{"next-section": "tab", "search": "/", "help": "?", "quit": "quit", "back": "back", "interrupt": "ctrl-c", "next-page": "right", "prev-page": "left", "next-match": "n", "prev-match": "N", "clear": "ctrl-u", "commit-query": "enter", "cancel-query": "esc"}[action]
}

func reportLines(text string) []string {
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return nil
	}
	return lines
}

func containsReportSection(line string) bool {
	plain := strings.TrimSpace(stripANSI(line))
	return strings.HasPrefix(plain, "╭") && strings.Count(plain, "╭") == 1
}
