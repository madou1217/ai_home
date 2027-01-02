package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	lsTickInterval     = 120 * time.Millisecond
	lsRefreshInterval  = 2 * time.Second
	lsActivityInterval = 1 * time.Second
	lsMaxQueryRunes    = 160
)

var lsBrailleFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// lsExitCode 是交互列表透传的静默退出码（Ctrl+C=130）。
type lsExitCode int

func (code lsExitCode) Error() string { return "" }
func (code lsExitCode) ExitCode() int { return int(code) }
func (code lsExitCode) SilentExit()   {}

type lsLoadResult struct {
	data       *lsData
	activities map[string]lsActivity
	loadedData bool
	ok         bool
}

// runLSAnimated 在真实 TTY 下以圆角自适应面板展示账号列表；非 TTY 返回 false，由调用方静态输出。
// 重绘遵循 aih ss 同一套底线：首帧只清一次屏，之后只写变化的行并包在 DECSET 2026 中；
// 无活动状态变化时周期 tick 一个字节都不写，绝不整屏重刷导致闪屏。
func runLSAnimated(
	ctx context.Context,
	runtime commandRuntime,
	data *lsData,
	load func() (*lsData, error),
	aiHomeDir string,
	palette terminalPalette,
	terminal *terminalSession,
	returnToServers bool,
) (bool, error) {
	if terminal == nil {
		return false, nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	screen, inputCh := terminal.screen, terminal.input

	width, height := terminalSize(runtime.stdout)
	nowInit := time.Now()
	model := &lsScreenModel{
		data:            data,
		returnToServers: returnToServers,
		activities:      make(map[string]lsActivity),
		usageByAccount:  make(map[string]ofAccountUsageSeries),
		rotationStart:   nowInit,
		loadedAt:        nowInit,
		growStart:       nowInit,
		syncing:         load != nil,
	}

	var paintErr error
	draw := func() {
		lines, off, page := buildLSFrame(model, width, height, time.Now())
		model.offset, model.pageSize = off, page
		if err := screen.Draw(lines, width, height); err != nil {
			paintErr = err
		}
	}

	refreshCh := make(chan lsLoadResult, 1)
	actCh := make(chan map[string]lsActivity, 1)
	usageCh := make(chan ofFastUsageSnapshot, 1)
	copyCh := make(chan string, 1)
	detailActCh := make(chan lsDetailActionResult, 2)
	refreshInFlight := false
	actInFlight := false
	usageInFlight := false
	lastAlertStep := 0

	requestUsage := func() {
		if usageInFlight || data.Source != nil || strings.TrimSpace(aiHomeDir) == "" {
			return
		}
		usageInFlight = true
		go func() {
			snap := loadFastUsageSnapshot(ctx, aiHomeDir, 7, "", "", time.Now())
			select {
			case usageCh <- snap:
			case <-ctx.Done():
			}
		}()
	}

	requestRefresh := func() {
		if load == nil || refreshInFlight {
			return
		}
		refreshInFlight = true
		go func() {
			next, loadErr := load()
			var acts map[string]lsActivity
			if aiHomeDir != "" {
				acts = readLSActivity(aiHomeDir)
			}
			select {
			case refreshCh <- lsLoadResult{data: next, activities: acts, loadedData: true, ok: loadErr == nil && next != nil}:
			case <-ctx.Done():
			}
		}()
	}
	requestActivity := func() {
		if actInFlight || strings.TrimSpace(aiHomeDir) == "" {
			return
		}
		actInFlight = true
		go func() {
			acts := readLSActivity(aiHomeDir)
			select {
			case actCh <- acts:
			case <-ctx.Done():
			}
		}()
	}

	// 首帧先用只读索引立刻画出来，再后台补额度/凭据镜像、7 日真实用量波形与请求中活动。
	draw()
	if paintErr != nil {
		return true, paintErr
	}
	requestRefresh()
	requestActivity()
	requestUsage()

	// 40ms 周期支撑 300ms 入场缓动，静止后零字节输出。
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()
	animTick := time.NewTicker(lsTickInterval)
	defer animTick.Stop()
	refreshEvery := lsRefreshInterval
	if data.Source != nil {
		refreshEvery = 10 * time.Second
	}
	refreshTicker := time.NewTicker(refreshEvery)
	defer refreshTicker.Stop()
	actTicker := time.NewTicker(lsActivityInterval)
	defer actTicker.Stop()
	lastRotationStep := 0

	hasActiveAccount := func() bool {
		for _, activity := range model.activities {
			if activity.InFlight > 0 {
				return true
			}
		}
		return false
	}
	appendQuery := func(text string) {
		text = lsCleanLine(text)
		if text == "" {
			return
		}
		runes := []rune(model.query + text)
		if len(runes) > lsMaxQueryRunes {
			runes = runes[:lsMaxQueryRunes]
		}
		model.query = string(runes)
		model.offset = 0
	}

	for {
		select {
		case <-ctx.Done():
			return true, paintErr
		case <-terminal.signals:
			return true, errTerminalInputClosed
		case res := <-refreshCh:
			refreshInFlight = false
			model.syncing = false
			model.loadFailed = !res.ok
			if res.ok && res.data != nil {
				model.data = res.data
				model.loadedAt = time.Now()
			}
			if res.activities != nil {
				model.activities = res.activities
			}
			draw()
		case acts := <-actCh:
			actInFlight = false
			if acts != nil {
				model.activities = acts
			}
			draw()
		case snap := <-usageCh:
			usageInFlight = false
			model.usageLoaded = true
			if len(snap.ByAccount) > 0 {
				model.usageByAccount = snap.ByAccount
			}
			if len(snap.DailyTotal) > 0 {
				model.usageDays7 = snap.DailyTotal
				if snap.TotalFresh > 0 {
					model.usageWeekLabel = formatTokenCount(snap.TotalFresh) + " 新 · " + formatTokenCount(snap.TotalCache) + " 缓存"
				} else if snap.TotalTokens > 0 {
					model.usageWeekLabel = formatTokenCount(snap.TotalTokens) + " tokens · 7天"
				}
			}
			model.growStart = time.Now()
			draw()
		case msg := <-copyCh:
			model.toast = msg
			model.toastTone = ofGood
			model.toastUntil = time.Now().Add(3 * time.Second)
			draw()
		case res := <-detailActCh:
			model.detailBusy = false
			model.detailBusyLabel = ""
			model.detailConfirmAction = ""
			model.toast = res.msg
			model.toastTone = res.tone
			model.toastUntil = time.Now().Add(4 * time.Second)
			if res.reload {
				model.syncing = true
				requestRefresh()
				requestUsage()
			}
			draw()
		case ev, open := <-inputCh:
			if !open || ev.err != nil {
				return true, errTerminalInputClosed
			}
			if ev.pasted {
				if model.finder != nil && model.finder.open {
					model.finder.appendPaste(ev.text)
					draw()
					continue
				}
				// 括号粘贴只在筛选输入态进搜索词；非输入态整体忽略，绝不触发 q 等快捷键。
				if model.editing {
					appendQuery(ev.text)
					draw()
				}
				continue
			}
			if ev.mouse != nil {
				synth := model.handleMouse(*ev.mouse, width, height)
				if model.returnRequested {
					return true, paintErr
				}
				if synth == "nav-jump" && model.jumpTarget != nil {
					return true, lsNavJumpError{req: *model.jumpTarget}
				}
				if synth == "" {
					draw()
					continue
				}
				ev.key = synth
			}
			if ev.key == "" {
				continue
			}
			if ev.key == "ctrl-c" {
				return true, lsExitCode(130)
			}
			if model.finder != nil && model.finder.open {
				if chosen, closed := model.finder.handleKey(ev.key); closed {
					if chosen != nil {
						if chosen.Req.View == ofViewAccounts && chosen.Req.Server == "" {
							model.provider = chosen.Req.Provider
							if chosen.Req.AccountRef != "" {
								model.selectedKey = chosen.Req.Provider + ":" + chosen.Req.AccountRef
							}
							model.detail = false
							model.offset = 0
						} else {
							req := chosen.Req
							model.jumpTarget = &req
							return true, lsNavJumpError{req: req}
						}
					}
				}
				draw()
				continue
			}
			switch ev.key {
			case "ctrl-k":
				p := newPickerPalette()
				items := lsBuildFinderItems(p, model)
				model.finder = newOFFinder(items)
				model.editing = false
				model.help = false
			case "enter":
				if model.editing {
					model.editing = false
				} else if model.help {
					model.help = false
				} else {
					model.detail = !model.detail
					model.detailConfirmAction = ""
					model.offset = 0
				}
			case "esc":
				switch {
				case model.detail && model.detailConfirmAction != "":
					model.detailConfirmAction = ""
					model.toast = "已取消操作"
					model.toastTone = ofDim
					model.toastUntil = time.Now().Add(2 * time.Second)
				case model.detail:
					model.detail = false
					model.detailConfirmAction = ""
					model.offset = 0
				case model.help:
					model.help = false
				case model.editing:
					model.editing = false
					model.query = ""
					model.offset = 0
				case model.query != "":
					model.query = ""
					model.offset = 0
				default:
					draw()
					return true, paintErr
				}
			case "q", "Q":
				if model.editing {
					appendQuery(ev.key)
				} else {
					draw()
					return true, paintErr
				}
			case "/":
				if model.editing {
					appendQuery("/")
				} else {
					model.help = false
					model.detail = false
					model.editing = true
				}
			case "?":
				if model.editing {
					appendQuery("?")
				} else {
					model.help = !model.help
					model.detail = false
					model.offset = 0
				}
			case "v", "V":
				if model.editing {
					appendQuery(ev.key)
				} else if !model.detail && !model.help {
					model.tableMode = !model.tableMode
					model.offset = 0
					model.cardPage = 0
					model.freeScroll = false
					model.growStart = time.Now()
				}
			case "!":
				if model.editing {
					appendQuery("!")
				} else if !model.help && model.activeAlertKey != "" {
					model.jumpToAlert(model.activeAlertKey)
				}
			case ",", "<":
				if model.editing {
					appendQuery(ev.key)
				} else if !model.detail && !model.help {
					alerts := lsCollectAlerts(model, time.Now())
					if len(alerts) > 0 {
						model.alertIdx = (model.alertIdx - 1 + len(alerts)) % len(alerts)
						model.alertPausedAt = time.Now()
					}
				}
			case ".", ">":
				if model.editing {
					appendQuery(ev.key)
				} else if !model.detail && !model.help {
					alerts := lsCollectAlerts(model, time.Now())
					if len(alerts) > 0 {
						model.alertIdx = (model.alertIdx + 1) % len(alerts)
						model.alertPausedAt = time.Now()
					}
				}
			case "detail-refresh-usage":
				if acc := model.selectedAccount(model.flatAccounts()); acc != nil {
					if model.data != nil && model.data.Source != nil {
						model.syncing = true
						requestRefresh()
						model.toast = "正在重读远端额度缓存…"
						model.toastTone = ofPink
						model.toastUntil = time.Now().Add(3 * time.Second)
					} else if !model.detailBusy {
						model.detailBusy = true
						model.detailBusyLabel = "刷新上游额度…"
						targetAcc := acc
						go func() {
							res := lsExecuteDetailManagementAction(ctx, runtime, targetAcc, "detail-refresh-usage")
							select {
							case detailActCh <- res:
							case <-ctx.Done():
							}
						}()
					}
				}
			case "d", "detail-set-default":
				if ev.key == "d" && model.editing {
					appendQuery("d")
				} else if model.detail {
					if acc := model.selectedAccount(model.flatAccounts()); acc != nil {
						switch {
						case model.data != nil && model.data.Source != nil:
							model.toast = "远端只读模式，不支持修改默认账号"
							model.toastTone = ofWarn
							model.toastUntil = time.Now().Add(3 * time.Second)
						case acc.Account.IsDefault:
							model.toast = "当前已是该 Provider 默认账号"
							model.toastTone = ofDim
							model.toastUntil = time.Now().Add(2 * time.Second)
						case !model.detailBusy:
							model.detailBusy = true
							model.detailBusyLabel = "设置默认账号…"
							targetAcc := acc
							go func() {
								res := lsExecuteDetailManagementAction(ctx, runtime, targetAcc, "detail-set-default")
								select {
								case detailActCh <- res:
								case <-ctx.Done():
								}
							}()
						}
					}
				}
			case "e", "detail-toggle-enabled":
				if ev.key == "e" && model.editing {
					appendQuery("e")
				} else if model.detail {
					if acc := model.selectedAccount(model.flatAccounts()); acc != nil {
						if model.data != nil && model.data.Source != nil {
							model.toast = "远端只读模式，不支持启停账号"
							model.toastTone = ofWarn
							model.toastUntil = time.Now().Add(3 * time.Second)
						} else if !model.detailBusy {
							now := time.Now()
							if model.detailConfirmAction == "toggle" && now.Before(model.detailConfirmUntil) {
								model.detailConfirmAction = ""
								model.detailBusy = true
								model.detailBusyLabel = "更新启停状态…"
								targetAcc := acc
								go func() {
									res := lsExecuteDetailManagementAction(ctx, runtime, targetAcc, "detail-toggle-enabled")
									select {
									case detailActCh <- res:
									case <-ctx.Done():
									}
								}()
							} else {
								model.detailConfirmAction = "toggle"
								model.detailConfirmUntil = now.Add(5 * time.Second)
							}
						}
					}
				}
			case "u", "detail-open-usage":
				if ev.key == "u" && model.editing {
					appendQuery("u")
				} else if model.detail {
					if acc := model.selectedAccount(model.flatAccounts()); acc != nil {
						return true, lsNavJumpError{req: ofNavRequest{View: ofViewUsage, Provider: acc.Account.Provider}}
					}
				}
			case "detail-open-models":
				if acc := model.selectedAccount(model.flatAccounts()); acc != nil {
					return true, lsNavJumpError{req: ofNavRequest{View: ofViewModels, Provider: acc.Account.Provider}}
				}
			case "c", "detail-copy-cmd":
				if ev.key == "c" && model.editing {
					appendQuery("c")
				} else if model.detail {
					if acc := model.selectedAccount(model.flatAccounts()); acc != nil {
						cmdText := lsDetailCopyCommand(acc)
						go func(text string) {
							msg := "已复制命令 " + text
							if err := copyTerminalText(ctx, text); err != nil {
								msg = "复制失败"
							}
							select {
							case copyCh <- msg:
							case <-ctx.Done():
							}
						}(cmdText)
					}
				}
			case "y", "Y", "detail-copy-ref":
				if ev.key != "detail-copy-ref" && model.editing {
					appendQuery(ev.key)
				} else if acc := model.selectedAccount(model.flatAccounts()); acc != nil {
					ref := acc.Account.Provider + " " + strconv.FormatInt(acc.Account.CLIAccountID, 10)
					if model.detail {
						ref = lsDetailCopyRef(acc)
					}
					go func(text string) {
						msg := "已复制 " + text
						if err := copyTerminalText(ctx, text); err != nil {
							msg = "复制失败"
						}
						select {
						case copyCh <- msg:
						case <-ctx.Done():
						}
					}(ref)
				}
			case "backspace":
				if model.editing && model.query != "" {
					_, size := utf8.DecodeLastRuneInString(model.query)
					if size <= 0 {
						size = 1
					}
					model.query = model.query[:len(model.query)-size]
				}
			case "ctrl-u":
				model.query = ""
				model.offset = 0
			case "up", "k":
				if ev.key == "k" && model.editing {
					appendQuery(ev.key)
				} else if model.detail || model.help {
					model.offset--
				} else {
					step := 1
					if !model.tableMode && model.gridCols == 2 {
						step = 2
					}
					model.moveSelection(-step)
				}
			case "down", "j":
				if ev.key == "j" && model.editing {
					appendQuery(ev.key)
				} else if model.detail || model.help {
					model.offset++
				} else {
					step := 1
					if !model.tableMode && model.gridCols == 2 {
						step = 2
					}
					model.moveSelection(step)
				}
			case "left":
				if !model.editing {
					if model.detail {
						model.moveSelection(-1)
						model.detailConfirmAction = ""
						model.offset = 0
					} else if !model.tableMode && model.gridCols == 2 {
						model.moveSelection(-1)
					} else {
						model.freeScroll = true
						model.offset = maxInt(0, model.offset-maxInt(1, model.pageSize))
					}
				}
			case "h":
				if model.editing {
					appendQuery(ev.key)
				} else if !model.detail && !model.help {
					return true, lsNavJumpError{req: ofNavRequest{View: ofViewHome}}
				} else if model.detail {
					model.detail = false
					model.offset = 0
				}
			case "w":
				if model.editing {
					appendQuery(ev.key)
				} else if !model.detail && !model.help {
					return true, lsNavJumpError{req: ofNavRequest{View: ofViewSessions}}
				}
			case "s":
				if model.editing {
					appendQuery(ev.key)
				} else if !model.detail && !model.help {
					return true, lsNavJumpError{req: ofNavRequest{View: ofViewUsage}}
				}
			case "m":
				if model.editing {
					appendQuery(ev.key)
				} else if model.detail {
					if acc := model.selectedAccount(model.flatAccounts()); acc != nil {
						return true, lsNavJumpError{req: ofNavRequest{View: ofViewModels, Provider: acc.Account.Provider}}
					}
				} else if !model.help {
					return true, lsNavJumpError{req: ofNavRequest{View: ofViewModels}}
				}
			case "p":
				if model.editing {
					appendQuery(ev.key)
				} else if !model.detail && !model.help {
					return true, lsNavJumpError{req: ofNavRequest{View: ofViewApps}}
				}
			case "g":
				if model.editing {
					appendQuery(ev.key)
				} else if !model.detail && !model.help {
					return true, lsNavJumpError{req: ofNavRequest{View: ofViewCommand, Args: []string{"proxy", "pool"}}}
				}
			case "D":
				if model.editing {
					appendQuery(ev.key)
				} else if !model.detail && !model.help {
					return true, lsNavJumpError{req: ofNavRequest{View: ofViewDoctor}}
				}
			case "right", "l":
				if ev.key == "l" && model.editing {
					appendQuery(ev.key)
				} else if !model.editing {
					if model.detail && ev.key == "right" {
						model.moveSelection(1)
						model.detailConfirmAction = ""
						model.offset = 0
					} else if !model.tableMode && model.gridCols == 2 {
						model.moveSelection(1)
					} else {
						model.freeScroll = true
						model.offset = minInt(maxInt(0, model.scrollTotal-model.pageSize), model.offset+maxInt(1, model.pageSize))
					}
				}
			case "pgup", "[":
				if ev.key == "[" && model.editing {
					appendQuery(ev.key)
				} else if model.detail || model.help {
					model.freeScroll = true
					model.offset = maxInt(0, model.offset-maxInt(1, model.pageSize))
				} else if !model.tableMode && len(model.cardPages) > 0 {
					model.stepCardPage(-1)
				} else {
					model.freeScroll = true
					model.offset = maxInt(0, model.offset-maxInt(1, model.pageSize))
				}
			case "pgdown", "]":
				if ev.key == "]" && model.editing {
					appendQuery(ev.key)
				} else if model.detail || model.help {
					model.freeScroll = true
					model.offset = minInt(maxInt(0, model.scrollTotal-model.pageSize), model.offset+maxInt(1, model.pageSize))
				} else if !model.tableMode && len(model.cardPages) > 0 {
					model.stepCardPage(1)
				} else {
					model.freeScroll = true
					model.offset = minInt(maxInt(0, model.scrollTotal-model.pageSize), model.offset+maxInt(1, model.pageSize))
				}
			case "home":
				model.freeScroll = false
				if model.detail || model.help {
					model.offset = 0
				} else if flat := model.flatAccounts(); len(flat) > 0 {
					model.selectedKey = lsAccountKey(flat[0])
					model.cardPage = 0
					model.offset = 0
				}
			case "end":
				model.freeScroll = false
				if model.detail || model.help {
					model.offset = model.scrollTotal
				} else if flat := model.flatAccounts(); len(flat) > 0 {
					model.selectedKey = lsAccountKey(flat[len(flat)-1])
					if len(model.cardPages) > 0 {
						model.cardPage = len(model.cardPages) - 1
					}
				}
			case "r":
				if !model.editing {
					if model.detail && (model.data == nil || model.data.Source == nil) {
						if acc := model.selectedAccount(model.flatAccounts()); acc != nil && !model.detailBusy {
							model.detailBusy = true
							model.detailBusyLabel = "刷新上游额度…"
							targetAcc := acc
							go func() {
								res := lsExecuteDetailManagementAction(ctx, runtime, targetAcc, "detail-refresh-usage")
								select {
								case detailActCh <- res:
								case <-ctx.Done():
								}
							}()
						}
					} else {
						model.syncing = true
						requestRefresh()
						requestUsage()
					}
				}
			case "tab", "shift-tab":
				if !model.editing {
					delta := 1
					if ev.key == "shift-tab" {
						delta = -1
					}
					model.changeTab(delta)
				}
			case "other":
			default:
				if model.editing && len([]rune(ev.key)) == 1 {
					appendQuery(ev.key)
				}
			}
			draw()
		case <-ticker.C:
			newWidth, newHeight := terminalSize(runtime.stdout)
			if newWidth != width || newHeight != height {
				width, height = newWidth, newHeight
				draw()
				continue
			}
			if _, growing := ofGrowFactor(model.growStart, time.Now()); growing {
				draw()
				continue
			}
			if model.toast != "" && !time.Now().Before(model.toastUntil) {
				model.toast = ""
				draw()
			}
		case <-animTick.C:
			needDraw := false
			if terminalMotionEnabled() && (hasActiveAccount() || model.syncing || model.detailBusy) {
				model.animFrame++
				needDraw = true
			}
			if model.detailConfirmAction != "" && !time.Now().Before(model.detailConfirmUntil) {
				model.detailConfirmAction = ""
				needDraw = true
			}
			step := int(time.Since(model.rotationStart) / lsRotationStep)
			if step != lastRotationStep {
				lastRotationStep = step
				needDraw = true
			}
			alertStep := int(time.Since(model.rotationStart) / lsAlertRotateInterval)
			if alertStep != lastAlertStep {
				lastAlertStep = alertStep
				if !model.detail && !model.help && !model.editing && (model.finder == nil || !model.finder.open) && time.Since(model.alertPausedAt) >= 5*time.Second {
					if alerts := lsCollectAlerts(model, time.Now()); len(alerts) > 1 {
						model.alertIdx = (model.alertIdx + 1) % len(alerts)
						needDraw = true
					}
				}
			}
			if needDraw {
				draw()
			}
		case <-refreshTicker.C:
			model.syncing = true
			requestRefresh()
			draw()
		case <-actTicker.C:
			requestActivity()
		}
	}
}

// lsNavJumpError 携带从 Ctrl+K 全局查找触发的跨视图跳转请求。
type lsNavJumpError struct{ req ofNavRequest }

func (e lsNavJumpError) Error() string { return "" }

func lsBuildFinderItems(p pickerPalette, m *lsScreenModel) []ofFinderItem {
	snap := ofSidebarSummary{}
	for _, a := range lsBaseAccounts(m.data) {
		snap.AccountsTotal++
		if b := lsStatusBucket(a, lsAccountActivity(a, m.activities)); b == "ok" || b == "active" {
			snap.AccountsOK++
		}
		w := lsWindowsOf(a)
		worst := w.long
		if w.short != nil && (worst == nil || *w.short < *worst) {
			worst = w.short
		}
		snap.Accounts = append(snap.Accounts, ofSidebarAccountItem{
			Provider:   a.Account.Provider,
			Label:      fmt.Sprintf("#%d %s", a.Account.CLIAccountID, lsCleanLine(a.Account.Email)),
			AccountRef: a.Account.AccountRef,
			RemainPct:  worst,
		})
	}
	return buildDefaultFinderItems(p, snap, nil)
}
