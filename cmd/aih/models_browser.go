package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/madou1217/ai_home/internal/runtime/harnessrun"
)

// A read-only workbench borrows one terminal, never launches a model, and has no
// mutation/default-selection dependency. Enter means inspect, not execute.
func runModelsBrowser(ctx context.Context, runtime commandRuntime, terminal *terminalSession, result harnessrun.ModelsList, origin *serverReadOrigin, back bool) error {
	model := newModelsBrowser(result, origin, back)
	copyCtx, stopCopy := context.WithCancel(ctx)
	defer stopCopy()
	copies := make(chan string, 1)
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()
	width, height := terminalSize(runtime.stdout)
	draw := func() error { return terminal.screen.Draw(model.frame(width, height, time.Now()), width, height) }
	if err := draw(); err != nil {
		return err
	}
	for {
		key := ""
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-terminal.signals:
			return errTerminalInputClosed
		case notice := <-copies:
			model.copying, model.notice = false, notice
		case ev, open := <-terminal.input:
			if !open || ev.err != nil {
				return errTerminalInputClosed
			}
			if ev.pasted {
				if model.finder != nil && model.finder.open {
					model.finder.appendPaste(ev.text)
				} else {
					model.overlay, model.editing = "", true
					model.search(terminalAppendQuery(model.query, ev.text))
				}
			} else if ev.mouse != nil {
				mouse := *ev.mouse
				if mouse.release {
					continue
				}
				if mouse.wheel != 0 {
					if model.finder != nil && model.finder.open {
						continue
					}
					if model.overlay != "" || width >= 100 && mouse.x >= 3+minInt(62, maxInt(38, (width-5)/2))+3 {
						model.moveDetail(mouse.wheel * 3)
					} else {
						model.move(mouse.wheel, false)
					}
				} else if mouse.button == 0 {
					if hit, ok := ofMatchNavDockHit(model.navHits, mouse); ok {
						if hit.IsFinder {
							model.overlay, model.editing = "", false
							model.finder = newOFFinder(buildDefaultFinderItems(newPickerPalette(), ofSidebarSummary{}, nil))
							if err := draw(); err != nil {
								return fmt.Errorf("绘制模型工作台失败: %w", err)
							}
							continue
						}
						if hit.Req.View != ofViewModels {
							return ofNavJumpError{Req: hit.Req}
						}
						continue
					}
					if model.finder != nil && model.finder.open {
						if idx, ok := model.finder.rowHits[mouse.y]; ok {
							model.finder.selected = idx
							if chosen, closed := model.finder.handleKey("enter"); closed && chosen != nil && chosen.Req.View != ofViewModels {
								return ofNavJumpError{Req: chosen.Req}
							}
						}
						if err := draw(); err != nil {
							return fmt.Errorf("绘制模型工作台失败: %w", err)
						}
						continue
					}
					action := terminalHitAction(model.hits, mouse)
					switch {
					case action == "back-servers":
						return nil
					case strings.HasPrefix(action, "tab:"):
						index, _ := strconv.Atoi(strings.TrimPrefix(action, "tab:"))
						if index >= 0 && index < len(model.tabs) {
							model.changeTab(index - model.tab)
						}
					case action != "":
						key = modelsBrowserActionKey(action)
					case mouse.y == height-1 && mouse.x >= 3 && mouse.x < width-2:
						fraction := maxInt(0, minInt(mouse.x-3, width-6))
						if model.overlay != "" {
							model.moveDetail(fraction*maxInt(0, model.detailTotal-model.room)/maxInt(1, width-6) - model.detailOffset)
						} else {
							model.move(fraction*maxInt(0, len(model.visible)-1)/maxInt(1, width-6)-model.selected, false)
						}
					case model.overlay == "":
						if index, ok := model.rowHits[mouse.y]; ok && mouse.x >= 3 && (width < 100 || mouse.x < 3+minInt(62, maxInt(38, (width-5)/2))) {
							next := model.items[model.visible[index]].model.ID
							elapsed := time.Since(model.lastClickAt)
							if next == model.lastClick && elapsed >= 50*time.Millisecond && elapsed <= 400*time.Millisecond {
								key = "enter"
							}
							model.selected, model.lastClick, model.lastClickAt, model.detailOffset = index, next, time.Now(), 0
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
			} else if at, _ := model.motion.position(time.Now()); at == model.paintOffset && (!model.copying || !terminalMotionEnabled()) {
				continue
			}
		}
		if key == "ctrl-y" {
			model.editing = false
		}
		if key == "ctrl-c" {
			return lsExitCode(130)
		}
		if model.finder != nil && model.finder.open {
			if key != "" {
				if chosen, closed := model.finder.handleKey(key); closed && chosen != nil && chosen.Req.View != ofViewModels {
					return ofNavJumpError{Req: chosen.Req}
				}
			}
			if err := draw(); err != nil {
				return fmt.Errorf("绘制模型工作台失败: %w", err)
			}
			continue
		}
		if key == "ctrl-k" {
			model.overlay, model.editing = "", false
			model.finder = newOFFinder(buildDefaultFinderItems(newPickerPalette(), ofSidebarSummary{}, nil))
			if err := draw(); err != nil {
				return fmt.Errorf("绘制模型工作台失败: %w", err)
			}
			continue
		}
		if key == "quit" {
			return nil
		}
		if model.editing {
			switch key {
			case "enter":
				model.editing = false
			case "esc":
				model.editing = false
				model.search("")
			case "ctrl-u":
				model.search("")
			case "backspace":
				if model.query != "" {
					_, size := utf8.DecodeLastRuneInString(model.query)
					model.search(model.query[:len(model.query)-size])
				}
			default:
				if len([]rune(key)) == 1 {
					model.search(terminalAppendQuery(model.query, key))
				}
			}
		} else {
			overlay := model.overlay != ""
			switch key {
			case "q", "Q", "esc":
				if overlay {
					model.overlay, model.detailOffset = "", 0
				} else if key == "esc" && model.query != "" {
					model.search("")
				} else {
					return nil
				}
			case "/":
				model.overlay, model.editing = "", true
			case "ctrl-u":
				model.search("")
			case "enter":
				if model.selection() != nil {
					model.overlay, model.detailOffset = "details", 0
				}
			case "?":
				if model.overlay == "help" {
					model.overlay = ""
				} else {
					model.overlay = "help"
				}
				model.detailOffset = 0
			case "tab", "shift-tab":
				delta := 1
				if key == "shift-tab" {
					delta = -1
				}
				model.changeTab(delta)
			case "up", "k":
				if overlay {
					model.moveDetail(-1)
				} else {
					model.move(-1, false)
				}
			case "down", "j":
				if overlay {
					model.moveDetail(1)
				} else {
					model.move(1, false)
				}
			case "n":
				model.move(1, true)
			case "N":
				model.move(-1, true)
			case "pgup", "left":
				if overlay {
					model.moveDetail(-model.room)
				} else {
					model.move(-model.pageSize, false)
				}
			case "pgdown", "right", " ":
				if overlay {
					model.moveDetail(model.room)
				} else {
					model.move(model.pageSize, false)
				}
			case "home":
				if overlay {
					model.moveDetail(-model.detailTotal)
				} else {
					model.move(-len(model.visible), false)
				}
			case "end":
				if overlay {
					model.moveDetail(model.detailTotal)
				} else {
					model.move(len(model.visible), false)
				}
			case "y", "ctrl-y":
				if selected := model.selection(); selected != nil && !model.copying {
					// Public IDs are data, never shell fragments. Reject control characters
					// instead of silently copying a normalized/different identifier.
					value := selected.ID
					if strings.IndexFunc(value, unicode.IsControl) >= 0 {
						model.notice = "模型 ID 含控制字符，未复制；可检查 --json 原始目录"
						break
					}
					model.copying = true
					go func(value string) {
						notice := "已复制模型 ID  " + lsCleanLine(value)
						if err := copyTerminalText(copyCtx, value); err != nil {
							notice = err.Error()
						}
						select {
						case copies <- notice:
						case <-copyCtx.Done():
						}
					}(value)
				}
			default:
				if len([]rune(key)) == 1 {
					model.overlay, model.editing = "", true
					model.search(terminalAppendQuery(model.query, key))
				}
			}
		}
		if err := draw(); err != nil {
			return fmt.Errorf("绘制模型工作台失败: %w", err)
		}
	}
}

func modelsBrowserActionKey(action string) string {
	return map[string]string{"detail": "enter", "copy": "y", "search": "/", "help": "?", "quit": "quit", "close-overlay": "esc", "next-tab": "tab", "commit-query": "enter", "clear-query": "ctrl-u", "cancel-query": "esc", "interrupt": "ctrl-c"}[action]
}
