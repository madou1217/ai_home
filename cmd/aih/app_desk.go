package main

// `aih app`：本机应用看台。
//
// 看台只展示通过 `aih app` 启动的实例（app-instances.json），把进程、代理、
// 租约与恢复方式放在同一屏。终端交互沿用 `aih ss` 的原始模式选择器：
// ↑/↓ 选择、space 标记、r 续约、x 结束、X 全部结束、d 详情。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/term"

	"github.com/madou1217/ai_home/internal/runtime/applaunch"
	"github.com/madou1217/ai_home/internal/runtime/appproxyhealth"
	"github.com/madou1217/ai_home/internal/runtime/appproxyregion"
	"github.com/madou1217/ai_home/internal/runtime/appsessions"
	"github.com/madou1217/ai_home/internal/runtime/proxycontrol"
	"github.com/madou1217/ai_home/internal/runtime/proxyregion"
)

const (
	ansiDim    = "\x1b[2m"
	ansiBold   = "\x1b[1m"
	ansiAmber  = ansiYellow
	ansiAltOn  = "\x1b[?1049h"
	ansiAltOff = "\x1b[?1049l"
	ansiHide   = "\x1b[?25l"
	ansiShow   = "\x1b[?25h"
	ansiClear  = "\x1b[2J\x1b[H"
)

var spinnerFrames = []string{"◐", "◓", "◑", "◒"}

type appDeskState struct {
	instances []appsessions.Instance
	// historyCount keeps ended launches out of the live list while still
	// telling the user they exist (aih app --history / WebUI history).
	historyCount int
	loading      bool
	proxy        proxycontrol.Status
	proxyErr     string

	screen                     *terminalScreen
	offset, pageSize, rowStart int
	filterTab                  int // 0=全部 1=代理 2=直连
	tableMode                  bool
	query                      string
	editing                    bool
	help                       bool
	selectedID                 string
	gridCols                   int
	cardPages                  [][]string
	cardPage                   int
	cardTotalPages             int
	growStart                  time.Time
	pool                       proxyPoolTelemetry
	tcpRTT                     map[string]int64
	accountLabels              map[string]string
	traffic                    *hostTrafficSnapshot
	rxRateHist                 []float64
	txRateHist                 []float64
	instRateHist               map[string][]float64
	curRxBPS                   float64
	curTxBPS                   float64
	navHits                    []ofNavDockHit
	actionHits                 []terminalActionHit
	cardHits                   []appDeskCardHit
	rowHits                    map[int]string
	lastClickID                string
	lastClickAt                time.Time
	finder                     *ofFinderModel
	jumpReq                    *ofNavRequest
	confirmIDs                 []string
	confirmAllIDs              []string
	confirmAt                  time.Time
	selected       int
	marked         map[string]bool
	detail         bool
	detailTab      int // 0=链路总览 1=进程实时请求 2=AIH Provider 追踪
	detailSelected int
	detailScroll   int
	inspect        *appInspectSnapshot
	inspectLoading bool

	toast      string
	toastUntil time.Time
	toastTone  string

	busy        string
	busyStart   time.Time
	confirmAll  bool
	frame       int
	initialized bool
	lastActive  bool
	reconnects  int
}

type deskActionResult struct {
	kind     string
	status   proxycontrol.Status
	results  []appsessions.KillResult
	err      error
	duration time.Duration
}

func runAppDashboard(ctx context.Context, runtime commandRuntime, aiHome string, plain bool) error {
	store := appsessions.New(aiHome)
	file, ok := runtime.stdin.(*os.File)
	interactive := !plain && ok && terminalInteractive(file, runtime.stdout)
	state := &appDeskState{
		marked:       map[string]bool{},
		instRateHist: map[string][]float64{},
		rowHits:      map[int]string{},
		growStart:    time.Now(),
	}
	if !interactive {
		state.refresh(ctx, store, aiHome)
		renderAppDeskPlain(runtime.stdout, state)
		return nil
	}
	return runAppDeskInteractive(ctx, runtime, store, aiHome, state)
}

func (state *appDeskState) refresh(ctx context.Context, store *appsessions.Store, aiHome string) {
	if instances, err := store.List(ctx); err == nil {
		instances = appproxyregion.Enrich(ctx, instances, aiHome)
		active, history := appsessions.SplitActive(instances)
		active = appproxyhealth.Enrich(ctx, active)
		state.instances = active
		state.historyCount = len(history)
	}
	state.proxyErr = ""
	state.proxy = proxycontrol.Status{}
	status := state.proxy
	if client, err := proxycontrol.Load(aiHome); err != nil {
		state.proxyErr = err.Error()
	} else if fetched, statusErr := client.Status(ctx); statusErr != nil {
		state.proxyErr = statusErr.Error()
		state.proxy = fetched
		status = fetched
	} else {
		state.proxy = fetched
		status = fetched
	}
	if state.initialized {
		switch {
		case status.Reconnects > state.reconnects:
			target := status.LeaseName
			if target == "" {
				target = "新出口"
			}
			state.toast = "⚡ 上游已重连 · " + target
			state.toastTone = ansiGreen
			state.toastUntil = time.Now().Add(4 * time.Second)
		case state.lastActive && !status.LeaseActive && status.Running:
			state.toast = "⚠ 租约失效，正在重连…"
			state.toastTone = ansiAmber
			state.toastUntil = time.Now().Add(4 * time.Second)
		}
	}
	state.initialized = true
	state.lastActive = status.LeaseActive
	state.reconnects = status.Reconnects
	state.clampSelection()
}

func (state *appDeskState) clampSelection() {
	visible := state.visibleInstances()
	if len(visible) == 0 {
		state.selected = 0
		state.selectedID = ""
		return
	}
	if state.selectedID != "" {
		for i, inst := range visible {
			if inst.ID == state.selectedID {
				state.selected = i
				return
			}
		}
	}
	if state.selected >= len(visible) {
		state.selected = len(visible) - 1
	}
	if state.selected < 0 {
		state.selected = 0
	}
	state.selectedID = visible[state.selected].ID
}

func (state *appDeskState) move(delta int) {
	visible := state.visibleInstances()
	if len(visible) == 0 {
		return
	}
	state.clampSelection()
	next := state.selected + delta
	if next < 0 {
		next = 0
	}
	if next >= len(visible) {
		next = len(visible) - 1
	}
	state.selected = next
	state.selectedID = visible[next].ID
}

func (state *appDeskState) current() *appsessions.Instance {
	visible := state.visibleInstances()
	if len(visible) == 0 {
		return nil
	}
	state.clampSelection()
	if state.selected < 0 || state.selected >= len(visible) {
		return nil
	}
	inst := visible[state.selected]
	return &inst
}

func (state *appDeskState) selectedIDs() []string {
	if len(state.marked) > 0 {
		ids := make([]string, 0, len(state.marked))
		for id := range state.marked {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		return ids
	}
	if current := state.current(); current != nil {
		return []string{current.ID}
	}
	return nil
}

func (state *appDeskState) hasProxiedSelection() bool {
	ids := state.selectedIDs()
	if len(ids) == 0 {
		for _, instance := range state.instances {
			if instance.Proxied {
				return true
			}
		}
		return false
	}
	wanted := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		wanted[id] = struct{}{}
	}
	for _, instance := range state.instances {
		if _, ok := wanted[instance.ID]; ok && instance.Proxied {
			return true
		}
	}
	return false
}

func (state *appDeskState) liveCount() int {
	count := 0
	for _, instance := range state.instances {
		if instance.Live {
			count++
		}
	}
	return count
}

func runAppDeskInteractive(ctx context.Context, runtime commandRuntime, store *appsessions.Store, aiHome string, state *appDeskState) error {
	file, ok := runtime.stdin.(*os.File)
	if !ok {
		return errors.New("交互看台需要真实终端")
	}
	runtime.activity.handoff()
	previous, err := term.MakeRaw(int(file.Fd()))
	if err != nil {
		return err
	}
	bgOK := pickerBackgroundResolved()
	var earlyKeys []byte
	if detectPickerDepth() != depthNone && !bgOK {
		bg, known, keys := queryTerminalBackground(file, runtime.stdout)
		setPickerTerminalBackground(bg, known)
		earlyKeys = keys
	}
	state.screen = openTerminalScreen(runtime.stdout)

	// 复用流式按键解码与括号粘贴隔离：修掉 8 字节分包导致的方向键误判退出、连键丢弃，
	// 并防止粘贴文本里的 x/y/q 被当成破坏性快捷键。
	inputCh, stopInput := startPickerInputOptions(file, earlyKeys, pickerInputOptions{includePaste: true, commandKeys: true})
	var cleanupOnce sync.Once
	cleanup := func() {
		cleanupOnce.Do(func() {
			stopInput()
			if state.screen != nil {
				state.screen.Close()
			}
			_ = term.Restore(int(file.Fd()), previous)
		})
	}
	defer cleanup()

	refreshResults := make(chan *appDeskState, 1)
	inspectResults := make(chan appInspectSnapshot, 2)
	acctResults := make(chan map[string]string, 1)
	copyCh := make(chan string, 1)
	go func() {
		labels := loadAppAccountLabels(ctx, runtime)
		select {
		case acctResults <- labels:
		case <-ctx.Done():
		}
	}()
	inspectInFlight := false
	requestInspect := func(force bool) {
		if !state.detail {
			return
		}
		cur := state.current()
		if cur == nil {
			return
		}
		if inspectInFlight {
			return
		}
		if !force && state.inspect != nil && state.inspect.InstanceID == cur.ID && time.Since(state.inspect.SampledAt) < 1800*time.Millisecond {
			return
		}
		inspectInFlight = true
		if state.inspect == nil || state.inspect.InstanceID != cur.ID {
			state.inspectLoading = true
		}
		instCopy := *cur
		poolCopy := state.pool
		labelsCopy := state.accountLabels
		go func() {
			iCtx, cancel := context.WithTimeout(ctx, 2200*time.Millisecond)
			defer cancel()
			snap := collectAppInspectSnapshot(iCtx, aiHome, runtime, instCopy, poolCopy, labelsCopy)
			select {
			case inspectResults <- snap:
			case <-ctx.Done():
			}
		}()
	}
	refreshInFlight := false
	requestRefresh := func() {
		if refreshInFlight {
			return
		}
		refreshInFlight = true
		if !state.initialized {
			state.loading = true
		}
		next := &appDeskState{
			initialized: state.initialized,
			lastActive:  state.lastActive,
			reconnects:  state.reconnects,
		}
		prevTraffic := state.traffic
		go func() {
			refreshCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			next.refresh(refreshCtx, store, aiHome)
			next.pool = collectProxyPoolTelemetry(refreshCtx, aiHome, runtime)
			next.tcpRTT = probeUniqueProxyTCPDial(refreshCtx, next.instances, next.pool)
			tr := collectHostProcTelemetry(refreshCtx, next.instances, prevTraffic)
			next.traffic = &tr
			select {
			case refreshResults <- next:
			case <-ctx.Done():
			}
		}()
	}
	results := make(chan deskActionResult, 4)
	frameTicker := time.NewTicker(40 * time.Millisecond)
	defer frameTicker.Stop()
	spinTicker := time.NewTicker(120 * time.Millisecond)
	defer spinTicker.Stop()
	refreshTicker := time.NewTicker(1000 * time.Millisecond)
	defer refreshTicker.Stop()

	render := func() {
		renderAppDesk(runtime.stdout, state)
	}
	render()
	requestRefresh()

	for {
		select {
		case <-ctx.Done():
			return nil
		case labels := <-acctResults:
			state.accountLabels = labels
			render()
		case msg := <-copyCh:
			state.flash(msg, ansiGreen)
			render()
		case snap := <-inspectResults:
			inspectInFlight = false
			state.inspectLoading = false
			sCopy := snap
			state.inspect = &sCopy
			render()
		case next := <-refreshResults:
			refreshInFlight = false
			state.applyRefresh(next)
			if state.detail {
				requestInspect(false)
			}
			render()
		case result := <-results:
			state.busy = ""
			switch result.kind {
			case "renew":
				if result.err != nil {
					state.flash("续约失败: "+result.err.Error(), ansiRed)
				} else {
					name := terminalRegionLabel(result.status.LeaseName)
					if name == "" {
						name = "当前出口"
					}
					if result.status.Reconnects > state.reconnects {
						state.flash(fmt.Sprintf("✓ 已重连 %s · %dms", name, result.duration.Milliseconds()), ansiGreen)
					} else {
						state.flash(fmt.Sprintf("✓ 已续约 %s · %dms", name, result.duration.Milliseconds()), ansiGreen)
					}
				}
			case "kill":
				if result.err != nil {
					state.flash("结束进程失败: "+result.err.Error(), ansiRed)
				} else {
					killed := 0
					pending := false
					for _, item := range result.results {
						if item.Message == appsessions.ProxyStopPending {
							pending = true
						}
						if item.Killed {
							killed++
						}
					}
					if pending {
						state.flash(appsessions.ProxyStopPending, ansiAmber)
					} else {
						state.flash(fmt.Sprintf("✓ 已结束 %d 个实例", killed), ansiGreen)
					}
				}
			}
			requestRefresh()
			render()
		case <-frameTicker.C:
			if _, growing := ofGrowFactor(state.growStart, time.Now()); growing {
				render()
			}
		case <-spinTicker.C:
			if terminalMotionEnabled() && (state.loading || state.busy != "" || state.inspectLoading) {
				state.frame++
				render()
			}
		case <-refreshTicker.C:
			requestRefresh()
			if state.detail {
				requestInspect(false)
			}
		case ev, open := <-inputCh:
			if !open {
				return nil
			}
			if ev.err != nil {
				return ev.err
			}
			if ev.pasted {
				if state.finder != nil && state.finder.open {
					state.finder.appendPaste(ev.text)
					render()
					continue
				}
				if state.editing {
					state.query = terminalAppendQuery(state.query, ev.text)
					state.cardPage, state.offset = 0, 0
					state.clampSelection()
					render()
					continue
				}
				state.confirmIDs = nil
				state.confirmAllIDs = nil
				if state.confirmAll {
					state.confirmAll = false
					state.flash("已取消全部结束（粘贴输入已忽略）", ansiAmber)
				} else {
					state.flash("粘贴内容已忽略（防止误触快捷键）", ansiAmber)
				}
				render()
				continue
			}
			if ev.mouse != nil {
				state.confirmAll = false
				state.confirmIDs = nil
				wasDetail := state.detail
				synth := state.handleMouse(*ev.mouse)
				if state.jumpReq != nil {
					req := *state.jumpReq
					state.jumpReq = nil
					ofPrepareNavTransition(runtime.stdout, req)
					cleanup()
					return runOFNavLoop(ctx, runtime, req)
				}
				if !wasDetail && state.detail {
					state.detailTab, state.detailSelected, state.detailScroll = 0, 0, 0
					requestInspect(true)
				}
				if synth == "" {
					render()
					continue
				}
				ev.key = synth
			}
			key := ev.key
			if key == "" {
				continue
			}
			if key == "ctrl-c" {
				cleanup()
				return lsExitCode(130)
			}
			if state.finder != nil && state.finder.open {
				if chosen, closed := state.finder.handleKey(key); closed && chosen != nil && chosen.Req.View != ofViewApps {
					req := chosen.Req
					ofPrepareNavTransition(runtime.stdout, req)
					cleanup()
					return runOFNavLoop(ctx, runtime, req)
				}
				render()
				continue
			}
			if state.editing {
				switch key {
				case "enter":
					state.editing = false
				case "esc":
					state.editing = false
					state.query = ""
					state.cardPage, state.offset = 0, 0
					state.clampSelection()
				case "ctrl-u":
					state.query = ""
					state.cardPage, state.offset = 0, 0
					state.clampSelection()
				case "backspace":
					if state.query != "" {
						_, sz := utf8.DecodeLastRuneInString(state.query)
						if sz <= 0 {
							sz = 1
						}
						state.query = state.query[:len(state.query)-sz]
						state.cardPage, state.offset = 0, 0
						state.clampSelection()
					}
				default:
					if len([]rune(key)) == 1 {
						state.query = terminalAppendQuery(state.query, key)
						state.cardPage, state.offset = 0, 0
						state.clampSelection()
					}
				}
				render()
				continue
			}
			if state.confirmAll {
				state.confirmAll = false
				if key == "y" {
					ids := append([]string(nil), state.confirmAllIDs...)
					state.confirmAllIDs = nil
					if time.Since(state.confirmAt) > pickerConfirmTTL || time.Since(state.confirmAt) < pickerConfirmMinGap {
						state.flash("确认已失效，请重新按 X", ansiAmber)
						render()
						continue
					}
					if len(ids) == 0 {
						state.flash("没有正在运行的实例", ansiAmber)
					} else {
						state.busy = "kill"
						state.busyStart = time.Now()
						go runDeskKill(ctx, store, ids, results)
					}
				} else {
					state.flash("已取消全部结束", ansiDim)
				}
				render()
				continue
			}
			if key == "other" {
				state.confirmIDs = nil
				continue
			}
			if key != "x" {
				state.confirmIDs = nil
			}
			switch key {
			case "ctrl-k":
				state.help = false
				state.finder = newOFFinder(buildDefaultFinderItems(newPickerPalette(), ofSidebarSummary{}, nil))
			case "h":
				if !state.help {
					req := ofNavRequest{View: ofViewHome}
					ofPrepareNavTransition(runtime.stdout, req)
					cleanup()
					return runOFNavLoop(ctx, runtime, req)
				}
			case "a":
				if !state.help {
					req := ofNavRequest{View: ofViewAccounts}
					ofPrepareNavTransition(runtime.stdout, req)
					cleanup()
					return runOFNavLoop(ctx, runtime, req)
				}
			case "w":
				if !state.help {
					req := ofNavRequest{View: ofViewSessions}
					ofPrepareNavTransition(runtime.stdout, req)
					cleanup()
					return runOFNavLoop(ctx, runtime, req)
				}
			case "s":
				if !state.help {
					req := ofNavRequest{View: ofViewUsage}
					ofPrepareNavTransition(runtime.stdout, req)
					cleanup()
					return runOFNavLoop(ctx, runtime, req)
				}
			case "m":
				if !state.help {
					req := ofNavRequest{View: ofViewModels}
					ofPrepareNavTransition(runtime.stdout, req)
					cleanup()
					return runOFNavLoop(ctx, runtime, req)
				}
			case "V":
				if !state.help {
					req := ofNavRequest{View: ofViewServers}
					ofPrepareNavTransition(runtime.stdout, req)
					cleanup()
					return runOFNavLoop(ctx, runtime, req)
				}
			case "g":
				if !state.help {
					req := ofNavRequest{View: ofViewCommand, Args: []string{"proxy", "pool"}}
					ofPrepareNavTransition(runtime.stdout, req)
					cleanup()
					return runOFNavLoop(ctx, runtime, req)
				}
			case "D":
				if !state.help {
					req := ofNavRequest{View: ofViewDoctor}
					ofPrepareNavTransition(runtime.stdout, req)
					cleanup()
					return runOFNavLoop(ctx, runtime, req)
				}
			case "q", "Q":
				return nil
			case "esc":
				switch {
				case state.help:
					state.help = false
				case state.detail:
					state.detail = false
				case state.query != "":
					state.query = ""
					state.cardPage, state.offset = 0, 0
					state.clampSelection()
				default:
					return nil
				}
			case "?":
				state.help = !state.help
			case "/":
				state.help = false
				state.detail = false
				state.editing = true
			case "v":
				if !state.help && !state.detail {
					state.tableMode = !state.tableMode
					state.cardPage, state.offset = 0, 0
					state.growStart = time.Now()
				}
			case "tab":
				if state.detail {
					state.detailTab = (state.detailTab + 1) % 3
					state.detailSelected, state.detailScroll = 0, 0
					requestInspect(false)
					break
				}
				state.filterTab = (state.filterTab + 1) % 3
				state.cardPage, state.offset = 0, 0
				state.detail = false
				state.help = false
				state.growStart = time.Now()
				state.clampSelection()
			case "shift-tab":
				if state.detail {
					state.detailTab = (state.detailTab + 2) % 3
					state.detailSelected, state.detailScroll = 0, 0
					requestInspect(false)
					break
				}
				state.filterTab = (state.filterTab + 2) % 3
				state.cardPage, state.offset = 0, 0
				state.detail = false
				state.help = false
				state.growStart = time.Now()
				state.clampSelection()
			case "1", "2", "3":
				if state.detail {
					state.detailTab = int(key[0] - '1')
					state.detailSelected, state.detailScroll = 0, 0
					requestInspect(false)
				}
			case "f", "F":
				if state.detail {
					state.flash("正在重新采样进程套接字与请求追踪…", ansiDim)
					requestInspect(true)
				}
			case "up", "k":
				if state.detail {
					state.moveDetailRow(-1)
					break
				}
				step := 1
				if !state.tableMode && !state.detail && state.gridCols == 2 {
					step = 2
				}
				state.move(-step)
			case "down", "j":
				if state.detail {
					state.moveDetailRow(1)
					break
				}
				step := 1
				if !state.tableMode && !state.detail && state.gridCols == 2 {
					step = 2
				}
				state.move(step)
			case "left":
				if state.detail {
					state.detailTab = (state.detailTab + 2) % 3
					state.detailSelected, state.detailScroll = 0, 0
					break
				}
				if !state.tableMode && !state.detail && state.gridCols == 2 {
					state.move(-1)
				} else {
					state.move(-maxInt(1, state.pageSize))
				}
			case "right":
				if state.detail {
					state.detailTab = (state.detailTab + 1) % 3
					state.detailSelected, state.detailScroll = 0, 0
					break
				}
				if !state.tableMode && !state.detail && state.gridCols == 2 {
					state.move(1)
				} else {
					state.move(maxInt(1, state.pageSize))
				}
			case "pgup", "[":
				if state.detail {
					state.moveDetailRow(-8)
					break
				}
				if !state.tableMode && !state.detail && len(state.cardPages) > 0 {
					state.stepCardPage(-1)
				} else {
					state.move(-maxInt(1, state.pageSize))
				}
			case "pgdown", "]":
				if state.detail {
					state.moveDetailRow(8)
					break
				}
				if !state.tableMode && !state.detail && len(state.cardPages) > 0 {
					state.stepCardPage(1)
				} else {
					state.move(maxInt(1, state.pageSize))
				}
			case " ":
				if current := state.current(); current != nil {
					if state.marked[current.ID] {
						delete(state.marked, current.ID)
					} else {
						state.marked[current.ID] = true
					}
				}
			case "d", "enter":
				if state.help {
					state.help = false
				} else if state.current() != nil {
					state.detail = !state.detail
					if state.detail {
						state.detailTab, state.detailSelected, state.detailScroll = 0, 0, 0
						requestInspect(true)
					}
				}
			case "home":
				state.selected = 0
				state.cardPage, state.offset = 0, 0
				state.clampSelection()
			case "end":
				visible := state.visibleInstances()
				if len(visible) > 0 {
					state.selected = len(visible) - 1
					state.selectedID = visible[state.selected].ID
					if len(state.cardPages) > 0 {
						state.cardPage = len(state.cardPages) - 1
					}
				}
			case "y":
				if current := state.current(); current != nil {
					node, proto, rttMS, _, laneDesc := resolveInstanceProxyInfo(*current, state.pool, state.proxy, state.tcpRTT)
					summary := fmt.Sprintf("%s (PID %v)", current.Name, current.PIDs)
					if current.Proxied {
						summary = fmt.Sprintf("%s · %s (%s %dms) %s %s", current.Name, node, proto, rttMS, sanitizeProxyURL(current.ProxyURL), laneDesc)
					}
					go func(text string) {
						msg := "已复制 " + ofCut(lsCleanLine(text), 44)
						if err := copyTerminalText(ctx, strings.TrimSpace(text)); err != nil {
							msg = "复制失败"
						}
						select {
						case copyCh <- msg:
						case <-ctx.Done():
						}
					}(summary)
				}
			case "r":
				if state.busy != "" {
					break
				}
				if !state.hasProxiedSelection() {
					state.flash("选中的应用没有使用代理", ansiAmber)
					break
				}
				state.busy = "renew"
				state.busyStart = time.Now()
				go runDeskRenew(ctx, aiHome, state.instances, state.selectedIDs(), results)
			case "x":
				if state.busy != "" {
					break
				}
				ids := state.selectedIDs()
				if len(ids) == 0 {
					state.flash("没有选中的应用", ansiAmber)
					break
				}
				if strings.Join(ids, "\x00") != strings.Join(state.confirmIDs, "\x00") || time.Since(state.confirmAt) > pickerConfirmTTL {
					state.confirmIDs = append([]string(nil), ids...)
					state.confirmAt = time.Now()
					state.flash("再按 x 确认结束所选实例（其他键取消）", ansiAmber)
					break
				}
				if time.Since(state.confirmAt) < pickerConfirmMinGap {
					break
				}
				state.confirmIDs = nil
				state.busy = "kill"
				state.busyStart = time.Now()
				go runDeskKill(ctx, store, ids, results)
			case "X":
				if state.busy != "" {
					break
				}
				if state.liveCount() == 0 {
					state.flash("没有正在运行的实例", ansiAmber)
					break
				}
				state.confirmAllIDs = nil
				for _, instance := range state.instances {
					if instance.Live {
						state.confirmAllIDs = append(state.confirmAllIDs, instance.ID)
					}
				}
				state.confirmAt = time.Now()
				state.confirmAll = true
				state.flash(fmt.Sprintf("再按 y 确认结束全部 %d 个运行实例（其他键取消）", state.liveCount()), ansiRed)
			}
			render()
		}
	}
}

func (state *appDeskState) flash(message, tone string) {
	state.toast = message
	state.toastTone = tone
	state.toastUntil = time.Now().Add(4 * time.Second)
}

// Renew only selected entries, once per shared listener. In particular a
// temporary node must never trigger renewal of an unrelated resident proxy.
func runDeskRenew(ctx context.Context, home string, rows []appsessions.Instance, ids []string, results chan<- deskActionResult) {
	started := time.Now()
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	seen := make(map[string]bool)
	var status proxycontrol.Status
	var failures []error
	callCtx, cancel := context.WithTimeout(ctx, 32*time.Second)
	defer cancel()
	for _, row := range rows {
		if !row.Live || !row.Proxied || (len(wanted) > 0 && !wanted[row.ID]) || seen[row.ProxyURL] {
			continue
		}
		seen[row.ProxyURL] = true
		var client *proxycontrol.Client
		var err error
		if row.ProxyPID > 1 || row.ProxySelector != "" {
			client, err = row.ProxyControl(callCtx, home)
		} else {
			client, err = proxycontrol.Load(home)
			if err == nil {
				resident, probeErr := client.Status(callCtx)
				if probeErr != nil || resident.HTTPURL != row.ProxyURL {
					err = errors.New("不是当前常驻入口")
				}
			}
		}
		if err == nil {
			status, err = client.Renew(callCtx)
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", row.Name, err))
		}
	}
	if len(seen) == 0 {
		failures = append(failures, errors.New("所选应用没有正在运行的代理"))
	}
	if len(seen) > 1 {
		status.LeaseName = fmt.Sprintf("%d 个入口", len(seen))
	}
	results <- deskActionResult{kind: "renew", status: status, err: errors.Join(failures...), duration: time.Since(started)}
}

func runDeskKill(ctx context.Context, store *appsessions.Store, ids []string, results chan<- deskActionResult) {
	result, err := store.Kill(ctx, ids)
	results <- deskActionResult{kind: "kill", results: result, err: err}
}

func renderProxyLine(state *appDeskState) string {
	status := state.proxy
	var dot, text, tone string
	switch {
	case state.proxyErr != "":
		dot, text, tone = "○", "代理入口未运行", ansiDim
	case status.Running && status.LeaseActive:
		dot, text, tone = "●", "租约活跃", ansiGreen
	case status.Running:
		dot, text, tone = "◌", "正在重连", ansiAmber
	default:
		dot, text, tone = "○", "代理入口未运行", ansiDim
	}
	name := status.LeaseName
	if name == "" {
		name = "—"
	}
	if status.Region != "" {
		name += " · " + status.Region
	}
	recovery := "—"
	if status.Running {
		if status.InPlace {
			recovery = "原地"
		} else {
			recovery = "重建"
		}
	}
	return fmt.Sprintf("%s%s%s %s   %s出口%s %s%s%s   %s恢复%s %s%s%s",
		tone, dot, ansiReset, text,
		ansiDim, ansiReset, ansiBold, name, ansiReset,
		ansiDim, ansiReset, tone, recovery, ansiReset)
}

func renderInstanceLine(instance appsessions.Instance, selected, marked bool) string {
	marker := "  "
	if marked {
		marker = "◆ "
	}
	cursor := " "
	if selected {
		cursor = ">"
	}
	dot, dotColor := "○", ansiDim
	switch instance.Status {
	case appsessions.StatusRunning:
		dot, dotColor = "●", ansiGreen
	case appsessions.StatusStarting:
		dot, dotColor = "◌", ansiAmber
	case appsessions.StatusExited:
		dot, dotColor = "○", ansiDim
	}
	name := truncateRunes(instance.Name, 24)
	pid := "—"
	if len(instance.PIDs) > 0 {
		parts := make([]string, 0, len(instance.PIDs))
		for _, value := range instance.PIDs {
			parts = append(parts, fmt.Sprintf("%d", value))
		}
		pid = strings.Join(parts, ",")
	}
	proxyText := "—"
	if instance.ProxyMode == string(applaunch.ProxyModeSystem) {
		proxyText = applaunch.ProxyModeSystem.Label()
	}
	if instance.Proxied {
		proxyText = "6152"
		port := proxyPort(instance.ProxyURL)
		if port != "" {
			proxyText = port
		}
		if instance.ProxyRegion != "" {
			flag := proxyregion.Flag(instance.ProxyCountry)
			if flag != "" {
				proxyText += " · " + flag
			} else {
				proxyText += " ·"
			}
			proxyText += " " + instance.ProxyRegion
		}
		if instance.ProxyHealth == "down" {
			proxyText = "⚠ " + proxyText
		}
	}
	proxyCell := fmt.Sprintf("%-26s", proxyText)
	if instance.Proxied && instance.ProxyHealth == "down" {
		proxyCell = ansiAmber + proxyCell + ansiReset
	}
	stateText := instance.Status
	stateColor := ansiDim
	if instance.Status == appsessions.StatusRunning {
		stateColor = ansiGreen
	}
	uptime := formatDeskDuration(time.Since(time.UnixMilli(instance.StartedAtMs)))
	if !instance.Live && instance.ExitedAtMs > 0 {
		uptime = "exited " + formatDeskDuration(time.UnixMilli(instance.ExitedAtMs).Sub(time.UnixMilli(instance.StartedAtMs)))
	}
	line := fmt.Sprintf("%s%s %s%s%s %-24s %-16s %s %s%-10s%s %s",
		cursor, marker,
		dotColor, dot, ansiReset,
		name, pid, proxyCell,
		stateColor, stateText, ansiReset,
		uptime)
	if selected {
		return ansiBold + line + ansiReset
	}
	return line
}

func renderAppDeskPlain(output io.Writer, state *appDeskState) {
	if len(state.instances) == 0 {
		_, _ = fmt.Fprintln(output, "还没有通过 aih app 启动的实例。")
		return
	}
	_, _ = fmt.Fprintf(output, "%-3s %-24s %-16s %-26s %-10s %s\n", "", "APP", "PID", "PROXY / 地区", "STATE", "UPTIME")
	for _, instance := range state.instances {
		pid := "—"
		if len(instance.PIDs) > 0 {
			parts := make([]string, 0, len(instance.PIDs))
			for _, value := range instance.PIDs {
				parts = append(parts, fmt.Sprintf("%d", value))
			}
			pid = strings.Join(parts, ",")
		}
		proxyText := "—"
		if instance.ProxyMode == string(applaunch.ProxyModeSystem) {
			proxyText = applaunch.ProxyModeSystem.Label()
		}
		if instance.Proxied {
			proxyText = "6152"
			if port := proxyPort(instance.ProxyURL); port != "" {
				proxyText = port
			}
			if instance.ProxyRegion != "" {
				if flag := proxyregion.Flag(instance.ProxyCountry); flag != "" {
					proxyText += " · " + flag
				} else {
					proxyText += " ·"
				}
				proxyText += " " + instance.ProxyRegion
			}
			if instance.ProxyHealth == "down" {
				proxyText = "⚠ " + proxyText + " [代理已断开]"
			}
		}
		uptime := formatDeskDuration(time.Since(time.UnixMilli(instance.StartedAtMs)))
		if !instance.Live && instance.ExitedAtMs > 0 {
			uptime = "exited " + formatDeskDuration(time.UnixMilli(instance.ExitedAtMs).Sub(time.UnixMilli(instance.StartedAtMs)))
		}
		_, _ = fmt.Fprintf(output, "%-3s %-24s %-16s %-26s %-10s %s\n", "", truncateRunes(instance.Name, 24), pid, proxyText, instance.Status, uptime)
	}
	if state.historyCount > 0 {
		_, _ = fmt.Fprintf(output, "\n已结束 %d 个，已移入历史（aih app --history 查看）\n", state.historyCount)
	}
	_, _ = fmt.Fprintf(output, "\n代理入口: ")
	if state.proxyErr != "" || !state.proxy.Running {
		_, _ = fmt.Fprintln(output, "未运行")
		return
	}
	_, _ = fmt.Fprintf(output, "%s · 租约=%v · 恢复=%s\n", state.proxy.LeaseName, state.proxy.LeaseActive, recoveryLabel(state.proxy))
}

func renderAppDeskJSON(output io.Writer, state *appDeskState, aiHome string) {
	proxy := state.proxy
	proxy.HTTPURL = sanitizeProxyURL(proxy.HTTPURL)
	proxy.SOCKS5URL = sanitizeProxyURL(proxy.SOCKS5URL)
	payload := map[string]any{
		"ok":           true,
		"instances":    state.instances,
		"historyCount": state.historyCount,
		"proxy":        proxy,
	}
	if state.proxyErr != "" {
		payload["proxyError"] = state.proxyErr
	}
	encoded, _ := json.MarshalIndent(payload, "", "  ")
	_, _ = fmt.Fprintln(output, string(encoded))
}

// renderAppHistory lists ended launches (the live desk excludes them).
func renderAppHistory(output io.Writer, history []appsessions.Instance, asJSON bool) {
	if history == nil {
		history = []appsessions.Instance{}
	}
	if asJSON {
		payload, _ := json.MarshalIndent(map[string]any{
			"ok":      true,
			"history": history,
		}, "", "  ")
		_, _ = fmt.Fprintln(output, string(payload))
		return
	}
	if renderAppHistoryHUD(output, history) {
		return
	}
	if len(history) == 0 {
		_, _ = fmt.Fprintln(output, "历史里还没有已结束的实例。")
		return
	}
	_, _ = fmt.Fprintf(output, "%-24s %-30s %-20s %s\n", "APP", "PROXY / 地区", "已结束", "运行时长")
	for _, instance := range history {
		proxyText := "直连"
		if instance.ProxyMode == string(applaunch.ProxyModeSystem) {
			proxyText = applaunch.ProxyModeSystem.Label()
		}
		if instance.Proxied {
			proxyText = "代理"
			if port := proxyPort(instance.ProxyURL); port != "" {
				proxyText = ":" + port
			}
			if instance.ProxyRegion != "" {
				if flag := proxyregion.Flag(instance.ProxyCountry); flag != "" {
					proxyText += " · " + flag
				} else {
					proxyText += " ·"
				}
				proxyText += " " + instance.ProxyRegion
			}
		}
		ended := instance.ExitedAtMs
		if ended <= 0 {
			ended = instance.StartedAtMs
		}
		duration := time.Duration(0)
		if instance.ExitedAtMs > instance.StartedAtMs {
			duration = time.UnixMilli(instance.ExitedAtMs).Sub(time.UnixMilli(instance.StartedAtMs))
		}
		_, _ = fmt.Fprintf(output, "%-24s %-30s %-20s %s\n",
			truncateRunes(instance.Name, 24),
			proxyText,
			time.UnixMilli(ended).Format("2006-01-02 15:04:05"),
			formatDeskDuration(duration))
	}
}

func proxyPort(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Port() == "" {
		return ""
	}
	return parsed.Port()
}

func sanitizeProxyURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil {
		return raw
	}
	parsed.User = nil
	return parsed.String()
}

func formatDeskDuration(duration time.Duration) string {
	if duration < 0 {
		duration = 0
	}
	switch {
	case duration < time.Minute:
		return fmt.Sprintf("%ds", int(duration.Seconds()))
	case duration < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(duration.Minutes()), int(duration.Seconds())%60)
	default:
		return fmt.Sprintf("%dh%02dm", int(duration.Hours()), int(duration.Minutes())%60)
	}
}

func recoveryLabel(status proxycontrol.Status) string {
	if !status.Running {
		return "未运行"
	}
	if status.InPlace {
		return "原地"
	}
	return "重建"
}
