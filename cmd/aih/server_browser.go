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
	stableServerID     string
	managementKey      string
	local, active      bool
	keyConfigured      bool
	routeCount         int
	cachedInfo         map[string]any
}

type serverProbeResult struct {
	seq  int
	key  string
	data *ofServerTelemetry
}

type serverBrowserHit struct{ x, y, width, height, index int }
type serverDetailTabHit struct{ x, y, width, tab int }
type serverActionHit struct {
	x, y, width int
	action      string
}

type serverBrowserModel struct {
	entries      []serverBrowserEntry
	selected     int
	query        string
	editing      bool
	message      string
	messageTone  ofTone
	pageSize     int
	detailTab    int // 0: 系统概览, 1: 运行配置, 2: 通道与能力
	frame        int
	telemetry    map[string]*ofServerTelemetry
	probeSeq     int
	probingCount int
	navHits      []ofNavDockHit
	finder       *ofFinderModel
	hits         []serverBrowserHit
	detailHits   []serverDetailTabHit
	actionHits   []serverActionHit
}

func (m *serverBrowserModel) filtered() []serverBrowserEntry {
	out := make([]serverBrowserEntry, 0, len(m.entries))
	query := strings.ToLower(strings.TrimSpace(m.query))
	for _, entry := range m.entries {
		if query == "" {
			out = append(out, entry)
			continue
		}
		hay := strings.ToLower(entry.name + " " + entry.id + " " + entry.endpoint + " " + entry.stableServerID)
		if t := m.telemetry[ofServerProbeKey(entry)]; t != nil && t.System != nil {
			hay += " " + strings.ToLower(t.System.OSName+" "+t.System.OSFamily+" "+t.System.Hostname+" "+t.System.Arch+" "+t.System.AIHVersion)
		}
		if strings.Contains(hay, query) {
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
	if m.telemetry == nil {
		m.telemetry = map[string]*ofServerTelemetry{}
	}
	m.entries = []serverBrowserEntry{{name: "本机", endpoint: "本地账号库", local: true}}
	active := textValueFromMap(store, "activeProfileId")
	for _, profile := range profileList(store) {
		id := textValueFromMap(profile, "id")
		mgmtKey := strings.TrimSpace(textValueFromMap(profile, "managementKey"))
		routes, _ := profile["routes"].([]any)
		cachedInfo, _ := profile["serverInfo"].(map[string]any)
		entry := serverBrowserEntry{
			id:             id,
			name:           textValueFromMap(profile, "name"),
			endpoint:       textValueFromMap(profile, "endpoint"),
			stableServerID: textValueFromMap(profile, "stableServerId"),
			managementKey:  mgmtKey,
			active:         id == active,
			keyConfigured:  mgmtKey != "",
			routeCount:     maxInt(1, len(routes)),
			cachedInfo:     cachedInfo,
		}
		m.entries = append(m.entries, entry)
		key := ofServerProbeKey(entry)
		if _, exists := m.telemetry[key]; !exists && len(cachedInfo) > 0 {
			m.telemetry[key] = ofBuildTelemetryFromCachedInfo(cachedInfo)
		}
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

func (m *serverBrowserModel) startProbes(ctx context.Context, home string, ch chan<- serverProbeResult) {
	m.probeSeq++
	seq := m.probeSeq
	m.probingCount = len(m.entries)
	if m.telemetry == nil {
		m.telemetry = map[string]*ofServerTelemetry{}
	}
	for _, entry := range m.entries {
		e := entry
		key := ofServerProbeKey(e)
		if cur := m.telemetry[key]; cur != nil {
			cp := *cur
			cp.Probing = true
			m.telemetry[key] = &cp
		} else {
			m.telemetry[key] = &ofServerTelemetry{Probing: true}
		}
		go func() {
			res := ofProbeServerNode(ctx, home, e)
			select {
			case ch <- serverProbeResult{seq: seq, key: key, data: res}:
			case <-ctx.Done():
			}
		}()
	}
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

// Interactive Server Telemetry & Configuration Studio; supports live async probes,
// switching active default profile, and drilling straight into accounts/models.
func runServerViewBrowser(ctx context.Context, home string, runtime commandRuntime, view serverBrowserView) error {
	model := &serverBrowserModel{pageSize: 1, telemetry: map[string]*ofServerTelemetry{}}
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

	probeCtx, cancelProbes := context.WithCancel(ctx)
	defer cancelProbes()
	probeCh := make(chan serverProbeResult, 32)
	model.startProbes(probeCtx, home, probeCh)

	draw := func() error {
		width, height := terminalSize(runtime.stdout)
		return terminal.screen.Draw(buildServerBrowserFrame(model, view, width, height), width, height)
	}
	if err := draw(); err != nil {
		return err
	}

	setActiveSelected := func() {
		entries := model.filtered()
		if model.selected >= len(entries) {
			return
		}
		entry := entries[model.selected]
		if entry.local {
			model.message = "本机模式通过 aih ls 直接读取本地库，无需设为远端默认"
			model.messageTone = ofTonePink
			return
		}
		if _, err := webuicontrolplaneapi.SetActiveProfile(ctx, home, entry.id); err != nil {
			model.message = "设为默认失败：" + lsCleanLine(err.Error())
			model.messageTone = ofToneWarn
			return
		}
		_ = model.reload(ctx, home)
		model.message = "已将「" + entry.name + "」设为默认 Server"
		model.messageTone = ofToneGood
	}

	ticker := time.NewTicker(120 * time.Millisecond)
	defer ticker.Stop()
	width, height := terminalSize(runtime.stdout)
	for {
		openSelected := false
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-terminal.signals:
			return nil
		case res := <-probeCh:
			if res.seq == model.probeSeq {
				model.telemetry[res.key] = res.data
				if model.probingCount > 0 {
					model.probingCount--
				}
			}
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
							handled := false
							for _, dt := range model.detailHits {
								if mouse.y == dt.y && mouse.x >= dt.x && mouse.x < dt.x+dt.width {
									model.detailTab = dt.tab
									handled = true
									break
								}
							}
							if !handled {
								for _, act := range model.actionHits {
									if mouse.y == act.y && mouse.x >= act.x && mouse.x < act.x+act.width {
										handled = true
										switch act.action {
										case "open":
											openSelected = true
										case "activate":
											setActiveSelected()
										case "refresh":
											_ = model.reload(ctx, home)
											model.startProbes(probeCtx, home, probeCh)
											model.message = "正在重新探测全部 Server…"
											model.messageTone = ofTonePink
										case "config":
											model.detailTab = 1
										}
										break
									}
								}
							}
							if !handled {
								for _, hit := range model.hits {
									if mouse.y >= hit.y && mouse.y < hit.y+hit.height && mouse.x >= hit.x && mouse.x < hit.x+hit.width {
										if model.selected == hit.index {
											openSelected = true
										} else {
											model.selected = hit.index
											model.message = ""
										}
										break
									}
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
				case "tab":
					model.detailTab = (model.detailTab + 1) % 3
				case "shift-tab":
					model.detailTab = (model.detailTab + 2) % 3
				case "up":
					model.move(-1)
				case "down":
					model.move(1)
				case "pgup":
					model.move(-maxInt(1, model.pageSize))
				case "pgdown":
					model.move(maxInt(1, model.pageSize))
				case "left":
					model.detailTab = (model.detailTab + 2) % 3
				case "right":
					model.detailTab = (model.detailTab + 1) % 3
				case "home":
					model.move(-len(model.entries))
				case "end":
					model.move(len(model.entries))
				default:
					if model.editing && len([]rune(ev.key)) == 1 {
						model.appendQuery(ev.key)
					} else {
						switch ev.key {
						case "j":
							model.move(1)
						case "k":
							model.move(-1)
						case "1":
							model.detailTab = 0
						case "2", "c":
							model.detailTab = 1
						case "3":
							model.detailTab = 2
						case "f", "*":
							setActiveSelected()
						case "r":
							model.message = "正在刷新并探测全部 Server…"
							model.messageTone = ofTonePink
							if err := model.reload(ctx, home); err != nil {
								model.message = "读取配置失败，请按 r 重试"
								model.messageTone = ofToneWarn
							} else {
								model.startProbes(probeCtx, home, probeCh)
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
			resized := nextWidth != width || nextHeight != height
			width, height = nextWidth, nextHeight
			if model.probingCount > 0 {
				model.frame++
			} else if !resized {
				continue
			}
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
				model.messageTone = ofToneWarn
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
