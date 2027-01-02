package main

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/madou1217/ai_home/internal/runtime/terminaltitle"
)

// of_workbench.go：全站可复用的 OpenFactory × 宋瓷美学全屏交互工作台引擎。
// 为 proxy / mcp / skill / plugin / provider / client-keys / failure-policy / server config
// 等所有高频浏览与治理命令提供统一的顶级视觉、实时检索、Tab 筛选、双栏圆角详情卡、
// 全鼠标点击/滚轮、复制命令与零残影退屏体验；新增任意子命令工作台只需声明式填数据。

type ofWorkbenchItem struct {
	ID         string
	Icon       string
	IconRGB    [3]int
	Title      string
	Subtitle   string
	Badge      string
	BadgeRGB   [3]int
	Category   string
	SearchText string
	CopyText   string
	Tone       ofTone
	Detail     func(p pickerPalette, width int) []string
}

type ofWorkbenchTab struct {
	Key   string
	Label string
}

type ofWorkbenchSpec struct {
	PageName     string
	WindowTitle  string
	Heading      string
	Subtitle     string
	TopStats     []ofStat
	Tiles        []ofTileSpec
	StatusBlocks []ofTone
	Tabs         []ofWorkbenchTab
	ListTitle    string
	DetailTitle  string
	EmptyText    string
	CopyHint     string
	EnterHint    string
	Items        []ofWorkbenchItem
	OnRefresh    func(ctx context.Context) (*ofWorkbenchSpec, error)
	OnEnter      func(ctx context.Context, item ofWorkbenchItem) (toast string, closeAfter bool)
}

func canRunOFWorkbench(runtime commandRuntime) bool {
	return terminalInteractive(runtime.stdin, runtime.stdout) && readEnv(runtime.lookupEnv, "AIH_PAGER") != "0"
}

type ofWorkbenchModel struct {
	spec         *ofWorkbenchSpec
	tab          int
	query        string
	editing      bool
	selected     int
	offset       int
	pageSize     int
	freeScroll   bool
	detailOpen   bool
	detailOffset int
	help         bool
	refreshing   bool
	animFrame    int
	growStart    time.Time
	toast        string
	toastUntil   time.Time
	lastClickIdx int
	lastClickAt  time.Time
	navHits      []ofNavDockHit
	finder       *ofFinderModel
	hits         []terminalActionHit
	rowHits      map[int]int
	splitX       int
}

func runOFWorkbench(ctx context.Context, runtime commandRuntime, initial *ofWorkbenchSpec) error {
	if initial == nil || !canRunOFWorkbench(runtime) {
		return nil
	}
	var jumpReq *ofNavRequest
	err := func() error {
		terminal, err := openTerminalSessionInput(runtime, pickerInputOptions{includePaste: true, commandKeys: true})
		if err != nil || terminal == nil {
			return err
		}
		defer func() {
			if jumpReq != nil {
				ofPrepareNavTransition(runtime.stdout, *jumpReq)
			}
			terminal.close()
		}()

		title := initial.WindowTitle
		if title == "" {
			title = "aih · " + initial.PageName
		}
		if providerTerminalTitleEnabled(runtime) {
			terminaltitle.Write(runtime.stdout, title)
		}

		model := &ofWorkbenchModel{
			spec:         initial,
			growStart:    time.Now(),
			lastClickIdx: -1,
			rowHits:      make(map[int]int),
		}

		width, height := terminalSize(runtime.stdout)
		draw := func() error {
			return terminal.screen.Draw(model.frame(width, height, time.Now()), width, height)
		}
		if err := draw(); err != nil {
			return err
		}

		type refreshRes struct {
			spec *ofWorkbenchSpec
			err  error
		}
		refreshCh := make(chan refreshRes, 1)
		copyCh := make(chan string, 1)

		triggerRefresh := func() {
			if model.spec.OnRefresh == nil || model.refreshing {
				return
			}
			model.refreshing = true
			fn := model.spec.OnRefresh
			go func() {
				next, rErr := fn(ctx)
				select {
				case refreshCh <- refreshRes{spec: next, err: rErr}:
				case <-ctx.Done():
				}
			}()
		}

		ticker := time.NewTicker(40 * time.Millisecond)
		defer ticker.Stop()
		spinTicker := time.NewTicker(120 * time.Millisecond)
		defer spinTicker.Stop()

		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-terminal.signals:
				return errTerminalInputClosed
			case res := <-refreshCh:
				model.refreshing = false
				if res.err != nil {
					model.toast = "刷新失败：" + lsCleanLine(res.err.Error())
					model.toastUntil = time.Now().Add(3 * time.Second)
				} else if res.spec != nil {
					model.spec = res.spec
					model.growStart = time.Now()
					model.toast = "已刷新"
					model.toastUntil = time.Now().Add(2 * time.Second)
				}
				if err := draw(); err != nil {
					return err
				}
			case msg := <-copyCh:
				model.toast = msg
				model.toastUntil = time.Now().Add(3 * time.Second)
				if err := draw(); err != nil {
					return err
				}
			case ev, open := <-terminal.input:
				if !open || ev.err != nil {
					return nil
				}
				if ev.pasted {
					if model.finder != nil && model.finder.open {
						model.finder.appendPaste(ev.text)
					} else if model.editing {
						model.query = terminalAppendQuery(model.query, ev.text)
						model.selected, model.offset, model.detailOffset = 0, 0, 0
						model.freeScroll = false
					}
					if err := draw(); err != nil {
						return err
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
						if model.finder != nil && model.finder.open {
							continue
						}
						if model.help || model.detailOpen || (model.splitX > 0 && mouse.x >= model.splitX) {
							model.detailOffset = maxInt(0, model.detailOffset+mouse.wheel*3)
						} else {
							visible := model.visibleItems()
							if len(visible) > 0 {
								model.freeScroll = false
								model.selected = maxInt(0, minInt(len(visible)-1, model.selected+mouse.wheel))
								model.detailOffset = 0
							}
						}
						if err := draw(); err != nil {
							return err
						}
						continue
					}
					if mouse.button == 0 {
						if hit, ok := ofMatchNavDockHit(model.navHits, mouse); ok {
							if hit.IsFinder {
								model.help = false
								model.editing = false
								model.finder = newOFFinder(buildDefaultFinderItems(newPickerPalette(), ofSidebarSummary{}, nil))
								if err := draw(); err != nil {
									return err
								}
								continue
							}
							r := hit.Req
							jumpReq = &r
							return nil
						}
						if model.finder != nil && model.finder.open {
							if idx, ok := model.finder.rowHits[mouse.y]; ok {
								model.finder.selected = idx
								if chosen, closed := model.finder.handleKey("enter"); closed && chosen != nil {
									r := chosen.Req
									jumpReq = &r
									return nil
								}
							}
							if err := draw(); err != nil {
								return err
							}
							continue
						}
						if action := terminalHitAction(model.hits, mouse); action != "" {
							switch {
							case action == "tab:prev":
								if len(model.spec.Tabs) > 1 {
									model.tab = (model.tab - 1 + len(model.spec.Tabs)) % len(model.spec.Tabs)
									model.selected, model.offset, model.detailOffset = 0, 0, 0
									model.freeScroll = false
									model.growStart = time.Now()
								}
								if err := draw(); err != nil {
									return err
								}
								continue
							case action == "tab:next":
								if len(model.spec.Tabs) > 1 {
									model.tab = (model.tab + 1) % len(model.spec.Tabs)
									model.selected, model.offset, model.detailOffset = 0, 0, 0
									model.freeScroll = false
									model.growStart = time.Now()
								}
								if err := draw(); err != nil {
									return err
								}
								continue
							case strings.HasPrefix(action, "tab:"):
								var idx int
								_, _ = fmt.Sscanf(action, "tab:%d", &idx)
								if idx >= 0 && idx < len(model.spec.Tabs) {
									model.tab = idx
									model.selected, model.offset, model.detailOffset = 0, 0, 0
									model.freeScroll = false
									model.growStart = time.Now()
								}
								if err := draw(); err != nil {
									return err
								}
								continue
							case action == "prev-page":
								key = "pgup"
							case action == "next-page":
								key = "pgdown"
							default:
								key = action
							}
						} else if idx, ok := model.rowHits[mouse.y]; ok {
							now := time.Now()
							model.freeScroll = false
							if idx == model.lastClickIdx && now.Sub(model.lastClickAt) >= 50*time.Millisecond && now.Sub(model.lastClickAt) <= 450*time.Millisecond {
								model.selected = idx
								key = "enter"
							} else {
								model.selected = idx
								model.detailOffset = 0
								model.lastClickIdx = idx
								model.lastClickAt = now
								if err := draw(); err != nil {
									return err
								}
								continue
							}
						}
					}
				}
				if key == "" {
					continue
				}
				if key == "ctrl-c" {
					return lsExitCode(130)
				}
				if model.finder != nil && model.finder.open {
					if chosen, closed := model.finder.handleKey(key); closed && chosen != nil {
						r := chosen.Req
						jumpReq = &r
						return nil
					}
					if err := draw(); err != nil {
						return err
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
						model.selected, model.offset, model.detailOffset = 0, 0, 0
					case "ctrl-u":
						model.query = ""
						model.selected, model.offset, model.detailOffset = 0, 0, 0
					case "backspace":
						if model.query != "" {
							_, sz := utf8.DecodeLastRuneInString(model.query)
							if sz <= 0 {
								sz = 1
							}
							model.query = model.query[:len(model.query)-sz]
							model.selected, model.offset, model.detailOffset = 0, 0, 0
						}
					default:
						if len([]rune(key)) == 1 {
							model.query = terminalAppendQuery(model.query, key)
							model.selected, model.offset, model.detailOffset = 0, 0, 0
						}
					}
					if err := draw(); err != nil {
						return err
					}
					continue
				}

				visible := model.visibleItems()
				switch key {
				case "ctrl-k":
					model.help = false
					model.finder = newOFFinder(buildDefaultFinderItems(newPickerPalette(), ofSidebarSummary{}, nil))
				case "q", "Q":
					return nil
				case "esc":
					switch {
					case model.help:
						model.help = false
					case model.detailOpen:
						model.detailOpen = false
						model.detailOffset = 0
					case model.query != "":
						model.query = ""
						model.selected, model.offset, model.detailOffset = 0, 0, 0
					default:
						return nil
					}
				case "?":
					model.help = !model.help
				case "/":
					model.help = false
					model.editing = true
				case "tab":
					if len(model.spec.Tabs) > 1 {
						model.tab = (model.tab + 1) % len(model.spec.Tabs)
						model.selected, model.offset, model.detailOffset = 0, 0, 0
						model.freeScroll = false
						model.growStart = time.Now()
					}
				case "shift-tab":
					if len(model.spec.Tabs) > 1 {
						model.tab = (model.tab - 1 + len(model.spec.Tabs)) % len(model.spec.Tabs)
						model.selected, model.offset, model.detailOffset = 0, 0, 0
						model.freeScroll = false
						model.growStart = time.Now()
					}
				case "up", "k":
					if model.detailOpen || model.help {
						model.detailOffset = maxInt(0, model.detailOffset-1)
					} else if len(visible) > 0 && model.selected > 0 {
						model.selected--
						model.detailOffset = 0
						model.freeScroll = false
					}
				case "down", "j":
					if model.detailOpen || model.help {
						model.detailOffset++
					} else if len(visible) > 0 && model.selected < len(visible)-1 {
						model.selected++
						model.detailOffset = 0
						model.freeScroll = false
					}
				case "pgup", "[":
					step := maxInt(1, model.pageSize)
					if model.detailOpen || model.help {
						model.detailOffset = maxInt(0, model.detailOffset-step)
					} else if len(visible) > 0 {
						model.selected = maxInt(0, model.selected-step)
						model.detailOffset = 0
						model.freeScroll = false
					}
				case "pgdown", "]", " ":
					step := maxInt(1, model.pageSize)
					if model.detailOpen || model.help {
						model.detailOffset += step
					} else if len(visible) > 0 {
						model.selected = minInt(len(visible)-1, model.selected+step)
						model.detailOffset = 0
						model.freeScroll = false
					}
				case "home":
					model.selected, model.offset, model.detailOffset = 0, 0, 0
					model.freeScroll = false
				case "end":
					if len(visible) > 0 {
						model.selected = len(visible) - 1
						model.detailOffset = 0
						model.freeScroll = false
					}
				case "d", "D":
					if key == "D" {
						r := ofNavRequest{View: ofViewDoctor}
						jumpReq = &r
						return nil
					}
					if width < 96 {
						model.detailOpen = !model.detailOpen
						model.detailOffset = 0
					}
				case "h":
					r := ofNavRequest{View: ofViewHome}
					jumpReq = &r
					return nil
				case "a":
					r := ofNavRequest{View: ofViewAccounts}
					jumpReq = &r
					return nil
				case "w":
					r := ofNavRequest{View: ofViewSessions}
					jumpReq = &r
					return nil
				case "s":
					r := ofNavRequest{View: ofViewUsage}
					jumpReq = &r
					return nil
				case "m":
					r := ofNavRequest{View: ofViewModels}
					jumpReq = &r
					return nil
				case "p":
					r := ofNavRequest{View: ofViewApps}
					jumpReq = &r
					return nil
				case "v":
					r := ofNavRequest{View: ofViewServers}
					jumpReq = &r
					return nil
				case "g":
					if !strings.Contains(model.spec.PageName, "代理池") {
						r := ofNavRequest{View: ofViewCommand, Args: []string{"proxy", "pool"}}
						jumpReq = &r
						return nil
					}
				case "r", "R":
					triggerRefresh()
				case "y", "Y", "ctrl-y":
					if len(visible) > 0 && model.selected >= 0 && model.selected < len(visible) {
						text := strings.TrimSpace(visible[model.selected].CopyText)
						if text == "" {
							text = visible[model.selected].ID
						}
						if text == "" {
							text = visible[model.selected].Title
						}
						if text != "" {
							go func(payload string) {
								msg := "已复制 " + ofCut(payload, 42)
								if err := copyTerminalText(ctx, payload); err != nil {
									msg = "复制失败"
								}
								select {
								case copyCh <- msg:
								case <-ctx.Done():
								}
							}(text)
						}
					}
				case "enter":
					if model.help {
						model.help = false
					} else if len(visible) > 0 && model.selected >= 0 && model.selected < len(visible) {
						picked := visible[model.selected]
						if model.spec.OnEnter != nil {
							toast, closeAfter := model.spec.OnEnter(ctx, picked)
							if closeAfter {
								return nil
							}
							if toast != "" {
								model.toast = toast
								model.toastUntil = time.Now().Add(3 * time.Second)
							}
						} else if width < 96 {
							model.detailOpen = !model.detailOpen
							model.detailOffset = 0
						} else if strings.TrimSpace(picked.CopyText) != "" {
							go func(payload string) {
								msg := "已复制 " + ofCut(payload, 42)
								if err := copyTerminalText(ctx, payload); err != nil {
									msg = "复制失败"
								}
								select {
								case copyCh <- msg:
								case <-ctx.Done():
								}
							}(picked.CopyText)
						}
					}
				}
				if err := draw(); err != nil {
					return err
				}
			case <-ticker.C:
				nw, nh := terminalSize(runtime.stdout)
				need := false
				if nw != width || nh != height {
					width, height = nw, nh
					need = true
				}
				if _, growing := ofGrowFactor(model.growStart, time.Now()); growing {
					need = true
				}
				if model.toast != "" && !time.Now().Before(model.toastUntil) {
					model.toast = ""
					need = true
				}
				if need {
					if err := draw(); err != nil {
						return err
					}
				}
			case <-spinTicker.C:
				if terminalMotionEnabled() {
					model.animFrame++
					if model.refreshing || (model.toast != "" && time.Now().Before(model.toastUntil)) || model.animFrame%3 == 0 {
						if err := draw(); err != nil {
							return err
						}
					}
				}
			}
		}
	}()
	if err != nil {
		return err
	}
	if jumpReq != nil {
		return runOFNavLoop(ctx, runtime, *jumpReq)
	}
	return nil
}

func (m *ofWorkbenchModel) visibleItems() []ofWorkbenchItem {
	if m.spec == nil {
		return nil
	}
	tabKey := ""
	if m.tab >= 0 && m.tab < len(m.spec.Tabs) {
		tabKey = m.spec.Tabs[m.tab].Key
	}
	words := strings.Fields(strings.ToLower(strings.TrimSpace(m.query)))
	out := make([]ofWorkbenchItem, 0, len(m.spec.Items))
	for _, it := range m.spec.Items {
		if tabKey != "" && !strings.EqualFold(it.Category, tabKey) {
			continue
		}
		if len(words) > 0 {
			hay := strings.ToLower(it.Title + " " + it.Subtitle + " " + it.Badge + " " + it.Category + " " + it.ID + " " + it.SearchText)
			matched := true
			for _, w := range words {
				if !strings.Contains(hay, w) {
					matched = false
					break
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, it)
	}
	return out
}

func (m *ofWorkbenchModel) frame(width, height int, now time.Time) []string {
	p := newPickerPalette()
	m.hits = nil
	m.navHits = nil
	m.rowHits = make(map[int]int)
	m.splitX = 0
	if width < 32 || height < 10 {
		return []string{"  " + ofCut(m.spec.PageName+" · 请放大终端窗口", maxInt(1, width-3)), "  q 退出"}
	}
	s := newOFScreen(p, width)
	visible := m.visibleItems()
	if m.selected >= len(visible) {
		m.selected = maxInt(0, len(visible)-1)
	}

	stats := append([]ofStat(nil), m.spec.TopStats...)
	if m.refreshing {
		stats = append(stats, ofStat{dot: ofPink, words: ofSpinnerGlyph(m.animFrame) + " 刷新中", hot: true})
	}
	navLine, ruleLine, navHits := ofRenderNavDockWithRule(p, ofViewCommand, m.spec.PageName, s.avail, 3, 2)
	m.navHits = navHits
	out := []string{s.row(ofTopBar(p, s.avail, m.spec.PageName, stats)), s.row(navLine), s.row(ruleLine)}

	// Row 4: L1 主标题 + 精炼副标题 + 右侧状态色带 / 丝滑动效 toast / 呼吸灯
	rightHead := ""
	if m.toast != "" && now.Before(m.toastUntil) {
		rightHead = ofAnimatedToast(p, m.toast, ofToneGood, now, m.toastUntil, 3*time.Second)
	} else if len(m.spec.StatusBlocks) > 0 {
		rightHead = ofBlocks(p, m.spec.StatusBlocks, minInt(44, s.avail/2))
	} else if m.spec.OnRefresh != nil {
		rightHead = ofLivePulseBadge(p, "实时就绪", m.animFrame, ofGood)
	}
	heading := m.spec.Heading
	if heading == "" {
		heading = m.spec.PageName
	}
	headLeft := ofHeroInk(p, heading)
	if strings.TrimSpace(m.spec.Subtitle) != "" {
		subBudget := maxInt(10, s.avail-ofSize(headLeft)-ofSize(rightHead)-4)
		headLeft += "  " + ofWhisperText(p, ofCut(m.spec.Subtitle, subBudget))
	}
	out = append(out, s.row(ofEnds(headLeft, rightHead, s.avail)))

	// Row 5: 搜索行或分段 Tab 筛选轨道
	switch {
	case m.editing:
		q := truncateInputTail(m.query, maxInt(8, s.avail-30))
		out = append(out, s.row(ofEnds(ofInk(p, "❯", ofPink)+" "+q+ofInk(p, "▏", ofPink), ofWhisperText(p, "Enter 确认 · Esc 清空"), s.avail)))
	case strings.TrimSpace(m.query) != "":
		out = append(out, s.row(ofEnds(ofDimText(p, "筛选 ")+ofInk(p, "❯", ofPink)+" "+ofHeroInk(p, m.query), ofWhisperText(p, fmt.Sprintf("%d 项 · Esc 清空", len(visible))), s.avail)))
	case len(m.spec.Tabs) > 1:
		tabY := len(out) + 1
		railItems := make([]ofTabItem, 0, len(m.spec.Tabs))
		for _, tb := range m.spec.Tabs {
			cnt := 0
			for _, it := range m.spec.Items {
				if tb.Key == "" || strings.EqualFold(it.Category, tb.Key) {
					cnt++
				}
			}
			it := ofTabItem{Label: tb.Label}
			if cnt > 0 || tb.Key == "" {
				it.Count = fmt.Sprint(cnt)
				it.HasCount = true
			}
			railItems = append(railItems, it)
		}
		railStr, railHits := ofRenderTabRail(p, railItems, m.tab, s.avail, 3, tabY, "tab")
		m.hits = append(m.hits, railHits...)
		out = append(out, s.row(railStr))
	}

	// 可选 KPI 瓦片行
	if len(m.spec.Tiles) > 0 && height >= 24 && !m.help {
		out = append(out, s.row(""))
		for _, tl := range ofTileRow(p, s.avail, m.spec.Tiles) {
			out = append(out, s.row(tl))
		}
	}
	out = append(out, s.row(""))

	// 主区可用高度（预留底部 2 行：空行 + 键位操作栏）
	room := maxInt(6, height-len(out)-2)
	split := width >= 96 && !m.help && !m.detailOpen

	switch {
	case m.finder != nil && m.finder.open:
		fLines := m.finder.render(p, s.avail, maxInt(10, room), len(out)+1)
		for i := 0; i < room && i < len(fLines); i++ {
			out = append(out, s.row(fLines[i]))
		}
	case m.help:
		keys := [][2]string{
			{"↑↓ / j k", "上下选择项目"},
			{"PgUp / PgDn / [ ]", "快速翻页"},
			{"Tab / Shift+Tab", "切换分类标签"},
			{"/", "多词实时检索（支持标题、描述、标签）"},
			{"y", "复制当前项 ID / 路径 / 命令"},
			{"r", "刷新实时数据"},
			{"鼠标", "单击选行、点击标签/底栏、左右分栏独立滚轮"},
			{"Esc / q", "清空筛选 / 关闭帮助 / 干净退出"},
		}
		helpRows := make([]string, 0, len(keys))
		for _, kv := range keys {
			helpRows = append(helpRows, ofPad(ofInk(p, kv[0], ofText), 20)+ofDimText(p, kv[1]))
		}
		card := ofCard(p, "工作台键位速查", helpRows, s.avail, ofTonePink)
		for i := 0; i < room && i < len(card); i++ {
			out = append(out, s.row(card[i]))
		}

	case m.detailOpen && len(visible) > 0:
		picked := visible[m.selected]
		dLines := m.buildDetailLines(p, picked, s.avail-4)
		innerH := maxInt(2, room-2)
		if m.detailOffset > maxInt(0, len(dLines)-innerH) {
			m.detailOffset = maxInt(0, len(dLines)-innerH)
		}
		slice := dLines[m.detailOffset:minInt(len(dLines), m.detailOffset+innerH)]
		for len(slice) < innerH {
			slice = append(slice, "")
		}
		dTitle := m.spec.DetailTitle
		if dTitle == "" {
			dTitle = "详情"
		}
		tone := picked.Tone
		if tone == ofToneDim {
			tone = ofTonePink
		}
		for _, l := range ofCard(p, dTitle+" · Esc 返回", slice, s.avail, tone) {
			out = append(out, s.row(l))
		}

	case split:
		leftW := minInt(66, maxInt(40, s.avail*47/100))
		rightW := s.avail - leftW - ofCardGap
		m.splitX = 3 + leftW + ofCardGap
		innerH := maxInt(2, room-2)
		hasSub := m.hasSubtitles(visible)
		// 呼吸感间距：带副标题时每项占 3 行（主行 + 副行 + 留白呼吸行），单行项在充裕高度下占 2 行，绝不密密麻麻堆叠。
		rowHeight := 1
		if hasSub {
			if innerH >= 9 {
				rowHeight = 3
			} else {
				rowHeight = 2
			}
		} else if innerH >= 12 {
			rowHeight = 2
		}
		perPage := maxInt(1, (innerH+1)/rowHeight)
		m.pageSize = perPage
		if !m.freeScroll {
			if m.selected < m.offset {
				m.offset = m.selected
			}
			if m.selected >= m.offset+perPage {
				m.offset = m.selected - perPage + 1
			}
		}
		maxOff := maxInt(0, len(visible)-perPage)
		if m.offset > maxOff {
			m.offset = maxOff
		}
		if m.offset < 0 {
			m.offset = 0
		}

		listRows := make([]string, 0, innerH)
		cardTopY := len(out) + 2 // 1-based row of first content line inside card
		if len(visible) == 0 {
			empty := m.spec.EmptyText
			if empty == "" {
				empty = "当前筛选条件下暂无条目"
			}
			listRows = append(listRows, "", "  "+ofDimText(p, empty))
		} else {
			for i := m.offset; i < len(visible) && i < m.offset+perPage; i++ {
				if len(listRows) >= innerH {
					break
				}
				it := visible[i]
				sel := i == m.selected
				y0 := cardTopY + len(listRows)
				m.rowHits[y0] = i
				line1 := m.renderListRowPrimary(p, it, sel, leftW-4)
				listRows = append(listRows, ofPick(sel, line1))
				if hasSub && len(listRows) < innerH {
					m.rowHits[y0+1] = i
					sub := "    " + ofDimText(p, ofCut(it.Subtitle, maxInt(6, leftW-8)))
					listRows = append(listRows, ofPick(sel, sub))
				}
				// 条目间留白呼吸行（最后一行不溢出卡片高度）
				if ((hasSub && rowHeight >= 3) || (!hasSub && rowHeight >= 2)) && len(listRows) < innerH {
					listRows = append(listRows, "")
				}
			}
		}
		for len(listRows) < innerH {
			listRows = append(listRows, "")
		}

		var detailRows []string
		detailTone := ofToneDim
		if len(visible) > 0 && m.selected >= 0 && m.selected < len(visible) {
			picked := visible[m.selected]
			detailRows = m.buildDetailLines(p, picked, rightW-4)
			detailTone = picked.Tone
			if detailTone == ofToneDim {
				detailTone = ofTonePink
			}
		} else {
			detailRows = []string{ofDimText(p, "无选中条目")}
		}
		if m.detailOffset > maxInt(0, len(detailRows)-innerH) {
			m.detailOffset = maxInt(0, len(detailRows)-innerH)
		}
		detailSlice := detailRows[m.detailOffset:minInt(len(detailRows), m.detailOffset+innerH)]
		for len(detailSlice) < innerH {
			detailSlice = append(detailSlice, "")
		}

		lTitle := m.spec.ListTitle
		if lTitle == "" {
			lTitle = "列表"
		}
		dTitle := m.spec.DetailTitle
		if dTitle == "" {
			dTitle = "详情"
		}
		lc := ofCard(p, fmt.Sprintf("%s, %d", lTitle, len(visible)), listRows, leftW, ofTonePink)
		dc := ofCard(p, dTitle, detailSlice, rightW, detailTone)
		gap := strings.Repeat(" ", ofCardGap)
		for i := range lc {
			out = append(out, s.row(ofPad(lc[i], leftW)+gap+ofPad(dc[i], rightW)))
		}

	default:
		innerH := maxInt(2, room-2)
		hasSub := m.hasSubtitles(visible)
		rowHeight := 1
		if hasSub {
			if innerH >= 9 {
				rowHeight = 3
			} else {
				rowHeight = 2
			}
		} else if innerH >= 12 {
			rowHeight = 2
		}
		perPage := maxInt(1, (innerH+1)/rowHeight)
		m.pageSize = perPage
		if m.selected < m.offset {
			m.offset = m.selected
		}
		if m.selected >= m.offset+perPage {
			m.offset = m.selected - perPage + 1
		}
		maxOff := maxInt(0, len(visible)-perPage)
		if m.offset > maxOff {
			m.offset = maxOff
		}
		listRows := make([]string, 0, innerH)
		cardTopY := len(out) + 2
		if len(visible) == 0 {
			empty := m.spec.EmptyText
			if empty == "" {
				empty = "暂无条目"
			}
			listRows = append(listRows, "", "  "+ofDimText(p, empty))
		} else {
			for i := m.offset; i < len(visible) && i < m.offset+perPage; i++ {
				if len(listRows) >= innerH {
					break
				}
				it := visible[i]
				sel := i == m.selected
				y0 := cardTopY + len(listRows)
				m.rowHits[y0] = i
				listRows = append(listRows, ofPick(sel, m.renderListRowPrimary(p, it, sel, s.avail-4)))
				if hasSub && len(listRows) < innerH {
					m.rowHits[y0+1] = i
					listRows = append(listRows, ofPick(sel, "    "+ofDimText(p, ofCut(it.Subtitle, maxInt(6, s.avail-8)))))
				}
				if ((hasSub && rowHeight >= 3) || (!hasSub && rowHeight >= 2)) && len(listRows) < innerH {
					listRows = append(listRows, "")
				}
			}
		}
		for len(listRows) < innerH {
			listRows = append(listRows, "")
		}
		lTitle := m.spec.ListTitle
		if lTitle == "" {
			lTitle = "列表"
		}
		for _, l := range ofCard(p, fmt.Sprintf("%s, %d", lTitle, len(visible)), listRows, s.avail, ofTonePink) {
			out = append(out, s.row(l))
		}
	}

	// 填充至底栏贴底
	for len(out) < height-2 {
		out = append(out, s.row(""))
	}

	copyLbl := m.spec.CopyHint
	if copyLbl == "" {
		copyLbl = "复制"
	}
	actions := []terminalAction{{"↑↓", "选择", ""}}
	if m.spec.EnterHint != "" {
		actions = append(actions, terminalAction{"Enter", m.spec.EnterHint, "enter"})
	} else if !split {
		actions = append(actions, terminalAction{"Enter", "详情", "enter"})
	}
	if len(m.spec.Tabs) > 1 {
		actions = append(actions, terminalAction{"Tab", "分类", "tab"})
	}
	actions = append(actions, terminalAction{"/", "搜索", "/"}, terminalAction{"y", copyLbl, "y"})
	if m.spec.OnRefresh != nil {
		actions = append(actions, terminalAction{"r", "刷新", "r"})
	}
	actions = append(actions, terminalAction{"Ctrl+K", "全部菜单", "ctrl-k"}, terminalAction{"?", "键位", "?"}, terminalAction{"q", "退出", "q"})

	rightFoot := now.Format("15:04")
	if len(visible) > 0 {
		if m.pageSize > 0 && len(visible) > m.pageSize {
			pages := (len(visible) + m.pageSize - 1) / m.pageSize
			page := minInt(pages, m.offset/m.pageSize+1)
			if m.offset >= len(visible)-m.pageSize {
				page = pages
			}
			rightFoot = fmt.Sprintf("‹ %d/%d ›", page, pages)
			rw := ofSize(rightFoot)
			px := 3 + s.avail - rw
			half := maxInt(2, rw/2)
			m.hits = append(m.hits,
				terminalActionHit{x: px, y: height, width: half, action: "prev-page"},
				terminalActionHit{x: px + half, y: height, width: maxInt(2, rw-half), action: "next-page"},
			)
		} else {
			rightFoot = fmt.Sprintf("%d/%d", m.selected+1, len(visible))
		}
	}
	footBar, footHits := terminalActionBar(p, actions, rightFoot, s.avail, 3, height)
	m.hits = append(m.hits, footHits...)
	out = append(out, s.row(""), s.row(footBar))
	if len(out) > height {
		out = out[:height]
	}
	return out
}

func (m *ofWorkbenchModel) hasSubtitles(items []ofWorkbenchItem) bool {
	for _, it := range items {
		if strings.TrimSpace(it.Subtitle) != "" {
			return true
		}
	}
	return false
}

func (m *ofWorkbenchModel) renderListRowPrimary(p pickerPalette, it ofWorkbenchItem, sel bool, w int) string {
	icon := it.Icon
	if icon == "" {
		icon = "●"
	}
	iconRGB := it.IconRGB
	if iconRGB == ([3]int{}) {
		iconRGB = ofDim
	}
	badge := ""
	if strings.TrimSpace(it.Badge) != "" {
		bRGB := it.BadgeRGB
		if bRGB == ([3]int{}) {
			bRGB = ofDim
		}
		badge = ofInk(p, it.Badge, bRGB)
	}
	title := it.Title
	if sel {
		title = ofBold(p, title)
	}
	left := ofCursor(p, sel) + ofInk(p, icon, iconRGB) + " " + title
	return ofEnds(left, badge, w)
}

func (m *ofWorkbenchModel) buildDetailLines(p pickerPalette, it ofWorkbenchItem, w int) []string {
	if it.Detail != nil {
		lines := it.Detail(p, w)
		if len(lines) > 0 {
			return lines
		}
	}
	var out []string
	out = append(out, ofBold(p, ofCut(it.Title, w)))
	if it.Subtitle != "" {
		out = append(out, ofDimText(p, ofCut(it.Subtitle, w)))
	}
	if it.Badge != "" {
		out = append(out, "", ofDimText(p, "状态"), ofInk(p, it.Badge, it.BadgeRGB))
	}
	if it.CopyText != "" {
		out = append(out, "", ofDimText(p, "快捷复制 (y)"), ofInk(p, ofCut(it.CopyText, w), ofPink))
	}
	return out
}
