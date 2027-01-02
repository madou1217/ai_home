package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/madou1217/ai_home/internal/runtime/terminaltitle"
)

// Bare `aih` opens the OpenFactory-style multi-view AI Home Cockpit; explicit
// --help, pipes and opt-out retain reports. AIH_COCKPIT=0 enters the command
// navigator directly.
func runCommandNavigator(ctx context.Context, runtime commandRuntime) (bool, error) {
	if !terminalInteractive(runtime.stdin, runtime.stdout) || readEnv(runtime.lookupEnv, "AIH_PAGER") == "0" {
		return false, nil
	}
	if readEnv(runtime.lookupEnv, "AIH_COCKPIT") != "0" {
		return true, runOFNavLoop(ctx, runtime, ofNavRequest{View: ofViewHome})
	}
	model := &commandNavigatorModel{catalog: loadNavigatorCatalog()}
	var terminal *terminalSession
	open := func() error {
		var err error
		terminal, err = openTerminalSessionInput(runtime, pickerInputOptions{includePaste: true, commandKeys: true})
		if err == nil && terminal != nil {
			if providerTerminalTitleEnabled(runtime) {
				terminaltitle.Write(runtime.stdout, "aih · 命令导航")
			}
			width, height := terminalSize(runtime.stdout)
			return terminal.screen.Draw(model.frame(width, height, time.Now()), width, height)
		}
		return err
	}
	if err := open(); err != nil || terminal == nil {
		if terminal != nil {
			terminal.close()
			return true, err
		}
		return false, nil
	}
	defer func() {
		if terminal != nil {
			terminal.close()
		}
	}()
	copyResult := make(chan string, 1)
	copyCtx, stopCopy := context.WithCancel(ctx)
	defer stopCopy()
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()
	width, height := terminalSize(runtime.stdout)
	draw := func() error { return terminal.screen.Draw(model.frame(width, height, time.Now()), width, height) }
	for {
		key := ""
		select {
		case <-ctx.Done():
			return true, ctx.Err()
		case <-terminal.signals:
			return true, &cliExitCode{code: 129}
		case result := <-copyResult:
			model.copying, model.notice = false, result
		case ev, available := <-terminal.input:
			if !available || ev.err != nil {
				return true, nil
			}
			if ev.pasted {
				model.search(terminalAppendQuery(model.location.query, ev.text))
			} else if ev.mouse != nil {
				mouse := *ev.mouse
				if mouse.release {
					continue
				}
				if mouse.wheel != 0 {
					if model.detail || model.help || width >= 100 && mouse.x >= minInt(50, maxInt(36, (width-5)*2/5))+6 {
						model.detailOffset += mouse.wheel * 3
					} else {
						model.move(mouse.wheel, false, time.Now())
					}
				} else if mouse.button == 0 {
					action := terminalHitAction(model.hits, mouse)
					switch {
					case action == "root":
						model.location, model.back = navigatorLocation{}, nil
						model.detail, model.help, model.detailOffset = false, false, 0
						model.motion.snap(0)
					case strings.HasPrefix(action, "group:"):
						group, _ := strconv.Atoi(strings.TrimPrefix(action, "group:"))
						model.changeGroup(group - model.location.group)
					case strings.HasPrefix(action, "path:"):
						path := strings.TrimPrefix(action, "path:")
						if model.catalog.entries[path] != nil {
							model.location, model.back = navigatorLocation{path: path}, nil
							model.detail, model.help, model.detailOffset = false, false, 0
							model.motion.snap(0)
						}
					case action != "":
						key = navigatorActionKey(action)
					case !model.detail && !model.help:
						limit := width - 3
						if width >= 100 {
							limit = 3 + minInt(50, maxInt(36, (width-5)*2/5))
						}
						if mouse.x >= 3 && mouse.x < limit {
							if id, found := model.rowHits[mouse.y]; found {
								now := time.Now()
								elapsed := now.Sub(model.lastClickAt)
								if id == model.lastClick && elapsed >= 50*time.Millisecond && elapsed <= 400*time.Millisecond {
									key = "enter"
								}
								model.location.selected, model.lastClick, model.lastClickAt, model.detailOffset = id, id, now, 0
							}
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
				model.listRoom = 0 // resize reanchors the selected entry
			} else if at, _ := model.motion.position(time.Now()); model.detail || model.help || at == model.paintOffset {
				continue
			}
		}
		if key == "ctrl-c" {
			return true, &cliExitCode{code: 130}
		}
		requestOpen := false
		switch key {
		case "esc", "left":
			if !model.goBack() {
				return true, nil
			}
		case "backspace":
			if model.location.query != "" {
				_, size := utf8.DecodeLastRuneInString(model.location.query)
				model.search(model.location.query[:len(model.location.query)-size])
			} else {
				model.goBack()
			}
		case "ctrl-u":
			model.search("")
		case "enter":
			if model.help {
				model.help, model.detailOffset = false, 0
			} else if !model.enter(model.selected()) {
				if len(navigatorEntryAction(model.selected()).args) > 0 {
					requestOpen = true
				} else {
					model.detail, model.detailOffset = true, 0
				}
			}
		case "ctrl-o":
			if len(navigatorEntryAction(model.selected()).args) > 0 {
				requestOpen = true
			} else {
				model.notice = "此入口仅浏览子命令与用法；不会直接执行管理或启动操作"
			}
		case "ctrl-y":
			if entry := model.selected(); entry != nil && !model.copying {
				model.copying, model.notice = true, "正在复制固定命令入口…"
				go func(entry *navigatorEntry) {
					result := copyNavigatorCommand(copyCtx, entry)
					select {
					case copyResult <- result:
					case <-copyCtx.Done():
					}
				}(entry)
			}
		case "right":
			model.detail, model.help, model.detailOffset = true, false, 0
		case "?":
			model.help, model.detailOffset = !model.help, 0
		case "tab", "shift-tab":
			delta := 1
			if key == "shift-tab" {
				delta = -1
			}
			model.changeGroup(delta)
		case "up", "down", "pgup", "pgdown", "home", "end":
			if model.detail || model.help {
				switch key {
				case "up":
					model.detailOffset--
				case "down":
					model.detailOffset++
				case "pgup":
					model.detailOffset -= maxInt(1, model.detailRoom)
				case "pgdown":
					model.detailOffset += maxInt(1, model.detailRoom)
				case "home":
					model.detailOffset = 0
				case "end":
					model.detailOffset = model.detailTotal
				}
			} else {
				delta := map[string]int{"up": -1, "down": 1, "pgup": -maxInt(1, model.listRoom), "pgdown": maxInt(1, model.listRoom), "home": -len(model.catalog.ordered), "end": len(model.catalog.ordered)}[key]
				model.move(delta, false, time.Now())
			}
		case "/":
			if model.location.query != "" {
				model.search(terminalAppendQuery(model.location.query, key))
			}
		case "", "other":
		default:
			if len([]rune(key)) == 1 {
				model.search(terminalAppendQuery(model.location.query, key))
			}
		}
		if requestOpen {
			entry := model.selected()
			terminal.close()
			terminal = nil
			result := runNavigatorCommand(ctx, runtime, entry)
			if ctx.Err() != nil {
				return true, ctx.Err()
			}
			switch {
			case result.err != nil:
				model.notice = "无法打开视图 · " + lsCleanLine(result.err.Error())
			case result.code == 130:
				model.notice = "子视图已中断（130）· 已返回命令导航"
			case result.code < 0:
				model.notice = "子视图被信号结束 · 已恢复终端"
			default:
				model.notice = fmt.Sprintf("已返回 · aih %s · 退出码 %d", entry.key, result.code)
			}
			model.listRoom = 0
			if err := open(); err != nil || terminal == nil {
				if err != nil {
					return true, err
				}
				return true, nil
			}
			width, height = terminalSize(runtime.stdout)
		}
		if err := draw(); err != nil {
			return true, err
		}
	}
}

func navigatorActionKey(action string) string {
	return map[string]string{"enter": "enter", "group": "tab", "detail": "right", "copy": "ctrl-y", "open": "ctrl-o", "help": "?", "back": "esc", "quit": "ctrl-c"}[action]
}

// runCommandNavigatorBorrowed 在驾驶舱共享的 terminalSession 内运行完整 49 命令导航器。
// Esc 在顶层返回驾驶舱首页；若选中某个可直接打开的只读视图，返回对应的跨视图请求。
func runCommandNavigatorBorrowed(
	ctx context.Context,
	runtime commandRuntime,
	terminal *terminalSession,
	catalog *navigatorCatalog,
	initialQuery string,
) (*ofNavRequest, error) {
	if terminal == nil {
		return nil, nil
	}
	if catalog == nil {
		catalog = loadNavigatorCatalog()
	}
	model := &commandNavigatorModel{catalog: catalog}
	if initialQuery != "" {
		model.search(initialQuery)
	}
	if providerTerminalTitleEnabled(runtime) {
		terminaltitle.Write(runtime.stdout, "aih · 命令导航")
	}
	width, height := terminalSize(runtime.stdout)
	draw := func() error { return terminal.screen.Draw(model.frame(width, height, time.Now()), width, height) }
	if err := draw(); err != nil {
		return nil, err
	}
	copyResult := make(chan string, 1)
	copyCtx, stopCopy := context.WithCancel(ctx)
	defer stopCopy()
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()

	for {
		key := ""
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-terminal.signals:
			return nil, &cliExitCode{code: 129}
		case result := <-copyResult:
			model.copying, model.notice = false, result
		case ev, available := <-terminal.input:
			if !available || ev.err != nil {
				return nil, nil
			}
			if ev.pasted {
				model.search(terminalAppendQuery(model.location.query, ev.text))
			} else if ev.mouse != nil {
				mouse := *ev.mouse
				if mouse.release {
					continue
				}
				if mouse.wheel != 0 {
					if model.detail || model.help || width >= 100 && mouse.x >= minInt(50, maxInt(36, (width-5)*2/5))+6 {
						model.detailOffset += mouse.wheel * 3
					} else {
						model.move(mouse.wheel, false, time.Now())
					}
				} else if mouse.button == 0 {
					action := terminalHitAction(model.hits, mouse)
					switch {
					case action == "root":
						model.location, model.back = navigatorLocation{}, nil
						model.detail, model.help, model.detailOffset = false, false, 0
						model.motion.snap(0)
					case strings.HasPrefix(action, "group:"):
						group, _ := strconv.Atoi(strings.TrimPrefix(action, "group:"))
						model.changeGroup(group - model.location.group)
					case strings.HasPrefix(action, "path:"):
						path := strings.TrimPrefix(action, "path:")
						if model.catalog.entries[path] != nil {
							model.location, model.back = navigatorLocation{path: path}, nil
							model.detail, model.help, model.detailOffset = false, false, 0
							model.motion.snap(0)
						}
					case action != "":
						key = navigatorActionKey(action)
					case !model.detail && !model.help:
						if id, found := model.rowHits[mouse.y]; found {
							now := time.Now()
							elapsed := now.Sub(model.lastClickAt)
							if id == model.lastClick && elapsed >= 50*time.Millisecond && elapsed <= 400*time.Millisecond {
								key = "enter"
							}
							model.location.selected, model.lastClick, model.lastClickAt, model.detailOffset = id, id, now, 0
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
				model.listRoom = 0
			} else if at, _ := model.motion.position(time.Now()); model.detail || model.help || at == model.paintOffset {
				continue
			}
		}
		if key == "ctrl-c" {
			return nil, &cliExitCode{code: 130}
		}
		requestOpen := false
		switch key {
		case "esc", "left":
			if !model.goBack() {
				return nil, nil
			}
		case "backspace":
			if model.location.query != "" {
				_, size := utf8.DecodeLastRuneInString(model.location.query)
				model.search(model.location.query[:len(model.location.query)-size])
			} else {
				model.goBack()
			}
		case "ctrl-u":
			model.search("")
		case "enter":
			if model.help {
				model.help, model.detailOffset = false, 0
			} else if !model.enter(model.selected()) {
				if len(navigatorEntryAction(model.selected()).args) > 0 {
					requestOpen = true
				} else {
					model.detail, model.detailOffset = true, 0
				}
			}
		case "ctrl-o":
			if len(navigatorEntryAction(model.selected()).args) > 0 {
				requestOpen = true
			} else {
				model.notice = "此入口仅浏览子命令与用法；不会直接执行管理或启动操作"
			}
		case "ctrl-y":
			if entry := model.selected(); entry != nil && !model.copying {
				model.copying, model.notice = true, "正在复制固定命令入口…"
				go func(entry *navigatorEntry) {
					result := copyNavigatorCommand(copyCtx, entry)
					select {
					case copyResult <- result:
					case <-copyCtx.Done():
					}
				}(entry)
			}
		case "right":
			model.detail, model.help, model.detailOffset = true, false, 0
		case "?":
			model.help, model.detailOffset = !model.help, 0
		case "tab", "shift-tab":
			delta := 1
			if key == "shift-tab" {
				delta = -1
			}
			model.changeGroup(delta)
		case "up", "down", "pgup", "pgdown", "home", "end":
			if model.detail || model.help {
				switch key {
				case "up":
					model.detailOffset--
				case "down":
					model.detailOffset++
				case "pgup":
					model.detailOffset -= maxInt(1, model.detailRoom)
				case "pgdown":
					model.detailOffset += maxInt(1, model.detailRoom)
				case "home":
					model.detailOffset = 0
				case "end":
					model.detailOffset = model.detailTotal
				}
			} else {
				delta := map[string]int{"up": -1, "down": 1, "pgup": -maxInt(1, model.listRoom), "pgdown": maxInt(1, model.listRoom), "home": -len(model.catalog.ordered), "end": len(model.catalog.ordered)}[key]
				model.move(delta, false, time.Now())
			}
		case "/":
			if model.location.query != "" {
				model.search(terminalAppendQuery(model.location.query, key))
			}
		case "", "other":
		default:
			if len([]rune(key)) == 1 {
				model.search(terminalAppendQuery(model.location.query, key))
			}
		}
		if requestOpen {
			if req := navigatorEntryToCockpitReq(model.selected()); req != nil {
				return req, nil
			}
			model.detail, model.detailOffset = true, 0
		}
		if err := draw(); err != nil {
			return nil, err
		}
	}
}

func navigatorEntryToCockpitReq(entry *navigatorEntry) *ofNavRequest {
	if entry == nil {
		return nil
	}
	action := navigatorEntryAction(entry)
	if len(action.args) == 0 {
		return nil
	}
	switch action.args[0] {
	case "ls":
		return &ofNavRequest{View: ofViewAccounts}
	case "ss":
		return &ofNavRequest{View: ofViewSessions}
	case "usage", "summary":
		return &ofNavRequest{View: ofViewUsage}
	case "models":
		return &ofNavRequest{View: ofViewModels}
	case "app":
		return &ofNavRequest{View: ofViewApps}
	case "server":
		if len(action.args) > 1 && action.args[1] == "ls" {
			return &ofNavRequest{View: ofViewServers}
		}
	case "doctor":
		return &ofNavRequest{View: ofViewDoctor}
	case "resume":
		return &ofNavRequest{View: ofViewResume}
	}
	return nil
}
