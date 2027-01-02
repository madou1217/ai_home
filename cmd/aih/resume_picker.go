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

// resume_picker.go：OpenFactory × 宋瓷美学「历史续聊工作室 · Resume Studio」。
// 毫秒级加载 200+ 跨 Provider 历史会话、4 格实时 KPI 瓦片 + 近 7 日 Braille 活跃波形、
// 本项目/全部项目一键切换（f）、账号身份自动映射、按需惰性读取完整「我 / AI」多轮对话时间线 + 模型徽章 + 消息数、
// 支持「列表+时间线预览」与「2 列整页卡片网格」双视图切换（v / 鼠标直点）、/ 多词实时检索、y 复制续聊命令与顶栏零退出互跳。

type resumeCardHit struct {
	x, y, width, height int
	id                  string
}

type resumePickerModel struct {
	sessions       []resumeSession
	indexStats     resumeIndexStats
	accountLabels  map[string]string
	cwd            string
	account        string
	providers      []string // "" 表示全部
	providerCounts map[string]int
	tab            int
	onlyCurrentDir bool
	cardMode       bool
	query          string
	editing        bool
	selectedID     string
	selected       int
	offset         int
	pageSize       int
	gridCols       int
	cardPages      [][]string
	cardPage       int
	cardTotalPages int
	detail         bool
	help           bool
	loadingPreview bool
	animFrame      int
	growStart      time.Time
	toast          string
	toastUntil     time.Time
	lastClickID    string
	lastClickAt    time.Time
	navHits        []ofNavDockHit
	finder         *ofFinderModel
	hits           []terminalActionHit
	cardHits       []resumeCardHit
	rowHits        map[int]string
}

func runResumeInteractivePicker(
	ctx context.Context,
	runtime commandRuntime,
	home string,
	sessions []resumeSession,
	idxStats resumeIndexStats,
	cwd string,
	options resumeOptions,
) (*resumeSession, bool, error) {
	terminal, err := openTerminalSessionInput(runtime, pickerInputOptions{includePaste: true, commandKeys: true})
	if err != nil || terminal == nil {
		return nil, false, err
	}
	defer terminal.close()

	if providerTerminalTitleEnabled(runtime) {
		terminaltitle.Write(runtime.stdout, "aih · 历史续聊工作室")
	}

	provCounts := make(map[string]int)
	providers := []string{""}
	seen := map[string]bool{}
	for _, s := range sessions {
		p := strings.ToLower(strings.TrimSpace(s.Provider))
		if p != "" {
			provCounts[p]++
			if !seen[p] {
				seen[p] = true
				providers = append(providers, p)
			}
		}
	}

	model := &resumePickerModel{
		sessions:       append([]resumeSession(nil), sessions...),
		indexStats:     idxStats,
		accountLabels:  make(map[string]string),
		cwd:            cwd,
		account:        options.account,
		providers:      providers,
		providerCounts: provCounts,
		query:          options.query,
		loadingPreview: true,
		growStart:      time.Now(),
		rowHits:        make(map[int]string),
	}
	model.ensureSelection()

	width, height := terminalSize(runtime.stdout)
	draw := func() error {
		return terminal.screen.Draw(model.frame(width, height, time.Now()), width, height)
	}
	if err := draw(); err != nil {
		return nil, true, err
	}

	// 异步加载账号身份映射（< 5ms）
	acctCh := make(chan map[string]string, 1)
	go func() {
		labels := loadAppAccountLabels(ctx, runtime)
		select {
		case acctCh <- labels:
		case <-ctx.Done():
		}
	}()

	// 按需优先 + 首页预热：当前选中会话立即读取完整多轮对话脉络与模型名，避免全量扫 200 个 JSONL 卡顿
	type previewResult struct {
		id       string
		preview  string
		model    string
		msgCount int
		turns    []resumeTurn
	}
	previewCh := make(chan previewResult, 16)
	priorityCh := make(chan resumeSession, 8)
	hostHome := strings.TrimSpace(readEnv(runtime.lookupEnv, "HOME"))
	if hostHome == "" {
		hostHome, _ = runtime.userHomeDir()
	}
	readOpts := sessionread.Options{HostHomeDir: hostHome, AIHomeDir: home}
	var fetchedMu sync.Mutex
	fetchedIDs := make(map[string]bool)

	fetchSession := func(sess resumeSession) {
		fetchedMu.Lock()
		if fetchedIDs[sess.ID] {
			fetchedMu.Unlock()
			return
		}
		fetchedIDs[sess.ID] = true
		fetchedMu.Unlock()

		prev, mdl, cnt, turns, ok := readResumeFastPreview(ctx, readOpts, sess)
		if !ok {
			select {
			case previewCh <- previewResult{id: sess.ID}:
			case <-ctx.Done():
			}
			return
		}
		select {
		case previewCh <- previewResult{id: sess.ID, preview: prev, model: mdl, msgCount: cnt, turns: turns}:
		case <-ctx.Done():
		}
	}

	// 优先响应用户光标移动，同时后台预热前 8 条
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case sess := <-priorityCh:
				fetchSession(sess)
			}
		}
	}()
	go func() {
		sem := make(chan struct{}, 3)
		var wg sync.WaitGroup
		limit := minInt(10, len(sessions))
		for i := 0; i < limit; i++ {
			if ctx.Err() != nil {
				break
			}
			wg.Add(1)
			sem <- struct{}{}
			go func(s resumeSession) {
				defer func() { <-sem; wg.Done() }()
				fetchSession(s)
			}(sessions[i])
		}
		wg.Wait()
	}()

	requestSelectedPreview := func() {
		if cur := model.currentSession(); cur != nil && !cur.PreviewLoaded {
			select {
			case priorityCh <- *cur:
			default:
			}
		}
	}
	requestSelectedPreview()

	copyCh := make(chan string, 1)
	frameTicker := time.NewTicker(40 * time.Millisecond)
	defer frameTicker.Stop()
	spinTicker := time.NewTicker(120 * time.Millisecond)
	defer spinTicker.Stop()

	jumpTo := func(req ofNavRequest) (*resumeSession, bool, error) {
		ofPrepareNavTransition(runtime.stdout, req)
		terminal.close()
		return nil, true, runOFNavLoop(ctx, runtime, req)
	}

	for {
		select {
		case <-ctx.Done():
			return nil, true, ctx.Err()
		case <-terminal.signals:
			return nil, true, errTerminalInputClosed
		case labels := <-acctCh:
			model.accountLabels = labels
			if err := draw(); err != nil {
				return nil, true, err
			}
		case res := <-previewCh:
			for i := range model.sessions {
				if model.sessions[i].ID == res.id {
					model.sessions[i].PreviewLoaded = true
					if res.preview != "" {
						model.sessions[i].Preview = res.preview
					}
					if res.model != "" {
						model.sessions[i].Model = res.model
					}
					if res.msgCount > 0 {
						model.sessions[i].MsgCount = res.msgCount
					}
					if len(res.turns) > 0 {
						model.sessions[i].Turns = res.turns
					}
					break
				}
			}
			if cur := model.currentSession(); cur != nil && cur.PreviewLoaded {
				model.loadingPreview = false
			}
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
					model.cardPage, model.offset = 0, 0
					model.ensureSelection()
					requestSelectedPreview()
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
					if model.cardMode && !model.detail && !model.help && len(model.cardPages) > 1 {
						if mouse.wheel > 0 {
							model.stepCardPage(1)
						} else {
							model.stepCardPage(-1)
						}
					} else {
						model.move(mouse.wheel)
					}
					requestSelectedPreview()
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
						case action == "toggle-dir":
							key = "f"
						case action == "mode-studio":
							if model.cardMode {
								model.cardMode = false
								model.offset, model.cardPage = 0, 0
								model.growStart = time.Now()
							}
							if err := draw(); err != nil {
								return nil, true, err
							}
							continue
						case action == "mode-cards":
							if !model.cardMode {
								model.cardMode = true
								model.offset, model.cardPage = 0, 0
								model.growStart = time.Now()
							}
							if err := draw(); err != nil {
								return nil, true, err
							}
							continue
						case action == "tab:prev":
							if len(model.providers) > 1 {
								model.tab = (model.tab - 1 + len(model.providers)) % len(model.providers)
								model.cardPage, model.offset = 0, 0
								model.growStart = time.Now()
								model.ensureSelection()
								requestSelectedPreview()
							}
							if err := draw(); err != nil {
								return nil, true, err
							}
							continue
						case action == "tab:next":
							if len(model.providers) > 1 {
								model.tab = (model.tab + 1) % len(model.providers)
								model.cardPage, model.offset = 0, 0
								model.growStart = time.Now()
								model.ensureSelection()
								requestSelectedPreview()
							}
							if err := draw(); err != nil {
								return nil, true, err
							}
							continue
						case strings.HasPrefix(action, "tab:"):
							var idx int
							_, _ = fmt.Sscanf(action, "tab:%d", &idx)
							if idx >= 0 && idx < len(model.providers) {
								model.tab, model.cardPage, model.offset = idx, 0, 0
								model.growStart = time.Now()
								model.ensureSelection()
								requestSelectedPreview()
							}
							if err := draw(); err != nil {
								return nil, true, err
							}
							continue
						case action == "prev-page":
							key = "pgup"
						case action == "next-page":
							key = "pgdown"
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
						default:
							key = action
						}
					} else if !model.help {
						clickedID := ""
						for _, ch := range model.cardHits {
							if mouse.y >= ch.y && mouse.y < ch.y+ch.height && mouse.x >= ch.x && mouse.x < ch.x+ch.width {
								clickedID = ch.id
								break
							}
						}
						if clickedID == "" {
							clickedID = model.rowHits[mouse.y]
						}
						if clickedID != "" {
							now := time.Now()
							if clickedID == model.lastClickID && now.Sub(model.lastClickAt) >= 50*time.Millisecond && now.Sub(model.lastClickAt) <= 450*time.Millisecond {
								model.selectedID = clickedID
								model.ensureSelection()
								key = "enter"
							} else {
								model.selectedID = clickedID
								model.ensureSelection()
								model.lastClickID = clickedID
								model.lastClickAt = now
								requestSelectedPreview()
								if err := draw(); err != nil {
									return nil, true, err
								}
								continue
							}
							model.lastClickID = clickedID
							model.lastClickAt = now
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
					model.editing, model.query = false, ""
					model.cardPage, model.offset = 0, 0
					model.ensureSelection()
					requestSelectedPreview()
				case "ctrl-u":
					model.query = ""
					model.cardPage, model.offset = 0, 0
					model.ensureSelection()
					requestSelectedPreview()
				case "backspace":
					if model.query != "" {
						_, sz := utf8.DecodeLastRuneInString(model.query)
						if sz <= 0 {
							sz = 1
						}
						model.query = model.query[:len(model.query)-sz]
						model.cardPage, model.offset = 0, 0
						model.ensureSelection()
						requestSelectedPreview()
					}
				default:
					if len([]rune(key)) == 1 {
						model.query = terminalAppendQuery(model.query, key)
						model.cardPage, model.offset = 0, 0
						model.ensureSelection()
						requestSelectedPreview()
					}
				}
				if err := draw(); err != nil {
					return nil, true, err
				}
				continue
			}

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
			case "V":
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
				case model.query != "":
					model.query = ""
					model.cardPage, model.offset = 0, 0
					model.ensureSelection()
					requestSelectedPreview()
				case model.onlyCurrentDir:
					model.onlyCurrentDir = false
					model.cardPage, model.offset = 0, 0
					model.ensureSelection()
					requestSelectedPreview()
				default:
					return nil, true, nil
				}
			case "?":
				model.help = !model.help
			case "/":
				model.help = false
				model.editing = true
			case "f":
				model.onlyCurrentDir = !model.onlyCurrentDir
				model.cardPage, model.offset = 0, 0
				model.growStart = time.Now()
				model.ensureSelection()
				requestSelectedPreview()
			case "v":
				if !model.help && !model.detail {
					model.cardMode = !model.cardMode
					model.cardPage, model.offset = 0, 0
					model.growStart = time.Now()
				}
			case "d":
				model.detail = !model.detail
			case "tab":
				if len(model.providers) > 1 {
					model.tab = (model.tab + 1) % len(model.providers)
					model.cardPage, model.offset = 0, 0
					model.growStart = time.Now()
					model.ensureSelection()
					requestSelectedPreview()
				}
			case "shift-tab":
				if len(model.providers) > 1 {
					model.tab = (model.tab - 1 + len(model.providers)) % len(model.providers)
					model.cardPage, model.offset = 0, 0
					model.growStart = time.Now()
					model.ensureSelection()
					requestSelectedPreview()
				}
			case "up", "k":
				step := 1
				if model.cardMode && !model.detail && model.gridCols == 2 {
					step = 2
				}
				model.move(-step)
				requestSelectedPreview()
			case "down", "j":
				step := 1
				if model.cardMode && !model.detail && model.gridCols == 2 {
					step = 2
				}
				model.move(step)
				requestSelectedPreview()
			case "left":
				if model.cardMode && !model.detail && model.gridCols == 2 {
					model.move(-1)
				} else {
					model.move(-maxInt(1, model.pageSize))
				}
				requestSelectedPreview()
			case "right":
				if model.cardMode && !model.detail && model.gridCols == 2 {
					model.move(1)
				} else {
					model.move(maxInt(1, model.pageSize))
				}
				requestSelectedPreview()
			case "pgup", "[":
				if model.cardMode && !model.detail && len(model.cardPages) > 0 {
					model.stepCardPage(-1)
				} else {
					model.move(-maxInt(1, model.pageSize))
				}
				requestSelectedPreview()
			case "pgdown", "]", " ":
				if model.cardMode && !model.detail && len(model.cardPages) > 0 {
					model.stepCardPage(1)
				} else {
					model.move(maxInt(1, model.pageSize))
				}
				requestSelectedPreview()
			case "home":
				if vis := model.visible(); len(vis) > 0 {
					model.selectedID = vis[0].ID
					model.selected, model.offset, model.cardPage = 0, 0, 0
					requestSelectedPreview()
				}
			case "end":
				if vis := model.visible(); len(vis) > 0 {
					model.selected = len(vis) - 1
					model.selectedID = vis[model.selected].ID
					if len(model.cardPages) > 0 {
						model.cardPage = len(model.cardPages) - 1
					}
					requestSelectedPreview()
				}
			case "y", "Y", "ctrl-y":
				if picked := model.currentSession(); picked != nil {
					cmdText := resumeCommandPreview(*picked, model.account)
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
				} else if picked := model.currentSession(); picked != nil {
					copyPicked := *picked
					return &copyPicked, true, nil
				}
			}
			if err := draw(); err != nil {
				return nil, true, err
			}
		case <-frameTicker.C:
			nw, nh := terminalSize(runtime.stdout)
			if nw != width || nh != height {
				width, height = nw, nh
				if err := draw(); err != nil {
					return nil, true, err
				}
				continue
			}
			if _, growing := ofGrowFactor(model.growStart, time.Now()); growing {
				if err := draw(); err != nil {
					return nil, true, err
				}
			}
			if model.toast != "" && !time.Now().Before(model.toastUntil) {
				model.toast = ""
				if err := draw(); err != nil {
					return nil, true, err
				}
			}
		case <-spinTicker.C:
			cur := model.currentSession()
			needSpin := cur != nil && !cur.PreviewLoaded
			if terminalMotionEnabled() && needSpin {
				model.animFrame++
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
		if m.onlyCurrentDir && !sameResumePath(s.ProjectPath, m.cwd) {
			continue
		}
		if prov != "" && !strings.EqualFold(s.Provider, prov) {
			continue
		}
		if len(words) > 0 {
			acct := m.accountLabels[strings.TrimSpace(s.AccountRef)]
			hay := strings.ToLower(strings.Join([]string{
				s.Provider, s.Title, s.ProjectPath, s.ID, s.Preview, s.Model, acct,
			}, " "))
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

func (m *resumePickerModel) ensureSelection() {
	vis := m.visible()
	if len(vis) == 0 {
		m.selected = 0
		m.selectedID = ""
		return
	}
	if m.selectedID != "" {
		for i, s := range vis {
			if s.ID == m.selectedID {
				m.selected = i
				return
			}
		}
	}
	m.selected = maxInt(0, minInt(m.selected, len(vis)-1))
	m.selectedID = vis[m.selected].ID
}

func (m *resumePickerModel) currentSession() *resumeSession {
	vis := m.visible()
	if len(vis) == 0 {
		return nil
	}
	m.ensureSelection()
	if m.selected < 0 || m.selected >= len(vis) {
		return nil
	}
	s := vis[m.selected]
	return &s
}

func (m *resumePickerModel) move(delta int) {
	vis := m.visible()
	if len(vis) == 0 {
		return
	}
	m.ensureSelection()
	next := maxInt(0, minInt(len(vis)-1, m.selected+delta))
	m.selected = next
	m.selectedID = vis[next].ID
}

func (m *resumePickerModel) stepCardPage(delta int) {
	if len(m.cardPages) == 0 {
		return
	}
	next := maxInt(0, minInt(len(m.cardPages)-1, m.cardPage+delta))
	if next == m.cardPage {
		return
	}
	m.cardPage = next
	if len(m.cardPages[next]) > 0 {
		m.selectedID = m.cardPages[next][0]
		m.ensureSelection()
	}
	m.growStart = time.Now()
}

func (m *resumePickerModel) currentDirCount() int {
	n := 0
	for _, s := range m.sessions {
		if sameResumePath(s.ProjectPath, m.cwd) {
			n++
		}
	}
	return n
}

func (m *resumePickerModel) frame(width, height int, now time.Time) []string {
	p := newPickerPalette()
	m.hits = nil
	m.navHits = nil
	m.cardHits = nil
	m.rowHits = make(map[int]string)
	if width < 28 || height < 10 {
		return []string{"  " + ofCut("历史续聊 · 请放大终端窗口", maxInt(1, width-3)), "  q 退出"}
	}
	s := newOFScreen(p, width)
	grow, _ := ofGrowFactor(m.growStart, now)
	visible := m.visible()
	m.ensureSelection()
	hereCount := m.currentDirCount()
	cwdName := filepath.Base(m.cwd)
	if cwdName == "" || cwdName == "." || cwdName == "/" {
		cwdName = "当前目录"
	}

	stats := []ofStat{
		{dot: ofPink, words: fmt.Sprintf("%d 近期", len(visible))},
		{dot: ofDeep, words: fmt.Sprintf("%d Provider", maxInt(1, m.indexStats.ProviderCount))},
	}
	if hereCount > 0 {
		stats = append(stats, ofStat{dot: ofGood, words: fmt.Sprintf("本项目 %d", hereCount)})
	}
	navLine, ruleLine, navHits := ofRenderNavDockWithRule(p, ofViewResume, "", s.avail, 3, 2)
	m.navHits = navHits
	lines := []string{
		s.row(ofTopBar(p, s.avail, "历史续聊", stats)),
		s.row(navLine),
		s.row(ruleLine),
	}

	// Row 4: L1 主标题 + 精炼索引摘要（左） | 本项目筛选芯片 + 分段视图开关（右，消除双行冗余）
	row4Y := len(lines) + 1
	totalIdx := maxInt(len(m.sessions), m.indexStats.TotalIndexed)
	useCards := m.cardMode && s.avail >= 74 && !m.help && !m.detail && (m.finder == nil || !m.finder.open)

	headLeft := ofHeroInk(p, "历史续聊") + "  " + ofWhisperText(p, fmt.Sprintf("索引 %s · 近期 %d · Enter 续聊", formatCommaInt64(int64(totalIdx)), len(visible)))
	if m.toast != "" && now.Before(m.toastUntil) {
		headLeft = ofHeroInk(p, "历史续聊") + "  " + ofPill(p, "✓ "+ofCut(m.toast, maxInt(16, s.avail/2)), ofGood)
	}

	rightControls := ""
	if !m.help && !m.detail && (m.finder == nil || !m.finder.open) && s.avail >= 74 {
		dirChip := ofFilterChip{
			Icon:   "◇",
			Label:  fmt.Sprintf("全部项目 · 本项目 %d f", hereCount),
			Action: "toggle-dir",
			Active: false,
			RGB:    ofGood,
		}
		if m.onlyCurrentDir {
			dirChip.Icon = "◆"
			dirChip.Label = fmt.Sprintf("仅看本项目: %s f", ofCut(cwdName, 14))
			dirChip.Active = true
		}
		modeIdx := 0
		if useCards {
			modeIdx = 1
		}
		modeStr, modeHits := ofRenderModeSwitch(
			p,
			[2]ofModeOpt{
				{Icon: "◫", Label: "分栏", Action: "mode-studio"},
				{Icon: "⊞", Label: "卡片", Action: "mode-cards"},
			},
			modeIdx, "v", 3+s.avail, row4Y,
		)
		modeW := ofSize(modeStr)
		chips := []ofFilterChip{dirChip}
		chipStr, _ := ofRenderFilterChips(p, chips, 0, row4Y)
		chipW := ofSize(chipStr)
		chipStartX := 3 + s.avail - modeW - 2 - chipW
		chipStr, chipHits := ofRenderFilterChips(p, chips, chipStartX, row4Y)
		m.hits = append(m.hits, chipHits...)
		m.hits = append(m.hits, modeHits...)
		rightControls = chipStr + "  " + modeStr
	}
	lines = append(lines, s.row(ofEnds(headLeft, rightControls, s.avail)))

	// Row 5: Provider 分段筛选轨道（带厂商徽记 + 超宽 ‹ › 滑动） / 搜索输入条
	row5Y := len(lines) + 1
	var tabLine string
	if m.editing {
		tabLine = ofEnds(ofInk(p, "❯ ", ofPink)+truncateInputTail(m.query, maxInt(6, s.avail-26))+ofInk(p, "▏", ofPink), ofWhisperText(p, "Enter 确认 · Esc 清空"), s.avail)
	} else {
		rightHint := ofWhisperText(p, "/ 搜索 · Tab 切厂商")
		if m.query != "" {
			rightHint = ofDimText(p, "筛选 ") + ofHeroInk(p, ofCut(m.query, 20)) + " " + ofWhisperText(p, "Esc")
		}
		railW := s.avail - ofSize(rightHint) - 2
		if railW < 36 {
			rightHint = ""
			railW = s.avail
		}
		tabItems := make([]ofTabItem, 0, len(m.providers))
		for _, prov := range m.providers {
			if prov == "" {
				tabItems = append(tabItems, ofTabItem{Label: "全部", Count: fmt.Sprint(len(m.sessions)), HasCount: true})
				continue
			}
			b := ofBrandOf(prov)
			tabItems = append(tabItems, ofTabItem{
				Key:      prov,
				Icon:     b.sign,
				IconRGB:  b.color,
				HasIcon:  true,
				Label:    b.name,
				Count:    fmt.Sprint(m.providerCounts[prov]),
				HasCount: true,
			})
		}
		railStr, railHits := ofRenderTabRail(p, tabItems, m.tab, railW, 3, row5Y, "tab")
		m.hits = append(m.hits, railHits...)
		tabLine = ofEnds(railStr, rightHint, s.avail)
	}
	lines = append(lines, s.row(tabLine))

	switch {
	case m.finder != nil && m.finder.open:
		lines = append(lines, s.row(""))
		for _, l := range m.finder.render(p, s.avail, maxInt(10, height-len(lines)-2), len(lines)+1) {
			lines = append(lines, s.row(l))
		}
	case m.help:
		lines = append(lines, s.row(""))
		for _, l := range m.renderHelpCard(p, s.avail) {
			lines = append(lines, s.row(l))
		}
	default:
		// 4 格紧凑 KPI 瓦片（含近 7 天真实活跃曲线）
		if height >= 28 && !m.detail {
			lines = append(lines, s.row(""))
			winLbl := nonEmptyOr(m.indexStats.WindowLabel, "近 7 天")
			actWave := ofDimText(p, winLbl)
			if len(m.indexStats.Daily7) == 7 && m.indexStats.Total7d > 0 {
				wRows := ofCurve(p, m.indexStats.Daily7, 14, 1, ofDeep, ofPink, grow, 0)
				if len(wRows) > 0 {
					actWave = wRows[0] + " " + ofDimText(p, winLbl)
				}
			}
			tiles := []ofTileSpec{
				{Title: "历史总索引", Value: formatCommaInt64(int64(totalIdx)), Sub: ofDimText(p, fmt.Sprintf("已载入近期 %d 条", len(m.sessions))), ValueRGB: ofPink, HasColor: true},
				{Title: "当前项目 · f", Value: fmt.Sprint(hereCount), Sub: ofDimText(p, ofCut(cwdName, 18)), ValueRGB: ofGood, HasColor: true},
				{Title: "覆盖 Provider", Value: fmt.Sprint(maxInt(1, m.indexStats.ProviderCount)), Sub: ofDimText(p, "Tab 切换厂商"), ValueRGB: ofDeep, HasColor: true},
				{Title: "活跃窗口 · " + winLbl, Value: fmt.Sprint(m.indexStats.Total7d), Sub: actWave, ValueRGB: [3]int{56, 189, 248}, HasColor: true},
			}
			for _, tl := range ofTileRow(p, s.avail, tiles) {
				lines = append(lines, s.row(tl))
			}
		}

		lines = append(lines, s.row(""))
		bodyRoom := maxInt(6, height-len(lines)-2)
		cardBodyRoom := maxInt(4, bodyRoom-2)

		if useCards {
			bodyY := len(lines) + 1
			rows, hits, cols, pages, activeP := m.renderCardsPaged(p, visible, s.avail, bodyRoom, bodyY, now)
			m.cardHits = hits
			m.gridCols = cols
			m.cardPages = pages
			m.cardPage = activeP
			m.cardTotalPages = len(pages)
			for _, r := range rows {
				lines = append(lines, s.row(r))
			}
		} else {
			m.cardPages, m.cardTotalPages = nil, 0
			m.gridCols = 1
			// 舒朗 3 行节律（2 行内容 + 1 行呼吸留白），消除列表拥挤感，凸显宋瓷留白美学
			m.pageSize = maxInt(1, (cardBodyRoom+1)/3)
			if m.selected < m.offset {
				m.offset = m.selected
			}
			if m.selected >= m.offset+m.pageSize {
				m.offset = m.selected - m.pageSize + 1
			}
			m.offset = maxInt(0, minInt(m.offset, maxInt(0, len(visible)-m.pageSize)))
			current := m.currentSession()
			listYStart := len(lines) + 1

			listSpec := ofCardSpec{
				Title:    fmt.Sprintf("历史会话, %d", len(visible)),
				Selected: !m.detail,
				Lines: func(w int) []string {
					if len(visible) == 0 {
						return []string{ofDimText(p, "没有匹配的历史会话 · 按 f 切换项目范围或 Esc 清空搜索")}
					}
					end := minInt(len(visible), m.offset+m.pageSize)
					rows := make([]string, 0, cardBodyRoom)
					for idx := m.offset; idx < end; idx++ {
						if idx > m.offset && len(rows) < cardBodyRoom {
							rows = append(rows, "")
						}
						sess := visible[idx]
						sel := sess.ID == m.selectedID
						title := strings.TrimSpace(sess.Title)
						if title == "" {
							title = shortSessionID(sess.ID)
						}
						age := relativeTimeLabel(sess.UpdatedAt, now)
						badge := ofBrandBadge(p, sess.Provider)
						lead := ofCursor(p, sel) + badge + " "
						tStyled := ofCut(lsCleanLine(title), maxInt(8, w-ofSize(lead)-displayWidth(age)-2))
						if sel {
							tStyled = ofHeroInk(p, tStyled)
						} else {
							tStyled = ofInk(p, tStyled, ofText)
						}
						line1 := ofEnds(lead+tStyled, ofWhisperText(p, age), w)

						proj := strings.TrimSpace(sess.ProjectPath)
						if proj != "" {
							proj = filepath.Base(proj)
						} else {
							proj = sess.ProjectDirName
						}
						metaLeft := ""
						if acct := m.accountLabels[strings.TrimSpace(sess.AccountRef)]; acct != "" {
							metaLeft = ofCut(acct, 18)
						}
						if strings.TrimSpace(sess.Preview) != "" {
							if metaLeft != "" {
								metaLeft += " · " + lsCleanLine(sess.Preview)
							} else {
								metaLeft = lsCleanLine(sess.Preview)
							}
						} else if sess.Model != "" && w >= 48 {
							if metaLeft != "" {
								metaLeft += " · " + ofCut(sess.Model, 22)
							} else {
								metaLeft = ofCut(sess.Model, 22)
							}
						} else if metaLeft == "" {
							metaLeft = ofBrandOf(sess.Provider).name
						}
						hereDot := ""
						if sameResumePath(sess.ProjectPath, m.cwd) {
							hereDot = ofInk(p, "● ", ofGood)
						}
						subRightRaw := proj + " · " + shortSessionID(sess.ID)
						subRight := hereDot + ofWhisperText(p, ofCut(subRightRaw, maxInt(8, w/2)))
						indent := "       " // 精确对齐首行标题起点（2 游标 + 4 印章 + 1 空格）
						subLeft := indent + ofDimText(p, ofCut(metaLeft, maxInt(8, w-ofSize(subRight)-len(indent)-2)))
						line2 := ofEnds(subLeft, subRight, w)

						rowY := listYStart + 1 + len(rows)
						m.rowHits[rowY] = sess.ID
						m.rowHits[rowY+1] = sess.ID
						rows = append(rows, ofPick(sel, line1), ofPick(sel, line2))
					}
					for len(rows) < cardBodyRoom {
						rows = append(rows, "")
					}
					if len(rows) > cardBodyRoom {
						rows = rows[:cardBodyRoom]
					}
					return rows
				},
			}

			detailSpec := ofCardSpec{
				Title: "对话脉络与续聊详情",
				Tone:  ofTonePink,
				Lines: func(w int) []string {
					return m.renderTimelineDetail(p, current, w, cardBodyRoom, now)
				},
			}

			var cardRows []string
			switch {
			case width >= 98 && !m.detail:
				// 黄金比例分栏：左 46% 会话列表 + 右 54% 对话时间线预览
				leftW := minInt(64, maxInt(42, s.avail*46/100))
				rightW := s.avail - leftW - ofCardGap
				lBody := listSpec.Lines(maxInt(12, leftW-4))
				rBody := detailSpec.Lines(maxInt(12, rightW-4))
				maxH := maxInt(len(lBody), len(rBody))
				for len(lBody) < maxH {
					lBody = append(lBody, "")
				}
				for len(rBody) < maxH {
					rBody = append(rBody, "")
				}
				lc := ofCardMeta(p, listSpec.Title, "", lBody, leftW, ofToneDim)
				dc := ofCardMeta(p, detailSpec.Title, "Enter 续聊", rBody, rightW, ofTonePink)
				gap := strings.Repeat(" ", ofCardGap)
				cardRows = make([]string, len(lc))
				for i := range lc {
					cardRows[i] = ofPad(lc[i], leftW) + gap + ofPad(dc[i], rightW)
				}
			case m.detail:
				cardRows = ofBeside(p, s.avail, detailSpec)
			default:
				cardRows = ofBeside(p, s.avail, listSpec)
			}
			for _, r := range cardRows {
				lines = append(lines, s.row(r))
			}
		}
	}

	actions := []terminalAction{
		{"Enter", "续聊", "resume"},
		{"↑↓", "选择", ""},
		{"v", "分栏/卡片", "v"},
		{"f", "本项目", "toggle-dir"},
		{"Tab", "Provider", "tab"},
		{"/", "搜索", "search"},
		{"y", "复制命令", "copy"},
		{"Ctrl+K", "菜单", "ctrl-k"},
		{"?", "键位", "help"},
		{"q", "退出", "quit"},
	}
	switch {
	case m.finder != nil && m.finder.open:
		actions = []terminalAction{{"↑↓", "选择", ""}, {"Enter", "跳转", "enter"}, {"Esc", "关闭菜单", "esc"}}
	case m.editing:
		actions = []terminalAction{{"Enter", "确认", "enter"}, {"Ctrl+U", "清空", "ctrl-u"}, {"Esc", "取消", "esc"}}
	case m.help:
		actions = []terminalAction{{"Esc", "返回", "esc"}, {"?", "关闭", "?"}, {"q", "退出", "q"}}
	}

	right := fmt.Sprintf("%d/%d", minInt(len(visible), m.selected+1), len(visible))
	hasPager := false
	if useCards && m.cardTotalPages > 1 {
		right = fmt.Sprintf("‹ %d/%d ›", m.cardPage+1, m.cardTotalPages)
		hasPager = true
	} else if !useCards && m.pageSize > 0 && len(visible) > m.pageSize {
		totalP := (len(visible) + m.pageSize - 1) / m.pageSize
		curP := minInt(totalP, m.offset/m.pageSize+1)
		right = fmt.Sprintf("‹ %d/%d ›", curP, totalP)
		hasPager = true
	}
	if hasPager {
		rw := ofSize(right)
		px := 3 + s.avail - rw
		half := maxInt(2, rw/2)
		m.hits = append(m.hits,
			terminalActionHit{x: px, y: height, width: half, action: "prev-page"},
			terminalActionHit{x: px + half, y: height, width: maxInt(2, rw-half), action: "next-page"},
		)
	}
	for len(lines) < height-2 {
		lines = append(lines, s.row(""))
	}
	if len(lines) > height-2 {
		lines = lines[:height-2]
	}
	footBar, footHits := terminalActionBar(p, actions, right, s.avail, 3, height)
	m.hits = append(m.hits, footHits...)
	lines = append(lines, s.row(""), s.row(footBar))
	return lines
}

func (m *resumePickerModel) renderTimelineDetail(p pickerPalette, current *resumeSession, w, room int, now time.Time) []string {
	if current == nil {
		out := make([]string, room)
		out[0] = ofDimText(p, "未选中会话")
		return out
	}
	b := ofBrandOf(current.Provider)
	headLeft := ofBrandBadge(p, current.Provider) + " " + ofHeroInk(p, b.name)
	var tailBadges []string
	if current.MsgCount > 0 {
		tailBadges = append(tailBadges, ofDimText(p, fmt.Sprintf("%d 条消息", current.MsgCount)))
	}
	if sameResumePath(current.ProjectPath, m.cwd) {
		tailBadges = append(tailBadges, ofPill(p, "本项目", ofGood))
	}
	var badges []string
	if current.Model != "" {
		tailW := ofSize(strings.Join(tailBadges, " "))
		modelCap := maxInt(16, w-ofSize(headLeft)-tailW-6)
		badges = append(badges, ofPill(p, ofCut(current.Model, modelCap), ofDeep))
	}
	badges = append(badges, tailBadges...)
	out := []string{
		ofEnds(headLeft, strings.Join(badges, " "), w),
		"",
	}
	title := strings.TrimSpace(current.Title)
	if title == "" {
		title = "（无标题会话）"
	}
	for i, wl := range terminalWrap(lsCleanLine(title), w) {
		if i >= 2 {
			break
		}
		out = append(out, ofBold(p, wl))
	}
	metaParts := []string{}
	if acct := m.accountLabels[strings.TrimSpace(current.AccountRef)]; acct != "" {
		metaParts = append(metaParts, acct)
	}
	if current.ProjectPath != "" {
		metaParts = append(metaParts, ofTildePath(current.ProjectPath))
	}
	if len(metaParts) > 0 {
		out = append(out, ofDimText(p, ofCut(strings.Join(metaParts, " · "), w)))
	}
	whenStr := shortSessionID(current.ID)
	if current.UpdatedAt > 0 {
		ts := time.UnixMilli(current.UpdatedAt).In(now.Location())
		clockStr := formatChineseDayPeriodClock(ts, now)
		relStr := relativeTimeLabel(current.UpdatedAt, now)
		if relStr != "" && !strings.Contains(clockStr, relStr) {
			whenStr = fmt.Sprintf("%s · %s · %s", clockStr, relStr, shortSessionID(current.ID))
		} else {
			whenStr = fmt.Sprintf("%s · %s", clockStr, shortSessionID(current.ID))
		}
	}
	out = append(out, ofDimText(p, ofCut(whenStr, w)), "")

	// 最近多轮对话时间线（保留底部 3 行给续聊命令）
	turnBudget := maxInt(2, room-len(out)-3)
	out = append(out, ofInk(p, "最近对话脉络", ofPink))
	turnBudget--
	switch {
	case !current.PreviewLoaded:
		out = append(out, ofSpinner(p, m.animFrame)+" "+ofDimText(p, "正在读取最近对话记录与模型信息…"))
	case len(current.Turns) > 0:
		for _, t := range current.Turns {
			if turnBudget <= 0 {
				break
			}
			tag := ofPill(p, "AI", ofGood)
			if t.Role == "user" {
				tag = ofPill(p, "我", ofPink)
			}
			tagW := ofSize(tag) + 1
			wrapped := terminalWrap(lsCleanLine(t.Text), maxInt(10, w-tagW))
			maxLines := minInt(2, turnBudget)
			for wi := 0; wi < minInt(len(wrapped), maxLines); wi++ {
				if wi == 0 {
					out = append(out, tag+" "+ofInk(p, wrapped[wi], ofText))
				} else {
					out = append(out, strings.Repeat(" ", tagW)+ofDimText(p, wrapped[wi]))
				}
				turnBudget--
			}
		}
	case strings.TrimSpace(current.Preview) != "":
		for i, wl := range terminalWrap(lsCleanLine(current.Preview), w) {
			if i >= turnBudget {
				break
			}
			out = append(out, ofInk(p, wl, ofText))
		}
	default:
		out = append(out, ofDimText(p, "（暂无可解析的消息文本，仍可直接按 Enter 续聊）"))
	}

	// 底部固定放续聊命令条
	cmdLine := ofInk(p, "❯ "+ofCut(resumeCommandPreview(*current, m.account), maxInt(10, w-2)), ofPink)
	for len(out) < room-2 {
		out = append(out, "")
	}
	if len(out) > room-2 {
		out = out[:room-2]
	}
	out = append(out, "", cmdLine)
	return out
}

func (m *resumePickerModel) renderCardsPaged(
	p pickerPalette,
	vis []resumeSession,
	width, room, startY int,
	now time.Time,
) (lines []string, hits []resumeCardHit, cols int, pages [][]string, activePage int) {
	cols = 1
	if width >= ofGridMinTwoCols {
		cols = 2
	}
	const cardH = 6
	rowsPerPage := maxInt(1, (room+1)/(cardH+1))
	perPage := rowsPerPage * cols

	for i := 0; i < len(vis); i += perPage {
		end := minInt(len(vis), i+perPage)
		ids := make([]string, 0, end-i)
		for j := i; j < end; j++ {
			ids = append(ids, vis[j].ID)
			if vis[j].ID == m.selectedID {
				activePage = len(pages)
			}
		}
		pages = append(pages, ids)
	}
	if len(pages) == 0 {
		return ofCard(p, "历史会话", []string{ofDimText(p, "没有匹配的历史会话 · Esc 清空筛选")}, width, ofToneDim), nil, cols, nil, 0
	}
	byID := make(map[string]resumeSession, len(vis))
	for _, s := range vis {
		byID[s.ID] = s
	}
	pageIDs := pages[activePage]
	halfW := (width - ofCardGap) / 2

	makeSpec := func(sess resumeSession) ofCardSpec {
		sel := sess.ID == m.selectedID
		here := sameResumePath(sess.ProjectPath, m.cwd)
		tone := ofToneDim
		if here {
			tone = ofToneGood
		}
		return ofCardSpec{
			Selected: sel,
			Tone:     tone,
			Lines: func(w int) []string {
				b := ofBrandOf(sess.Provider)
				lead := ofCursor(p, sel) + ofBrandBadge(p, sess.Provider) + " " + ofBold(p, b.name)
				right1 := ofDimText(p, relativeTimeLabel(sess.UpdatedAt, now))
				if here {
					right1 = ofPill(p, "本项目", ofGood) + " " + right1
				}
				if sess.Model != "" {
					modelCap := maxInt(12, w-ofSize(lead)-ofSize(right1)-3)
					lead += " " + ofDimText(p, ofCut(sess.Model, modelCap))
				}
				l1 := ofEnds(ofCut(lead, maxInt(10, w-ofSize(right1)-2)), right1, w)

				title := strings.TrimSpace(sess.Title)
				if title == "" {
					title = shortSessionID(sess.ID)
				}
				l2 := "  " + ofBold(p, ofCut(lsCleanLine(title), maxInt(8, w-2)))

				snippet := strings.TrimSpace(sess.Preview)
				if snippet == "" {
					if !sess.PreviewLoaded {
						snippet = "读取最近消息中…"
					} else {
						snippet = "按 Enter 立即续聊"
					}
				}
				l3 := "  " + ofDimText(p, ofCut(lsCleanLine(snippet), maxInt(8, w-2)))

				proj := filepath.Base(sess.ProjectPath)
				if proj == "" || proj == "." || proj == "/" {
					proj = sess.ProjectDirName
				}
				left4 := proj
				if acct := m.accountLabels[strings.TrimSpace(sess.AccountRef)]; acct != "" {
					left4 = ofCut(acct, 22) + " · " + proj
				}
				right4 := shortSessionID(sess.ID)
				if sess.MsgCount > 0 {
					right4 = fmt.Sprintf("%d条 · %s", sess.MsgCount, right4)
				}
				l4 := ofEnds("  "+ofDimText(p, ofCut(left4, maxInt(8, w-displayWidth(right4)-4))), ofDimText(p, right4), w)
				return []string{l1, l2, l3, l4}
			},
		}
	}

	for i := 0; i < len(pageIDs); i += cols {
		if i > 0 {
			lines = append(lines, "")
		}
		rowY := startY + len(lines)
		if cols == 2 && i+1 < len(pageIDs) {
			s1, s2 := byID[pageIDs[i]], byID[pageIDs[i+1]]
			rendered := ofBeside(p, width, makeSpec(s1), makeSpec(s2))
			lines = append(lines, rendered...)
			hits = append(hits,
				resumeCardHit{x: 3, y: rowY, width: halfW, height: len(rendered), id: s1.ID},
				resumeCardHit{x: 3 + halfW + ofCardGap, y: rowY, width: width - halfW - ofCardGap, height: len(rendered), id: s2.ID},
			)
		} else {
			s1 := byID[pageIDs[i]]
			cw := width
			if cols == 2 && len(pageIDs) > 1 {
				cw = halfW
			}
			rendered := ofBeside(p, cw, makeSpec(s1))
			lines = append(lines, rendered...)
			hits = append(hits, resumeCardHit{x: 3, y: rowY, width: cw, height: len(rendered), id: s1.ID})
		}
	}
	return lines, hits, cols, pages, activePage
}

func (m *resumePickerModel) renderHelpCard(p pickerPalette, width int) []string {
	keys := [][2]string{
		{"↑↓ / j k", "选择历史会话（即时加载多轮对话脉络）"},
		{"Enter / 双击", "退出选择器并直接续聊选中会话"},
		{"v", "切换 分栏时间线 / 2 列卡片网格 视图"},
		{"f", "一键切换 仅看当前目录项目 / 全部项目"},
		{"Tab / Shift+Tab", "按 Provider 过滤（含各厂商会话数）"},
		{"/", "按标题、项目、账号、模型、ID、摘要多词搜索"},
		{"y / Ctrl+Y", "复制完整 aih <provider> resume <id> 命令"},
		{"Ctrl+K / 顶栏", "零退出直达 概览/账号/会话/用量/代理/应用"},
		{"Esc / q", "清空过滤 / 取消并退出"},
	}
	lines := make([]string, 0, len(keys))
	for _, kv := range keys {
		lines = append(lines, ofPad(ofInk(p, kv[0], ofText), 20)+ofDimText(p, kv[1]))
	}
	return ofCard(p, "历史续聊键位", lines, width, ofTonePink)
}
