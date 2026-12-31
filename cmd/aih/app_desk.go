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
	"time"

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
	proxy        proxycontrol.Status
	proxyErr     string

	selected int
	marked   map[string]bool
	detail   bool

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
	interactive := !plain && ok && term.IsTerminal(int(file.Fd()))
	state := &appDeskState{marked: map[string]bool{}}
	state.refresh(ctx, store, aiHome)
	if !interactive {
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
	if len(state.instances) == 0 {
		state.selected = 0
		return
	}
	if state.selected >= len(state.instances) {
		state.selected = len(state.instances) - 1
	}
	if state.selected < 0 {
		state.selected = 0
	}
}

func (state *appDeskState) move(delta int) {
	if len(state.instances) == 0 {
		return
	}
	next := state.selected + delta
	if next < 0 {
		next = 0
	}
	if next >= len(state.instances) {
		next = len(state.instances) - 1
	}
	state.selected = next
}

func (state *appDeskState) current() *appsessions.Instance {
	if state.selected < 0 || state.selected >= len(state.instances) {
		return nil
	}
	return &state.instances[state.selected]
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
	restore := func() {
		_ = term.Restore(int(file.Fd()), previous)
		_, _ = io.WriteString(runtime.stdout, "\x1b[?2004l"+ansiShow+ansiAltOff)
	}
	defer restore()
	bg, bgOK, _ := queryTerminalBackground(file, runtime.stdout)
	setPickerTerminalBackground(bg, bgOK)
	_, _ = io.WriteString(runtime.stdout, ansiAltOn+"\x1b[?2004h"+ansiHide+ansiClear)

	// 复用流式按键解码与括号粘贴隔离：修掉 8 字节分包导致的方向键误判退出、连键丢弃，
	// 并防止粘贴文本里的 x/y/q 被当成破坏性快捷键。
	inputCh, stopInput := startPickerInput(file)
	defer stopInput()

	results := make(chan deskActionResult, 4)
	frameTicker := time.NewTicker(120 * time.Millisecond)
	defer frameTicker.Stop()
	refreshTicker := time.NewTicker(1 * time.Second)
	defer refreshTicker.Stop()

	render := func() {
		renderAppDesk(runtime.stdout, state)
	}
	render()

	for {
		select {
		case <-ctx.Done():
			return nil
		case result := <-results:
			state.busy = ""
			switch result.kind {
			case "renew":
				if result.err != nil {
					state.flash("续约失败: "+result.err.Error(), ansiRed)
				} else {
					name := result.status.LeaseName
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
			state.refresh(ctx, store, aiHome)
			render()
		case <-frameTicker.C:
			state.frame++
			render()
		case <-refreshTicker.C:
			state.refresh(ctx, store, aiHome)
			render()
		case ev, open := <-inputCh:
			if !open {
				return nil
			}
			if ev.err != nil {
				return ev.err
			}
			if ev.pasted {
				if state.confirmAll {
					state.confirmAll = false
					state.flash("已取消全部结束（粘贴输入已忽略）", ansiAmber)
				} else {
					state.flash("粘贴内容已忽略（防止误触快捷键）", ansiAmber)
				}
				render()
				continue
			}
			key := ev.key
			if key == "" {
				continue
			}
			if state.confirmAll {
				state.confirmAll = false
				if key == "y" {
					ids := make([]string, 0, len(state.instances))
					for _, instance := range state.instances {
						if instance.Live {
							ids = append(ids, instance.ID)
						}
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
				continue
			}
			switch key {
			case "q", "esc", "ctrl-c":
				return nil
			case "up", "k":
				state.move(-1)
			case "down", "j":
				state.move(1)
			case " ":
				if current := state.current(); current != nil {
					if state.marked[current.ID] {
						delete(state.marked, current.ID)
					} else {
						state.marked[current.ID] = true
					}
				}
			case "d":
				state.detail = !state.detail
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

func renderAppDesk(output io.Writer, state *appDeskState) {
	p := newPickerPalette()
	width := 100
	height := 30
	if file, ok := output.(*os.File); ok {
		if cols, rows, err := term.GetSize(int(file.Fd())); err == nil {
			if cols > 0 {
				width = cols
			}
			if rows > 0 {
				height = rows
			}
		}
	}
	if width < 48 {
		width = 48
	}
	if width > 132 {
		width = 132
	}
	s := newOFScreen(p, width)
	live := state.liveCount()
	proxyStat := ofStat{dot: ofDim, words: "代理未运行"}
	switch {
	case state.proxyErr != "":
	case state.proxy.Running && state.proxy.LeaseActive:
		proxyStat = ofStat{dot: ofGood, words: "租约活跃"}
	case state.proxy.Running:
		proxyStat = ofStat{dot: ofWarn, words: "重连中", hot: true}
	}
	stats := []ofStat{{dot: ofGood, words: fmt.Sprintf("%d 运行中", live)}, proxyStat}
	lines := []string{
		s.row(ofTopBar(p, s.avail, "应用看台", stats)),
		s.row(""),
	}

	leadRight := ofDimText(p, "本机代理未运行")
	if state.proxyErr == "" && state.proxy.Running {
		exit := strings.TrimSpace(state.proxy.LeaseName)
		if exit == "" {
			exit = "—"
		}
		if state.proxy.Region != "" {
			exit += " · " + state.proxy.Region
		}
		recovery := "重建"
		if state.proxy.InPlace {
			recovery = "原地"
		}
		tone := ofWarn
		if state.proxy.LeaseActive {
			tone = ofGood
		}
		leadRight = ofPill(p, exit+" · "+recovery, tone)
	}
	sub := "通过 aih app 启动的本机实例"
	if state.historyCount > 0 {
		sub += fmt.Sprintf(" · 历史 %d 条", state.historyCount)
	}
	lines = append(lines,
		s.row(ofEnds(ofBold(p, "应用看台"), leadRight, s.avail)),
		s.row(ofDimText(p, sub)),
		s.row(""),
	)

	cardInner := s.avail - 4
	cardLines := make([]string, 0, len(state.instances)+2)
	cardTone := ofToneDim
	if len(state.instances) == 0 {
		cardLines = append(cardLines,
			ofDimText(p, "还没有通过 aih app 启动的实例。"),
			ofDimText(p, "试试：")+ofInk(p, "aih app \"Google Chrome\" --proxy", ofPink),
		)
	} else {
		for index, instance := range state.instances {
			if instance.Proxied && instance.ProxyHealth == "down" {
				cardTone = ofToneWarn
			}
			cardLines = append(cardLines, renderOFInstanceLine(p, instance, index == state.selected, state.marked[instance.ID], cardInner))
		}
	}
	cardTitle := fmt.Sprintf("实例, %d", len(state.instances))
	if live > 0 {
		cardTitle = fmt.Sprintf("运行中, %d", live)
	}
	for _, l := range ofCard(p, cardTitle, cardLines, s.avail, cardTone) {
		lines = append(lines, s.row(l))
	}

	if state.detail {
		if current := state.current(); current != nil {
			lines = append(lines, s.row(""))
			detailLines := []string{
				ofDimText(p, "路径      ") + ofCut(ofTildePath(current.Path), maxInt(8, cardInner-10)),
			}
			if current.ProfileDir != "" {
				detailLines = append(detailLines, ofDimText(p, "配置      ")+ofCut(ofTildePath(current.ProfileDir), maxInt(8, cardInner-10)))
			}
			if current.Proxied {
				detailLines = append(detailLines, ofDimText(p, "代理      ")+ofCut(sanitizeProxyURL(current.ProxyURL)+" ("+current.ProxyMode+")", maxInt(8, cardInner-10)))
				if current.ProxyRegion != "" {
					detailLines = append(detailLines, ofDimText(p, "地区      ")+proxyregion.Flag(current.ProxyCountry)+" "+current.ProxyRegion)
				}
				switch current.ProxyHealth {
				case "down":
					detailLines = append(detailLines, ofInk(p, "⚠ 代理已断开  "+current.ProxyHealthDetail, ofWarn))
				case "ok":
					detailLines = append(detailLines, ofInk(p, "● 代理端口可达", ofGood))
				}
			}
			detailLines = append(detailLines, ofDimText(p, "启动      ")+time.UnixMilli(current.StartedAtMs).Format("2006-01-02 15:04:05"))
			if current.ExitedAtMs > 0 {
				detailLines = append(detailLines, ofDimText(p, "结束      ")+time.UnixMilli(current.ExitedAtMs).Format("2006-01-02 15:04:05"))
			}
			detailLines = append(detailLines, ofDimText(p, "ID        ")+current.ID)
			if current.Adopted {
				detailLines = append(detailLines, ofDimText(p, "模式      复用已有实例（单实例应用）"))
			}
			for _, l := range ofCard(p, "详情 · d 收起", detailLines, s.avail, ofTonePink) {
				lines = append(lines, s.row(l))
			}
		}
	}

	if state.busy != "" {
		label := map[string]string{"renew": "正在续约上游…", "kill": "正在结束进程…"}[state.busy]
		lines = append(lines, s.row(""), s.row(ofSpinner(p, state.frame)+" "+label+" "+ofDimText(p, fmt.Sprintf("(%dms)", time.Since(state.busyStart).Milliseconds()))))
	} else if state.toast != "" && time.Now().Before(state.toastUntil) {
		tone := ofGood
		switch state.toastTone {
		case ansiRed:
			tone = ofBad
		case ansiAmber:
			tone = ofWarn
		case ansiDim:
			tone = ofDim
		}
		lines = append(lines, s.row(""), s.row(ofPill(p, state.toast, tone)))
	}

	keys := []ofKey{
		{"↑↓", "选择"}, {"space", "标记"}, {"d", "详情"},
		{"r", "续约"}, {"x", "结束"}, {"X", "全结束"}, {"q", "退出"},
	}
	lines = append(lines, s.row(""), s.row(ofFoot(p, keys, time.Now().Format("15:04"), s.avail)))
	if height > 0 && len(lines) > height {
		foot := lines[len(lines)-1]
		lines = append(lines[:height-1], foot)
	}
	var b strings.Builder
	b.WriteString("\x1b[?2026h")
	for i, line := range lines {
		fmt.Fprintf(&b, "\x1b[%d;1H", i+1)
		b.WriteString(line)
		b.WriteString("\x1b[K")
	}
	if len(lines) < height {
		fmt.Fprintf(&b, "\x1b[%d;1H\x1b[J", len(lines)+1)
	}
	b.WriteString("\x1b[?2026l")
	_, _ = io.WriteString(output, b.String())
}

func renderOFInstanceLine(p pickerPalette, instance appsessions.Instance, selected, marked bool, width int) string {
	gutter := "  "
	if selected {
		gutter = ofInk(p, "> ", ofPink)
	}
	mark := " "
	if marked {
		mark = ofInk(p, "◆", ofPink)
	}
	dot, dotRGB := "○", ofDim
	switch instance.Status {
	case appsessions.StatusRunning:
		dot, dotRGB = "●", ofGood
	case appsessions.StatusStarting:
		dot, dotRGB = "◌", ofWarn
	}
	pid := "—"
	if len(instance.PIDs) > 0 {
		parts := make([]string, 0, len(instance.PIDs))
		for _, value := range instance.PIDs {
			parts = append(parts, fmt.Sprintf("%d", value))
		}
		pid = strings.Join(parts, ",")
	}
	proxyText := "直连"
	proxyRGB := ofDim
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
			proxyText = "⚠ " + proxyText
			proxyRGB = ofWarn
		} else {
			proxyRGB = ofText
		}
	}
	uptime := formatDeskDuration(time.Since(time.UnixMilli(instance.StartedAtMs)))
	if !instance.Live && instance.ExitedAtMs > 0 {
		uptime = "已退出 " + formatDeskDuration(time.UnixMilli(instance.ExitedAtMs).Sub(time.UnixMilli(instance.StartedAtMs)))
	}
	stateRGB := ofDim
	if instance.Status == appsessions.StatusRunning {
		stateRGB = ofGood
	}
	right := ofInk(p, instance.Status, stateRGB) + "  " + ofDimText(p, uptime)
	left := gutter + mark + " " + ofInk(p, dot, dotRGB) + " " + ofBold(p, ofCut(instance.Name, maxInt(10, width/3)))
	if width >= 66 {
		left += "  " + ofDimText(p, ofCut(pid, 12)) + "  " + ofInk(p, ofCut(proxyText, 24), proxyRGB)
	} else {
		left += "  " + ofInk(p, ofCut(proxyText, 16), proxyRGB)
	}
	return ofPick(selected, ofEnds(left, right, width))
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
