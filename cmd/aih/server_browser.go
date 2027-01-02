package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/madou1217/ai_home/internal/adapters/accounts/managementapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuicontrolplaneapi"
)

type serverBrowserEntry struct {
	id, name, endpoint string
	local, active      bool
	keyConfigured      bool
}

type serverBrowserModel struct {
	entries  []serverBrowserEntry
	selected int
	query    string
	editing  bool
	message  string
	pageSize int
	navHits  []ofNavDockHit
	finder   *ofFinderModel
	hits     []serverBrowserHit
}

type serverBrowserHit struct{ x, y, width, height, index int }

func (m *serverBrowserModel) filtered() []serverBrowserEntry {
	out := make([]serverBrowserEntry, 0, len(m.entries))
	query := strings.ToLower(strings.TrimSpace(m.query))
	for _, entry := range m.entries {
		if query == "" || strings.Contains(strings.ToLower(entry.name+" "+entry.id+" "+entry.endpoint), query) {
			out = append(out, entry)
		}
	}
	return out
}

func (m *serverBrowserModel) move(delta int) {
	m.selected = maxInt(0, minInt(m.selected+delta, len(m.filtered())-1))
	m.message = ""
}

func (m *serverBrowserModel) appendQuery(text string) {
	runes := []rune(m.query + strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, text))
	if len(runes) > lsMaxQueryRunes {
		runes = runes[:lsMaxQueryRunes]
	}
	m.query, m.selected, m.message = string(runes), 0, ""
}

func (m *serverBrowserModel) reload(ctx context.Context, home string) error {
	selectedID, selectedLocal := "", false
	if filtered := m.filtered(); m.selected < len(filtered) {
		selectedID, selectedLocal = filtered[m.selected].id, filtered[m.selected].local
	}
	store, err := webuicontrolplaneapi.ListProfiles(ctx, home)
	if err != nil {
		return err
	}
	m.entries = []serverBrowserEntry{{name: "本机", endpoint: "本地账号库", local: true}}
	active := textValueFromMap(store, "activeProfileId")
	for _, profile := range profileList(store) {
		id := textValueFromMap(profile, "id")
		m.entries = append(m.entries, serverBrowserEntry{
			id: id, name: textValueFromMap(profile, "name"), endpoint: textValueFromMap(profile, "endpoint"),
			active: id == active, keyConfigured: strings.TrimSpace(textValueFromMap(profile, "managementKey")) != "",
		})
	}
	m.selected = 0
	for i, entry := range m.filtered() {
		if entry.id == selectedID && entry.local == selectedLocal {
			m.selected = i
			break
		}
	}
	return nil
}

// serverBrowserView keeps selection, input and screen ownership shared while
// each read-only command supplies its scope and a focused borrowed-terminal view.
type serverBrowserView struct {
	scope, content, localEndpoint, example string
	commandKeys                            bool
	open                                   func(context.Context, serverBrowserEntry, *terminalSession) error
}

func runServerBrowser(ctx context.Context, home string, runtime commandRuntime, options lsOptions) error {
	scope := "全部账号"
	if len(options.Providers) > 0 {
		scope = strings.Join(options.Providers, ", ")
	}
	if options.FilterID > 0 {
		scope += fmt.Sprintf(" · #%d", options.FilterID)
	}
	return runServerViewBrowser(ctx, home, runtime, serverBrowserView{
		scope: scope, content: "账号", localEndpoint: "本地账号库", example: "aih ls --server <name|id>",
		open: func(ctx context.Context, entry serverBrowserEntry, terminal *terminalSession) error {
			next := options
			next.Server, next.SelectServer = entry.id, false
			return runLSListOnTerminal(ctx, runtime, next, terminal)
		},
	})
}

// Navigation only: no activation, probe, mutation or refresh; one terminal owner.
func runServerViewBrowser(ctx context.Context, home string, runtime commandRuntime, view serverBrowserView) error {
	model := &serverBrowserModel{pageSize: 1}
	if err := model.reload(ctx, home); err != nil {
		return err
	}
	terminal, err := openTerminalSessionInput(runtime, pickerInputOptions{includePaste: true, commandKeys: true})
	if err != nil {
		return err
	}
	if terminal == nil {
		return fmt.Errorf("当前终端不支持交互选择，请使用 %s", view.example)
	}
	defer terminal.close()
	draw := func() error {
		width, height := terminalSize(runtime.stdout)
		return terminal.screen.Draw(buildServerBrowserFrame(model, view, width, height), width, height)
	}
	if err := draw(); err != nil {
		return err
	}
	ticker := time.NewTicker(lsTickInterval)
	defer ticker.Stop()
	width, height := terminalSize(runtime.stdout)
	for {
		openSelected := false
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-terminal.signals:
			return nil
		case ev, open := <-terminal.input:
			if !open || ev.err != nil {
				return nil
			}
			if ev.pasted {
				if model.finder != nil && model.finder.open {
					model.finder.appendPaste(ev.text)
				} else if model.editing {
					model.appendQuery(ev.text)
				}
			} else if ev.mouse != nil {
				mouse := ev.mouse
				if !mouse.release {
					if mouse.wheel != 0 {
						if model.finder == nil || !model.finder.open {
							model.move(mouse.wheel)
						}
					} else if mouse.button == 0 {
						if hit, ok := ofMatchNavDockHit(model.navHits, *mouse); ok {
							if hit.IsFinder {
								model.editing = false
								model.finder = newOFFinder(buildDefaultFinderItems(newPickerPalette(), ofSidebarSummary{}, model.entries))
							} else if hit.Req.View != ofViewServers {
								ofPrepareNavTransition(runtime.stdout, hit.Req)
								terminal.close()
								return runOFNavLoop(ctx, runtime, hit.Req)
							}
						} else if model.finder != nil && model.finder.open {
							if idx, ok := model.finder.rowHits[mouse.y]; ok {
								model.finder.selected = idx
								if chosen, closed := model.finder.handleKey("enter"); closed && chosen != nil && chosen.Req.View != ofViewServers {
									ofPrepareNavTransition(runtime.stdout, chosen.Req)
									terminal.close()
									return runOFNavLoop(ctx, runtime, chosen.Req)
								}
							}
						} else {
							for _, hit := range model.hits {
								if mouse.y >= hit.y && mouse.y < hit.y+hit.height && mouse.x >= hit.x && mouse.x < hit.x+hit.width {
									model.selected, openSelected = hit.index, true
									break
								}
							}
						}
					}
				}
			} else {
				if ev.key == "ctrl-c" {
					return lsExitCode(130)
				}
				if model.finder != nil && model.finder.open {
					if chosen, closed := model.finder.handleKey(ev.key); closed && chosen != nil && chosen.Req.View != ofViewServers {
						ofPrepareNavTransition(runtime.stdout, chosen.Req)
						terminal.close()
						return runOFNavLoop(ctx, runtime, chosen.Req)
					}
					if err := draw(); err != nil {
						return err
					}
					continue
				}
				switch ev.key {
				case "ctrl-k":
					model.editing = false
					model.finder = newOFFinder(buildDefaultFinderItems(newPickerPalette(), ofSidebarSummary{}, model.entries))
				case "enter":
					if model.editing {
						model.editing = false
					} else {
						openSelected = true
					}
				case "esc":
					if model.editing || model.query != "" {
						model.query, model.editing, model.selected = "", false, 0
					} else {
						return nil
					}
				case "q", "Q":
					if model.editing {
						model.appendQuery(ev.key)
					} else {
						return nil
					}
				case "/":
					if model.editing {
						model.appendQuery("/")
					} else {
						model.editing = true
					}
				case "backspace":
					if model.editing && model.query != "" {
						_, size := utf8.DecodeLastRuneInString(model.query)
						model.query = model.query[:len(model.query)-size]
						model.selected = 0
					}
				case "ctrl-u":
					model.query, model.selected = "", 0
				case "tab", "shift-tab":
					n := len(model.filtered())
					if n > 0 {
						delta := 1
						if ev.key == "shift-tab" {
							delta = -1
						}
						model.selected = (model.selected + delta + n) % n
						model.message = ""
					}
				case "up":
					model.move(-1)
				case "down":
					model.move(1)
				case "pgup", "left":
					model.move(-model.pageSize)
				case "pgdown", "right":
					model.move(model.pageSize)
				case "home":
					model.move(-len(model.entries))
				case "end":
					model.move(len(model.entries))
				default:
					if model.editing && len([]rune(ev.key)) == 1 {
						model.appendQuery(ev.key)
					} else {
						switch ev.key {
						case "r":
							model.message = ""
							if err := model.reload(ctx, home); err != nil {
								model.message = "读取配置失败，请按 r 重试"
							}
						case "h":
							req := ofNavRequest{View: ofViewHome}
							ofPrepareNavTransition(runtime.stdout, req)
							terminal.close()
							return runOFNavLoop(ctx, runtime, req)
						case "a":
							req := ofNavRequest{View: ofViewAccounts}
							ofPrepareNavTransition(runtime.stdout, req)
							terminal.close()
							return runOFNavLoop(ctx, runtime, req)
						case "w":
							req := ofNavRequest{View: ofViewSessions}
							ofPrepareNavTransition(runtime.stdout, req)
							terminal.close()
							return runOFNavLoop(ctx, runtime, req)
						case "s":
							req := ofNavRequest{View: ofViewUsage}
							ofPrepareNavTransition(runtime.stdout, req)
							terminal.close()
							return runOFNavLoop(ctx, runtime, req)
						case "m":
							req := ofNavRequest{View: ofViewModels}
							ofPrepareNavTransition(runtime.stdout, req)
							terminal.close()
							return runOFNavLoop(ctx, runtime, req)
						case "p":
							req := ofNavRequest{View: ofViewApps}
							ofPrepareNavTransition(runtime.stdout, req)
							terminal.close()
							return runOFNavLoop(ctx, runtime, req)
						case "g":
							req := ofNavRequest{View: ofViewCommand, Args: []string{"proxy", "pool"}}
							ofPrepareNavTransition(runtime.stdout, req)
							terminal.close()
							return runOFNavLoop(ctx, runtime, req)
						case "D":
							req := ofNavRequest{View: ofViewDoctor}
							ofPrepareNavTransition(runtime.stdout, req)
							terminal.close()
							return runOFNavLoop(ctx, runtime, req)
						}
					}
				}
			}
		case <-ticker.C:
			nextWidth, nextHeight := terminalSize(runtime.stdout)
			if nextWidth == width && nextHeight == height {
				continue
			}
			width, height = nextWidth, nextHeight
		}
		entries := model.filtered()
		if openSelected && model.selected < len(entries) {
			entry := entries[model.selected]
			model.editing, model.message = false, ""
			err := view.open(ctx, entry, terminal)
			if jumpReq, jumped := ofExtractNavJump(err); jumped {
				ofPrepareNavTransition(runtime.stdout, jumpReq)
				terminal.close()
				return runOFNavLoop(ctx, runtime, jumpReq)
			}
			if errors.Is(err, errTerminalInputClosed) {
				return nil
			}
			var silent silentExit
			if errors.As(err, &silent) {
				return err
			}
			if err != nil {
				model.message = serverBrowserError(err)
			}
			width, height = terminalSize(runtime.stdout)
		}
		if err := draw(); err != nil {
			return err
		}
	}
}

// Keep actionable causes ahead of long URLs; never show remote response bodies
// or management credentials in the navigation screen.
func serverBrowserError(err error) string {
	cause := "读取失败"
	var remote managementapi.RemoteError
	var network net.Error
	var catalogHTTP interface{ HTTPStatusCode() int }
	switch {
	case errors.As(err, &remote):
		if remote.StatusCode == 401 || remote.StatusCode == 403 {
			cause = "管理认证失败"
		} else {
			cause = fmt.Sprintf("Server 返回 HTTP %d", remote.StatusCode)
		}
	case errors.As(err, &catalogHTTP):
		switch catalogHTTP.HTTPStatusCode() {
		case 401, 403:
			cause = "管理认证失败"
		case 404:
			cause = "此 Server 不支持模型目录（HTTP 404）"
		default:
			cause = fmt.Sprintf("模型目录返回 HTTP %d", catalogHTTP.HTTPStatusCode())
		}
	case errors.As(err, &network):
		cause = "连接失败"
		if network.Timeout() {
			cause = "连接超时"
		}
	case errors.Is(err, managementapi.ErrInvalidResponse):
		cause = "Server 响应格式无效"
	}
	return cause + " · Enter 重试 / 另选 Server"
}
