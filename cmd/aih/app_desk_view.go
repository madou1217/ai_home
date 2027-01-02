package main

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/applaunch"
	"github.com/madou1217/ai_home/internal/runtime/appsessions"
	"github.com/madou1217/ai_home/internal/runtime/proxyregion"
)

func renderAppDesk(output io.Writer, state *appDeskState) {
	p := newPickerPalette()
	state.navHits = nil
	width, height := terminalSize(output)
	if width < 24 || height < 10 {
		state.rowStart, state.pageSize = 0, 0
		_ = state.screen.Draw([]string{ofCut("窗口过小，请放大 · q 退出", width-1)}, width, height)
		return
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
	if state.loading {
		proxyStat = ofStat{dot: ofPink, words: "同步中"}
	}
	stats := []ofStat{{dot: ofGood, words: fmt.Sprintf("%d 运行中", live)}, proxyStat}
	navLine, navHits := ofRenderNavDock(p, ofViewApps, "", s.avail, 3, 2)
	state.navHits = navHits
	lines := []string{
		s.row(ofTopBar(p, s.avail, "应用看台", stats)),
		s.row(navLine),
	}

	leadRight := ofDimText(p, "本机代理未运行")
	if state.proxyErr == "" && state.proxy.Running {
		exit := terminalRegionLabel(strings.TrimSpace(state.proxy.LeaseName))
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
		s.row(appDeskTabs(p, state, s.avail)),
	)

	splitDetail := state.detail && s.avail >= 104 && state.current() != nil
	listOuterW := s.avail
	detailOuterW := 0
	if state.finder != nil && state.finder.open {
		for _, l := range state.finder.render(p, s.avail, maxInt(10, height-len(lines)-2), len(lines)+1) {
			lines = append(lines, s.row(l))
		}
	} else if splitDetail {
		detailOuterW = minInt(46, maxInt(36, s.avail*2/5))
		listOuterW = s.avail - detailOuterW - ofCardGap
	}
	cardInner := maxInt(16, listOuterW-4)
	cardLines := make([]string, 0, len(state.instances)+2)
	cardTone := ofToneDim
	if len(state.instances) == 0 {
		message := "还没有通过 aih app 启动的实例。"
		if state.loading {
			message = "正在读取本机实例…"
		}
		cardLines = append(cardLines,
			ofDimText(p, message),
			ofDimText(p, "试试：")+ofInk(p, "aih app \"Google Chrome\" --proxy", ofPink),
		)
	} else {
		// Reserve stable header/footer space and detail rows before paging.
		room := maxInt(1, height-11)
		if state.detail && !splitDetail {
			room = maxInt(1, room-10)
		}
		state.pageSize = room
		if state.selected < state.offset {
			state.offset = state.selected
		}
		if state.selected >= state.offset+room {
			state.offset = state.selected - room + 1
		}
		state.offset = maxInt(0, minInt(state.offset, maxInt(0, len(state.instances)-room)))
		state.rowStart = len(lines) + 2
		for index := state.offset; index < minInt(len(state.instances), state.offset+room); index++ {
			instance := state.instances[index]
			if instance.Proxied && instance.ProxyHealth == "down" {
				cardTone = ofToneWarn
			}
			cardLines = append(cardLines, renderOFInstanceLine(p, instance, index == state.selected, state.marked[instance.ID], cardInner))
		}
	}
	cardTitle := fmt.Sprintf("实例, %d", len(state.instances))
	if len(state.instances) > state.pageSize && state.pageSize > 0 {
		cardTitle += fmt.Sprintf(" · %d-%d", state.offset+1, minInt(len(state.instances), state.offset+state.pageSize))
	}
	if live > 0 {
		cardTitle = fmt.Sprintf("运行中 %d · 实例 %d", live, len(state.instances))
		if state.pageSize > 0 && len(state.instances) > state.pageSize {
			cardTitle += fmt.Sprintf(" · %d-%d", state.offset+1, minInt(len(state.instances), state.offset+state.pageSize))
		}
	}

	buildDetailLines := func(dw int) []string {
		current := state.current()
		if current == nil {
			return nil
		}
		var detailLines []string
		if strings.TrimSpace(current.Path) != "" {
			detailLines = append(detailLines, ofDimText(p, "路径  ")+ofCut(ofTildePath(current.Path), maxInt(8, dw-6)))
		}
		if current.ProfileDir != "" {
			detailLines = append(detailLines, ofDimText(p, "配置  ")+ofCut(ofTildePath(current.ProfileDir), maxInt(8, dw-6)))
		}
		if current.Proxied {
			proxyLine := sanitizeProxyURL(current.ProxyURL)
			if mode := strings.TrimSpace(current.ProxyMode); mode != "" {
				proxyLine += " (" + mode + ")"
			}
			detailLines = append(detailLines, ofDimText(p, "代理  ")+ofCut(proxyLine, maxInt(8, dw-6)))
			if current.ProxyRegion != "" {
				detailLines = append(detailLines, ofDimText(p, "地区  ")+strings.ToUpper(current.ProxyCountry)+" "+current.ProxyRegion)
			}
			switch current.ProxyHealth {
			case "down":
				detailLines = append(detailLines, ofInk(p, "⚠ 代理已断开  "+current.ProxyHealthDetail, ofWarn))
			case "ok":
				detailLines = append(detailLines, ofInk(p, "● 代理端口可达", ofGood))
			}
		}
		detailLines = append(detailLines, ofDimText(p, "启动  ")+time.UnixMilli(current.StartedAtMs).Format("2006-01-02 15:04:05"))
		if current.ExitedAtMs > 0 {
			detailLines = append(detailLines, ofDimText(p, "结束  ")+time.UnixMilli(current.ExitedAtMs).Format("2006-01-02 15:04:05"))
		}
		detailLines = append(detailLines, ofDimText(p, "ID    ")+ofCut(current.ID, maxInt(8, dw-6)))
		if current.Adopted {
			detailLines = append(detailLines, ofDimText(p, "模式  复用已有实例（单实例应用）"))
		}
		return detailLines
	}

	if state.finder != nil && state.finder.open {
		for _, l := range state.finder.render(p, s.avail, maxInt(10, height-len(lines)-2), len(lines)+1) {
			lines = append(lines, s.row(l))
		}
	} else if splitDetail {
		detailLines := buildDetailLines(maxInt(12, detailOuterW-4))
		maxH := maxInt(len(cardLines), len(detailLines))
		for len(cardLines) < maxH {
			cardLines = append(cardLines, "")
		}
		for len(detailLines) < maxH {
			detailLines = append(detailLines, "")
		}
		lc := ofCard(p, cardTitle, cardLines, listOuterW, cardTone)
		dc := ofCard(p, "详情 · d 收起", detailLines, detailOuterW, ofTonePink)
		gap := strings.Repeat(" ", ofCardGap)
		for i := range lc {
			lines = append(lines, s.row(ofPad(lc[i], listOuterW)+gap+ofPad(dc[i], detailOuterW)))
		}
	} else {
		for _, l := range ofCard(p, cardTitle, cardLines, s.avail, cardTone) {
			lines = append(lines, s.row(l))
		}
		if state.detail {
			if detailLines := buildDetailLines(maxInt(16, s.avail-4)); len(detailLines) > 0 {
				lines = append(lines, s.row(""))
				for _, l := range ofCard(p, "详情 · d 收起", detailLines, s.avail, ofTonePink) {
					lines = append(lines, s.row(l))
				}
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
		{"Tab", "视图"}, {"↑↓", "选择"}, {"←→", "翻页"}, {"space", "标记"}, {"d", "详情"},
		{"r", "续约"}, {"x", "结束"}, {"X", "全结束"}, {"q", "退出"},
	}
	if height > 0 {
		for len(lines) < height-2 {
			lines = append(lines, "")
		}
	}
	lines = append(lines, s.row(""), s.row(ofFoot(p, keys, time.Now().Format("15:04"), s.avail)))
	if height > 0 && len(lines) > height {
		foot := lines[len(lines)-1]
		lines = append(lines[:height-1], foot)
	}
	_ = state.screen.Draw(lines, width, height)
}

func renderOFInstanceLine(p pickerPalette, instance appsessions.Instance, selected, marked bool, width int) string {
	gutter := ofCursor(p, selected)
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
				proxyText += " · " + strings.ToUpper(instance.ProxyCountry)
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
	status := map[string]string{appsessions.StatusRunning: "运行中", appsessions.StatusStarting: "启动中", appsessions.StatusExited: "已结束"}[instance.Status]
	if status == "" {
		status = instance.Status
	}
	right := ofPad(ofInk(p, status, stateRGB), 8) + ofLeft(ofDimText(p, uptime), 9)
	lead := gutter + mark + " " + ofInk(p, dot, dotRGB) + " "
	nameWidth := maxInt(6, width-6-19)
	left := lead + ofPad(ofBold(p, ofCut(instance.Name, nameWidth-1)), nameWidth)
	if width >= 76 {
		nameWidth = maxInt(10, width-6-14-24-19)
		left = lead + ofPad(ofBold(p, ofCut(instance.Name, nameWidth-1)), nameWidth) + ofPad(ofDimText(p, ofCut(pid, 12)), 14) + ofPad(ofInk(p, ofCut(proxyText, 22), proxyRGB), 24)
	} else if width >= 56 {
		nameWidth = maxInt(10, width-6-18-19)
		left = lead + ofPad(ofBold(p, ofCut(instance.Name, nameWidth-1)), nameWidth) + ofPad(ofInk(p, ofCut(proxyText, 16), proxyRGB), 18)
	}

	return ofPick(selected, ofEnds(left, right, width))
}
