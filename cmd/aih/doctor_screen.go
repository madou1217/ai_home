package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/madou1217/ai_home/internal/runtime/doctor"
)

// runDoctorScreen borrows the real diagnostic observer, not simulated steps.
// q cancels unfinished work; only a completed Run may return a healthy report.
func runDoctorScreen(ctx context.Context, runtime commandRuntime, options doctor.Options) (doctor.Report, bool, error) {
	terminal, err := openTerminalSession(runtime)
	if err != nil || terminal == nil {
		return doctor.Report{}, false, nil
	}
	defer terminal.close()
	progress := make(chan doctor.Progress, 32)
	ready := make(chan doctor.Report, 1)
	var cancel context.CancelFunc = func() {}
	defer func() { cancel() }()
	model := &doctorScreenModel{}
	start := func() {
		cancel()
		runCtx, stop := context.WithCancel(ctx)
		cancel = stop
		*model = doctorScreenModel{follow: true, started: time.Now()}
		nextOptions := options
		nextOptions.OnProgress = func(next doctor.Progress) {
			select {
			case progress <- next:
			case <-runCtx.Done():
			}
		}
		go func() {
			report := doctor.Run(runCtx, nextOptions)
			select {
			case ready <- report:
			case <-runCtx.Done():
			}
		}()
	}
	start()
	width, height := terminalSize(runtime.stdout)
	draw := func() error { return terminal.screen.Draw(model.draw(width, height, time.Now()), width, height) }
	if err := draw(); err != nil {
		return doctor.Report{}, true, err
	}
	ticker := time.NewTicker(lsTickInterval)
	defer ticker.Stop()
	finish := func(interrupt bool) (doctor.Report, bool, error) {
		cancel()
		terminal.close()
		if !model.done {
			_, _, _, complete := model.counts()
			_, _ = fmt.Fprintf(runtime.stdout, "[aih] 诊断已取消 · %d 项已检查 · 未完成项目不代表健康\n", complete)
			return doctor.Report{}, true, &cliExitCode{code: 130}
		}
		if interrupt {
			return model.report, true, &cliExitCode{code: 130}
		}
		if h := buildDoctorHUD(runtime, model.report); h != nil {
			width, _ := terminalSize(runtime.stdout)
			h.width = width
			_, err := fmt.Fprint(runtime.stdout, h.Render())
			return model.report, true, err
		}
		writeDoctorTable(runtime.stdout, model.report)
		return model.report, true, nil
	}
	for {
		key := ""
		select {
		case <-ctx.Done():
			return finish(true)
		case <-terminal.signals:
			return finish(true)
		case next := <-progress:
			model.progress(next, time.Now())
		case report := <-ready:
			// Run sends completion after all observer events. Drain those events
			// first so result timing and final rows cannot appear out of order.
			for len(progress) > 0 {
				model.progress(<-progress, time.Now())
			}
			model.finish(report, time.Now())
		case ev, open := <-terminal.input:
			if !open || ev.err != nil {
				return finish(!model.done)
			}
			if ev.pasted {
				if model.editing {
					model.query = terminalAppendQuery(model.query, ev.text)
					model.follow, model.detailOffset = false, 0
				}
			} else if ev.mouse != nil {
				mouse := *ev.mouse
				if mouse.release {
					continue
				}
				if mouse.wheel != 0 {
					if model.help || model.detail && width < 100 || width >= 100 && mouse.x >= 39 {
						model.detailOffset += mouse.wheel * 3
					} else {
						model.move(mouse.wheel, false)
					}
				} else if mouse.button == 0 {
					if action := terminalHitAction(model.hits, mouse); action != "" {
						if strings.HasPrefix(action, "tab-") {
							model.tab, _ = strconv.Atoi(strings.TrimPrefix(action, "tab-"))
							model.follow, model.detailOffset = false, 0
							model.move(0, false)
						} else {
							key = doctorActionKey(action)
						}
					} else if !model.help && !(width < 100 && model.detail) && mouse.x >= 3 && (width < 100 || mouse.x <= 36) {
						if id, found := model.rowHits[mouse.y]; found {
							model.selected, model.detail, model.follow, model.detailOffset = id, true, false, 0
						}
					}
				}
			} else {
				key = ev.key
			}
		case <-ticker.C:
			w, h := terminalSize(runtime.stdout)
			if w != width || h != height {
				width, height = w, h
			} else if model.done {
				continue
			}
			if terminalMotionEnabled() {
				model.frame++
			}
		}
		if key == "ctrl-c" {
			return finish(true)
		}
		if model.editing {
			switch key {
			case "enter":
				model.editing = false
			case "esc":
				model.editing, model.query = false, ""
			case "ctrl-u":
				model.query = ""
			case "backspace":
				if model.query != "" {
					_, size := utf8.DecodeLastRuneInString(model.query)
					model.query = model.query[:len(model.query)-size]
				}
			default:
				if len([]rune(key)) == 1 {
					model.query = terminalAppendQuery(model.query, key)
				}
			}
			model.follow = false
		} else {
			switch key {
			case "q", "Q":
				return finish(false)
			case "esc":
				switch {
				case model.help:
					model.help, model.detailOffset = false, 0
				case model.detail:
					model.detail, model.detailOffset = false, 0
				case model.query != "":
					model.query = ""
				default:
					return finish(false)
				}
			case "up", "k":
				if model.help || width < 100 && model.detail {
					model.detailOffset--
				} else {
					model.move(-1, false)
				}
			case "down", "j":
				if model.help || width < 100 && model.detail {
					model.detailOffset++
				} else {
					model.move(1, false)
				}
			case "tab", "shift-tab":
				delta := 1
				if key == "shift-tab" {
					delta = -1
				}
				model.changeTab(delta)
			case "home", "end":
				if model.help || width < 100 && model.detail {
					model.detailOffset = 0
					if key == "end" {
						model.detailOffset = model.detailTotal
					}
				} else {
					delta := -len(model.checks)
					if key == "end" {
						delta = len(model.checks)
					}
					model.move(delta, false)
				}
			case "pgup", "left":
				model.detailOffset -= maxInt(1, model.detailRoom)
			case "pgdown", "right":
				model.detailOffset += maxInt(1, model.detailRoom)
			case "enter":
				model.detail, model.detailOffset = !model.detail, 0
			case "f":
				model.follow = true
				if len(model.checks) > 0 {
					model.selected = model.checks[len(model.checks)-1].id
				}
			case "r":
				if model.done {
					start()
				}
			case "/":
				model.editing, model.help, model.detail = true, false, false
			case "?":
				model.help, model.detailOffset = !model.help, 0
			}
		}
		if err := draw(); err != nil {
			return doctor.Report{}, true, err
		}
	}
}

func doctorActionKey(action string) string {
	return map[string]string{"tab": "tab", "detail": "enter", "search": "/", "help": "?", "quit": "q", "rerun": "r", "commit-query": "enter", "clear": "esc", "back": "esc"}[action]
}
