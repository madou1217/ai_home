package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	goruntime "runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/appsessions"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/proxycontrol"
	"github.com/madou1217/ai_home/internal/runtime/terminaltitle"
	"github.com/madou1217/ai_home/internal/transport/http/webuicontrolplaneapi"
	"golang.org/x/term"
)

// of_cockpit.go：OpenFactory（AgentlyLabs/OpenFactory src/open.mjs + src/screen.mjs）风格
// 的统一终端驾驶舱（裸命令 `aih` 入口）与跨视图无缝跳转调度器。
// 宽屏常驻左侧导航栏（活跃会话、近 7 日迷你 Braille 波形、Top 账号额度细条、快捷工作台），
// 主区呈现实时 KPI 瓦片 + 谁在做什么 + 账号概览 + 快捷入口；支持 a/w/s/m/p/v/D/r 键直达、
// / 或 Tab 进入完整 49 命令导航、Ctrl+K 全局查找，以及同终端会话内零闪屏切换。

type cockpitSnapshot struct {
	sidebar     ofSidebarSummary
	usage       ofFastUsageSnapshot
	servers     []serverBrowserEntry
	accounts    []*lsAccount
	sessions    []persistent.SessionRow
	appsRunning int
	appsProxied int
	proxy       proxyPoolTelemetry
	resident    proxycontrol.Status
	loaded      bool
	loadedAt    time.Time
}

type cockpitClickZone struct {
	x, y, width, height int
	req                 *ofNavRequest
	action              string
}

type cockpitModel struct {
	home        string
	snap        cockpitSnapshot
	loading     bool
	sidebarFold bool
	sideFocused bool
	sideIdx     int
	sideStops   []ofViewID
	sideHits    []ofSidebarHit
	navHits     []ofNavDockHit
	clickZones  []cockpitClickZone
	hits        []terminalActionHit
	help        bool
	finder      *ofFinderModel
	offset      int
	pageSize    int
	scrollTotal int
	animFrame   int
	growStart   time.Time
	notice      string
	catalog     *navigatorCatalog
}

func runOFCockpit(ctx context.Context, runtime commandRuntime) (bool, error) {
	if !terminalInteractive(runtime.stdin, runtime.stdout) || readEnv(runtime.lookupEnv, "AIH_PAGER") == "0" {
		return false, nil
	}
	home, _ := resolveAIHomeDir(runtime)
	model := &cockpitModel{
		home:      home,
		loading:   true,
		growStart: time.Now(),
	}

	var terminal *terminalSession
	openSession := func() error {
		var err error
		terminal, err = openTerminalSessionInput(runtime, pickerInputOptions{includePaste: true, commandKeys: true})
		if err == nil && terminal != nil {
			if providerTerminalTitleEnabled(runtime) {
				terminaltitle.Write(runtime.stdout, "aih · AI Home Cockpit")
			}
		}
		return err
	}
	if err := openSession(); err != nil || terminal == nil {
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

	fastCh := make(chan cockpitSnapshot, 1)
	type cockpitSessResult struct {
		rows []persistent.SessionRow
		err  error
	}
	sessCh := make(chan cockpitSessResult, 1)
	catCh := make(chan *navigatorCatalog, 1)
	loadInFlight := false
	sessInFlight := false

	go func() {
		cat := loadNavigatorCatalog()
		select {
		case catCh <- cat:
		case <-ctx.Done():
		}
	}()

	requestLoad := func() {
		if !loadInFlight {
			loadInFlight = true
			model.loading = true
			go func() {
				snap := collectCockpitFastSnapshot(ctx, runtime, home)
				select {
				case fastCh <- snap:
				case <-ctx.Done():
				}
			}()
		}
		if !sessInFlight {
			sessInFlight = true
			go func() {
				rows, err := collectGlobalRows(ctx, runtime, true)
				select {
				case sessCh <- cockpitSessResult{rows: rows, err: err}:
				case <-ctx.Done():
				}
			}()
		}
	}

	width, height := terminalSize(runtime.stdout)
	draw := func() error {
		if terminal == nil {
			return nil
		}
		return terminal.screen.Draw(model.frame(width, height, time.Now()), width, height)
	}
	if err := draw(); err != nil {
		return true, err
	}
	requestLoad()

	// 在当前终端会话内零退屏切换任意视图（统一交由外层 runOFNavLoop 平铺调度，零嵌套零子进程）
	openView := func(req ofNavRequest) error {
		if req.View == ofViewHome || req.View == "" {
			model.growStart = time.Now()
			requestLoad()
			return nil
		}
		ofPrepareNavTransition(runtime.stdout, req)
		if terminal != nil {
			terminal.close()
			terminal = nil
		}
		return runOFNavLoop(ctx, runtime, req)
	}

	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()
	spinTicker := time.NewTicker(120 * time.Millisecond)
	defer spinTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return true, ctx.Err()
		case <-terminal.signals:
			return true, &cliExitCode{code: 129}
		case snap := <-fastCh:
			loadInFlight = false
			model.loading = false
			// 保留已异步加载好的活跃会话，避免被快路径快照覆盖清空
			prevSessions := model.snap.sessions
			prevSideSess := model.snap.sidebar.Sessions
			prevRun, prevWait, prevQuiet, prevTot, prevLoaded := model.snap.sidebar.SessionsRunning, model.snap.sidebar.SessionsWaiting, model.snap.sidebar.SessionsQuiet, model.snap.sidebar.SessionsTotal, model.snap.sidebar.SessionsLoaded
			model.snap = snap
			if prevLoaded {
				model.snap.sessions = prevSessions
				model.snap.sidebar.Sessions = prevSideSess
				model.snap.sidebar.SessionsRunning = prevRun
				model.snap.sidebar.SessionsWaiting = prevWait
				model.snap.sidebar.SessionsQuiet = prevQuiet
				model.snap.sidebar.SessionsTotal = prevTot
				model.snap.sidebar.SessionsLoaded = true
			}
			model.growStart = time.Now()
			if err := draw(); err != nil {
				return true, err
			}
		case res := <-sessCh:
			sessInFlight = false
			if res.err == nil || !model.snap.sidebar.SessionsLoaded {
				applyCockpitSessions(&model.snap, res.rows)
			}
			if err := draw(); err != nil {
				return true, err
			}
		case cat := <-catCh:
			model.catalog = cat
			if err := draw(); err != nil {
				return true, err
			}
		case ev, ok := <-terminal.input:
			if !ok || ev.err != nil {
				return true, nil
			}
			if ev.pasted {
				if model.finder != nil && model.finder.open {
					model.finder.appendPaste(ev.text)
				}
				if err := draw(); err != nil {
					return true, err
				}
				continue
			}
			key := ev.key
			if ev.mouse != nil {
				mouse := *ev.mouse
				if mouse.release {
					continue
				}
				if mouse.wheel != 0 && (model.finder == nil || !model.finder.open) {
					model.offset = maxInt(0, minInt(maxInt(0, model.scrollTotal-model.pageSize), model.offset+mouse.wheel*3))
					if err := draw(); err != nil {
						return true, err
					}
					continue
				}
				if mouse.button == 0 {
					if hit, ok := ofMatchNavDockHit(model.navHits, mouse); ok {
						if hit.IsFinder {
							model.help = false
							model.finder = newOFFinder(model.buildFinderItems(newPickerPalette()))
							if err := draw(); err != nil {
								return true, err
							}
							continue
						}
						if hit.Req.View != ofViewHome {
							return true, openView(hit.Req)
						}
						continue
					}
					if model.finder != nil && model.finder.open {
						if idx, found := model.finder.rowHits[mouse.y]; found {
							model.finder.selected = idx
							if chosen, closed := model.finder.handleKey("enter"); closed && chosen != nil {
								if chosen.Req.View != ofViewHome {
									return true, openView(chosen.Req)
								}
							}
						}
						if err := draw(); err != nil {
							return true, err
						}
						continue
					}
					handledClick := false
					for _, sh := range model.sideHits {
						if mouse.y == sh.y && mouse.x >= sh.x && mouse.x < sh.x+sh.width {
							handledClick = true
							if sh.req.View != ofViewHome {
								return true, openView(sh.req)
							}
							break
						}
					}
					if handledClick {
						if err := draw(); err != nil {
							return true, err
						}
						continue
					}
					for _, cz := range model.clickZones {
						if mouse.y >= cz.y && mouse.y < cz.y+cz.height && mouse.x >= cz.x && mouse.x < cz.x+cz.width {
							if cz.action == "finder" {
								key = "ctrl-k"
								break
							}
							if cz.req != nil && cz.req.View != ofViewHome {
								return true, openView(*cz.req)
							}
							break
						}
					}
					if key != "" {
						// handled via clickZone -> fall through to key dispatch
					} else if action := terminalHitAction(model.hits, mouse); action != "" {
						switch {
						case strings.HasPrefix(action, "view:"):
							target := ofNavRequest{View: ofViewID(strings.TrimPrefix(action, "view:"))}
							if target.View != ofViewHome {
								return true, openView(target)
							}
							continue
						case action == "finder":
							key = "ctrl-k"
						case action == "help":
							key = "?"
						case action == "refresh":
							key = "r"
						case action == "quit":
							key = "q"
						}
					}
				}
			}
			if key == "" {
				continue
			}
			if key == "ctrl-c" {
				return true, &cliExitCode{code: 130}
			}
			if model.finder != nil && model.finder.open {
				if chosen, closed := model.finder.handleKey(key); closed && chosen != nil {
					if chosen.Req.View != ofViewHome {
						return true, openView(chosen.Req)
					}
				}
				if err := draw(); err != nil {
					return true, err
				}
				continue
			}
			if model.sideFocused {
				switch key {
				case "up", "k":
					if len(model.sideStops) > 0 {
						model.sideIdx = (model.sideIdx - 1 + len(model.sideStops)) % len(model.sideStops)
					}
				case "down", "j":
					if len(model.sideStops) > 0 {
						model.sideIdx = (model.sideIdx + 1) % len(model.sideStops)
					}
				case "right", "l", "enter", "tab":
					model.sideFocused = false
					if model.sideIdx >= 0 && model.sideIdx < len(model.sideStops) && model.sideStops[model.sideIdx] != ofViewHome {
						return true, openView(ofNavRequest{View: model.sideStops[model.sideIdx]})
					}
				case "esc":
					model.sideFocused = false
				case "ctrl-b":
					model.sideFocused = false
					model.sidebarFold = !model.sidebarFold
				case "q", "Q":
					return true, nil
				}
				if err := draw(); err != nil {
					return true, err
				}
				continue
			}

			switch key {
			case "ctrl-k":
				model.help = false
				model.finder = newOFFinder(model.buildFinderItems(newPickerPalette()))
			case "ctrl-b":
				model.sidebarFold = !model.sidebarFold
			case "left":
				if !model.sidebarFold && width >= 100 && len(model.sideStops) > 0 {
					model.sideFocused = true
				}
			case "?", "h":
				if key == "?" {
					model.help = !model.help
				} else {
					model.help = false
				}
				model.offset = 0
			case "up", "k":
				if model.offset > 0 {
					model.offset = maxInt(0, model.offset-1)
				}
			case "down", "j":
				if model.offset+model.pageSize < model.scrollTotal {
					model.offset++
				}
			case "pgup":
				model.offset = maxInt(0, model.offset-maxInt(1, model.pageSize-2))
			case "pgdown", " ":
				model.offset = minInt(maxInt(0, model.scrollTotal-model.pageSize), model.offset+maxInt(1, model.pageSize-2))
			case "home":
				model.offset = 0
			case "end":
				model.offset = maxInt(0, model.scrollTotal-model.pageSize)
			case "esc":
				if model.help {
					model.help = false
				} else {
					return true, nil
				}
			case "q", "Q":
				return true, nil
			case "r":
				model.notice = ""
				requestLoad()
			case "a", "A":
				return true, openView(ofNavRequest{View: ofViewAccounts})
			case "w", "W":
				return true, openView(ofNavRequest{View: ofViewSessions})
			case "s", "S":
				return true, openView(ofNavRequest{View: ofViewUsage})
			case "m", "M":
				return true, openView(ofNavRequest{View: ofViewModels})
			case "p", "P":
				return true, openView(ofNavRequest{View: ofViewApps})
			case "v", "V":
				return true, openView(ofNavRequest{View: ofViewServers})
			case "g", "G":
				return true, openView(ofNavRequest{View: ofViewCommand, Args: []string{"proxy", "pool"}})
			case "d", "D":
				return true, openView(ofNavRequest{View: ofViewDoctor})
			case "R":
				return true, openView(ofNavRequest{View: ofViewResume})
			case "/", "tab":
				return true, openView(ofNavRequest{View: ofViewCommands})
			case "enter":
				return true, openView(ofNavRequest{View: ofViewAccounts})
			}
			if err := draw(); err != nil {
				return true, err
			}
		case <-ticker.C:
			nw, nh := terminalSize(runtime.stdout)
			if nw != width || nh != height {
				width, height = nw, nh
				if err := draw(); err != nil {
					return true, err
				}
				continue
			}
			if _, growing := ofGrowFactor(model.growStart, time.Now()); growing {
				if err := draw(); err != nil {
					return true, err
				}
			}
		case <-spinTicker.C:
			if terminalMotionEnabled() && (model.loading || model.snap.sidebar.SessionsRunning > 0) {
				model.animFrame++
				if err := draw(); err != nil {
					return true, err
				}
			}
		}
	}
}

func (m *cockpitModel) frame(width, height int, now time.Time) []string {
	p := newPickerPalette()
	m.hits = nil
	m.sideHits = nil
	m.navHits = nil
	m.clickZones = nil
	if width < 28 || height < 10 {
		return []string{"  " + ofCut("AI Home · 请放大终端窗口", maxInt(1, width-3)), "  q 退出"}
	}
	s := newOFScreen(p, width)
	if m.sidebarFold {
		s.side = 0
		s.main = s.avail
	}
	grow, _ := ofGrowFactor(m.growStart, now)

	stats := []ofStat{
		{dot: ofGood, words: fmt.Sprintf("%d 运行中", m.snap.sidebar.SessionsRunning)},
		{dot: ofPink, words: fmt.Sprintf("%d 账号可用", m.snap.sidebar.AccountsOK)},
	}
	if egressLbl, rttMS, ok := formatResidentEgressLabel(m.snap.resident, m.snap.proxy); egressLbl != "" && rttMS > 0 {
		stats = append(stats, ofStat{dot: rttToneRGB(rttMS, ok), words: fmt.Sprintf("%dms", rttMS)})
	}
	if m.snap.sidebar.SessionsWaiting > 0 {
		stats = append(stats, ofStat{dot: ofWarn, words: fmt.Sprintf("%d 待你处理", m.snap.sidebar.SessionsWaiting), hot: true})
	}
	if m.snap.sidebar.SessionsQuiet > 0 {
		stats = append(stats, ofStat{dot: ofWarn, words: fmt.Sprintf("%d 安静", m.snap.sidebar.SessionsQuiet), hot: true})
	}
	navLine, ruleLine, navHits := ofRenderNavDockWithRule(p, ofViewHome, "", s.avail, 3, 2)
	m.navHits = navHits
	top := []string{s.row(ofTopBar(p, s.avail, "Cockpit", stats)), s.row(navLine), s.row(ruleLine)}

	mainX := 3
	if s.side > 0 {
		mainX += s.side + 2
	}
	mid := height - len(top) - 2

	if s.side > 0 {
		sideLines, sideHits, stops := renderOFSidebar(p, ofViewHome, m.snap.sidebar, s.side, mid, m.animFrame, m.sideFocused, m.sideIdx, len(top)+1)
		s.sideLines = sideLines
		m.sideHits = sideHits
		m.sideStops = stops
	}

	type pendingZone struct {
		x, lineStart, width, height int
		req                         *ofNavRequest
		action                      string
	}
	var zones []pendingZone
	addZone := func(x, lineStart, w, h int, req *ofNavRequest, action string) {
		if w > 0 && h > 0 {
			zones = append(zones, pendingZone{x: x, lineStart: lineStart, width: w, height: h, req: req, action: action})
		}
	}

	var mainLines []string
	switch {
	case m.finder != nil && m.finder.open:
		mainLines = append(mainLines,
			ofBold(p, "快速跳转 / 查找"),
			ofDimText(p, "搜索视图、实时账号、已保存 Server 与全部 CLI 命令"),
			"",
		)
		mainLines = append(mainLines, m.finder.render(p, s.main, maxInt(10, mid-4), len(top)+4)...)
	case m.help:
		mainLines = append(mainLines,
			ofBold(p, "键位速查"),
			ofDimText(p, "任意界面按 Ctrl+K 快速跳转 · Esc 返回"),
			"",
		)
		mainLines = append(mainLines, m.renderHelpCard(p, s.main)...)
	default:
		// 0. 霸气 3D 渐变「AI HOME」Hero Banner 卡片（含实时出口延迟、健康脉冲、可点击命令检索条）
		heroStart := len(mainLines)
		heroLines, heroProxyLine, heroSearchLine, heroRightX, heroRightW := renderCockpitHeroBanner(p, s.main, m, now)
		mainLines = append(mainLines, heroLines...)
		if heroProxyLine >= 0 && heroRightW > 0 {
			req := ofNavRequest{View: ofViewCommand, Args: []string{"proxy", "pool"}}
			addZone(mainX+heroRightX, heroStart+heroProxyLine, heroRightW, 1, &req, "")
		}
		if heroSearchLine >= 0 && heroRightW > 0 {
			addZone(mainX+heroRightX, heroStart+heroSearchLine, heroRightW, 1, nil, "finder")
		}
		mainLines = append(mainLines, "")

		// 1. 4 格实时可点击 KPI 瓦片
		usageVal := "—"
		usageSub := ofDimText(p, "近 7 天")
		if m.snap.usage.HasData {
			usageVal = formatTokenCount(m.snap.usage.TotalTokens)
			usageSub = ofInk(p, formatUsageCost(m.snap.usage.TotalCostUSD), ofGood) + " " + ofDimText(p, "· 7天")
		}
		sessTone := ofToneDim
		if m.snap.sidebar.SessionsWaiting > 0 {
			sessTone = ofToneWarn
		}
		appSub := ofDimText(p, fmt.Sprintf("%d 代理 · %d Server", m.snap.appsProxied, maxInt(1, len(m.snap.servers))))
		if _, rttMS, ok := formatResidentEgressLabel(m.snap.resident, m.snap.proxy); rttMS > 0 {
			appSub = ofInk(p, fmt.Sprintf("%dms", rttMS), rttToneRGB(rttMS, ok)) + " " + ofDimText(p, fmt.Sprintf("· %d 代理", m.snap.appsProxied))
		}
		tiles := []ofTileSpec{
			{Title: "账号池 · a", Value: fmt.Sprintf("%d/%d", m.snap.sidebar.AccountsOK, m.snap.sidebar.AccountsTotal), Sub: ofDimText(p, "可用账号"), ValueRGB: ofGood, HasColor: true},
			{Title: "活跃会话 · w", Value: fmt.Sprint(m.snap.sidebar.SessionsRunning), Sub: func() string {
				if m.snap.sidebar.SessionsWaiting > 0 {
					return ofInk(p, fmt.Sprintf("%d 待你处理", m.snap.sidebar.SessionsWaiting), ofWarn)
				}
				return ofDimText(p, fmt.Sprintf("共 %d 条持久会话", m.snap.sidebar.SessionsTotal))
			}(), Tone: sessTone, ValueRGB: ofPink, HasColor: true},
			{Title: "用量 · s", Value: usageVal, Sub: usageSub, ValueRGB: ofDeep, HasColor: true},
			{Title: "应用 / 代理 · p", Value: fmt.Sprint(m.snap.appsRunning), Sub: appSub, ValueRGB: [3]int{56, 189, 248}, HasColor: true},
		}
		tileStart := len(mainLines)
		tileRows := ofTileRow(p, s.main, tiles)
		mainLines = append(mainLines, tileRows...)
		tileViews := []ofNavRequest{
			{View: ofViewAccounts},
			{View: ofViewSessions},
			{View: ofViewUsage},
			{View: ofViewApps},
		}
		if len(tileRows) <= 5 {
			each := (s.main - ofCardGap*(len(tiles)-1)) / len(tiles)
			for i := range tileViews {
				req := tileViews[i]
				tw := each
				if i == len(tiles)-1 {
					tw = s.main - (each+ofCardGap)*i
				}
				addZone(mainX+i*(each+ofCardGap), tileStart, tw, len(tileRows), &req, "")
			}
		}
		mainLines = append(mainLines, "")

		// 2. 双栏实时卡片：谁在做什么 + 账号额度（整卡可鼠标点击进入）
		whoCard := ofCardSpec{
			Title: "谁在做什么 · w",
			Tone:  sessTone,
			Lines: func(w int) []string {
				if len(m.snap.sidebar.Sessions) == 0 {
					if !m.snap.sidebar.SessionsLoaded {
						return []string{ofSpinner(p, m.animFrame) + " " + ofDimText(p, "正在扫描活跃持久会话…")}
					}
					return []string{ofDimText(p, "当前没有活跃持久会话")}
				}
				out := make([]string, 0, 4)
				for i, it := range m.snap.sidebar.Sessions {
					if i >= 4 {
						break
					}
					sign := ofDimText(p, "○")
					end := ""
					switch it.Kind {
					case "waiting":
						sign = ofInk(p, "!", ofWarn)
						end = ofInk(p, "待处理", ofWarn)
					case "quiet":
						sign = ofInk(p, "○", ofWarn)
						end = ofInk(p, fmt.Sprintf("安静 %dm", it.QuietMin), ofWarn)
					case "running":
						sign = ofSpinner(p, m.animFrame)
						end = ofDimText(p, "运行中")
					}
					left := sign + " " + ofMark(p, it.Provider) + " " + ofCut(lsCleanLine(it.Title), maxInt(8, w-ofSize(end)-6))
					out = append(out, ofEnds(left, end, w))
				}
				return out
			},
		}
		acctCard := ofCardSpec{
			Title: "账号额度 · a",
			Lines: func(w int) []string {
				if len(m.snap.sidebar.Accounts) == 0 {
					return []string{ofDimText(p, "暂无已配置账号快照")}
				}
				out := make([]string, 0, 4)
				barW := maxInt(6, minInt(14, w-26))
				for i, a := range m.snap.sidebar.Accounts {
					if i >= 4 {
						break
					}
					right := ofDimText(p, "—")
					if a.RemainPct != nil {
						from, to := ofHeat(*a.RemainPct, a.Provider)
						right = ofMeter(p, (*a.RemainPct)*grow, barW, from, to) + " " + ofLeft(ofPercent(p, *a.RemainPct), 4)
					}
					left := ofMark(p, a.Provider) + " " + ofCut(ofBrandOf(a.Provider).name+" "+a.Label, maxInt(6, w-ofSize(right)-4))
					out = append(out, ofEnds(left, right, w))
				}
				return out
			},
		}
		pairStart := len(mainLines)
		if s.main >= 76 {
			pairRows := ofBeside(p, s.main, whoCard, acctCard)
			mainLines = append(mainLines, pairRows...)
			half := (s.main - ofCardGap) / 2
			reqSS := ofNavRequest{View: ofViewSessions}
			reqLS := ofNavRequest{View: ofViewAccounts}
			addZone(mainX, pairStart, half, len(pairRows), &reqSS, "")
			addZone(mainX+half+ofCardGap, pairStart, s.main-half-ofCardGap, len(pairRows), &reqLS, "")
		} else {
			r1 := ofBeside(p, s.main, whoCard)
			mainLines = append(mainLines, r1...)
			reqSS := ofNavRequest{View: ofViewSessions}
			addZone(mainX, pairStart, s.main, len(r1), &reqSS, "")
			mainLines = append(mainLines, "")
			p2 := len(mainLines)
			r2 := ofBeside(p, s.main, acctCard)
			mainLines = append(mainLines, r2...)
			reqLS := ofNavRequest{View: ofViewAccounts}
			addZone(mainX, p2, s.main, len(r2), &reqLS, "")
		}

		// 3. 近 7 天平滑 Braille 用量波形卡片（整卡可点击进入用量看板）
		if m.snap.usage.HasData && len(m.snap.usage.DailyTotal) > 0 {
			mainLines = append(mainLines, "")
			peakIdx := 0
			for i, v := range m.snap.usage.DailyTotal {
				if v > m.snap.usage.DailyTotal[peakIdx] {
					peakIdx = i
				}
			}
			peakMeta := ""
			if m.snap.usage.DailyTotal[peakIdx] > 0 && peakIdx < len(m.snap.usage.DayKeys) {
				pk := m.snap.usage.DayKeys[peakIdx]
				if len(pk) >= 10 {
					pk = pk[5:]
				}
				peakMeta = fmt.Sprintf("峰值 %s · %s", pk, formatTokenCount(int64(m.snap.usage.DailyTotal[peakIdx])))
			}
			waveCard := ofCardSpec{
				Title: "近 7 天用量趋势 · s",
				Meta:  peakMeta,
				Lines: func(w int) []string {
					hasCache := m.snap.usage.TotalCache > 0 && m.snap.usage.TotalFresh > 0
					var rows []string
					if hasCache {
						rows = ofCurves(
							p,
							[][]float64{m.snap.usage.DailyCache, m.snap.usage.DailyFresh},
							w,
							4,
							[][2][3]int{
								{{96, 84, 152}, {132, 108, 198}},
								{ofPink, ofDeep},
							},
							grow,
						)
					} else {
						rows = ofCurve(p, m.snap.usage.DailyTotal, w, 4, ofDeep, ofPink, grow, 0)
					}
					if len(m.snap.usage.DayKeys) == 7 && w >= 48 {
						lbls := make([]string, 7)
						for i, k := range m.snap.usage.DayKeys {
							if i == 6 {
								lbls[i] = "今日"
							} else if len(k) >= 10 {
								lbls[i] = k[5:]
							} else {
								lbls[i] = k
							}
						}
						rows = append(rows, usageAlignedAxis(w, lbls, peakIdx, p))
					}
					if len(m.snap.usage.ByProvider) > 0 {
						parts := make([]string, 0, 4)
						for i, pr := range m.snap.usage.ByProvider {
							if i >= 4 {
								break
							}
							b := ofBrandOf(pr.Provider)
							parts = append(parts, ofMark(p, pr.Provider)+" "+ofInk(p, b.name, ofText)+" "+ofDimText(p, formatTokenCount(pr.Total)))
						}
						rows = append(rows, ofCut(strings.Join(parts, "   "), w))
					}
					return rows
				},
			}
			waveStart := len(mainLines)
			waveRows := ofBeside(p, s.main, waveCard)
			mainLines = append(mainLines, waveRows...)
			reqUsage := ofNavRequest{View: ofViewUsage}
			addZone(mainX, waveStart, s.main, len(waveRows), &reqUsage, "")
		}

		// 4. 底部交互式快捷发射台（每个按钮皆可鼠标直点）
		mainLines = append(mainLines, "")
		cmdCount := "65"
		if m.catalog != nil && len(m.catalog.roots) > 0 {
			cmdCount = fmt.Sprint(len(m.catalog.roots))
		}
		type quickBtn struct {
			key   string
			label string
			rgb   [3]int
			req   ofNavRequest
		}
		row1Btns := []quickBtn{
			{"a", "账号池", ofPink, ofNavRequest{View: ofViewAccounts}},
			{"w", "会话雷达", ofPink, ofNavRequest{View: ofViewSessions}},
			{"s", "用量看板", ofPink, ofNavRequest{View: ofViewUsage}},
			{"m", "模型工作台", ofPink, ofNavRequest{View: ofViewModels}},
			{"p", "应用看台", ofGood, ofNavRequest{View: ofViewApps}},
		}
		row2Btns := []quickBtn{
			{"g", "代理出口池", ofDeep, ofNavRequest{View: ofViewCommand, Args: []string{"proxy", "pool"}}},
			{"v", "Server", ofDeep, ofNavRequest{View: ofViewServers}},
			{"D", "系统诊断", ofDeep, ofNavRequest{View: ofViewDoctor}},
			{"R", "历史续聊", ofDeep, ofNavRequest{View: ofViewResume}},
			{"/", "全部命令 (" + cmdCount + ")", ofPink, ofNavRequest{View: ofViewCommands}},
		}
		quickStart := len(mainLines)
		renderBtnRow := func(btns []quickBtn, w int, lineIdx int) string {
			var parts []string
			curX := 2 // card left border + padding
			for _, b := range btns {
				seg := ofPill(p, b.key, b.rgb) + " " + ofInk(p, b.label, ofText)
				sw := ofSize(seg)
				gap := 0
				if len(parts) > 0 {
					gap = 2
				}
				if curX-2+gap+sw > w {
					break
				}
				curX += gap
				req := b.req
				addZone(mainX+curX, lineIdx, sw, 1, &req, "")
				parts = append(parts, seg)
				curX += sw
			}
			return strings.Join(parts, "  ")
		}
		quickCard := ofCardSpec{
			Title: "快捷工作台 · 点击按钮或按快捷键直达",
			Tone:  ofToneDim,
			Lines: func(w int) []string {
				return []string{
					renderBtnRow(row1Btns, w, quickStart+1),
					renderBtnRow(row2Btns, w, quickStart+2),
				}
			},
		}
		mainLines = append(mainLines, ofBeside(p, s.main, quickCard)...)
	}

	m.scrollTotal = len(mainLines)
	m.pageSize = mid
	if m.offset > maxInt(0, m.scrollTotal-mid) {
		m.offset = maxInt(0, m.scrollTotal-mid)
	}
	visibleMain := mainLines
	if len(mainLines) > mid && mid > 0 {
		visibleMain = mainLines[m.offset:minInt(len(mainLines), m.offset+mid)]
	}
	// 把逻辑行号换算为当前视口屏幕 1-based 坐标，保证滚动后点击依然像素级精准
	for _, z := range zones {
		visStart := maxInt(z.lineStart, m.offset)
		visEnd := minInt(z.lineStart+z.height-1, m.offset+len(visibleMain)-1)
		if visEnd < visStart {
			continue
		}
		m.clickZones = append(m.clickZones, cockpitClickZone{
			x:      z.x,
			y:      len(top) + 1 + (visStart - m.offset),
			width:  z.width,
			height: visEnd - visStart + 1,
			req:    z.req,
			action: z.action,
		})
	}

	actions := []terminalAction{
		{"a", "账号", "view:accounts"},
		{"w", "会话", "view:sessions"},
		{"s", "用量", "view:usage"},
		{"m", "模型", "view:models"},
		{"p", "应用", "view:apps"},
		{"/", "命令", "view:commands"},
		{"Ctrl+K", "查找", "finder"},
		{"?", "键位", "help"},
		{"q", "退出", "quit"},
	}
	if m.finder != nil && m.finder.open {
		actions = []terminalAction{{"↑↓", "选择", ""}, {"Enter", "跳转", ""}, {"Esc", "关闭", ""}}
	}
	rightFoot := now.Format("15:04")
	if m.scrollTotal > mid && mid > 0 {
		totalPages := (m.scrollTotal + mid - 1) / mid
		curPage := minInt(totalPages, m.offset/mid+1)
		rightFoot = ofDimText(p, fmt.Sprintf("‹ %d/%d ›", curPage, totalPages))
	}
	footBar, footHits := terminalActionBar(p, actions, rightFoot, s.avail, 3, height)
	m.hits = append(m.hits, footHits...)
	foot := []string{s.row(""), s.row(footBar)}

	out := append(append([]string(nil), top...), s.compose(visibleMain, mid, ofBrandSignature(p, ""))...)
	out = append(out, foot...)
	if len(out) > height {
		out = out[:height]
	}
	return out
}

func (m *cockpitModel) renderHelpCard(p pickerPalette, width int) []string {
	keys := [][2]string{
		{"a", "账号池 Accounts（双栏卡片网格、7日波形与详情）"},
		{"w", "会话雷达 Sessions（按待处理 / 运行中 / 安静分区）"},
		{"s", "用量看板 Usage（今日/7天/30天波形、热力图与额度）"},
		{"m", "模型工作台 Models（缓存目录、能力筛选与复制 ID）"},
		{"p", "应用看台 Apps（本机代理与应用实例）"},
		{"v", "Server 浏览（切换查看本机或远端 Server）"},
		{"D", "系统诊断 Doctor（12 项实时只读体检）"},
		{"/", "命令导航（搜索全部命令、别名与用法）"},
		{"Ctrl+K", "全局快速跳转（视图 / 账号 / Server / 命令）"},
		{"← / Ctrl+B", "焦点移至左侧导航栏 / 折叠侧栏"},
		{"r", "立即刷新驾驶舱快照"},
		{"q / Esc", "退出"},
	}
	lines := make([]string, 0, len(keys))
	for _, kv := range keys {
		lines = append(lines, ofPad(ofInk(p, kv[0], ofText), 14)+ofDimText(p, kv[1]))
	}
	return ofCard(p, "驾驶舱键位", lines, width, ofTonePink)
}

func (m *cockpitModel) buildFinderItems(p pickerPalette) []ofFinderItem {
	if m.catalog == nil {
		m.catalog = loadNavigatorCatalog()
	}
	items := buildDefaultFinderItems(p, m.snap.sidebar, m.snap.servers)
	if m.catalog != nil {
		for _, root := range m.catalog.roots {
			if root == nil || root.provider {
				continue
			}
			items = append(items, ofFinderItem{
				Sign:  ofDimText(p, "›"),
				Title: "aih " + root.key,
				Sub:   lsCleanLine(root.doc.Description),
				Kind:  "命令",
				Req:   ofNavRequest{View: ofViewCommands, Query: root.key},
			})
		}
	}
	return items
}

func collectCockpitFastSnapshot(ctx context.Context, runtime commandRuntime, home string) cockpitSnapshot {
	now := time.Now()
	out := cockpitSnapshot{loaded: true, loadedAt: now}

	// 1. 7 日极速用量 rollup (< 5ms)
	out.usage = loadFastUsageSnapshot(ctx, home, 7, "", "", now)
	out.sidebar.UsageLoaded = true
	out.sidebar.UsageDays7 = out.usage.DailyTotal
	if out.usage.TotalFresh > 0 {
		out.sidebar.UsageLabel = formatTokenCount(out.usage.TotalFresh) + " 新 · 7天"
	} else if out.usage.TotalTokens > 0 {
		out.sidebar.UsageLabel = formatTokenCount(out.usage.TotalTokens) + " tokens · 7天"
	}

	// 2. 账号池索引
	if src, err := newLSListSource(ctx, runtime, lsOptions{}); err == nil {
		if data, dErr := src.load(ctx, false); dErr == nil && data != nil {
			out.accounts = lsBaseAccounts(data)
			for _, a := range out.accounts {
				out.sidebar.AccountsTotal++
				if a.Account.Enabled && a.Configured && !a.RuntimeBlocked {
					out.sidebar.AccountsOK++
				}
				w := lsWindowsOf(a)
				worst := w.long
				if w.short != nil && (worst == nil || *w.short < *worst) {
					worst = w.short
				}
				state := "ok"
				if a.RuntimeBlocked || a.QuotaStatus == "exhausted" {
					state = "bad"
				} else if len(a.Throttle) > 0 {
					state = "warn"
				}
				out.sidebar.Accounts = append(out.sidebar.Accounts, ofSidebarAccountItem{
					Provider:   a.Account.Provider,
					Label:      "#" + strconv.FormatInt(a.Account.CLIAccountID, 10),
					AccountRef: a.Account.AccountRef,
					RemainPct:  worst,
					State:      state,
				})
			}
			sort.Slice(out.sidebar.Accounts, func(i, j int) bool {
				ai, aj := out.sidebar.Accounts[i].RemainPct, out.sidebar.Accounts[j].RemainPct
				if (ai == nil) != (aj == nil) {
					return ai != nil
				}
				if ai != nil && aj != nil && *ai != *aj {
					return *ai < *aj
				}
				return out.sidebar.Accounts[i].Provider < out.sidebar.Accounts[j].Provider
			})
		}
	}

	// 3. 本机运行中应用数与代理实例数 + 实时出口遥测
	if instances, lErr := appsessions.New(home).List(ctx); lErr == nil {
		for _, inst := range instances {
			if inst.Live {
				out.appsRunning++
				if inst.Proxied {
					out.appsProxied++
				}
			}
		}
	}
	out.sidebar.AppsRunning = out.appsRunning
	out.proxy = collectProxyPoolTelemetry(ctx, home, runtime)
	if client, err := proxycontrol.Load(home); err == nil {
		pCtx, pCancel := context.WithTimeout(ctx, 400*time.Millisecond)
		if st, sErr := client.Status(pCtx); sErr == nil {
			out.resident = st
		}
		pCancel()
	}

	// 4. 已保存 Server 列表
	if store, err := webuicontrolplaneapi.ListProfiles(ctx, home); err == nil {
		out.servers = append(out.servers, serverBrowserEntry{name: "本机", endpoint: "本地账号库", local: true})
		active := textValueFromMap(store, "activeProfileId")
		for _, profile := range profileList(store) {
			id := textValueFromMap(profile, "id")
			out.servers = append(out.servers, serverBrowserEntry{
				id: id, name: textValueFromMap(profile, "name"), endpoint: textValueFromMap(profile, "endpoint"),
				active: id == active, keyConfigured: strings.TrimSpace(textValueFromMap(profile, "managementKey")) != "",
			})
		}
		out.sidebar.ServersCount = len(out.servers)
	}

	// 5. 先用 30 分钟会话缓存（< 1ms）秒出首帧，实时 tmux 扫描在后台 sessCh 静默刷新
	if cached := cachedGlobalRows(home); len(cached) > 0 {
		applyCockpitSessions(&out, cached)
	}
	return out
}

func applyCockpitSessions(out *cockpitSnapshot, rows []persistent.SessionRow) {
	out.sessions = rows
	out.sidebar.SessionsLoaded = true
	out.sidebar.SessionsTotal = len(rows)
	out.sidebar.SessionsRunning = 0
	out.sidebar.SessionsWaiting = 0
	out.sidebar.SessionsQuiet = 0
	out.sidebar.Sessions = nil
	for _, r := range rows {
		kind := globalSessionState(r).Kind
		qMin := 0
		switch kind {
		case "running":
			out.sidebar.SessionsRunning++
		case "waiting":
			out.sidebar.SessionsWaiting++
		default:
			if d, ok := pickerQuietDuration(r); ok {
				kind = "quiet"
				qMin = maxInt(1, int(d.Minutes()))
				out.sidebar.SessionsQuiet++
			}
		}
		out.sidebar.Sessions = append(out.sidebar.Sessions, ofSidebarSessionItem{
			Provider: r.Provider,
			Title:    globalSessionTitle(r),
			Kind:     kind,
			QuietMin: qMin,
		})
	}
	rankOf := func(k string) int {
		switch k {
		case "waiting":
			return 0
		case "quiet":
			return 1
		case "running":
			return 2
		default:
			return 3
		}
	}
	sort.SliceStable(out.sidebar.Sessions, func(i, j int) bool {
		return rankOf(out.sidebar.Sessions[i].Kind) < rankOf(out.sidebar.Sessions[j].Kind)
	})
}

func cockpitChildArgs(req ofNavRequest) []string {
	switch req.View {
	case ofViewAccounts:
		args := []string{"ls"}
		if req.Provider != "" {
			args = append(args, req.Provider)
		}
		if req.Server != "" {
			args = append(args, "--server", req.Server)
		}
		return args
	case ofViewSessions:
		return []string{"ss"}
	case ofViewUsage:
		args := []string{"usage"}
		if req.Provider != "" {
			args = append(args, "--provider", req.Provider)
		}
		return args
	case ofViewModels:
		args := []string{"models"}
		if req.Provider != "" {
			args = append(args, req.Provider)
		}
		if req.Server != "" {
			args = append(args, "--server", req.Server)
		}
		return args
	case ofViewApps:
		return []string{"app"}
	case ofViewServers:
		return []string{"server", "ls"}
	case ofViewDoctor:
		return []string{"doctor"}
	case ofViewResume:
		return []string{"resume"}
	case ofViewCommand:
		return append([]string(nil), req.Args...)
	case ofViewHome:
		return []string{}
	default:
		return nil
	}
}

func dispatchCockpitStandaloneJump(ctx context.Context, runtime commandRuntime, req ofNavRequest) error {
	args := cockpitChildArgs(req)
	res := runCockpitChildProcess(ctx, runtime, args)
	if res.code == 130 || res.code == 143 {
		return lsExitCode(res.code)
	}
	if res.err != nil && res.code != 0 {
		return res.err
	}
	return nil
}

func runCockpitChildProcess(ctx context.Context, runtime commandRuntime, args []string) (result navigatorCommandResult) {
	input, ok := runtime.stdin.(*os.File)
	if !ok {
		return navigatorCommandResult{code: -1, err: errors.New("需要真实终端输入")}
	}
	output, err := navigatorProcessWriter(runtime.stdout)
	if err != nil {
		return navigatorCommandResult{code: -1, err: err}
	}
	stderr, err := navigatorProcessWriter(runtime.stderr)
	if err != nil {
		return navigatorCommandResult{code: -1, err: err}
	}
	previous, err := term.GetState(int(input.Fd()))
	if err != nil {
		return navigatorCommandResult{code: -1, err: err}
	}
	started := false
	defer func() {
		if started {
			if result.code < 0 {
				(&terminalScreen{output: runtime.stdout}).Close()
			} else {
				_, _ = io.WriteString(runtime.stdout, "\x1b[?2026l\x1b[0m\x1b[?1000l\x1b[?1006l\x1b[?2004l\x1b[?25h")
			}
		}
		_ = term.Restore(int(input.Fd()), previous)
	}()
	executable, err := os.Executable()
	if err != nil {
		return navigatorCommandResult{code: -1, err: err}
	}
	child := exec.CommandContext(ctx, executable, args...)
	child.Stdin, child.Stdout, child.Stderr = input, output, stderr
	child.Env = os.Environ()
	child.Cancel = func() error {
		if child.Process == nil {
			return os.ErrProcessDone
		}
		if goruntime.GOOS == "windows" {
			return child.Process.Kill()
		}
		return child.Process.Signal(os.Interrupt)
	}
	child.WaitDelay = 2 * time.Second
	if err = child.Start(); err != nil {
		return navigatorCommandResult{code: -1, err: err}
	}
	started = true
	err = child.Wait()
	if err == nil {
		return navigatorCommandResult{}
	}
	var exited *exec.ExitError
	if errors.As(err, &exited) {
		return navigatorCommandResult{code: exited.ExitCode()}
	}
	return navigatorCommandResult{code: -1, err: err}
}

func isSilentCode(err error) bool {
	var se silentExit
	return errors.As(err, &se)
}
