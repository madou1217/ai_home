package main

import (
	"fmt"
	"strings"
	"time"
)

// models_browser_view.go：旗舰级模型目录工作室渲染层。
// 遵循四档排版层级（L1 标题/大指标 · L2 实色激活焦段 · L3 正文 · L4 退后辅助）、
// 2 行建筑感横贯底线导航栏、一等公民 Provider 分段筛选轨道、多选能力芯片、
// 4 格比例 KPI 瓦片，以及可点击切换的「◫ 分栏 / ⊞ 卡片」双视图。

func (m *modelsBrowserModel) frame(width, height int, now time.Time) []string {
	p := newPickerPalette()
	m.hits = nil
	m.navHits = nil
	m.cardHits = nil
	m.rowHits = make(map[int]int)
	m.splitX = 0
	if width < 28 || height < 10 {
		hint := "q / Esc 退出"
		if m.back {
			hint = "q / Esc 返回"
		}
		return []string{"  " + ofCut("模型目录 · 请放大终端窗口", maxInt(1, width-3)), "  " + hint}
	}
	s := newOFScreen(p, width)
	changed := m.width != width || m.height != height
	m.width, m.height = width, height
	grow, _ := ofGrowFactor(m.growStart, now)

	provCount := maxInt(0, len(m.providerTabs)-1)
	stats := []ofStat{
		{dot: ofPink, words: fmt.Sprintf("%d 模型", len(m.items))},
		{dot: ofDeep, words: fmt.Sprintf("%d 厂商", provCount)},
	}
	if m.totalVision > 0 {
		stats = append(stats, ofStat{dot: ofGood, words: fmt.Sprintf("%d 视觉", m.totalVision)})
	}
	if m.totalReasoning > 0 && s.avail >= 112 {
		stats = append(stats, ofStat{dot: ofWarn, words: fmt.Sprintf("%d 推理", m.totalReasoning)})
	}

	scope := "本机只读缓存"
	if m.origin != nil {
		scope = m.origin.Name + " · 只读"
	} else if m.result.Provider != "" || m.result.Harness != "" {
		parts := []string{}
		if m.result.Harness != "" {
			parts = append(parts, m.result.Harness)
		}
		if m.result.Provider != "" {
			parts = append(parts, m.result.Provider)
		}
		if m.result.AccountRef != "" {
			parts = append(parts, m.result.AccountRef)
		}
		scope = strings.Join(parts, " / ") + " · 只读"
	}

	var navLine, ruleLine string
	if m.back {
		var backW int
		navLine, ruleLine, m.navHits, backW = ofRenderNavDockWithBackRule(p, "‹ Server", scope, s.avail, 3, 2)
		m.hits = append(m.hits, terminalActionHit{x: 3, y: 2, width: backW, action: "back-servers"})
	} else {
		navLine, ruleLine, m.navHits = ofRenderNavDockWithRule(p, ofViewModels, "", s.avail, 3, 2)
	}
	lines := []string{
		s.row(ofTopBar(p, s.avail, "模型目录", stats)),
		s.row(navLine),
		s.row(ruleLine),
	}

	// Row 4: L1 主标题 + 右侧能力多选芯片 + 排序 + 分段视图开关（零重复冗余）
	useCards := m.cardMode && s.avail >= 74 && m.overlay == "" && (m.finder == nil || !m.finder.open)
	row4Y := len(lines) + 1
	titleLeft := ofHeroInk(p, "模型目录") + "  " + ofWhisperText(p, scope)
	if m.copying {
		titleLeft = ofHeroInk(p, "模型目录") + "  " + ofPill(p, ofSpinner(p, int(now.UnixMilli()/120))+" 复制中…", ofPink)
	} else if m.notice != "" && now.Before(m.noticeUntil) {
		titleLeft = ofHeroInk(p, "模型目录") + "  " + ofPill(p, "✓ "+ofCut(m.notice, maxInt(18, s.avail/2)), ofGood)
	}

	rightControls := ""
	if m.overlay == "" && (m.finder == nil || !m.finder.open) && s.avail >= 74 {
		visCnt, imgCnt, rsnCnt := m.activeCapCounts()
		var chips []ofFilterChip
		if m.totalVision > 0 {
			chips = append(chips, ofFilterChip{
				Icon: "✦", Label: "视觉", Count: fmt.Sprint(visCnt),
				Action: "cap-vision", Active: m.capVision, RGB: ofGood,
			})
		}
		if m.totalReasoning > 0 {
			chips = append(chips, ofFilterChip{
				Icon: "◈", Label: "推理", Count: fmt.Sprint(rsnCnt),
				Action: "cap-reasoning", Active: m.capReasoning, RGB: ofDeep,
			})
		}
		if m.totalImageOut > 0 && s.avail >= 116 {
			chips = append(chips, ofFilterChip{
				Icon: "▣", Label: "生图", Count: fmt.Sprint(imgCnt),
				Action: "cap-image-out", Active: m.capImageOut, RGB: ofWarn,
			})
		}
		if s.avail >= 102 {
			chips = append(chips, ofFilterChip{
				Label: m.sortLabel() + " o", Action: "cycle-sort", Active: m.sortMode != 0, RGB: ofPink,
			})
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

		// 从右侧依次排入芯片（优先保住模式开关）
		chipsStr, _ := ofRenderFilterChips(p, chips, 0, row4Y)
		chipsW := ofSize(chipsStr)
		maxRightW := maxInt(modeW, s.avail-ofSize(ofHeroInk(p, "模型目录"))-4)
		for len(chips) > 0 && chipsW+2+modeW > maxRightW {
			chips = chips[:len(chips)-1]
			chipsStr, _ = ofRenderFilterChips(p, chips, 0, row4Y)
			chipsW = ofSize(chipsStr)
		}
		if chipsW > 0 {
			chipsStartX := 3 + s.avail - modeW - 2 - chipsW
			chipsStr, chipHits := ofRenderFilterChips(p, chips, chipsStartX, row4Y)
			m.hits = append(m.hits, chipHits...)
			rightControls = chipsStr + "  " + modeStr
		} else {
			rightControls = modeStr
		}
		m.hits = append(m.hits, modeHits...)
	}
	lines = append(lines, s.row(ofEnds(titleLeft, rightControls, s.avail)))

	// Row 5: 一等公民 Provider 分段筛选轨道（支持点击、1-9、Tab、[ ] 与 ‹ › 溢出滑动）
	row5Y := len(lines) + 1
	var provRow string
	if m.editing {
		q := truncateInputTail(m.query, maxInt(8, s.avail-30))
		provRow = ofEnds(ofInk(p, "❯ ", ofPink)+q+ofInk(p, "▏", ofPink), ofWhisperText(p, "Enter 确认 · Esc 清空"), s.avail)
	} else {
		searchBadge := ofWhisperText(p, "/ 搜索 · 1-9 秒切厂商")
		if m.query != "" {
			searchBadge = ofDimText(p, "筛选 ") + ofHeroInk(p, ofCut(m.query, 18)) + " " + ofWhisperText(p, "Esc")
		}
		badgeW := ofSize(searchBadge)
		railW := s.avail - badgeW - 2
		if railW < 36 {
			searchBadge = ""
			railW = s.avail
		}
		tabItems := make([]ofTabItem, 0, len(m.providerTabs))
		for _, pt := range m.providerTabs {
			it := ofTabItem{
				Key:      pt.key,
				Label:    pt.label,
				Count:    fmt.Sprint(pt.count),
				HasCount: true,
			}
			if pt.key != "" {
				b := ofBrandOf(pt.key)
				it.Icon = b.sign
				it.IconRGB = b.color
				it.HasIcon = true
			}
			tabItems = append(tabItems, it)
		}
		railStr, railHits := ofRenderTabRail(p, tabItems, m.providerTab, railW, 3, row5Y, "prov")
		m.hits = append(m.hits, railHits...)
		provRow = ofEnds(railStr, searchBadge, s.avail)
	}
	lines = append(lines, s.row(provRow))

	// KPI 瓦片条（height >= 28 且未打开浮层时展示，跟随当前厂商实时联动）
	if height >= 28 && m.overlay == "" && (m.finder == nil || !m.finder.open) {
		lines = append(lines, s.row(""))
		totalN := maxInt(1, len(m.items))
		scopeTotal := totalN
		scopeVis, scopeImg, scopeRsn := m.totalVision, m.totalImageOut, m.totalReasoning
		scopeLabel := "总目录"
		if m.providerTab > 0 && m.providerTab < len(m.providerTabs) {
			pt := m.providerTabs[m.providerTab]
			scopeTotal = maxInt(1, pt.count)
			scopeVis, scopeImg, scopeRsn = m.activeCapCounts()
			scopeLabel = pt.label
		}
		visRatio := float64(scopeVis) * 100 / float64(scopeTotal)
		rsnRatio := float64(scopeRsn) * 100 / float64(scopeTotal)
		matchRatio := float64(len(m.visible)) * 100 / float64(totalN)

		tile1Val := fmt.Sprint(len(m.items))
		tile1Meta := "全量"
		tile1Sub := ofDimText(p, fmt.Sprintf("%d 家厂商 · 只读快照", provCount))
		if len(m.visible) != len(m.items) {
			tile1Val = fmt.Sprintf("%d / %d", len(m.visible), len(m.items))
			tile1Meta = fmt.Sprintf("%.0f%%", matchRatio)
			tile1Sub = ofDimText(p, "当前筛选命中 · Esc 重置")
		}
		topProvVal := "—"
		topProvMeta := ""
		topProvSub := ofDimText(p, fmt.Sprintf("池账号 %d 个", m.distinctAccounts))
		if m.providerTab > 0 && m.providerTab < len(m.providerTabs) {
			pt := m.providerTabs[m.providerTab]
			topProvVal = pt.label
			topProvMeta = fmt.Sprintf("%d 款", pt.count)
			topProvSub = ofDimText(p, fmt.Sprintf("占总目录 %.0f%% · 0 返回全部", float64(pt.count)*100/float64(totalN)))
		} else if len(m.providerTabs) > 1 {
			pt := m.providerTabs[1]
			topProvVal = pt.label
			topProvMeta = fmt.Sprintf("%d 款", pt.count)
			topProvSub = ofDimText(p, fmt.Sprintf("共 %d 厂商 · %d 池账号", provCount, m.distinctAccounts))
		}
		visSub := ofDimText(p, fmt.Sprintf("图片输入 · 生图 %d 款", scopeImg))
		rsnSub := ofDimText(p, "支持思考/推理档位")
		if m.providerTab > 0 {
			visSub = ofDimText(p, fmt.Sprintf("%s 占比 · 总计 %d", scopeLabel, m.totalVision))
			rsnSub = ofDimText(p, fmt.Sprintf("%s 占比 · 总计 %d", scopeLabel, m.totalReasoning))
		}

		tiles := []ofTileSpec{
			{
				Title:    "模型目录",
				Meta:     tile1Meta,
				Value:    tile1Val,
				Right:    ofMeter(p, matchRatio*grow, 8, ofPink, ofDeep),
				Sub:      tile1Sub,
				ValueRGB: ofPink,
				HasColor: true,
			},
			{
				Title:    "视觉多模态 · i",
				Meta:     fmt.Sprintf("%.0f%%", visRatio),
				Value:    fmt.Sprint(scopeVis),
				Right:    ofMeter(p, visRatio*grow, 8, ofGood, ofPink),
				Sub:      visSub,
				ValueRGB: ofGood,
				HasColor: true,
			},
			{
				Title:    "深度推理 · r",
				Meta:     fmt.Sprintf("%.0f%%", rsnRatio),
				Value:    fmt.Sprint(scopeRsn),
				Right:    ofMeter(p, rsnRatio*grow, 8, ofDeep, ofPink),
				Sub:      rsnSub,
				ValueRGB: ofDeep,
				HasColor: true,
			},
			{
				Title:    "主力厂商",
				Meta:     topProvMeta,
				Value:    topProvVal,
				Sub:      topProvSub,
				ValueRGB: [3]int{56, 189, 248},
				HasColor: true,
			},
		}
		for _, tl := range ofTileRow(p, s.avail, tiles) {
			lines = append(lines, s.row(tl))
		}
	}

	lines = append(lines, s.row(""))
	bodyRoom := maxInt(6, height-len(lines)-2)
	cardRoom := maxInt(4, bodyRoom-2)
	m.room = cardRoom

	switch {
	case m.finder != nil && m.finder.open:
		fLines := m.finder.render(p, s.avail, maxInt(10, bodyRoom), len(lines)+1)
		for i := 0; i < bodyRoom && i < len(fLines); i++ {
			lines = append(lines, s.row(fLines[i]))
		}
	case m.overlay != "":
		var detailLines []string
		overlayTitle := "模型完整档案"
		if m.overlay == "help" {
			overlayTitle = "模型目录键位"
			detailLines = modelsBrowserHelp(p, maxInt(16, s.avail-4), m.back)
		} else {
			detailLines = modelsBrowserDetails(p, m, m.selection(), maxInt(16, s.avail-4), cardRoom)
		}
		m.detailTotal = len(detailLines)
		m.detailOffset = maxInt(0, minInt(m.detailOffset, maxInt(0, len(detailLines)-cardRoom)))
		slice := make([]string, cardRoom)
		for i := 0; i < cardRoom && m.detailOffset+i < len(detailLines); i++ {
			slice[i] = detailLines[m.detailOffset+i]
		}
		for _, l := range ofCardMeta(p, overlayTitle, "Esc 返回 · y 复制 ID · c 复制命令", slice, s.avail, ofTonePink) {
			lines = append(lines, s.row(l))
		}
	case useCards:
		bodyY := len(lines) + 1
		rows, hits, cols, pages, activeP := m.renderModelCardsPaged(p, s.avail, bodyRoom, bodyY)
		m.cardHits = hits
		m.gridCols = cols
		m.cardPages = pages
		m.cardPage = activeP
		m.cardTotalPages = len(pages)
		for _, r := range rows {
			lines = append(lines, s.row(r))
		}
	default:
		m.cardPages, m.cardTotalPages = nil, 0
		m.gridCols = 1
		listOuterW, detailOuterW := s.avail, 0
		if width >= 98 {
			listOuterW = minInt(66, maxInt(44, s.avail*48/100))
			detailOuterW = s.avail - listOuterW - ofCardGap
			m.splitX = 3 + listOuterW + ofCardGap
		}
		listInnerW := maxInt(18, listOuterW-4)
		m.pageSize = maxInt(1, cardRoom/2)

		target := minInt(m.top, maxInt(0, len(m.visible)-1))
		if m.selected < target {
			target = m.selected
		}
		if m.selected >= target+m.pageSize {
			target = m.selected - m.pageSize + 1
		}
		target = maxInt(0, minInt(target, maxInt(0, len(m.visible)-m.pageSize)))
		if changed {
			m.motion.snap(target)
		} else if target != m.top {
			m.motion.move(target, maxInt(1, m.pageSize), now)
		}
		m.top = target
		at, _ := m.motion.position(now)
		at = maxInt(0, minInt(at, maxInt(0, len(m.visible)-1)))
		m.paintOffset = at
		end := minInt(len(m.visible), at+m.pageSize)

		listStartY := len(lines) + 1
		listRows := make([]string, 0, cardRoom)
		for idx := at; idx < end; idx++ {
			l1, l2 := m.renderCompactListItem(p, idx, listInnerW)
			rowY := listStartY + 1 + len(listRows)
			m.rowHits[rowY] = idx
			m.rowHits[rowY+1] = idx
			sel := idx == m.selected
			listRows = append(listRows, ofPick(sel, l1), ofPick(sel, l2))
		}
		if len(m.visible) == 0 {
			msg := "没有匹配的模型 · Esc 清空筛选或按 0 切回全部厂商"
			if len(m.items) == 0 {
				msg = "当前范围没有缓存模型。"
			}
			listRows = []string{ofDimText(p, msg)}
		}
		for len(listRows) < cardRoom {
			listRows = append(listRows, "")
		}

		listTitle := fmt.Sprintf("模型列表, %d", len(m.visible))
		if m.providerTab > 0 && m.providerTab < len(m.providerTabs) {
			listTitle = fmt.Sprintf("%s 模型, %d", m.providerTabs[m.providerTab].label, len(m.visible))
		}

		if detailOuterW > 0 {
			detailInnerW := maxInt(18, detailOuterW-4)
			details := modelsBrowserDetails(p, m, m.selection(), detailInnerW, cardRoom)
			m.detailTotal = len(details)
			m.detailOffset = maxInt(0, minInt(m.detailOffset, maxInt(0, len(details)-cardRoom)))
			detailSlice := make([]string, cardRoom)
			for i := 0; i < cardRoom && m.detailOffset+i < len(details); i++ {
				detailSlice[i] = details[m.detailOffset+i]
			}
			lc := ofCardMeta(p, listTitle, m.sortLabel(), listRows, listOuterW, ofToneDim)
			dc := ofCardMeta(p, "模型档案与能力矩阵", "Enter 详览 · y 复制 ID", detailSlice, detailOuterW, ofTonePink)
			gap := strings.Repeat(" ", ofCardGap)
			for i := range lc {
				lines = append(lines, s.row(ofPad(lc[i], listOuterW)+gap+ofPad(dc[i], detailOuterW)))
			}
		} else {
			for _, l := range ofCardMeta(p, listTitle, m.sortLabel(), listRows, s.avail, ofTonePink) {
				lines = append(lines, s.row(l))
			}
		}
	}

	// 底栏键位 + 右下角可点击分页器
	keys := []terminalAction{
		{"Tab/1-9", "厂商", "next-tab"},
		{"i/r", "视觉/推理", "cap-vision"},
		{"v", "分栏/卡片", "toggle-view"},
		{"o", "排序", "cycle-sort"},
		{"/", "搜索", "search"},
		{"y", "复制 ID", "copy"},
		{"c", "复制命令", "copy-cmd"},
		{"Enter", "详情", "detail"},
		{"?", "键位", "help"},
		{"q", "退出", "quit"},
	}
	if m.back {
		keys[len(keys)-1].label = "返回"
	}
	switch {
	case m.finder != nil && m.finder.open:
		keys = []terminalAction{{"↑↓", "选择", ""}, {"Enter", "跳转", ""}, {"Esc", "关闭菜单", "close-overlay"}}
	case m.overlay != "":
		keys = []terminalAction{{"Esc", "返回", "close-overlay"}, {"y", "复制 ID", "copy"}, {"c", "复制命令", "copy-cmd"}, {"↑↓", "滚动", ""}}
	case m.editing:
		keys = []terminalAction{{"Enter", "确认", "commit-query"}, {"Ctrl+U", "清空", "clear-query"}, {"Esc", "取消", "cancel-query"}}
	}

	right := fmt.Sprintf("%d/%d", minInt(len(m.visible), m.selected+1), len(m.visible))
	hasPager := false
	if m.overlay != "" {
		right = lsPageLabel(m.detailOffset, cardRoom, m.detailTotal)
	} else if useCards && m.cardTotalPages > 1 {
		right = fmt.Sprintf("‹ %d/%d ›", m.cardPage+1, m.cardTotalPages)
		hasPager = true
	} else if !useCards && m.pageSize > 0 && len(m.visible) > m.pageSize {
		totalP := (len(m.visible) + m.pageSize - 1) / m.pageSize
		curP := minInt(totalP, m.top/m.pageSize+1)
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
	footer, footHits := terminalActionBar(p, keys, right, s.avail, 3, height)
	m.hits = append(m.hits, footHits...)
	lines = append(lines, s.row(""), s.row(footer))
	return lines
}

// renderCompactListItem 渲染紧致 2 行模型条目：
// Line 1: 游标 + 厂商徽记 + L1 粗体模型 ID  |  右侧紧致能力微标（视觉/推理/生图）
// Line 2: 退后 L4 厂商名 · owned_by · 推理档位  |  右侧池账号深度
func (m *modelsBrowserModel) renderCompactListItem(p pickerPalette, visIdx, width int) (string, string) {
	it := m.items[m.visible[visIdx]]
	sel := visIdx == m.selected

	// 右侧能力微标（精炼不拥挤）
	var capTags []string
	if it.hasVision {
		capTags = append(capTags, ofInk(p, "✦视觉", ofGood))
	}
	if it.hasReason {
		capTags = append(capTags, ofInk(p, "◈推理", ofDeep))
	}
	if it.hasImgOut {
		capTags = append(capTags, ofInk(p, "▣生图", ofWarn))
	}
	right1 := strings.Join(capTags, " ")
	lead := ofCursor(p, sel) + ofBrandBadge(p, it.primaryP) + " "
	idBudget := maxInt(10, width-ofSize(lead)-ofSize(right1)-2)
	idText := ofCut(lsCleanLine(it.model.ID), idBudget)
	if sel {
		idText = ofHeroInk(p, idText)
	} else {
		idText = ofBold(p, ofInk(p, idText, ofText))
	}
	if m.query != "" {
		idText = terminalHighlight(idText, m.query, p)
	}
	line1 := ofEnds(lead+idText, right1, width)

	// 第二行：退后元信息
	provNames := make([]string, 0, len(it.model.Providers))
	for _, pv := range it.model.Providers {
		provNames = append(provNames, ofBrandOf(pv).name)
	}
	metaParts := []string{}
	if len(provNames) > 0 {
		metaParts = append(metaParts, strings.Join(provNames, "/"))
	}
	if it.model.OwnedBy != "" && !strings.EqualFold(it.model.OwnedBy, it.primaryP) {
		metaParts = append(metaParts, it.model.OwnedBy)
	}
	if len(it.model.ReasoningEfforts) > 0 && width >= 46 {
		metaParts = append(metaParts, strings.Join(it.model.ReasoningEfforts, "/"))
	}
	right2 := ""
	if n := len(it.model.AccountRefs); n > 0 {
		right2 = ofWhisperText(p, fmt.Sprintf("%d 账号", n))
	}
	left2 := "       " + ofWhisperText(p, ofCut(strings.Join(metaParts, " · "), maxInt(8, width-ofSize(right2)-9)))
	line2 := ofEnds(left2, right2, width)
	return line1, line2
}

// renderModelCardsPaged 渲染 2 列整卡不腰斩分页网格（每卡 6 行）。
func (m *modelsBrowserModel) renderModelCardsPaged(
	p pickerPalette,
	width, room, startY int,
) (lines []string, hits []modelsCardHit, cols int, pages [][]int, activePage int) {
	cols = 1
	if width >= ofGridMinTwoCols {
		cols = 2
	}
	const cardH = 6
	rowsPerPage := maxInt(1, (room+1)/(cardH+1))
	perPage := rowsPerPage * cols

	for i := 0; i < len(m.visible); i += perPage {
		end := minInt(len(m.visible), i+perPage)
		batch := make([]int, 0, end-i)
		for j := i; j < end; j++ {
			batch = append(batch, j)
			if j == m.selected {
				activePage = len(pages)
			}
		}
		pages = append(pages, batch)
	}
	if len(pages) == 0 {
		return ofCard(p, "模型目录", []string{ofDimText(p, "没有匹配的模型 · Esc 清空筛选或按 0 返回全部厂商")}, width, ofToneDim), nil, cols, nil, 0
	}
	pageIdxs := pages[activePage]
	halfW := (width - ofCardGap) / 2

	makeSpec := func(visIdx int) ofCardSpec {
		it := m.items[m.visible[visIdx]]
		sel := visIdx == m.selected
		tone := ofToneDim
		if it.hasVision && it.hasReason {
			tone = ofToneGood
		}
		return ofCardSpec{
			Selected: sel,
			Tone:     tone,
			Lines: func(w int) []string {
				b := ofBrandOf(it.primaryP)
				provPill := ""
				if it.primaryP != "" {
					provPill = ofPill(p, b.name, b.color)
				} else if it.model.OwnedBy != "" {
					provPill = ofGhostChip(p, it.model.OwnedBy)
				}
				lead := ofCursor(p, sel) + ofBrandBadge(p, it.primaryP) + " "
				idCap := maxInt(10, w-ofSize(lead)-ofSize(provPill)-2)
				idStr := ofHeroInk(p, ofCut(lsCleanLine(it.model.ID), idCap))
				l1 := ofEnds(lead+idStr, provPill, w)

				// Line 2: 能力徽章带
				var caps []string
				if it.hasVision {
					caps = append(caps, ofPill(p, "✦ 视觉", ofGood))
				}
				if it.hasReason {
					lbl := "◈ 推理"
					if len(it.model.ReasoningEfforts) > 0 {
						lbl = fmt.Sprintf("◈ 推理·%d档", len(it.model.ReasoningEfforts))
					}
					caps = append(caps, ofPill(p, lbl, ofDeep))
				}
				if it.hasImgOut {
					caps = append(caps, ofPill(p, "▣ 生图", ofWarn))
				}
				if len(caps) == 0 {
					caps = append(caps, ofDimText(p, "标准文本对话"))
				}
				l2 := "  " + ofCut(strings.Join(caps, " "), maxInt(8, w-2))

				// Line 3: 归属 + 账号池覆盖度
				acctN := len(it.model.AccountRefs)
				acctStr := "无直连账号引用"
				if acctN > 0 {
					acctStr = fmt.Sprintf("池覆盖 %d 个账号", acctN)
				}
				owner := it.model.OwnedBy
				if owner == "" {
					owner = b.name
				}
				poolPct := mathMinFloat(100, float64(acctN)*16)
				l3 := ofEnds(
					"  "+ofDimText(p, ofCut(owner+" · "+acctStr, maxInt(10, w-14))),
					ofMeter(p, poolPct, 8, b.from, b.to),
					w,
				)

				// Line 4: 快捷调用预览
				cmdPreview := modelQuickLaunchCmd(it.model)
				l4 := ofEnds(
					"  "+ofWhisperText(p, "❯ "+ofCut(cmdPreview, maxInt(10, w-12))),
					ofWhisperText(p, "y 复制"),
					w,
				)
				return []string{l1, l2, l3, l4}
			},
		}
	}

	for i := 0; i < len(pageIdxs); i += cols {
		if i > 0 {
			lines = append(lines, "")
		}
		rowY := startY + len(lines)
		if cols == 2 && i+1 < len(pageIdxs) {
			v1, v2 := pageIdxs[i], pageIdxs[i+1]
			rendered := ofBeside(p, width, makeSpec(v1), makeSpec(v2))
			lines = append(lines, rendered...)
			hits = append(hits,
				modelsCardHit{x: 3, y: rowY, width: halfW, height: len(rendered), index: v1},
				modelsCardHit{x: 3 + halfW + ofCardGap, y: rowY, width: width - halfW - ofCardGap, height: len(rendered), index: v2},
			)
		} else {
			v1 := pageIdxs[i]
			cw := width
			if cols == 2 && len(pageIdxs) > 1 {
				cw = halfW
			}
			rendered := ofBeside(p, cw, makeSpec(v1))
			lines = append(lines, rendered...)
			hits = append(hits, modelsCardHit{x: 3, y: rowY, width: cw, height: len(rendered), index: v1})
		}
	}
	return lines, hits, cols, pages, activePage
}

func mathMinFloat(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}
