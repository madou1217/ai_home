package main

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/terminaltitle"
)

// usage_workbench.go：OpenFactory（AgentlyLabs/OpenFactory src/usage-page.mjs）风格的交互式用量工作台。
// 毫秒级首帧打开（直接读小时级 rollup 投影），支持 d 切换 今日/7天/30天、Tab 切换 概览/模型/会话/额度、
// / 实时筛选、r 后台刷新、Ctrl+K 全局查找、鼠标点击与滚轮、以及有界 cubic ease-out 波形入场动效。

type usageWorkbenchTab int

const (
	usageTabOverview usageWorkbenchTab = iota
	usageTabModels
	usageTabSessions
	usageTabLimits
)

type usageWorkbenchModel struct {
	home          string
	provider      string
	modelFilter   string
	days          int // 1 | 7 | 30
	tab           usageWorkbenchTab
	snap          ofFastUsageSnapshot
	accounts      []*lsAccount
	sessions      []persistent.SessionRow
	loading       bool
	scanning      bool
	scanNote      string
	query         string
	editing       bool
	help          bool
	offset        int
	pageSize      int
	scrollTotal   int
	animFrame     int
	growStart     time.Time
	navHits       []ofNavDockHit
	hits          []terminalActionHit
	finder        *ofFinderModel
	jumpTarget    *ofNavRequest
	returnToOwner bool
}

type usageWorkbenchLoaded struct {
	days     int
	snap     ofFastUsageSnapshot
	accounts []*lsAccount
	sessions []persistent.SessionRow
}

func runUsageWorkbench(
	ctx context.Context,
	runtime commandRuntime,
	home string,
	initialTab usageWorkbenchTab,
	days int,
	providerFilter, modelFilter string,
	borrowed *terminalSession,
) (jumpReq *ofNavRequest, retErr error) {
	if days != 1 && days != 7 && days != 30 {
		days = 7
	}
	terminal := borrowed
	owned := false
	if terminal == nil {
		var err error
		terminal, err = openTerminalSessionInput(runtime, pickerInputOptions{includePaste: true, commandKeys: true})
		if err != nil || terminal == nil {
			return nil, err
		}
		owned = true
		defer func() {
			if jumpReq != nil {
				ofPrepareNavTransition(runtime.stdout, *jumpReq)
			}
			terminal.close()
		}()
	}
	if providerTerminalTitleEnabled(runtime) {
		terminaltitle.Write(runtime.stdout, "aih · 用量看板")
	}

	nowInit := time.Now()
	model := &usageWorkbenchModel{
		home:          home,
		provider:      providerFilter,
		modelFilter:   modelFilter,
		days:          days,
		tab:           initialTab,
		loading:       true,
		growStart:     nowInit,
		returnToOwner: !owned,
	}

	width, height := terminalSize(runtime.stdout)
	draw := func() error {
		lines := model.frame(width, height, time.Now())
		return terminal.screen.Draw(lines, width, height)
	}

	loadCh := make(chan usageWorkbenchLoaded, 2)
	scanCh := make(chan string, 1)
	loadGen := 0

	requestLoad := func(targetDays int) {
		loadGen++
		gen := loadGen
		model.loading = true
		go func() {
			snap := loadFastUsageSnapshot(ctx, home, targetDays, providerFilter, modelFilter, time.Now())
			var accounts []*lsAccount
			if src, err := newLSListSource(ctx, runtime, lsOptions{}); err == nil {
				if data, dErr := src.load(ctx, false); dErr == nil && data != nil {
					accounts = lsBaseAccounts(data)
				}
			}
			sessions := cachedGlobalRows(home)
			_ = gen
			select {
			case loadCh <- usageWorkbenchLoaded{days: targetDays, snap: snap, accounts: accounts, sessions: sessions}:
			case <-ctx.Done():
			}
		}()
	}

	requestScan := func() {
		if model.scanning {
			return
		}
		model.scanning = true
		model.scanNote = "后台同步最新会话用量…"
		go func() {
			note := "已同步最新用量"
			reader, closeReader, err := openLocalUsageReader(ctx, home, runtime)
			if err != nil {
				note = "同步跳过：" + lsCleanLine(err.Error())
			} else {
				defer closeReader()
				if _, pErr := reader.Prepare(ctx, managementopsScanQuery(providerFilter)); pErr != nil {
					note = "同步部分完成：" + lsCleanLine(pErr.Error())
				}
			}
			select {
			case scanCh <- note:
			case <-ctx.Done():
			}
		}()
	}

	if err := draw(); err != nil {
		return nil, err
	}
	requestLoad(model.days)

	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()
	spinTicker := time.NewTicker(120 * time.Millisecond)
	defer spinTicker.Stop()

	cyclePeriod := func() {
		switch model.days {
		case 7:
			model.days = 30
		case 30:
			model.days = 1
		default:
			model.days = 7
		}
		model.offset = 0
		model.growStart = time.Now()
		requestLoad(model.days)
	}

	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-terminal.signals:
			return nil, errTerminalInputClosed
		case loaded := <-loadCh:
			if loaded.days != model.days {
				continue
			}
			model.loading = false
			model.snap = loaded.snap
			if loaded.accounts != nil {
				model.accounts = loaded.accounts
			}
			if len(loaded.sessions) > 0 {
				model.sessions = loaded.sessions
			}
			model.growStart = time.Now()
			if err := draw(); err != nil {
				return nil, err
			}
		case note := <-scanCh:
			model.scanning = false
			model.scanNote = note
			requestLoad(model.days)
			if err := draw(); err != nil {
				return nil, err
			}
		case ev, open := <-terminal.input:
			if !open || ev.err != nil {
				return nil, errTerminalInputClosed
			}
			if ev.pasted {
				if model.finder != nil && model.finder.open {
					model.finder.appendPaste(ev.text)
				} else if model.editing {
					model.query = terminalAppendQuery(model.query, ev.text)
					model.offset = 0
				}
				if err := draw(); err != nil {
					return nil, err
				}
				continue
			}
			key := ev.key
			if ev.mouse != nil {
				mouse := *ev.mouse
				if mouse.release {
					continue
				}
				if mouse.wheel != 0 {
					model.offset += mouse.wheel * 3
					if err := draw(); err != nil {
						return nil, err
					}
					continue
				}
				if mouse.button == 0 {
					if hit, ok := ofMatchNavDockHit(model.navHits, mouse); ok {
						if hit.IsFinder {
							p := newPickerPalette()
							model.finder = newOFFinder(buildDefaultFinderItems(p, model.sidebarSummary(), nil))
							model.help = false
							model.editing = false
							if err := draw(); err != nil {
								return nil, err
							}
							continue
						}
						if hit.Req.View != ofViewUsage {
							r := hit.Req
							return &r, nil
						}
						continue
					}
					if model.finder != nil && model.finder.open {
						if idx, ok := model.finder.rowHits[mouse.y]; ok {
							model.finder.selected = idx
							if chosen, closed := model.finder.handleKey("enter"); closed && chosen != nil {
								if chosen.Req.View != ofViewUsage {
									req := chosen.Req
									return &req, nil
								}
							}
						}
						if err := draw(); err != nil {
							return nil, err
						}
						continue
					}
					action := terminalHitAction(model.hits, mouse)
					switch {
					case action == "period":
						cyclePeriod()
						if err := draw(); err != nil {
							return nil, err
						}
						continue
					case action == "tab:prev":
						model.tab = usageWorkbenchTab((int(model.tab) + 3) % 4)
						model.offset, model.help, model.growStart = 0, false, time.Now()
						if err := draw(); err != nil {
							return nil, err
						}
						continue
					case action == "tab:next":
						model.tab = usageWorkbenchTab((int(model.tab) + 1) % 4)
						model.offset, model.help, model.growStart = 0, false, time.Now()
						if err := draw(); err != nil {
							return nil, err
						}
						continue
					case action == "tab:0" || action == "tab-0":
						model.tab, model.offset, model.help, model.growStart = usageTabOverview, 0, false, time.Now()
						if err := draw(); err != nil {
							return nil, err
						}
						continue
					case action == "tab:1" || action == "tab-1":
						model.tab, model.offset, model.help = usageTabModels, 0, false
						if err := draw(); err != nil {
							return nil, err
						}
						continue
					case action == "tab:2" || action == "tab-2":
						model.tab, model.offset, model.help = usageTabSessions, 0, false
						if err := draw(); err != nil {
							return nil, err
						}
						continue
					case action == "tab:3" || action == "tab-3":
						model.tab, model.offset, model.help, model.growStart = usageTabLimits, 0, false, time.Now()
						if err := draw(); err != nil {
							return nil, err
						}
						continue
					case strings.HasPrefix(action, "nav:"):
						view := ofViewID(strings.TrimPrefix(action, "nav:"))
						if view != ofViewUsage {
							req := ofNavRequest{View: view}
							return &req, nil
						}
						continue
					case action == "refresh":
						key = "r"
					case action == "search":
						key = "/"
					case action == "help":
						key = "?"
					case action == "quit":
						key = "q"
					case action == "finder":
						key = "ctrl-k"
					}
				}
			}
			if key == "" {
				continue
			}
			if key == "ctrl-c" {
				return nil, lsExitCode(130)
			}
			if model.finder != nil && model.finder.open {
				if chosen, closed := model.finder.handleKey(key); closed && chosen != nil {
					if chosen.Req.View != ofViewUsage {
						req := chosen.Req
						return &req, nil
					}
				}
				if err := draw(); err != nil {
					return nil, err
				}
				continue
			}
			if model.editing {
				switch key {
				case "enter":
					model.editing = false
				case "esc":
					model.editing = false
					model.query = ""
					model.offset = 0
				case "ctrl-u":
					model.query = ""
					model.offset = 0
				case "backspace":
					if model.query != "" {
						_, sz := utf8.DecodeLastRuneInString(model.query)
						if sz <= 0 {
							sz = 1
						}
						model.query = model.query[:len(model.query)-sz]
						model.offset = 0
					}
				default:
					if len([]rune(key)) == 1 {
						model.query = terminalAppendQuery(model.query, key)
						model.offset = 0
					}
				}
				if err := draw(); err != nil {
					return nil, err
				}
				continue
			}
			switch key {
			case "ctrl-k":
				p := newPickerPalette()
				model.finder = newOFFinder(buildDefaultFinderItems(p, model.sidebarSummary(), nil))
				model.help = false
			case "q", "Q":
				return nil, nil
			case "esc":
				switch {
				case model.help:
					model.help = false
				case model.query != "":
					model.query = ""
					model.offset = 0
				default:
					return nil, nil
				}
			case "?":
				model.help = !model.help
				model.offset = 0
			case "/":
				model.help = false
				model.editing = true
			case "d":
				cyclePeriod()
			case "D":
				req := ofNavRequest{View: ofViewDoctor}
				return &req, nil
			case "h":
				req := ofNavRequest{View: ofViewHome}
				return &req, nil
			case "p":
				req := ofNavRequest{View: ofViewApps}
				return &req, nil
			case "v":
				req := ofNavRequest{View: ofViewServers}
				return &req, nil
			case "g":
				req := ofNavRequest{View: ofViewCommand, Args: []string{"proxy", "pool"}}
				return &req, nil
			case "tab":
				model.tab = (model.tab + 1) % 4
				model.offset = 0
				model.help = false
				model.growStart = time.Now()
			case "shift-tab":
				model.tab = (model.tab + 3) % 4
				model.offset = 0
				model.help = false
				model.growStart = time.Now()
			case "1":
				model.tab, model.offset, model.help, model.growStart = usageTabOverview, 0, false, time.Now()
			case "2":
				model.tab, model.offset, model.help = usageTabModels, 0, false
			case "3":
				model.tab, model.offset, model.help = usageTabSessions, 0, false
			case "4":
				model.tab, model.offset, model.help, model.growStart = usageTabLimits, 0, false, time.Now()
			case "a":
				req := ofNavRequest{View: ofViewAccounts}
				return &req, nil
			case "w":
				req := ofNavRequest{View: ofViewSessions}
				return &req, nil
			case "m":
				req := ofNavRequest{View: ofViewModels}
				return &req, nil
			case "r":
				requestLoad(model.days)
			case "R":
				requestScan()
			case "up", "k":
				model.offset--
			case "down", "j":
				model.offset++
			case "pgup", "b", "left":
				model.offset -= maxInt(1, model.pageSize)
			case "pgdown", " ", "right":
				model.offset += maxInt(1, model.pageSize)
			case "home":
				model.offset = 0
			case "end":
				model.offset = model.scrollTotal
			}
			if err := draw(); err != nil {
				return nil, err
			}
		case <-ticker.C:
			nw, nh := terminalSize(runtime.stdout)
			if nw != width || nh != height {
				width, height = nw, nh
				if err := draw(); err != nil {
					return nil, err
				}
				continue
			}
			if _, growing := ofGrowFactor(model.growStart, time.Now()); growing {
				if err := draw(); err != nil {
					return nil, err
				}
			}
		case <-spinTicker.C:
			if terminalMotionEnabled() && (model.loading || model.scanning) {
				model.animFrame++
				if err := draw(); err != nil {
					return nil, err
				}
			}
		}
	}
}
