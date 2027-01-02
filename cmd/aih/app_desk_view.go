package main

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/applaunch"
	"github.com/madou1217/ai_home/internal/runtime/appsessions"
)

// app_desk_view.go：OpenFactory × 宋瓷美学下一代应用与代理遥测看台。
// 包含：4 格实时 KPI 瓦片（运行实例 / 代理通道 / 实时 RTT 延迟 / 实时吞吐流量）、
// 实时双层 Braille 网络流量波形与活跃出口车道条、整页不腰斩双栏卡片网格 + 紧致无空白表格（[ 卡片 ] 列表 v）、
// 每个代理实例明确展示真实出口节点名 + 协议 + 实时 RTT + 车道策略与上游域名 + 进程 CPU/内存/累计流量。

func renderAppDesk(output io.Writer, state *appDeskState) {
	p := newPickerPalette()
	state.navHits = nil
	state.actionHits = nil
	state.cardHits = nil
	state.rowHits = make(map[int]string)
	width, height := terminalSize(output)
	if width < 28 || height < 10 {
		state.rowStart, state.pageSize = 0, 0
		_ = state.screen.Draw([]string{ofCut("应用看台 · 请放大终端窗口 · q 退出", maxInt(1, width-1))}, width, height)
		return
	}
	s := newOFScreen(p, width)
	now := time.Now()
	grow, _ := ofGrowFactor(state.growStart, now)

	live := state.liveCount()
	proxiedTotal := state.proxiedCount()
	directTotal := maxInt(0, len(state.instances)-proxiedTotal)
	visible := state.visibleInstances()
	state.clampSelection()

	egressLbl, egressRTT, egressOK := formatResidentEgressLabel(state.proxy, state.pool)
	stats := []ofStat{
		{dot: ofGood, words: fmt.Sprintf("%d 运行中", live)},
		{dot: ofPink, words: fmt.Sprintf("%d 代理", proxiedTotal)},
	}
	if egressRTT > 0 {
		stats = append(stats, ofStat{dot: rttToneRGB(egressRTT, egressOK), words: fmt.Sprintf("%dms", egressRTT)})
	}
	if state.curRxBPS+state.curTxBPS > 1 {
		stats = append(stats, ofStat{dot: ofDeep, words: "↓" + formatNetRate(state.curRxBPS)})
	} else if state.traffic != nil && state.traffic.HasNet && (state.traffic.TotalIn+state.traffic.TotalOut > 0) {
		stats = append(stats, ofStat{dot: ofDeep, words: "↓" + formatNetBytes(state.traffic.TotalIn)})
	}

	navLine, navHits := ofRenderNavDock(p, ofViewApps, "", s.avail, 3, 2)
	state.navHits = navHits
	lines := []string{
		s.row(ofTopBar(p, s.avail, "应用看台", stats)),
		s.row(navLine),
	}

	// Row 3: 标题 + 可点击实时出口节点/延迟胶囊（点击直达 proxy pool）
	leadRight := ofDimText(p, "本机代理未运行 · 点击配置")
	if egressLbl != "" {
		pillText := "◎ " + egressLbl
		if state.pool.ActiveProtocol != "" && s.avail >= 96 {
			pillText += " · " + state.pool.ActiveProtocol
		}
		if egressRTT > 0 {
			pillText += fmt.Sprintf(" · %dms", egressRTT)
		} else if state.proxy.Running && state.proxy.InPlace {
			pillText += " · 原地"
		}
		tone := ofGood
		if !egressOK {
			tone = ofWarn
		} else if egressRTT >= 750 {
			tone = ofPink
		}
		leadRight = ofPill(p, ofCut(pillText, maxInt(16, s.avail/2)), tone)
	}
	if state.toast != "" && now.Before(state.toastUntil) {
		tone := ofGood
		switch state.toastTone {
		case ansiRed:
			tone = ofBad
		case ansiAmber:
			tone = ofWarn
		case ansiDim:
			tone = ofDim
		}
		leadRight = ofPill(p, "· "+ofCut(state.toast, maxInt(16, s.avail/2)), tone)
	} else if state.busy != "" {
		lbl := map[string]string{"renew": "续约上游中…", "kill": "结束进程中…"}[state.busy]
		leadRight = ofPill(p, ofSpinner(p, state.frame)+" "+lbl, ofPink)
	}
	if egressLbl != "" && state.busy == "" && !(state.toast != "" && now.Before(state.toastUntil)) {
		rw := ofSize(leadRight)
		state.actionHits = append(state.actionHits, terminalActionHit{
			x: 3 + s.avail - rw, y: 3, width: rw, action: "open-proxy-pool",
		})
	}
	lines = append(lines, s.row(ofEnds(ofBold(p, "应用与代理看台"), leadRight, s.avail)))

	// Row 4: 副标题 + 可点击 [ 卡片 ] 列表 v 切换
	sub := fmt.Sprintf("%d 运行中 · %d 走代理 · %d 直连", live, proxiedTotal, directTotal)
	if state.pool.NodeCount > 0 {
		sub += fmt.Sprintf(" · 代理池 %d/%d 可用", state.pool.HealthyNodes, state.pool.NodeCount)
	}
	if state.historyCount > 0 {
		sub += fmt.Sprintf(" · 历史 %d", state.historyCount)
	}
	useCards := !state.tableMode && s.avail >= 74 && !state.help && !state.detail && (state.finder == nil || !state.finder.open)
	modeSwitch := ""
	if !state.help && !state.detail && (state.finder == nil || !state.finder.open) && s.avail >= 74 {
		cBtn := ofDimText(p, " 卡片 ")
		lBtn := ofDimText(p, " 列表 ")
		if useCards {
			cBtn = ofPill(p, "卡片", ofPink)
		} else {
			lBtn = ofPill(p, "列表", ofPink)
		}
		modeSwitch = cBtn + " " + lBtn + " " + ofDimText(p, "v")
		totW := ofSize(modeSwitch)
		cW, lW := ofSize(cBtn), ofSize(lBtn)
		sx := 3 + s.avail - totW
		state.actionHits = append(state.actionHits,
			terminalActionHit{x: sx, y: 4, width: cW, action: "mode-cards"},
			terminalActionHit{x: sx + cW + 1, y: 4, width: lW + 2, action: "mode-table"},
		)
	}
	lines = append(lines, s.row(ofEnds(ofDimText(p, ofCut(sub, maxInt(16, s.avail-ofSize(modeSwitch)-2))), modeSwitch, s.avail)))

	// Row 5: 筛选 Tab / 搜索输入条
	tabLabels := []string{
		fmt.Sprintf("全部 %d", len(state.instances)),
		fmt.Sprintf("代理 %d", proxiedTotal),
		fmt.Sprintf("直连 %d", directTotal),
	}
	var tabRow string
	if state.editing {
		tabRow = ofEnds(ofInk(p, "❯ ", ofPink)+truncateInputTail(state.query, maxInt(6, s.avail-28))+ofInk(p, "▏", ofPink), ofDimText(p, "Enter 确认 · Esc 清空"), s.avail)
	} else {
		var parts []string
		tx := 3
		for i, lbl := range tabLabels {
			seg := ofDimText(p, " "+lbl+" ")
			if i == state.filterTab {
				seg = ofPill(p, lbl, ofPink)
			}
			sw := ofSize(seg)
			state.actionHits = append(state.actionHits, terminalActionHit{x: tx, y: 5, width: sw, action: fmt.Sprintf("tab-%d", i)})
			tx += sw + 2
			parts = append(parts, seg)
		}
		leftTabs := strings.Join(parts, "  ")
		if state.query != "" {
			leftTabs += "   " + ofDimText(p, "筛选 ") + ofBold(p, ofCut(state.query, 20))
		}
		rightHint := ofDimText(p, "Tab 筛选 · 双击/Enter 详情 · / 搜索")
		if s.avail < 86 {
			rightHint = ofDimText(p, "Tab 筛选 · / 搜索")
		}
		tabRow = ofEnds(leftTabs, rightHint, s.avail)
	}
	lines = append(lines, s.row(tabRow))

	// 全局查找 / 帮助 / 详情 / 主体遥测+实例区
	switch {
	case state.finder != nil && state.finder.open:
		lines = append(lines, s.row(""))
		for _, fl := range state.finder.render(p, s.avail, maxInt(10, height-len(lines)-2), len(lines)+1) {
			lines = append(lines, s.row(fl))
		}
	case state.help:
		lines = append(lines, s.row(""))
		for _, hl := range appDeskHelpCard(p, s.avail) {
			lines = append(lines, s.row(hl))
		}
	default:
		// 1. 4 格实时 KPI 瓦片（height >= 24 展示）
		if height >= 24 && !state.detail {
			lines = append(lines, s.row(""))
			for _, tl := range appDeskKPITiles(p, state, s.avail, live, proxiedTotal, directTotal, egressRTT, egressOK) {
				lines = append(lines, s.row(tl))
			}
		}

		// 2. 实时网络流量波形 & 活跃出口车道条（height >= 31 展示，100% 真实数据）
		if height >= 31 && !state.detail {
			for _, wl := range appDeskTrafficCard(p, state, s.avail, grow) {
				lines = append(lines, s.row(wl))
			}
		}

		lines = append(lines, s.row(""))
		bodyRoom := maxInt(6, height-len(lines)-2)

		switch {
		case state.detail:
			state.cardPages, state.cardTotalPages = nil, 0
			for _, dl := range appDeskDetailCard(p, state, state.current(), s.avail, bodyRoom) {
				lines = append(lines, s.row(dl))
			}
		case len(visible) == 0:
			state.cardPages, state.cardTotalPages = nil, 0
			msg := "还没有通过 aih app 启动的实例。"
			if state.loading {
				msg = ofSpinner(p, state.frame) + " 正在读取本机运行实例与出口代理遥测…"
			} else if state.query != "" {
				msg = fmt.Sprintf("没有匹配「%s」的实例 · Esc 清空筛选", truncateDisplay(state.query, 24))
			} else if state.filterTab == 1 {
				msg = "当前没有走代理的实例 · 按 Tab 切回全部"
			} else if state.filterTab == 2 {
				msg = "当前没有直连实例 · 按 Tab 切回全部"
			}
			emptyBody := []string{
				ofDimText(p, msg),
				ofDimText(p, "试试：") + ofInk(p, "aih app \"Google Chrome\" --proxy", ofPink) + "   " + ofDimText(p, "或按 g 查看代理池"),
			}
			for _, cl := range ofCard(p, "运行实例", emptyBody, s.avail, ofToneDim) {
				lines = append(lines, s.row(cl))
			}
		case useCards:
			bodyYStart := len(lines) + 1
			cardRows, hits, cols, pages, activePage := appDeskRenderCardsPaged(p, state, visible, s.avail, bodyRoom, bodyYStart, grow)
			state.cardHits = hits
			state.gridCols = cols
			state.cardPages = pages
			state.cardPage = activePage
			state.cardTotalPages = len(pages)
			for _, cr := range cardRows {
				lines = append(lines, s.row(cr))
			}
		default:
			state.cardPages, state.cardTotalPages = nil, 0
			state.gridCols = 1
			bodyYStart := len(lines) + 1
			tblRows := appDeskRenderTable(p, state, visible, s.avail, bodyRoom, bodyYStart)
			for _, tr := range tblRows {
				lines = append(lines, s.row(tr))
			}
		}
	}

	// 底栏：可点击键位栏 + 可点击翻页器 ‹ 1/3 ›
	actions := []terminalAction{
		{"↑↓←→", "选择", ""},
		{"Enter", "详情", "enter"},
		{"v", "卡片/列表", "v"},
		{"Tab", "筛选", "tab"},
		{"/", "搜索", "/"},
		{"r", "续约", "r"},
		{"y", "复制", "y"},
		{"x", "结束", "x"},
		{"Ctrl+K", "菜单", "ctrl-k"},
		{"?", "键位", "?"},
		{"q", "退出", "q"},
	}
	switch {
	case state.finder != nil && state.finder.open:
		actions = []terminalAction{{"↑↓", "选择", ""}, {"Enter", "跳转", "enter"}, {"Esc", "关闭菜单", "esc"}}
	case state.detail:
		actions = []terminalAction{{"r", "续约代理", "r"}, {"y", "复制信息", "y"}, {"x", "结束实例", "x"}, {"Esc", "返回列表", "esc"}, {"q", "退出", "q"}}
	case state.help:
		actions = []terminalAction{{"Esc", "返回", "esc"}, {"?", "关闭", "?"}, {"q", "退出", "q"}}
	case state.editing:
		actions = []terminalAction{{"Enter", "确认", "enter"}, {"Ctrl+U", "清空", "ctrl-u"}, {"Esc", "取消", "esc"}}
	}

	rightFoot := now.Format("15:04")
	hasPager := false
	if useCards && state.cardTotalPages > 1 {
		rightFoot = fmt.Sprintf("‹ %d/%d ›", state.cardPage+1, state.cardTotalPages)
		hasPager = true
	} else if !useCards && !state.detail && !state.help && state.pageSize > 0 && len(visible) > state.pageSize {
		totalP := (len(visible) + state.pageSize - 1) / state.pageSize
		curP := minInt(totalP, state.offset/state.pageSize+1)
		rightFoot = fmt.Sprintf("‹ %d/%d ›", curP, totalP)
		hasPager = true
	}
	if hasPager {
		rw := ofSize(rightFoot)
		px := 3 + s.avail - rw
		half := maxInt(2, rw/2)
		state.actionHits = append(state.actionHits,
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
	footBar, footHits := terminalActionBar(p, actions, rightFoot, s.avail, 3, height)
	state.actionHits = append(state.actionHits, footHits...)
	lines = append(lines, s.row(""), s.row(footBar))
	_ = state.screen.Draw(lines, width, height)
}

func appDeskKPITiles(p pickerPalette, state *appDeskState, width, live, proxied, direct int, egressRTT int64, egressOK bool) []string {
	rttVal := "—"
	rttSub := ofDimText(p, "无活跃代理探活")
	rttColor := ofDim
	if egressRTT > 0 {
		rttVal = fmt.Sprintf("%dms", egressRTT)
		rttColor = rttToneRGB(egressRTT, egressOK)
		subParts := []string{}
		if state.pool.ActiveHandshakeMS > 0 {
			subParts = append(subParts, fmt.Sprintf("握手 %dms", state.pool.ActiveHandshakeMS))
		}
		if state.pool.ActiveProtocol != "" {
			subParts = append(subParts, state.pool.ActiveProtocol)
		}
		if len(subParts) > 0 {
			rttSub = ofDimText(p, strings.Join(subParts, " · "))
		} else {
			rttSub = ofDimText(p, "当前出口 RTT")
		}
	}

	netVal := "—"
	netSub := ofDimText(p, "采样实时流量…")
	if state.curRxBPS+state.curTxBPS > 1 {
		netVal = "↓ " + formatNetRate(state.curRxBPS)
		totalCum := int64(0)
		if state.traffic != nil {
			totalCum = state.traffic.TotalIn + state.traffic.TotalOut
		}
		netSub = ofInk(p, "↑ "+formatNetRate(state.curTxBPS), ofDeep) + " " + ofDimText(p, "· 累计 "+formatNetBytes(totalCum))
	} else if state.traffic != nil && state.traffic.HasNet {
		netVal = "↓ " + formatNetBytes(state.traffic.TotalIn)
		netSub = ofDimText(p, "↑ "+formatNetBytes(state.traffic.TotalOut)+" · 追踪累计")
	}

	proxySub := fmt.Sprintf("%d 代理 · %d 直连", proxied, direct)
	if len(state.pool.Lanes) > 0 {
		proxySub = fmt.Sprintf("%d 活跃车道 · %d 直连", len(state.pool.Lanes), direct)
	}

	tiles := []ofTileSpec{
		{Title: "运行实例", Value: fmt.Sprint(live), Sub: ofDimText(p, fmt.Sprintf("总计 %d · 历史 %d", len(state.instances), state.historyCount)), ValueRGB: ofGood, HasColor: true},
		{Title: "代理 / 直连", Value: fmt.Sprintf("%d / %d", proxied, direct), Sub: ofDimText(p, proxySub), ValueRGB: ofPink, HasColor: true},
		{Title: "出口延迟 RTT", Value: rttVal, Sub: rttSub, ValueRGB: rttColor, HasColor: true},
		{Title: "实时流量 ↓/↑", Value: netVal, Sub: netSub, ValueRGB: ofDeep, HasColor: true},
	}
	return ofTileRow(p, width, tiles)
}

func appDeskTrafficCard(p pickerPalette, state *appDeskState, width int, grow float64) []string {
	meta := "采样中…"
	if state.traffic != nil && state.traffic.HasNet {
		if len(state.rxRateHist) >= 1 {
			meta = fmt.Sprintf("↓ %s  ↑ %s  · 累计 ↓%s / ↑%s",
				formatNetRate(state.curRxBPS), formatNetRate(state.curTxBPS),
				formatNetBytes(state.traffic.TotalIn), formatNetBytes(state.traffic.TotalOut))
		} else {
			meta = fmt.Sprintf("累计 ↓%s / ↑%s · 引擎 ↓%s / ↑%s",
				formatNetBytes(state.traffic.TotalIn), formatNetBytes(state.traffic.TotalOut),
				formatNetBytes(state.traffic.EngineIn), formatNetBytes(state.traffic.EngineOut))
		}
	}

	hasLiveWave := false
	for _, v := range state.rxRateHist {
		if v > 0 {
			hasLiveWave = true
			break
		}
	}
	if !hasLiveWave {
		for _, v := range state.txRateHist {
			if v > 0 {
				hasLiveWave = true
				break
			}
		}
	}

	return ofBeside(p, width, ofCardSpec{
		Title: "实时网络流量与出口车道",
		Meta:  meta,
		Tone:  ofToneDim,
		Lines: func(w int) []string {
			var rows []string
			if hasLiveWave && len(state.rxRateHist) >= 1 {
				rxSeries := append([]float64(nil), state.rxRateHist...)
				txSeries := append([]float64(nil), state.txRateHist...)
				if len(rxSeries) < 16 {
					pad := make([]float64, 16-len(rxSeries))
					rxSeries = append(pad, rxSeries...)
					txSeries = append(make([]float64, 16-len(txSeries)), txSeries...)
				}
				rows = append(rows, ofCurves(
					p,
					[][]float64{txSeries, rxSeries},
					w,
					2,
					[][2][3]int{
						{{139, 92, 246}, {192, 132, 252}},
						{ofPink, ofGood},
					},
					grow,
				)...)
			} else if state.traffic != nil && state.traffic.HasNet {
				// 尚未产生实时吞吐脉冲时，展示各追踪实例 + 代理引擎的真实累计流量热力分布条（绝不造假波）
				type barItem struct {
					name  string
					bytes int64
					rgb   [3]int
				}
				var items []barItem
				if state.traffic.EngineIn+state.traffic.EngineOut > 0 {
					items = append(items, barItem{name: "代理引擎", bytes: state.traffic.EngineIn + state.traffic.EngineOut, rgb: ofGood})
				}
				for _, inst := range state.instances {
					if m, ok := state.traffic.ByInstance[inst.ID]; ok && m.BytesIn+m.BytesOut > 0 {
						rgb := ofDeep
						if inst.Proxied {
							rgb = ofPink
						}
						items = append(items, barItem{name: inst.Name, bytes: m.BytesIn + m.BytesOut, rgb: rgb})
					}
				}
				sort.Slice(items, func(i, j int) bool { return items[i].bytes > items[j].bytes })
				if len(items) > 0 {
					maxB := items[0].bytes
					if maxB <= 0 {
						maxB = 1
					}
					parts := make([]string, 0, 3)
					limit := minInt(3, len(items))
					barW := maxInt(6, minInt(14, (w-limit*22)/limit))
					for i := 0; i < limit; i++ {
						it := items[i]
						pct := float64(it.bytes) / float64(maxB) * 100 * grow
						parts = append(parts, ofInk(p, ofCut(it.name, 14), ofText)+" "+ofMeter(p, pct, barW, it.rgb, ofPink)+" "+ofDimText(p, formatNetBytes(it.bytes)))
					}
					rows = append(rows, ofCut(strings.Join(parts, "   "), w))
				} else {
					rows = append(rows, ofDimText(p, "当前追踪进程暂无活跃网络字节增量 · 实时监测中"))
				}
			} else {
				rows = append(rows, ofDimText(p, ofSpinner(p, state.frame)+" 正在采样进程网络流量与代理车道…"))
			}

			// 活跃出口车道行（精确交代每个端口对应的真实节点与延迟）
			if len(state.pool.Lanes) > 0 {
				var laneSegs []string
				for i, ln := range state.pool.Lanes {
					if i >= 3 {
						break
					}
					rttStr := ""
					if ln.LatencyMS > 0 {
						rttStr = " " + ofInk(p, fmt.Sprintf("%dms", ln.LatencyMS), rttToneRGB(ln.LatencyMS, ln.ProbeOK))
					}
					seg := ofInk(p, ":"+ln.Port, ofPink) + " " + ofInk(p, ofCut(ln.NodeLabel, 24), ofText) + rttStr
					if ln.Upstream != "" && width >= 112 {
						seg += ofDimText(p, " ("+ln.Upstream+")")
					}
					laneSegs = append(laneSegs, seg)
				}
				rows = append(rows, ofCut(ofDimText(p, "车道  ")+strings.Join(laneSegs, "   "), w))
			} else if state.proxy.Running {
				lbl := terminalRegionLabel(state.proxy.LeaseName)
				rows = append(rows, ofCut(ofDimText(p, "常驻入口  ")+ofInk(p, lbl, ofText)+" "+ofDimText(p, sanitizeProxyURL(state.proxy.HTTPURL)), w))
			}
			return rows
		},
	})
}

func appDeskRenderCardsPaged(
	p pickerPalette,
	state *appDeskState,
	visible []appsessions.Instance,
	width, room, startY int,
	grow float64,
) (lines []string, hits []appDeskCardHit, cols int, pages [][]string, activePage int) {
	cols = 1
	if width >= ofGridMinTwoCols {
		cols = 2
	}
	// 每张卡片 4 行内容 + 2 行边框 = 6 行，行间留 1 空行 => 7 行一组
	const cardH = 6
	rowsPerPage := maxInt(1, (room+1)/(cardH+1))
	perPage := rowsPerPage * cols

	for i := 0; i < len(visible); i += perPage {
		end := minInt(len(visible), i+perPage)
		keys := make([]string, 0, end-i)
		for j := i; j < end; j++ {
			keys = append(keys, visible[j].ID)
			if visible[j].ID == state.selectedID {
				activePage = len(pages)
			}
		}
		pages = append(pages, keys)
	}
	if len(pages) == 0 {
		return nil, nil, cols, nil, 0
	}
	if activePage >= len(pages) {
		activePage = 0
	}

	byID := make(map[string]appsessions.Instance, len(visible))
	var maxInstBytes int64
	for _, inst := range visible {
		byID[inst.ID] = inst
		if state.traffic != nil {
			if m, ok := state.traffic.ByInstance[inst.ID]; ok && m.BytesIn+m.BytesOut > maxInstBytes {
				maxInstBytes = m.BytesIn + m.BytesOut
			}
		}
	}
	pageIDs := pages[activePage]
	halfW := (width - ofCardGap) / 2

	makeSpec := func(inst appsessions.Instance) ofCardSpec {
		sel := inst.ID == state.selectedID
		marked := state.marked[inst.ID]
		node, proto, rttMS, probeOK, laneDesc := resolveInstanceProxyInfo(inst, state.pool, state.proxy, state.tcpRTT)
		acct := state.accountLabels[strings.TrimSpace(inst.AccountRef)]
		var metrics instanceLiveMetrics
		if state.traffic != nil {
			metrics = state.traffic.ByInstance[inst.ID]
		}

		tone := ofToneDim
		if inst.Proxied && inst.ProxyHealth == "down" {
			tone = ofToneWarn
		} else if inst.Proxied {
			tone = ofToneGood
		}

		return ofCardSpec{
			Selected: sel,
			Tone:     tone,
			Lines: func(w int) []string {
				// Line 1: 状态点 + 品牌标 + 名称 + 标记 | 右侧：代理端口胶囊 / 本机直连徽章
				dot, dotRGB := "○", ofDim
				switch inst.Status {
				case appsessions.StatusRunning:
					dot, dotRGB = "●", ofGood
				case appsessions.StatusStarting:
					dot, dotRGB = "◌", ofWarn
				}
				lead := ofCursor(p, sel) + ofInk(p, dot, dotRGB) + " "
				if pk := appProviderKey(inst); pk != "" {
					lead += ofMark(p, pk) + " "
				}
				if marked {
					lead += ofInk(p, "◆ ", ofPink)
				}
				var badge string
				if inst.Proxied {
					port := proxyPort(inst.ProxyURL)
					if port == "" {
						port = "代理"
					} else {
						port = "代理 :" + port
					}
					if inst.ProxyHealth == "down" {
						badge = ofPill(p, "⚠ "+port, ofWarn)
					} else {
						badge = ofPill(p, port, ofGood)
					}
				} else if inst.ProxyMode == string(applaunch.ProxyModeSystem) {
					badge = ofPill(p, "系统代理", ofDeep)
				} else {
					badge = ofDimText(p, "本机直连")
				}
				nameStr := ofBold(p, ofCut(inst.Name, maxInt(8, w-ofSize(lead)-ofSize(badge)-2)))
				l1 := ofEnds(lead+nameStr, badge, w)

				// Line 2: 账号身份 + PID | 右侧：运行时长
				pidStr := "—"
				if len(inst.PIDs) > 0 {
					ps := make([]string, 0, len(inst.PIDs))
					for _, pid := range inst.PIDs {
						ps = append(ps, fmt.Sprint(pid))
					}
					pidStr = "PID " + strings.Join(ps, ",")
				}
				identLeft := pidStr
				if acct != "" {
					identLeft = acct + " · " + pidStr
				}
				uptime := formatDeskDuration(time.Since(time.UnixMilli(inst.StartedAtMs)))
				if !inst.Live && inst.ExitedAtMs > 0 {
					uptime = "已退 " + formatDeskDuration(time.UnixMilli(inst.ExitedAtMs).Sub(time.UnixMilli(inst.StartedAtMs)))
				}
				l2 := ofEnds("  "+ofDimText(p, ofCut(identLeft, maxInt(8, w-displayWidth(uptime)-4))), ofDimText(p, uptime), w)

				// Line 3: 真实代理节点 + 协议 + 实时 RTT 延迟（直连则说明网络路由）
				var l3 string
				if inst.Proxied {
					routeText := node
					if routeText == "" {
						routeText = sanitizeProxyURL(inst.ProxyURL)
					}
					if proto != "" {
						routeText += " · " + proto
					}
					rttRight := ""
					if inst.ProxyHealth == "down" {
						rttRight = ofInk(p, "断开", ofBad)
					} else if rttMS > 0 {
						rttRight = ofInk(p, fmt.Sprintf("● %dms", rttMS), rttToneRGB(rttMS, probeOK))
					} else if inst.ProxyHealth == "ok" {
						rttRight = ofInk(p, "● 可达", ofGood)
					}
					l3 = ofEnds("  "+ofInk(p, "◎ ", ofGood)+ofInk(p, ofCut(routeText, maxInt(8, w-ofSize(rttRight)-6)), ofText), rttRight, w)
				} else {
					routeDesc := "原生网络（默认出口）"
					if strings.TrimSpace(inst.EgressLabel) != "" && !strings.Contains(inst.EgressLabel, "默认网络") {
						routeDesc = lsCleanLine(inst.EgressLabel)
					}
					l3 = ofEnds("  "+ofDimText(p, "⇄ "+ofCut(routeDesc, maxInt(8, w-12))), ofDimText(p, "直连"), w)
				}

				// Line 4: 真实流量热力细条 + 实时/累计流量 + 车道策略 + 进程 CPU/内存
				var netLeft string
				totB := metrics.BytesIn + metrics.BytesOut
				miniBar := ""
				if totB > 0 && maxInstBytes > 0 && w >= 54 {
					pct := float64(totB) / float64(maxInstBytes) * 100
					if pct < 8 {
						pct = 8
					}
					pct *= grow
					cFrom, cTo := ofDeep, ofPink
					if inst.Proxied {
						cFrom, cTo = ofGood, ofPink
					}
					miniBar = ofMeter(p, pct, 6, cFrom, cTo) + " "
				}
				if metrics.HasRate && (metrics.RateInBPS+metrics.RateOutBPS > 1) {
					netLeft = miniBar + ofInk(p, "↓"+formatNetRate(metrics.RateInBPS), ofPink) + " " + ofInk(p, "↑"+formatNetRate(metrics.RateOutBPS), ofDeep)
				} else if metrics.HasNet && totB > 0 {
					netLeft = miniBar + ofInk(p, "↓"+formatNetBytes(metrics.BytesIn), ofText) + " " + ofDimText(p, "↑"+formatNetBytes(metrics.BytesOut))
				} else if laneDesc != "" {
					netLeft = ofDimText(p, "↳ "+laneDesc)
				} else {
					netLeft = ofDimText(p, "流量 0 B · 空闲监听")
				}
				if laneDesc != "" && metrics.HasNet && totB > 0 && w >= 56 {
					netLeft += " " + ofDimText(p, "· "+ofCut(laneDesc, maxInt(10, w-ofSize(netLeft)-18)))
				}
				resRight := ""
				if metrics.RSSBytes > 0 {
					if metrics.CPUPct >= 0.1 {
						resRight = fmt.Sprintf("CPU %.1f%% · %s", metrics.CPUPct, formatMemBytes(metrics.RSSBytes))
					} else {
						resRight = formatMemBytes(metrics.RSSBytes)
					}
				}
				l4 := ofEnds("  "+ofCut(netLeft, maxInt(8, w-displayWidth(resRight)-4)), ofDimText(p, resRight), w)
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
			a1, a2 := byID[pageIDs[i]], byID[pageIDs[i+1]]
			rendered := ofBeside(p, width, makeSpec(a1), makeSpec(a2))
			lines = append(lines, rendered...)
			hits = append(hits,
				appDeskCardHit{x: 3, y: rowY, width: halfW, height: len(rendered), id: a1.ID},
				appDeskCardHit{x: 3 + halfW + ofCardGap, y: rowY, width: width - halfW - ofCardGap, height: len(rendered), id: a2.ID},
			)
		} else {
			a1 := byID[pageIDs[i]]
			cardW := width
			if cols == 2 && len(pageIDs) > 1 {
				cardW = halfW
			}
			rendered := ofBeside(p, cardW, makeSpec(a1))
			lines = append(lines, rendered...)
			hits = append(hits, appDeskCardHit{x: 3, y: rowY, width: cardW, height: len(rendered), id: a1.ID})
		}
	}
	return lines, hits, cols, pages, activePage
}

// appDeskRenderTable 紧致无空白宋式比例表格模式（彻底告别中间 60 列空洞）。
func appDeskRenderTable(p pickerPalette, state *appDeskState, visible []appsessions.Instance, width, room, startY int) []string {
	inner := maxInt(24, width-4)
	bodyRoom := maxInt(1, room-3) // 2 边框 + 1 表头
	state.pageSize = bodyRoom
	if state.selected < state.offset {
		state.offset = state.selected
	}
	if state.selected >= state.offset+bodyRoom {
		state.offset = state.selected - bodyRoom + 1
	}
	state.offset = maxInt(0, minInt(state.offset, maxInt(0, len(visible)-bodyRoom)))

	// 动态紧凑列宽：按内容紧凑分布，绝不在应用名后留出大段死空白
	timeW := 7
	memW := 7
	netW := 16
	rttW := 8
	if inner < 92 {
		memW = 0
	}
	if inner < 78 {
		netW = 0
	}
	nameW := minInt(20, maxInt(14, inner/6))
	acctW := minInt(28, maxInt(16, inner/4))
	if inner < 84 {
		acctW = 0
	}
	fixed := 4 + nameW + acctW + rttW + netW + memW + timeW
	routeW := maxInt(16, inner-fixed)

	hdr := "    " + ofPad(ofDimText(p, "应用"), nameW)
	if acctW > 0 {
		hdr += ofPad(ofDimText(p, "账号 / PID"), acctW)
	}
	hdr += ofPad(ofDimText(p, "代理出口 / 路线"), routeW) + ofPad(ofDimText(p, "延迟"), rttW)
	if netW > 0 {
		hdr += ofPad(ofDimText(p, "流量 ↓/↑"), netW)
	}
	if memW > 0 {
		hdr += ofPad(ofDimText(p, "内存"), memW)
	}
	hdr += ofLeft(ofDimText(p, "时长"), timeW)

	rows := make([]string, 0, bodyRoom+1)
	rows = append(rows, ofCut(hdr, inner))
	end := minInt(len(visible), state.offset+bodyRoom)
	for i := state.offset; i < end; i++ {
		inst := visible[i]
		sel := inst.ID == state.selectedID
		node, proto, rttMS, probeOK, _ := resolveInstanceProxyInfo(inst, state.pool, state.proxy, state.tcpRTT)
		var metrics instanceLiveMetrics
		if state.traffic != nil {
			metrics = state.traffic.ByInstance[inst.ID]
		}
		dot, dotRGB := "○", ofDim
		if inst.Status == appsessions.StatusRunning {
			dot, dotRGB = "●", ofGood
		} else if inst.Status == appsessions.StatusStarting {
			dot, dotRGB = "◌", ofWarn
		}
		mark := ""
		if state.marked[inst.ID] {
			mark = ofInk(p, "◆", ofPink)
		}
		lead := ofCursor(p, sel) + ofInk(p, dot, dotRGB) + " "
		if mark != "" {
			lead = ofCursor(p, sel) + mark + " "
		}
		nameCell := ofPad(ofBold(p, ofCut(inst.Name, nameW-1)), nameW)

		acctCell := ""
		if acctW > 0 {
			who := state.accountLabels[strings.TrimSpace(inst.AccountRef)]
			if who == "" && len(inst.PIDs) > 0 {
				who = fmt.Sprintf("PID %d", inst.PIDs[0])
			}
			acctCell = ofPad(ofDimText(p, ofCut(who, acctW-1)), acctW)
		}

		var routeCell string
		if inst.Proxied {
			port := proxyPort(inst.ProxyURL)
			rt := node
			if rt == "" {
				rt = sanitizeProxyURL(inst.ProxyURL)
			}
			if proto != "" && routeW >= 30 {
				rt += " · " + proto
			}
			if port != "" {
				rt += " :" + port
			}
			if inst.ProxyHealth == "down" {
				routeCell = ofPad(ofInk(p, "⚠ "+ofCut(rt, routeW-3), ofWarn), routeW)
			} else {
				routeCell = ofPad(ofInk(p, "◎ "+ofCut(rt, routeW-3), ofGood), routeW)
			}
		} else {
			routeCell = ofPad(ofDimText(p, "⇄ 本机直连"), routeW)
		}

		rttCell := ofPad(ofDimText(p, "直连"), rttW)
		if inst.Proxied {
			if inst.ProxyHealth == "down" {
				rttCell = ofPad(ofInk(p, "断开", ofBad), rttW)
			} else if rttMS > 0 {
				rttCell = ofPad(ofInk(p, fmt.Sprintf("%dms", rttMS), rttToneRGB(rttMS, probeOK)), rttW)
			} else {
				rttCell = ofPad(ofInk(p, "可达", ofGood), rttW)
			}
		}

		netCell := ""
		if netW > 0 {
			if metrics.HasRate && (metrics.RateInBPS+metrics.RateOutBPS > 1) {
				netCell = ofPad(ofInk(p, "↓"+formatNetRate(metrics.RateInBPS), ofPink), netW)
			} else if metrics.HasNet && (metrics.BytesIn+metrics.BytesOut > 0) {
				netCell = ofPad(ofDimText(p, ofCut("↓"+formatNetBytes(metrics.BytesIn)+" ↑"+formatNetBytes(metrics.BytesOut), netW-1)), netW)
			} else {
				netCell = ofPad(ofDimText(p, "—"), netW)
			}
		}

		memCell := ""
		if memW > 0 {
			memCell = ofPad(ofDimText(p, formatMemBytes(metrics.RSSBytes)), memW)
		}

		uptime := formatDeskDuration(time.Since(time.UnixMilli(inst.StartedAtMs)))
		rowLine := lead + nameCell + acctCell + routeCell + rttCell + netCell + memCell + ofLeft(ofDimText(p, uptime), timeW)
		state.rowHits[startY+1+len(rows)] = inst.ID
		rows = append(rows, ofPick(sel, ofCut(rowLine, inner)))
	}
	title := fmt.Sprintf("运行实例, %d", len(visible))
	return ofCard(p, title, rows, width, ofToneDim)
}

func appDeskDetailCard(p pickerPalette, state *appDeskState, inst *appsessions.Instance, width, room int) []string {
	if inst == nil {
		return ofCard(p, "实例详情", []string{ofDimText(p, "未选中实例")}, width, ofToneDim)
	}
	node, proto, rttMS, probeOK, laneDesc := resolveInstanceProxyInfo(*inst, state.pool, state.proxy, state.tcpRTT)
	acct := state.accountLabels[strings.TrimSpace(inst.AccountRef)]
	var metrics instanceLiveMetrics
	if state.traffic != nil {
		metrics = state.traffic.ByInstance[inst.ID]
	}

	leftSpec := ofCardSpec{
		Title: "实例身份与进程",
		Tone:  ofTonePink,
		Lines: func(w int) []string {
			pids := "—"
			if len(inst.PIDs) > 0 {
				parts := make([]string, 0, len(inst.PIDs))
				for _, pid := range inst.PIDs {
					parts = append(parts, fmt.Sprint(pid))
				}
				pids = strings.Join(parts, ", ")
			}
			out := []string{
				ofBold(p, inst.Name) + "  " + ofDimText(p, "("+inst.Kind+")"),
				"",
				ofDimText(p, "状态    ") + ofInk(p, inst.Status, ofGood) + "  ·  运行 " + formatDeskDuration(time.Since(time.UnixMilli(inst.StartedAtMs))),
				ofDimText(p, "PID     ") + pids,
			}
			if acct != "" {
				out = append(out, ofDimText(p, "账号    ")+ofInk(p, ofCut(acct, maxInt(8, w-8)), ofText))
			}
			if metrics.RSSBytes > 0 {
				out = append(out, ofDimText(p, "资源    ")+fmt.Sprintf("CPU %.1f%% · 内存 %s", metrics.CPUPct, formatMemBytes(metrics.RSSBytes)))
			}
			if strings.TrimSpace(inst.Path) != "" {
				out = append(out, ofDimText(p, "路径    ")+ofCut(ofTildePath(inst.Path), maxInt(8, w-8)))
			}
			if strings.TrimSpace(inst.ProfileDir) != "" {
				out = append(out, ofDimText(p, "配置    ")+ofCut(ofTildePath(inst.ProfileDir), maxInt(8, w-8)))
			}
			out = append(out,
				ofDimText(p, "启动    ")+time.UnixMilli(inst.StartedAtMs).Format("2006-01-02 15:04:05"),
				ofDimText(p, "ID      ")+ofCut(inst.ID, maxInt(8, w-8)),
			)
			return out
		},
	}

	rightSpec := ofCardSpec{
		Title: "代理出口、延迟与实时流量",
		Tone:  ofToneGood,
		Lines: func(w int) []string {
			var out []string
			if inst.Proxied {
				out = append(out, ofDimText(p, "模式    ")+ofPill(p, "代理加速", ofGood))
				if node != "" {
					out = append(out, ofDimText(p, "出口节点 ")+ofBold(p, ofCut(node, maxInt(8, w-10))))
				}
				if proto != "" {
					out = append(out, ofDimText(p, "协议    ")+ofInk(p, proto, ofPink))
				}
				if rttMS > 0 {
					out = append(out, ofDimText(p, "实时延迟 ")+ofInk(p, fmt.Sprintf("%d ms", rttMS), rttToneRGB(rttMS, probeOK)))
				}
				if laneDesc != "" {
					out = append(out, ofDimText(p, "车道策略 ")+ofInk(p, ofCut(laneDesc, maxInt(8, w-10)), ofText))
				}
				out = append(out, ofDimText(p, "本地端口 ")+ofCut(sanitizeProxyURL(inst.ProxyURL), maxInt(8, w-10)))
				if inst.EgressIP != "" {
					out = append(out, ofDimText(p, "出口 IP  ")+inst.EgressIP)
				}
				if inst.ProxyHealth == "down" {
					out = append(out, ofInk(p, "⚠ 代理已断开 · "+inst.ProxyHealthDetail, ofBad))
				} else if inst.ProxyHealth == "ok" {
					out = append(out, ofInk(p, "● 代理端口 TCP 监听正常", ofGood))
				}
			} else {
				out = append(out,
					ofDimText(p, "模式    ")+ofDimText(p, "本机直连（原生网络）"),
					ofDimText(p, "说明    ")+ofDimText(p, "未绑定代理出口，直接走系统默认网络"),
				)
			}
			out = append(out, "")
			if metrics.HasNet {
				out = append(out,
					ofDimText(p, "累计流量 ")+ofInk(p, "↓ "+formatNetBytes(metrics.BytesIn), ofPink)+"   "+ofInk(p, "↑ "+formatNetBytes(metrics.BytesOut), ofDeep),
				)
				if metrics.HasRate {
					out = append(out,
						ofDimText(p, "实时速率 ")+ofInk(p, "↓ "+formatNetRate(metrics.RateInBPS), ofGood)+"   "+ofInk(p, "↑ "+formatNetRate(metrics.RateOutBPS), ofDeep),
					)
				}
			} else {
				out = append(out, ofDimText(p, "流量遥测 ")+ofDimText(p, "正在采样进程网络计数…"))
			}
			return out
		},
	}

	if width >= 92 {
		return ofBeside(p, width, leftSpec, rightSpec)
	}
	res := ofBeside(p, width, leftSpec)
	res = append(res, "")
	res = append(res, ofBeside(p, width, rightSpec)...)
	if len(res) > room {
		res = res[:room]
	}
	return res
}

func appDeskHelpCard(p pickerPalette, width int) []string {
	keys := [][2]string{
		{"↑ ↓ ← →", "选择应用卡片 / 行"},
		{"v", "切换 卡片网格 / 紧凑表格 视图"},
		{"Enter / d / 双击", "展开 / 收起代理节点、延迟与实时流量详情"},
		{"Tab / Shift+Tab", "切换 全部 / 代理 / 直连 过滤"},
		{"/", "按应用名、账号、PID、出口节点、端口实时搜索"},
		{"PgUp / PgDn / 滚轮", "整页翻页（零半截卡片）"},
		{"space", "多选标记实例"},
		{"r", "立即续约所选实例的上游代理租约"},
		{"y", "复制当前实例代理路由与诊断摘要"},
		{"x / X", "结束所选实例 / 结束全部实例（均带二次确认）"},
		{"Ctrl+K / 顶栏", "零退出直达 概览/账号/会话/用量/代理池 等全部命令"},
		{"Esc / q", "返回 / 退出"},
	}
	lines := make([]string, 0, len(keys))
	for _, kv := range keys {
		lines = append(lines, ofPad(ofInk(p, kv[0], ofText), 20)+ofDimText(p, kv[1]))
	}
	return ofCard(p, "应用看台键位", lines, width, ofTonePink)
}
