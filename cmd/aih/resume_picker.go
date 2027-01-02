package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/madou1217/ai_home/internal/runtime/terminaltitle"
	"github.com/madou1217/ai_home/internal/sessionscan/sessionread"
)

// resume_picker.go：OpenFactory 风格的交互式跨 Provider 历史会话续聊选择器（替代旧式回车编号输入）。
// 毫秒级打开（预览文本后台异步补齐）、支持 / 实时多词筛选、Tab 按 Provider 切换、
// 宽屏 ofBeside 左右双圆角卡片（列表 + 详情预览）、鼠标选择/双击续聊、y 复制续聊命令、Enter 交还终端并续聊。

type resumePickerModel struct {
	sessions       []resumeSession
	cwd            string
	account        string
	providers      []string // "" 表示全部，其余为实际存在的 Provider
	tab            int
	query          string
	editing        bool
	selected       int
	offset         int
	pageSize       int
	detail         bool
	detailOffset   int
	help           bool
	loadingPreview bool
	animFrame      int
	toast          string
	toastUntil     time.Time
	lastClickIdx   int
	lastClickAt    time.Time
	navHits        []ofNavDockHit
	finder         *ofFinderModel
	hits           []terminalActionHit
	rowHits        map[int]int
}

func runResumeInteractivePicker(
	ctx context.Context,
	runtime commandRuntime,
	home string,
	sessions []resumeSession,
	cwd string,
	options resumeOptions,
) (*resumeSession, bool, error) {
	terminal, err := openTerminalSessionInput(runtime, pickerInputOptions{includePaste: true, commandKeys: true})
	if err != nil || terminal == nil {
		return nil, false, err
	}
	defer terminal.close()

	if providerTerminalTitleEnabled(runtime) {
		terminaltitle.Write(runtime.stdout, "aih · 历史续聊")
	}

	// 收集实际存在的 Provider 标签页
	seen := map[string]bool{}
	providers := []string{""}
	for _, s := range sessions {
		p := strings.ToLower(strings.TrimSpace(s.Provider))
		if p != "" && !seen[p] {
			seen[p] = true
			providers = append(providers, p)
		}
	}

	model := &resumePickerModel{
		sessions:       append([]resumeSession(nil), sessions...),
		cwd:            cwd,
		account:        options.account,
		providers:      providers,
		query:          options.query,
		loadingPreview: true,
		lastClickIdx:   -1,
		rowHits:        make(map[int]int),
	}

	width, height := terminalSize(runtime.stdout)
	draw := func() error {
		return terminal.screen.Draw(model.frame(width, height, time.Now()), width, height)
	}
	if err := draw(); err != nil {
		return nil, true, err
	}

	// 后台按条渐进流式加载会话预览（优先首条，每条独立 2s 超时），绝不因单条超大 JSONL 卡住首屏
	type resumePreviewItem struct {
		index   int
		preview string
	}
	previewItemCh := make(chan resumePreviewItem, maxInt(1, len(sessions)))
	previewDoneCh := make(chan struct{}, 1)
	go func() {
		defer func() {
			select {
			case previewDoneCh <- struct{}{}:
			case <-ctx.Done():
			}
		}()
		if len(sessions) == 0 {
			return
		}
		hostHome := strings.TrimSpace(readEnv(runtime.lookupEnv, "HOME"))
		if hostHome == "" {
			hostHome, _ = runtime.userHomeDir()
		}
		readOpts := sessionread.Options{HostHomeDir: hostHome, AIHomeDir: home}
		fetchOne := func(i int) {
			sctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			snap, err := sessionread.ReadMessagesSnapshot(sctx, readOpts, sessions[i].Provider, sessions[i].ID, sessions[i].ProjectDirName)
			if err != nil {
				return
			}
			if text := resumePreviewFromMessages(snap.Messages); text != "" {
				select {
				case previewItemCh <- resumePreviewItem{index: i, preview: text}:
				case <-ctx.Done():
				}
			}
		}
		// 首条同步优先，让当前选中项百毫秒级出预览
		fetchOne(0)
		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup
		for i := 1; i < len(sessions); i++ {
			if ctx.Err() != nil {
				break
			}
			wg.Add(1)
			sem <- struct{}{}
			go func(idx int) {
				defer func() { <-sem; wg.Done() }()
				fetchOne(idx)
			}(i)
		}
		wg.Wait()
	}()

	copyCh := make(chan string, 1)
	ticker := time.NewTicker(120 * time.Millisecond)
	defer ticker.Stop()
	jumpTo := func(req ofNavRequest) (*resumeSession, bool, error) {
		terminal.close()
		return nil, true, runOFNavLoop(ctx, runtime, req)
	}

	for {
		select {
		case <-ctx.Done():
			return nil, true, ctx.Err()
		case <-terminal.signals:
			return nil, true, errTerminalInputClosed
		case item := <-previewItemCh:
			if item.index >= 0 && item.index < len(model.sessions) {
				model.sessions[item.index].Preview = item.preview
				if err := draw(); err != nil {
					return nil, true, err
				}
			}
		case <-previewDoneCh:
			model.loadingPreview = false
			if err := draw(); err != nil {
				return nil, true, err
			}
		case msg := <-copyCh:
			model.toast = msg
			model.toastUntil = time.Now().Add(3 * time.Second)
			if err := draw(); err != nil {
				return nil, true, err
			}
		case ev, open := <-terminal.input:
			if !open || ev.err != nil {
				return nil, true, nil
			}
			if ev.pasted {
				if model.finder != nil && model.finder.open {
					model.finder.appendPaste(ev.text)
				} else if model.editing {
					model.query = terminalAppendQuery(model.query, ev.text)
					model.selected, model.offset = 0, 0
				}
				if err := draw(); err != nil {
					return nil, true, err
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
					visible := model.visible()
					if len(visible) > 0 {
						model.selected = maxInt(0, minInt(len(visible)-1, model.selected+mouse.wheel))
						model.detailOffset = 0
					}
					if err := draw(); err != nil {
						return nil, true, err
					}
					continue
				}
				if mouse.button == 0 {
					if hit, ok := ofMatchNavDockHit(model.navHits, mouse); ok {
						if hit.IsFinder {
							model.help, model.editing = false, false
							model.finder = newOFFinder(buildDefaultFinderItems(newPickerPalette(), ofSidebarSummary{}, nil))
							if err := draw(); err != nil {
								return nil, true, err
							}
							continue
						}
						if hit.Req.View != ofViewResume {
							return jumpTo(hit.Req)
						}
						continue
					}
					if model.finder != nil && model.finder.open {
						if idx, ok := model.finder.rowHits[mouse.y]; ok {
							model.finder.selected = idx
							if chosen, closed := model.finder.handleKey("enter"); closed && chosen != nil && chosen.Req.View != ofViewResume {
								return jumpTo(chosen.Req)
							}
						}
						if err := draw(); err != nil {
							return nil, true, err
						}
						continue
					}
					if action := terminalHitAction(model.hits, mouse); action != "" {
						switch {
						case strings.HasPrefix(action, "tab:"):
							var idx int
							_, _ = fmt.Sscanf(action, "tab:%d", &idx)
							if idx >= 0 && idx < len(model.providers) {
								model.tab, model.selected, model.offset, model.detailOffset = idx, 0, 0, 0
							}
							if err := draw(); err != nil {
								return nil, true, err
							}
							continue
						case action == "resume":
							key = "enter"
						case action == "search":
							key = "/"
						case action == "copy":
							key = "y"
						case action == "detail":
							key = "d"
						case action == "help":
							key = "?"
						case action == "quit":
							key = "q"
						}
					} else if idx, ok := model.rowHits[mouse.y]; ok {
						now := time.Now()
						if idx == model.lastClickIdx && now.Sub(model.lastClickAt) >= 50*time.Millisecond && now.Sub(model.lastClickAt) <= 450*time.Millisecond {
							model.selected = idx
							key = "enter"
						} else {
							model.selected = idx
							model.detailOffset = 0
							model.lastClickIdx = idx
							model.lastClickAt = now
							if err := draw(); err != nil {
								return nil, true, err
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
				return nil, true, lsExitCode(130)
			}
			if model.finder != nil && model.finder.open {
				if chosen, closed := model.finder.handleKey(key); closed && chosen != nil && chosen.Req.View != ofViewResume {
					return jumpTo(chosen.Req)
				}
				if err := draw(); err != nil {
					return nil, true, err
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
					model.selected, model.offset = 0, 0
				case "ctrl-u":
					model.query = ""
					model.selected, model.offset = 0, 0
				case "backspace":
					if model.query != "" {
						_, sz := utf8.DecodeLastRuneInString(model.query)
						if sz <= 0 {
							sz = 1
						}
						model.query = model.query[:len(model.query)-sz]
						model.selected, model.offset = 0, 0
					}
				default:
					if len([]rune(key)) == 1 {
						model.query = terminalAppendQuery(model.query, key)
						model.selected, model.offset = 0, 0
					}
				}
				if err := draw(); err != nil {
					return nil, true, err
				}
				continue
			}
			visible := model.visible()
			switch key {
			case "ctrl-k":
				model.help = false
				model.finder = newOFFinder(buildDefaultFinderItems(newPickerPalette(), ofSidebarSummary{}, nil))
			case "h":
				if !model.help {
					return jumpTo(ofNavRequest{View: ofViewHome})
				}
			case "a":
				if !model.help {
					return jumpTo(ofNavRequest{View: ofViewAccounts})
				}
			case "w":
				if !model.help {
					return jumpTo(ofNavRequest{View: ofViewSessions})
				}
			case "s":
				if !model.help {
					return jumpTo(ofNavRequest{View: ofViewUsage})
				}
			case "m":
				if !model.help {
					return jumpTo(ofNavRequest{View: ofViewModels})
				}
			case "p":
				if !model.help {
					return jumpTo(ofNavRequest{View: ofViewApps})
				}
			case "v":
				if !model.help {
					return jumpTo(ofNavRequest{View: ofViewServers})
				}
			case "g":
				if !model.help {
					return jumpTo(ofNavRequest{View: ofViewCommand, Args: []string{"proxy", "pool"}})
				}
			case "D":
				if !model.help {
					return jumpTo(ofNavRequest{View: ofViewDoctor})
				}
			case "q", "Q":
				return nil, true, nil
			case "esc":
				switch {
				case model.help:
					model.help = false
				case model.detail:
					model.detail = false
					model.detailOffset = 0
				case model.query != "":
					model.query = ""
					model.selected, model.offset = 0, 0
				default:
					return nil, true, nil
				}
			case "?":
				model.help = !model.help
			case "/":
				model.help = false
				model.editing = true
			case "d":
				model.detail = !model.detail
				model.detailOffset = 0
			case "tab":
				if len(model.providers) > 1 {
					model.tab = (model.tab + 1) % len(model.providers)
					model.selected, model.offset, model.detailOffset = 0, 0, 0
				}
			case "shift-tab":
				if len(model.providers) > 1 {
					model.tab = (model.tab - 1 + len(model.providers)) % len(model.providers)
					model.selected, model.offset, model.detailOffset = 0, 0, 0
				}
			case "up", "k":
				if len(visible) > 0 && model.selected > 0 {
					model.selected--
					model.detailOffset = 0
				}
			case "down", "j":
				if len(visible) > 0 && model.selected < len(visible)-1 {
					model.selected++
					model.detailOffset = 0
				}
			case "pgup", "left":
				model.selected = maxInt(0, model.selected-maxInt(1, model.pageSize))
				model.detailOffset = 0
			case "pgdown", "right", " ":
				if len(visible) > 0 {
					model.selected = minInt(len(visible)-1, model.selected+maxInt(1, model.pageSize))
					model.detailOffset = 0
				}
			case "home":
				model.selected = 0
				model.detailOffset = 0
			case "end":
				if len(visible) > 0 {
					model.selected = len(visible) - 1
					model.detailOffset = 0
				}
			case "y", "Y", "ctrl-y":
				if len(visible) > 0 && model.selected < len(visible) {
					picked := visible[model.selected]
					cmdText := resumeCommandPreview(picked, model.account)
					go func(text string) {
						msg := "已复制 " + text
						if err := copyTerminalText(ctx, text); err != nil {
							msg = "复制失败"
						}
						select {
						case copyCh <- msg:
						case <-ctx.Done():
						}
					}(cmdText)
				}
			case "enter":
				if model.help {
					model.help = false
				} else if len(visible) > 0 && model.selected >= 0 && model.selected < len(visible) {
					picked := visible[model.selected]
					return &picked, true, nil
				}
			}
			if err := draw(); err != nil {
				return nil, true, err
			}
		case <-ticker.C:
			nw, nh := terminalSize(runtime.stdout)
			need := false
			if nw != width || nh != height {
				width, height = nw, nh
				need = true
			}
			if terminalMotionEnabled() && model.loadingPreview {
				model.animFrame++
				need = true
			}
			if model.toast != "" && !time.Now().Before(model.toastUntil) {
				model.toast = ""
				need = true
			}
			if need {
				if err := draw(); err != nil {
					return nil, true, err
				}
			}
		}
	}
}

func resumeCommandPreview(s resumeSession, account string) string {
	if strings.TrimSpace(account) != "" {
		return fmt.Sprintf("aih %s %s resume %s", s.Provider, account, s.ID)
	}
	return fmt.Sprintf("aih %s resume %s", s.Provider, s.ID)
}

func (m *resumePickerModel) visible() []resumeSession {
	prov := ""
	if m.tab >= 0 && m.tab < len(m.providers) {
		prov = m.providers[m.tab]
	}
	words := strings.Fields(strings.ToLower(strings.TrimSpace(m.query)))
	out := make([]resumeSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		if prov != "" && !strings.EqualFold(s.Provider, prov) {
			continue
		}
		if len(words) > 0 {
			hay := strings.ToLower(s.Provider + " " + s.Title + " " + s.ProjectPath + " " + s.ID + " " + s.Preview)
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
		out = append(out, s)
	}
	return out
}

func (m *resumePickerModel) frame(width, height int, now time.Time) []string {
	p := newPickerPalette()
	m.hits = nil
	m.navHits = nil
	m.rowHits = make(map[int]int)
	if width < 28 || height < 10 {
		return []string{"  " + ofCut("历史续聊 · 请放大终端窗口", maxInt(1, width-3)), "  q 退出"}
	}
	s := newOFScreen(p, width)
	visible := m.visible()
	if m.selected >= len(visible) {
		m.selected = maxInt(0, len(visible)-1)
	}

	stats := []ofStat{
		{dot: ofPink, words: fmt.Sprintf("%d 条会话", len(visible))},
		{dot: ofDeep, words: fmt.Sprintf("%d Provider", maxInt(0, len(m.providers)-1))},
	}
	if m.loadingPreview {
		stats = append(stats, ofStat{dot: ofGood, words: "读取预览中"})
	}
	navLine, navHits := ofRenderNavDock(p, ofViewResume, "", s.avail, 3, 2)
	m.navHits = navHits
	lines := []string{
		s.row(ofTopBar(p, s.avail, "历史续聊", stats)),
		s.row(navLine),
	}

	// 页头 + Provider 标签页 + 搜索框
	rightPill := ""
	if m.toast != "" && now.Before(m.toastUntil) {
		rightPill = ofPill(p, "· "+m.toast, ofGood)
	} else if m.loadingPreview {
		rightPill = ofDimText(p, ofSpinner(p, m.animFrame)+" 同步最近消息")
	}
	lines = append(lines, s.row(ofEnds(ofBold(p, "选择要续聊的历史会话"), rightPill, s.avail)))

	var tabParts []string
	tx := 3
	for i, prov := range m.providers {
		lbl := "全部"
		if prov != "" {
			lbl = ofBrandOf(prov).name
		}
		text := ofDimText(p, " "+lbl+" ")
		if i == m.tab {
			text = ofPill(p, lbl, ofPink)
		}
		if tx+ofSize(text) <= s.avail+3 {
			m.hits = append(m.hits, terminalActionHit{x: tx, y: 4, width: ofSize(text), action: fmt.Sprintf("tab:%d", i)})
			tx += ofSize(text) + 2
			tabParts = append(tabParts, text)
		}
	}
	tabLine := strings.Join(tabParts, "  ")
	if m.editing {
		tabLine = ofEnds(ofInk(p, "❯ ", ofPink)+truncateInputTail(m.query, maxInt(6, s.avail-26))+ofInk(p, "▏", ofPink), ofDimText(p, "Enter 确认  Esc 清空"), s.avail)
	} else if m.query != "" {
		tabLine = ofEnds(tabLine, ofDimText(p, "筛选 ")+ofBold(p, ofCut(m.query, 24)), s.avail)
	}
	lines = append(lines, s.row(tabLine), s.row(""))

	bodyRoom := maxInt(4, height-len(lines)-2)
	cardBodyRoom := maxInt(2, bodyRoom-2)
	m.pageSize = maxInt(1, cardBodyRoom/2)
	if m.selected < m.offset {
		m.offset = m.selected
	}
	if m.selected >= m.offset+m.pageSize {
		m.offset = m.selected - m.pageSize + 1
	}
	m.offset = maxInt(0, minInt(m.offset, maxInt(0, len(visible)-m.pageSize)))

	if m.finder != nil && m.finder.open {
		for _, l := range m.finder.render(p, s.avail, maxInt(10, bodyRoom), len(lines)+1) {
			lines = append(lines, s.row(l))
		}
	} else if m.help {
		helpLines := []string{
			ofPad(ofInk(p, "↑↓ / j k", ofText), 16) + ofDimText(p, "选择历史会话"),
			ofPad(ofInk(p, "Enter / 双击", ofText), 16) + ofDimText(p, "退出选择器并直接续聊选中会话"),
			ofPad(ofInk(p, "Tab / Shift+Tab", ofText), 16) + ofDimText(p, "按 Provider 过滤"),
			ofPad(ofInk(p, "/", ofText), 16) + ofDimText(p, "按标题、项目、ID、预览实时搜索"),
			ofPad(ofInk(p, "y / Ctrl+Y", ofText), 16) + ofDimText(p, "复制完整续聊命令"),
			ofPad(ofInk(p, "d", ofText), 16) + ofDimText(p, "窄屏切换详情预览"),
			ofPad(ofInk(p, "Esc / q", ofText), 16) + ofDimText(p, "取消并退出（不启动任何会话）"),
		}
		for _, l := range ofCard(p, "键位", helpLines, s.avail, ofTonePink) {
			lines = append(lines, s.row(l))
		}
	} else {
		var current *resumeSession
		if len(visible) > 0 && m.selected >= 0 && m.selected < len(visible) {
			cur := visible[m.selected]
			current = &cur
		}

		listSpec := ofCardSpec{
			Title:    fmt.Sprintf("历史会话, %d", len(visible)),
			Selected: !m.detail,
			Lines: func(w int) []string {
				if len(visible) == 0 {
					return []string{ofDimText(p, "没有匹配的历史会话 · Esc 清空筛选")}
				}
				end := minInt(len(visible), m.offset+m.pageSize)
				rows := make([]string, 0, cardBodyRoom)
				for idx := m.offset; idx < end; idx++ {
					sess := visible[idx]
					sel := idx == m.selected
					title := strings.TrimSpace(sess.Title)
					if title == "" {
						title = shortSessionID(sess.ID)
					}
					age := relativeTimeLabel(sess.UpdatedAt, now)
					lead := ofCursor(p, sel) + ofMark(p, sess.Provider) + " "
					tStyled := ofCut(lsCleanLine(title), maxInt(8, w-ofSize(lead)-ofSize(age)-2))
					if sel {
						tStyled = ofBold(p, tStyled)
					}
					line1 := ofEnds(lead+tStyled, ofDimText(p, age), w)

					proj := strings.TrimSpace(sess.ProjectPath)
					if proj != "" {
						proj = filepath.Base(proj)
					} else {
						proj = sess.ProjectDirName
					}
					subLeft := "    " + ofDimText(p, ofCut(lsCleanLine(sess.Preview), maxInt(6, w-ofSize(proj)-16)))
					if strings.TrimSpace(sess.Preview) == "" {
						subLeft = "    " + ofDimText(p, ofBrandOf(sess.Provider).name)
					}
					subRight := ofDimText(p, ofCut(proj+" · "+shortSessionID(sess.ID), maxInt(8, w/2)))
					line2 := ofEnds(subLeft, subRight, w)

					rowY := len(lines) + 1 + len(rows) + 1
					m.rowHits[rowY] = idx
					m.rowHits[rowY+1] = idx
					rows = append(rows, ofPick(sel, line1), ofPick(sel, line2))
				}
				for len(rows) < cardBodyRoom {
					rows = append(rows, "")
				}
				return rows
			},
		}

		detailSpec := ofCardSpec{
			Title: "会话详情与最近消息",
			Tone:  ofTonePink,
			Lines: func(w int) []string {
				if current == nil {
					return []string{ofDimText(p, "未选中会话")}
				}
				b := ofBrandOf(current.Provider)
				out := []string{
					ofMark(p, current.Provider) + " " + ofBold(p, b.name) + "  " + ofDimText(p, shortSessionID(current.ID)),
					"",
					ofDimText(p, "标题"),
				}
				title := strings.TrimSpace(current.Title)
				if title == "" {
					title = "（无标题）"
				}
				for _, wl := range terminalWrap(lsCleanLine(title), w) {
					out = append(out, ofBold(p, wl))
				}
				if current.ProjectPath != "" {
					out = append(out, "", ofDimText(p, "项目目录"))
					for _, wl := range terminalWrap(ofTildePath(current.ProjectPath), w) {
						out = append(out, ofInk(p, wl, ofText))
					}
				}
				out = append(out, "", ofDimText(p, "会话 ID"), ofDimText(p, ofCut(current.ID, w)))
				if current.UpdatedAt > 0 {
					out = append(out, "", ofDimText(p, "最后活跃"), time.UnixMilli(current.UpdatedAt).Format("2006-01-02 15:04")+" · "+relativeTimeLabel(current.UpdatedAt, now))
				}
				if strings.TrimSpace(current.Preview) != "" {
					out = append(out, "", ofDimText(p, "最近消息"))
					for _, wl := range terminalWrap(lsCleanLine(current.Preview), w) {
						out = append(out, ofInk(p, wl, ofText))
					}
				}
				out = append(out, "", ofDimText(p, "续聊命令"), ofInk(p, ofCut(resumeCommandPreview(*current, m.account), w), ofPink))
				if len(out) > cardBodyRoom {
					out = out[:cardBodyRoom]
				}
				for len(out) < cardBodyRoom {
					out = append(out, "")
				}
				return out
			},
		}

		var cardRows []string
		switch {
		case width >= 100 && !m.detail:
			cardRows = ofBeside(p, s.avail, listSpec, detailSpec)
		case m.detail:
			cardRows = ofBeside(p, s.avail, detailSpec)
		default:
			cardRows = ofBeside(p, s.avail, listSpec)
		}
		for _, r := range cardRows {
			lines = append(lines, s.row(r))
		}
	}

	for len(lines) < height-2 {
		lines = append(lines, s.row(""))
	}
	actions := []terminalAction{
		{"Enter", "续聊", "resume"},
		{"↑↓", "选择", ""},
		{"Tab", "Provider", ""},
		{"/", "搜索", "search"},
		{"y", "复制命令", "copy"},
		{"?", "键位", "help"},
		{"q", "退出", "quit"},
	}
	if width < 100 {
		actions = append(actions[:4], append([]terminalAction{{"d", "详情", "detail"}}, actions[4:]...)...)
	}
	right := fmt.Sprintf("%d/%d", minInt(len(visible), m.selected+1), len(visible))
	footBar, footHits := terminalActionBar(p, actions, right, s.avail, 3, height)
	m.hits = append(m.hits, footHits...)
	lines = append(lines, s.row(""), s.row(footBar))
	if len(lines) > height {
		lines = lines[:height]
	}
	return lines
}
