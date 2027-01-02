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

// runModelsBrowser：只读模型目录工作室。
// 绝不启动模型、绝不修改默认配置；支持一等公民 Provider 分段直选（点击 / Tab / 1-9 / [ ]）、
// 多选能力筛选芯片（视觉 / 推理 / 生图）、分栏/卡片双视图、极速搜索与一键复制 ID / 调用命令。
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
	copyValue := func(label, value string) {
		if model.copying {
			return
		}
		if strings.IndexFunc(value, unicode.IsControl) >= 0 {
			model.notice = "内容含控制字符，未复制；可检查 --json 原始目录"
			model.noticeUntil = time.Now().Add(3 * time.Second)
			return
		}
		model.copying = true
		go func(lbl, val string) {
			notice := "已复制" + lbl + "  " + lsCleanLine(val)
			if err := copyTerminalText(copyCtx, val); err != nil {
				notice = err.Error()
			}
			select {
			case copies <- notice:
			case <-copyCtx.Done():
			}
		}(label, value)
	}

	for {
		key := ""
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-terminal.signals:
			return errTerminalInputClosed
		case notice := <-copies:
			model.copying = false
			model.notice = notice
			model.noticeUntil = time.Now().Add(3 * time.Second)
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
					if model.overlay != "" {
						model.moveDetail(mouse.wheel * 3)
					} else if model.cardMode && model.cardTotalPages > 1 {
						if mouse.wheel > 0 {
							model.stepCardPage(1)
						} else {
							model.stepCardPage(-1)
						}
					} else if model.splitX > 0 && mouse.x >= model.splitX {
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
					case action == "prov:prev":
						model.changeProviderTab(-1)
					case action == "prov:next":
						model.changeProviderTab(1)
					case strings.HasPrefix(action, "prov:"):
						idx, err := strconv.Atoi(strings.TrimPrefix(action, "prov:"))
						if err == nil {
							model.setProviderTab(idx)
						}
					case action == "cap-vision":
						model.toggleVision()
					case action == "cap-reasoning":
						model.toggleReasoning()
					case action == "cap-image-out":
						model.toggleImageOut()
					case action == "cycle-sort":
						model.cycleSort()
					case action == "mode-studio":
						if model.cardMode {
							model.cardMode = false
							model.detailOffset = 0
							model.growStart = time.Now()
						}
					case action == "mode-cards":
						if !model.cardMode {
							model.cardMode = true
							model.detailOffset = 0
							model.growStart = time.Now()
						}
					case action == "prev-page":
						if model.cardMode {
							model.stepCardPage(-1)
						} else {
							model.move(-maxInt(1, model.pageSize), false)
						}
					case action == "next-page":
						if model.cardMode {
							model.stepCardPage(1)
						} else {
							model.move(maxInt(1, model.pageSize), false)
						}
					case action == "copy-cmd":
						if selected := model.selection(); selected != nil {
							copyValue("调用命令", modelQuickLaunchCmd(*selected))
						}
					case action != "":
						key = modelsBrowserActionKey(action)
					case model.overlay == "" && model.cardMode:
						for _, ch := range model.cardHits {
							if mouse.x >= ch.x && mouse.x < ch.x+ch.width && mouse.y >= ch.y && mouse.y < ch.y+ch.height {
								if ch.index >= 0 && ch.index < len(model.visible) {
									next := model.items[model.visible[ch.index]].model.ID
									elapsed := time.Since(model.lastClickAt)
									if next == model.lastClick && elapsed >= 50*time.Millisecond && elapsed <= 420*time.Millisecond {
										key = "enter"
									}
									model.selected, model.lastClick, model.lastClickAt, model.detailOffset = ch.index, next, time.Now(), 0
								}
								break
							}
						}
					case model.overlay == "":
						if index, ok := model.rowHits[mouse.y]; ok && mouse.x >= 3 && (model.splitX == 0 || mouse.x < model.splitX) {
							if index >= 0 && index < len(model.visible) {
								next := model.items[model.visible[index]].model.ID
								elapsed := time.Since(model.lastClickAt)
								if next == model.lastClick && elapsed >= 50*time.Millisecond && elapsed <= 420*time.Millisecond {
									key = "enter"
								}
								model.selected, model.lastClick, model.lastClickAt, model.detailOffset = index, next, time.Now(), 0
							}
						}
					}
				}
			} else {
				key = ev.key
			}
		case <-ticker.C:
			w, h := terminalSize(runtime.stdout)
			_, growing := ofGrowFactor(model.growStart, time.Now())
			if w != width || h != height {
				width, height = w, h
			} else if at, _ := model.motion.position(time.Now()); at == model.paintOffset && !growing && (!model.copying || !terminalMotionEnabled()) {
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
				} else if key == "esc" && model.hasAnyFilter() {
					model.resetFilters()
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
			case "v", "V":
				if !overlay {
					model.cardMode = !model.cardMode
					model.detailOffset = 0
					model.growStart = time.Now()
				}
			case "i", "I":
				model.toggleVision()
			case "r", "R":
				model.toggleReasoning()
			case "g", "G":
				if model.totalImageOut > 0 {
					model.toggleImageOut()
				}
			case "o", "O":
				model.cycleSort()
			case "tab", "]":
				model.changeProviderTab(1)
			case "shift-tab", "[":
				model.changeProviderTab(-1)
			case "0", "1", "2", "3", "4", "5", "6", "7", "8", "9":
				idx := int(key[0] - '0')
				if idx < len(model.providerTabs) {
					model.setProviderTab(idx)
				}
			case "up", "k":
				if overlay {
					model.moveDetail(-1)
				} else if model.cardMode && model.gridCols == 2 {
					model.move(-2, false)
				} else {
					model.move(-1, false)
				}
			case "down", "j":
				if overlay {
					model.moveDetail(1)
				} else if model.cardMode && model.gridCols == 2 {
					model.move(2, false)
				} else {
					model.move(1, false)
				}
			case "left":
				if overlay {
					model.moveDetail(-model.room)
				} else if model.cardMode {
					model.move(-1, false)
				} else {
					model.move(-maxInt(1, model.pageSize), false)
				}
			case "right":
				if overlay {
					model.moveDetail(model.room)
				} else if model.cardMode {
					model.move(1, false)
				} else {
					model.move(maxInt(1, model.pageSize), false)
				}
			case "pgup":
				if overlay {
					model.moveDetail(-model.room)
				} else if model.cardMode {
					model.stepCardPage(-1)
				} else {
					model.move(-maxInt(1, model.pageSize), false)
				}
			case "pgdown", " ":
				if overlay {
					model.moveDetail(model.room)
				} else if model.cardMode {
					model.stepCardPage(1)
				} else {
					model.move(maxInt(1, model.pageSize), false)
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
			case "n":
				model.move(1, true)
			case "N":
				model.move(-1, true)
			case "y", "ctrl-y":
				if selected := model.selection(); selected != nil {
					copyValue("模型 ID", selected.ID)
				}
			case "c", "C":
				if selected := model.selection(); selected != nil {
					copyValue("调用命令", modelQuickLaunchCmd(*selected))
				}
			}
		}
		if err := draw(); err != nil {
			return fmt.Errorf("绘制模型工作台失败: %w", err)
		}
	}
}

func modelsBrowserActionKey(action string) string {
	return map[string]string{
		"detail":        "enter",
		"copy":          "y",
		"search":        "/",
		"help":          "?",
		"quit":          "quit",
		"close-overlay": "esc",
		"next-tab":      "tab",
		"toggle-view":   "v",
		"commit-query":  "enter",
		"clear-query":   "ctrl-u",
		"cancel-query":  "esc",
		"interrupt":     "ctrl-c",
	}[action]
}
