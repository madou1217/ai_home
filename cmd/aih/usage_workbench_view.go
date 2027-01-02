package main

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/managementops"
)

// usage_workbench_view.go：OpenFactory「Usage」页全屏渲染器（对照 screen-usage.png）。
// 包含：左侧导航栏（迷你 7 日波形 + Top 账号细横条）、4 格 KPI 瓦片、多层平滑 Braille 波形 + 日期峰值标注、
// 消耗速率估算卡、当前额度卡、7×24 分时活跃热力图、以及并排的「按项目 / 按模型」拆解卡片。

func managementopsScanQuery(provider string) managementops.UsageQuery {
	now := time.Now()
	q, _ := managementops.ParseUsageQuery("", "", provider, "", "", 20, true, now)
	return q
}

func (m *usageWorkbenchModel) periodTitle() string {
	switch m.days {
	case 1:
		return "今日"
	case 30:
		return "近 30 天"
	default:
		return "近 7 天"
	}
}

func (m *usageWorkbenchModel) nextPeriodTitle() string {
	switch m.days {
	case 7:
		return "30天"
	case 30:
		return "今日"
	default:
		return "7天"
	}
}

func (m *usageWorkbenchModel) sidebarSummary() ofSidebarSummary {
	snap := ofSidebarSummary{
		UsageLoaded: !m.loading,
		UsageDays7:  m.snap.DailyTotal,
	}
	if m.snap.TotalFresh > 0 {
		snap.UsageLabel = fmt.Sprintf("%s 新 · %s", formatTokenCount(m.snap.TotalFresh), m.periodTitle())
	} else if m.snap.TotalTokens > 0 {
		snap.UsageLabel = fmt.Sprintf("%s tokens · %s", formatTokenCount(m.snap.TotalTokens), m.periodTitle())
	}
	for _, a := range m.accounts {
		snap.AccountsTotal++
		if a.Account.Enabled && a.Configured && !a.RuntimeBlocked {
			snap.AccountsOK++
		}
		w := lsWindowsOf(a)
		worst := w.long
		if w.short != nil && (worst == nil || *w.short < *worst) {
			worst = w.short
		}
		if worst == nil {
			continue
		}
		snap.Accounts = append(snap.Accounts, ofSidebarAccountItem{
			Provider:   a.Account.Provider,
			Label:      fmt.Sprintf("#%d", a.Account.CLIAccountID),
			AccountRef: a.Account.AccountRef,
			RemainPct:  worst,
		})
	}
	sort.Slice(snap.Accounts, func(i, j int) bool {
		return *snap.Accounts[i].RemainPct < *snap.Accounts[j].RemainPct
	})
	if len(m.sessions) > 0 {
		var tmp cockpitSnapshot
		applyCockpitSessions(&tmp, m.sessions)
		snap.SessionsLoaded = true
		snap.SessionsTotal = tmp.sidebar.SessionsTotal
		snap.SessionsRunning = tmp.sidebar.SessionsRunning
		snap.SessionsWaiting = tmp.sidebar.SessionsWaiting
		snap.SessionsQuiet = tmp.sidebar.SessionsQuiet
		snap.Sessions = tmp.sidebar.Sessions
	}
	return snap
}

func (m *usageWorkbenchModel) frame(width, height int, now time.Time) []string {
	p := newPickerPalette()
	m.hits = nil
	m.navHits = nil
	if width < 28 || height < 10 {
		return []string{"  " + ofCut("用量看板 · 请放大终端窗口", maxInt(1, width-3)), "  q 退出"}
	}
	s := newOFScreen(p, width)
	grow, _ := ofGrowFactor(m.growStart, now)

	stats := []ofStat{
		{dot: ofPink, words: m.periodTitle()},
	}
	if m.snap.HasData {
		stats = append(stats,
			ofStat{dot: ofDeep, words: formatTokenCount(m.snap.TotalTokens) + " tokens"},
			ofStat{dot: ofGood, words: formatUsageCost(m.snap.TotalCostUSD)},
		)
	}
	if m.loading || m.scanning {
		stats = append(stats, ofStat{dot: ofWarn, words: "同步中", hot: true})
	}
	navLine, navHits := ofRenderNavDock(p, ofViewUsage, "", s.avail, 3, 2)
	m.navHits = navHits
	top := []string{s.row(ofTopBar(p, s.avail, "用量看板", stats)), s.row(navLine)}

	mainX := 3
	if s.side > 0 {
		mainX += s.side + 2
	}

	// 页头：标题 + 周期切换胶囊 + 子页 Tab
	periodPill := ofPill(p, "d "+m.periodTitle()+" › "+m.nextPeriodTitle(), ofPink)
	if m.scanNote != "" {
		periodPill = ofDimText(p, m.scanNote) + "  " + periodPill
	}
	m.hits = append(m.hits, terminalActionHit{
		x:      mainX + s.main - ofSize(ofPill(p, "d "+m.periodTitle()+" › "+m.nextPeriodTitle(), ofPink)),
		y:      3,
		width:  ofSize(ofPill(p, "d "+m.periodTitle()+" › "+m.nextPeriodTitle(), ofPink)),
		action: "period",
	})

	subText := "本机实时聚合 · 不依赖远程服务"
	if m.provider != "" {
		subText = "Provider: " + m.provider + " · " + subText
	}
	if m.snap.LatestHourMS > 0 {
		subText += " · 数据至 " + time.UnixMilli(m.snap.LatestHourMS).In(now.Location()).Format("01-02 15:00")
	}
	if m.loading {
		subText = ofSpinner(p, m.animFrame) + " 正在读取用量投影…"
	} else if m.scanning {
		subText = ofSpinner(p, m.animFrame) + " " + m.scanNote
	}

	tabNames := []string{"概览", "模型", "会话", "额度"}
	tabParts := make([]string, 0, len(tabNames))
	tx := mainX
	for i, name := range tabNames {
		text := ofDimText(p, " "+name+" ")
		if usageWorkbenchTab(i) == m.tab {
			text = ofPill(p, name, ofPink)
		}
		m.hits = append(m.hits, terminalActionHit{x: tx, y: 5, width: ofSize(text), action: fmt.Sprintf("tab-%d", i)})
		tx += ofSize(text) + 2
		tabParts = append(tabParts, text)
	}
	tabLine := strings.Join(tabParts, "  ")
	if m.editing {
		tabLine = ofEnds(ofInk(p, "❯ ", ofPink)+truncateInputTail(m.query, maxInt(6, s.main-26))+ofInk(p, "▏", ofPink), ofDimText(p, "Enter 确认  Esc 清空"), s.main)
	} else if m.query != "" {
		tabLine += "   " + ofDimText(p, "筛选 ") + ofBold(p, m.query)
	}

	head := []string{
		ofEnds(ofBold(p, "用量看板"), periodPill, s.main),
		ofDimText(p, ofCut(subText, s.main)),
		tabLine,
		"",
	}

	var body []string
	switch {
	case m.finder != nil && m.finder.open:
		body = m.finder.render(p, s.main, maxInt(10, height-len(top)-len(head)-2), len(top)+len(head)+1)
	case m.help:
		body = m.renderHelp(p, s.main)
	case m.loading && !m.snap.HasData:
		body = ofCard(p, "读取中", []string{ofSpinner(p, m.animFrame) + " " + ofDimText(p, "正在聚合 "+m.periodTitle()+" 用量与账号额度…")}, s.main, ofTonePink)
	default:
		switch m.tab {
		case usageTabModels:
			body = m.renderModelsTab(p, s.main, grow)
		case usageTabSessions:
			body = m.renderSessionsTab(p, s.main, now)
		case usageTabLimits:
			body = m.renderLimitsCard(p, s.main, grow, now, true)
		default:
			body = m.renderOverview(p, s.main, grow, now)
		}
	}

	mid := height - len(top) - 2
	room := maxInt(1, mid-len(head))
	m.pageSize = room
	m.scrollTotal = len(body)
	window, offset := ofWindow(body, room, m.offset, -1, -1)
	m.offset = offset

	// 侧栏
	if s.side > 0 {
		sideLines, sideHits, _ := renderOFSidebar(p, ofViewUsage, m.sidebarSummary(), s.side, mid, m.animFrame, false, -1, len(top)+1)
		s.sideLines = sideLines
		for _, sh := range sideHits {
			m.hits = append(m.hits, terminalActionHit{
				x:      sh.x,
				y:      sh.y,
				width:  sh.width,
				action: "nav:" + string(sh.req.View),
			})
		}
	}

	actions := []terminalAction{
		{"d", m.nextPeriodTitle(), "period"},
		{"Tab", "切换分栏", ""},
		{"↑↓", "滚动", ""},
		{"/", "筛选", "search"},
		{"r", "刷新", "refresh"},
		{"Ctrl+K", "跳转", "finder"},
		{"?", "键位", "help"},
		{"q", "退出", "quit"},
	}
	if m.returnToOwner {
		actions[len(actions)-1].label = "返回"
	}
	if m.finder != nil && m.finder.open {
		actions = []terminalAction{{"↑↓", "选择", ""}, {"Enter", "跳转", ""}, {"Esc", "关闭", ""}}
	}
	right := now.Format("15:04")
	if len(body) > room {
		right = lsPageLabel(offset, room, len(body))
	}
	footBar, footHits := terminalActionBar(p, actions, right, s.avail, 3, height)
	m.hits = append(m.hits, footHits...)
	foot := []string{s.row(""), s.row(footBar)}

	mainLines := append(append([]string(nil), head...), window...)
	out := append(append([]string(nil), top...), s.compose(mainLines, mid, ofBrandSignature(p, ""))...)
	out = append(out, foot...)
	if len(out) > height {
		out = out[:height]
	}
	return out
}

func (m *usageWorkbenchModel) renderOverview(p pickerPalette, width int, grow float64, now time.Time) []string {
	var body []string

	// 1. 4 格 KPI 瓦片行
	cachePct := "—"
	if denom := m.snap.TotalFresh + m.snap.TotalCache; denom > 0 {
		cachePct = fmt.Sprintf("%.0f%%", float64(m.snap.TotalCache)/float64(denom)*100)
	}
	deltaSub := ofDimText(p, "无上周期数据")
	if m.snap.PrevTotal > 0 {
		diffPct := (float64(m.snap.TotalTokens) - float64(m.snap.PrevTotal)) / float64(m.snap.PrevTotal) * 100
		arrow, c := "↑", ofPink
		if diffPct < 0 {
			arrow, c = "↓", ofGood
		}
		deltaSub = ofInk(p, fmt.Sprintf("%s %.0f%%", arrow, math.Abs(diffPct)), c) + " " + ofDimText(p, "较上周期")
	}
	sessCount := m.snap.DistinctSessions
	if sessCount <= 0 {
		sessCount = len(m.snap.TopSessions)
	}
	tiles := []ofTileSpec{
		{Title: "调用 Calls", Value: formatCommaInt64(m.snap.TotalCalls), Sub: ofDimText(p, fmt.Sprintf("%s 个会话", formatCommaInt64(int64(sessCount)))), ValueRGB: [3]int{120, 180, 255}, HasColor: true},
		{Title: "总 Tokens", Value: formatTokenCount(m.snap.TotalTokens), Sub: deltaSub, ValueRGB: ofPink, HasColor: true},
		{Title: "新 / 缓存", Value: formatTokenCount(m.snap.TotalFresh), Sub: ofDimText(p, "缓存 "+formatTokenCount(m.snap.TotalCache)+" ("+cachePct+")"), ValueRGB: ofDeep, HasColor: true},
		{Title: "估算成本", Value: formatUsageCost(m.snap.TotalCostUSD), Sub: ofDimText(p, m.periodTitle()), ValueRGB: ofGood, HasColor: true},
	}
	body = append(body, ofTileRow(p, width, tiles)...)

	// 2. Tokens 波形与 Provider 拆解主卡片（对照 screen-usage.png）
	body = append(body, "")
	body = append(body, m.renderTokensCard(p, width, grow, now)...)

	// 3. 消耗速率估算卡片（仅当真实账号数据可诚实估算时出现）
	if paceCard := m.renderPaceCard(p, width, now); len(paceCard) > 0 {
		body = append(body, "")
		body = append(body, paceCard...)
	}

	// 4. 当前额度 Limits now 卡片
	if limitsCard := m.renderLimitsCard(p, width, grow, now, false); len(limitsCard) > 0 {
		body = append(body, "")
		body = append(body, limitsCard...)
	}

	// 5. 7×24 分时活跃热力图卡片
	if heatCard := m.renderHourlyCard(p, width, now); len(heatCard) > 0 {
		body = append(body, "")
		body = append(body, heatCard...)
	}

	// 6. 并排：按项目 By project + 按模型 By model
	var splitCards []ofCardSpec
	if len(m.snap.ByProject) > 0 {
		splitCards = append(splitCards, m.projectCardSpec(p))
	}
	if len(m.snap.ByModel) > 0 {
		splitCards = append(splitCards, m.modelCardSpec(p))
	}
	if len(splitCards) > 0 {
		body = append(body, "")
		if width >= ofGridMinTwoCols && len(splitCards) == 2 {
			body = append(body, ofBeside(p, width, splitCards...)...)
		} else {
			for i, c := range splitCards {
				if i > 0 {
					body = append(body, "")
				}
				body = append(body, ofBeside(p, width, c)...)
			}
		}
	}

	return body
}

func (m *usageWorkbenchModel) renderTokensCard(p pickerPalette, width int, grow float64, now time.Time) []string {
	title := "Tokens · " + m.periodTitle()
	if !m.snap.HasData {
		return ofCard(p, title, []string{ofDimText(p, "当前时间范围内暂无 Token 消耗记录（可按 d 切换周期或 R 触发后台扫描）")}, width, ofToneDim)
	}
	return ofBeside(p, width, ofCardSpec{
		Title: title,
		Lines: func(w int) []string {
			lines := make([]string, 0, 20)
			summaryLeft := ofBold(p, formatTokenCount(m.snap.TotalFresh)) + " " + ofDimText(p, "新 tokens")
			if m.snap.TotalCache > 0 {
				summaryLeft += " " + ofDimText(p, "· "+formatTokenCount(m.snap.TotalCache)+" 缓存")
			}
			summaryRight := ""
			if m.snap.PrevTotal > 0 {
				summaryRight = ofDimText(p, "上一周期 "+formatTokenCount(m.snap.PrevTotal))
			}
			lines = append(lines, ofEnds(summaryLeft, summaryRight, w), "")

			chartH := 6
			if m.days == 1 {
				// 今日：24 小时曲线
				hourVals := make([]float64, 24)
				peakH := 0
				var peakV float64
				for h := 0; h < 24; h++ {
					hourVals[h] = float64(m.snap.Hourly[6][h])
					if hourVals[h] > peakV {
						peakV = hourVals[h]
						peakH = h
					}
				}
				lines = append(lines, ofCurve(p, hourVals, w, chartH, ofDeep, ofPink, grow, 0)...)
				axis := usageAlignedAxis(w, []string{"00:00", "06:00", "12:00", "18:00", "23:00"}, -1, p)
				lines = append(lines, axis)
				if peakV > 0 {
					lines = append(lines, ofDimText(p, fmt.Sprintf("峰值时段 %02d:00 · %s", peakH, formatTokenCount(int64(peakV)))))
				}
			} else {
				// 7 天 / 30 天：双层堆叠（下层缓存暗紫 + 上层新 token 青粉）
				hasCache := m.snap.TotalCache > 0
				var curveLines []string
				if hasCache {
					curveLines = ofCurves(
						p,
						[][]float64{m.snap.DailyCache, m.snap.DailyFresh},
						w,
						chartH,
						[][2][3]int{
							{{96, 84, 152}, {132, 108, 198}},
							{ofPink, ofDeep},
						},
						grow,
					)
				} else {
					curveLines = ofCurve(p, m.snap.DailyTotal, w, chartH, ofDeep, ofPink, grow, 0)
				}
				lines = append(lines, curveLines...)

				// 日期与数值标注
				peakIdx := 0
				for i, v := range m.snap.DailyTotal {
					if v > m.snap.DailyTotal[peakIdx] {
						peakIdx = i
					}
				}
				if m.days == 7 && w >= 52 {
					dayLabels := make([]string, 7)
					valLabels := make([]string, 7)
					for i, k := range m.snap.DayKeys {
						if i == 6 {
							dayLabels[i] = "今日"
						} else if t, err := time.Parse("2006-01-02", k); err == nil {
							dayLabels[i] = t.Format("01-02")
						} else {
							dayLabels[i] = k
						}
						v := int64(m.snap.DailyTotal[i])
						if v > 0 {
							valLabels[i] = formatTokenCount(v)
						} else {
							valLabels[i] = "0"
						}
					}
					lines = append(lines, usageAlignedAxis(w, dayLabels, 6, p))
					lines = append(lines, usageAlignedAxis(w, valLabels, peakIdx, p))
				} else {
					firstDay := m.snap.DayKeys[0]
					lastDay := "今日"
					if len(firstDay) >= 10 {
						firstDay = firstDay[5:]
					}
					peakNote := ""
					if m.snap.DailyTotal[peakIdx] > 0 {
						pk := m.snap.DayKeys[peakIdx]
						if len(pk) >= 10 {
							pk = pk[5:]
						}
						peakNote = fmt.Sprintf("峰值 %s: %s", pk, formatTokenCount(int64(m.snap.DailyTotal[peakIdx])))
					}
					lines = append(lines, ofEnds(ofDimText(p, firstDay), ofDimText(p, lastDay), w))
					if peakNote != "" {
						lines = append(lines, ofInk(p, peakNote, ofPink))
					}
				}
			}

			// Provider 横向拆解条（对照 screen-usage.png 图例区）
			if len(m.snap.ByProvider) > 0 {
				lines = append(lines, "")
				lines = append(lines, ofEnds("", ofDimText(p, ofLeft("新", 9)+" "+ofLeft("缓存", 9)+" "+ofLeft("成本", 9)), w))
				maxP := m.snap.ByProvider[0].Total
				if maxP <= 0 {
					maxP = 1
				}
				nameCol := minInt(22, maxInt(14, w/4))
				barW := w - nameCol - 32
				for i, pr := range m.snap.ByProvider {
					if i >= 6 {
						break
					}
					b := ofBrandOf(pr.Provider)
					left := ofPad(ofMark(p, pr.Provider)+" "+ofBold(p, ofCut(b.name, nameCol-3)), nameCol)
					if barW >= 8 {
						pct := float64(pr.Total) / float64(maxP) * 100 * grow
						left += ofMeter(p, pct, barW, b.from, b.to)
					}
					right := ofLeft(ofBold(p, formatTokenCount(pr.Fresh)), 9) + " " +
						ofLeft(ofDimText(p, formatTokenCount(pr.Cache)), 9) + " " +
						ofLeft(ofInk(p, formatUsageCost(pr.CostUSD), ofGood), 9)
					lines = append(lines, ofEnds(left, right, w))
				}
			}
			return lines
		},
	})
}

func usageAlignedAxis(width int, labels []string, highlightIdx int, p pickerPalette) string {
	n := len(labels)
	if n == 0 {
		return ""
	}
	if n == 1 {
		return ofDimText(p, labels[0])
	}
	var out string
	for i, lbl := range labels {
		spot := int(math.Round(float64(i) * float64(width-1) / float64(n-1)))
		lw := displayWidth(lbl)
		from := spot
		if i > 0 && i < n-1 {
			from = spot - lw/2
		} else if i == n-1 {
			from = width - lw
		}
		cur := ofSize(out)
		minFrom := cur
		if i > 0 {
			minFrom = cur + 1
		}
		if from < minFrom {
			from = minFrom
		}
		if from+lw > width {
			from = maxInt(minFrom, width-lw)
		}
		if from+lw > width {
			continue
		}
		styled := ofDimText(p, lbl)
		if i == highlightIdx {
			styled = ofInk(p, lbl, ofPink)
		}
		out = ofPad(out, from) + styled
	}
	return out
}

// renderPaceCard 仅根据真实已用比例 + 真实重置时间推算窗口速率（无数据时直接省略）。
func (m *usageWorkbenchModel) renderPaceCard(p pickerPalette, width int, now time.Time) []string {
	if width < 68 || len(m.accounts) == 0 {
		return nil
	}
	type paceRow struct {
		account     *lsAccount
		label       string
		usedPct     float64
		resetAt     time.Time
		windowDur   time.Duration
		runOutDur   time.Duration
		willRunOut  bool
		exhausted   bool
	}
	var rows []paceRow
	for _, a := range m.accounts {
		if a.APIKeyMode || !a.Configured || !a.Account.Enabled {
			continue
		}
		for _, q := range lsStructuredQuotas(a) {
			if q.resetAtMS <= 0 {
				continue
			}
			resetAt := time.UnixMilli(q.resetAtMS)
			rem := resetAt.Sub(now)
			if rem <= 0 {
				continue
			}
			used := 100.0 - q.remaining
			if used <= 0 {
				continue
			}
			var winDur time.Duration
			lowLbl := strings.ToLower(q.label)
			switch {
			case strings.Contains(lowLbl, "5h"):
				winDur = 5 * time.Hour
			case strings.Contains(lowLbl, "week"):
				winDur = 7 * 24 * time.Hour
			case strings.Contains(lowLbl, "30d") || strings.Contains(lowLbl, "month"):
				winDur = 30 * 24 * time.Hour
			default:
				continue
			}
			elapsed := winDur - rem
			if elapsed < 10*time.Minute && used < 100 {
				continue
			}
			pr := paceRow{
				account:   a,
				label:     q.label,
				usedPct:   used,
				resetAt:   resetAt,
				windowDur: winDur,
				exhausted: used >= 99.5,
			}
			if !pr.exhausted && elapsed > 0 {
				ratePerHour := used / elapsed.Hours()
				if ratePerHour > 0 {
					hoursLeft := q.remaining / ratePerHour
					runOut := time.Duration(hoursLeft * float64(time.Hour))
					if runOut < rem {
						pr.willRunOut = true
						pr.runOutDur = runOut
					}
				}
			}
			rows = append(rows, pr)
			break
		}
	}
	if len(rows) == 0 {
		return nil
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].exhausted != rows[j].exhausted {
			return rows[i].exhausted
		}
		if rows[i].willRunOut != rows[j].willRunOut {
			return rows[i].willRunOut
		}
		return rows[i].usedPct > rows[j].usedPct
	})
	if len(rows) > 5 {
		rows = rows[:5]
	}
	tone := ofToneDim
	for _, r := range rows {
		if r.exhausted || r.willRunOut {
			tone = ofToneWarn
			break
		}
	}
	return ofBeside(p, width, ofCardSpec{
		Title: "按当前消耗进度估算",
		Tone:  tone,
		Lines: func(w int) []string {
			whoW := 22
			msgW := 26
			barW := maxInt(10, w-whoW-msgW-4)
			out := make([]string, 0, len(rows)+1)
			for _, r := range rows {
				b := ofBrandOf(r.account.Account.Provider)
				who := ofMark(p, r.account.Account.Provider) + " " + ofCut(b.name+" #"+strconv.FormatInt(r.account.Account.CLIAccountID, 10), whoW-4)
				rem := r.resetAt.Sub(now)
				var bar, words string
				switch {
				case r.exhausted:
					bar = ofDimText(p, strings.Repeat("╌", barW))
					words = ofInk(p, "已耗尽 · "+formatCompactDuration(rem)+"后重置", ofWarn)
				case r.willRunOut:
					pos := int(math.Round(float64(r.runOutDur) / float64(rem) * float64(barW)))
					pos = maxInt(1, minInt(barW-1, pos))
					bar = ofMeter(p, 100, pos-1, b.from, b.to) +
						ofInk(p, "●", ofWarn) +
						ofDimText(p, strings.Repeat("╌", maxInt(0, barW-pos)))
					words = ofInk(p, "预计 "+formatCompactDuration(r.runOutDur)+"后耗尽", ofWarn)
				default:
					bar = ofMeter(p, 100, barW, b.from, b.to)
					words = ofDimText(p, "预计可持续至本周期重置")
				}
				out = append(out, ofEnds(ofPad(who, whoW)+bar, ofCut(words, msgW), w))
			}
			out = append(out, strings.Repeat(" ", whoW)+ofEnds(ofDimText(p, "现在"), ofDimText(p, "下次重置"), barW))
			return out
		},
	})
}

func formatCompactDuration(d time.Duration) string {
	if d <= 0 {
		return "0m"
	}
	if d >= 48*time.Hour {
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
	if d >= time.Hour {
		h := int(d.Hours())
		m := int(d.Minutes()) % 60
		if m > 0 && h < 12 {
			return fmt.Sprintf("%dh%dm", h, m)
		}
		return fmt.Sprintf("%dh", h)
	}
	return fmt.Sprintf("%dm", maxInt(1, int(d.Minutes())))
}

func formatCommaInt64(n int64) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := strconv.FormatInt(n, 10)
	if len(s) <= 3 {
		if neg {
			return "-" + s
		}
		return s
	}
	var out strings.Builder
	if neg {
		out.WriteByte('-')
	}
	rem := len(s) % 3
	if rem > 0 {
		out.WriteString(s[:rem])
		if len(s) > rem {
			out.WriteByte(',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			out.WriteByte(',')
		}
		out.WriteString(s[i : i+3])
	}
	return out.String()
}

func (m *usageWorkbenchModel) renderLimitsCard(p pickerPalette, width int, grow float64, now time.Time, full bool) []string {
	type item struct {
		a      *lsAccount
		quotas []lsQuotaRow
		worst  float64
	}
	needle := strings.ToLower(strings.TrimSpace(m.query))
	var list []item
	for _, a := range m.accounts {
		qs := lsStructuredQuotas(a)
		if len(qs) == 0 {
			continue
		}
		if needle != "" && !strings.Contains(lsAccountSearchText(a), needle) {
			continue
		}
		worst := 100.0
		for _, q := range qs {
			if q.remaining < worst {
				worst = q.remaining
			}
		}
		list = append(list, item{a: a, quotas: qs, worst: worst})
	}
	if len(list) == 0 {
		if !full {
			return nil
		}
		return ofCard(p, "当前额度", []string{ofDimText(p, "暂无带额度快照的账号")}, width, ofToneDim)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].worst < list[j].worst
	})
	if !full && len(list) > 6 {
		list = list[:6]
	}
	tone := ofToneDim
	if list[0].worst <= 15 {
		tone = ofToneWarn
	}
	return ofBeside(p, width, ofCardSpec{
		Title: "当前额度 · Limits now",
		Meta:  fmt.Sprintf("%d 个账号", len(list)),
		Tone:  tone,
		Lines: func(w int) []string {
			whoW := 22
			if w < 72 {
				whoW = 16
			}
			barW := maxInt(8, minInt(30, w-whoW-42))
			out := make([]string, 0, len(list)*2)
			for _, it := range list {
				b := ofBrandOf(it.a.Account.Provider)
				for qi, q := range it.quotas {
					if !full && qi >= 2 {
						break
					}
					who := ""
					if qi == 0 {
						who = ofMark(p, it.a.Account.Provider) + " " + ofCut(b.name+" #"+strconv.FormatInt(it.a.Account.CLIAccountID, 10), whoW-4)
					}
					from, to := ofHeat(q.remaining, it.a.Account.Provider)
					resetStr := ""
					if q.resetAtMS > 0 {
						resetStr = ofDimText(p, quotaResetText("", time.UnixMilli(q.resetAtMS), now))
					}
					left := ofPad(who, whoW) + ofMeter(p, q.remaining*grow, barW, from, to) + " " +
						ofLeft(ofPercent(p, q.remaining), 4) + "  " + ofDimText(p, ofCut(q.label, 14))
					out = append(out, ofEnds(left, resetStr, w))
				}
			}
			return out
		},
	})
}

func (m *usageWorkbenchModel) renderHourlyCard(p pickerPalette, width int, now time.Time) []string {
	if !m.snap.HasHourly || width < 64 {
		return nil
	}
	var maxV int64
	peakD, peakH := 0, 0
	for d := 0; d < 7; d++ {
		for h := 0; h < 24; h++ {
			if m.snap.Hourly[d][h] > maxV {
				maxV = m.snap.Hourly[d][h]
				peakD, peakH = d, h
			}
		}
	}
	if maxV <= 0 {
		return nil
	}
	shades := [5]float64{0.18, 0.38, 0.60, 0.82, 1.0}
	nowHour := now.Hour()
	return ofBeside(p, width, ofCardSpec{
		Title: "分时活跃热力图 · 近 7 天",
		Lines: func(w int) []string {
			each := minInt(4, maxInt(1, (w-8)/24))
			blockW := maxInt(1, each-1)
			gap := strings.Repeat(" ", each-blockW)
			out := make([]string, 0, 10)
			for d := 0; d < 7; d++ {
				lbl := m.snap.HourlyDayKeys[d]
				if d == 6 {
					lbl = "今日"
				} else if len(lbl) >= 10 {
					lbl = lbl[5:]
				}
				rowLbl := ofPad(ofDimText(p, lbl), 7)
				if d == 6 {
					rowLbl = ofPad(ofBold(p, lbl), 7)
				}
				var sb strings.Builder
				sb.WriteString(rowLbl)
				for h := 0; h < 24; h++ {
					if d == 6 && h > nowHour {
						sb.WriteString(strings.Repeat(" ", each))
						continue
					}
					v := m.snap.Hourly[d][h]
					if v <= 0 {
						sb.WriteString(ofRaw(p, strings.Repeat("·", blockW), ofLineRGB(p)) + gap)
						continue
					}
					k := int(math.Floor(math.Pow(float64(v)/float64(maxV), 0.5) * 5))
					if k > 4 {
						k = 4
					}
					if p.depth == depthNone {
						glyphs := [5]string{"░", "▒", "▒", "▓", "█"}
						sb.WriteString(strings.Repeat(glyphs[k], blockW) + gap)
					} else {
						c := mixRGB(p.bgBase(), mixRGB(ofDeep, ofPink, float64(k)/4.0), shades[k])
						sb.WriteString(ofRaw(p, strings.Repeat("█", blockW), c) + gap)
					}
				}
				out = append(out, sb.String())
			}
			// 时刻标尺
			var ruler strings.Builder
			ruler.WriteString(strings.Repeat(" ", 7))
			for _, lbl := range []string{"00:00", "06:00", "12:00", "18:00"} {
				ruler.WriteString(ofPad(ofDimText(p, lbl), each*6))
			}
			out = append(out, ruler.String())
			peakDayLbl := m.snap.HourlyDayKeys[peakD]
			if peakD == 6 {
				peakDayLbl = "今日"
			} else if len(peakDayLbl) >= 10 {
				peakDayLbl = peakDayLbl[5:]
			}
			out = append(out, ofDimText(p, fmt.Sprintf("最活跃时段：%s %02d:00 · %s tokens", peakDayLbl, peakH, formatTokenCount(maxV))))
			return out
		},
	})
}

func (m *usageWorkbenchModel) projectCardSpec(p pickerPalette) ofCardSpec {
	return ofCardSpec{
		Title: "按项目 · By project",
		Lines: func(w int) []string {
			total := m.snap.TotalTokens
			if total <= 0 {
				total = 1
			}
			out := []string{ofEnds("", ofDimText(p, ofLeft("占比", 5)+" "+ofLeft("总计", 8)+" "+ofLeft("成本", 9)), w)}
			limit := minInt(6, len(m.snap.ByProject))
			for i := 0; i < limit; i++ {
				pr := m.snap.ByProject[i]
				pct := float64(pr.Total) / float64(total) * 100
				pctStr := fmt.Sprintf("%.0f%%", pct)
				if pct > 0 && pct < 1 {
					pctStr = "<1%"
				}
				right := ofLeft(ofDimText(p, pctStr), 5) + " " +
					ofLeft(ofBold(p, formatTokenCount(pr.Total)), 8) + " " +
					ofLeft(ofInk(p, formatUsageCost(pr.CostUSD), ofGood), 9)
				out = append(out, ofEnds(ofCut(pr.Project, maxInt(8, w-26)), right, w))
			}
			if len(m.snap.ByProject) > limit {
				out = append(out, ofDimText(p, fmt.Sprintf("还有 %d 个项目", len(m.snap.ByProject)-limit)))
			}
			return out
		},
	}
}

func (m *usageWorkbenchModel) modelCardSpec(p pickerPalette) ofCardSpec {
	return ofCardSpec{
		Title: "按模型 · By model",
		Lines: func(w int) []string {
			total := m.snap.TotalTokens
			if total <= 0 {
				total = 1
			}
			out := []string{ofEnds("", ofDimText(p, ofLeft("占比", 5)+" "+ofLeft("总计", 8)+" "+ofLeft("成本", 9)), w)}
			limit := minInt(6, len(m.snap.ByModel))
			for i := 0; i < limit; i++ {
				md := m.snap.ByModel[i]
				pct := float64(md.Total) / float64(total) * 100
				pctStr := fmt.Sprintf("%.0f%%", pct)
				if pct > 0 && pct < 1 {
					pctStr = "<1%"
				}
				right := ofLeft(ofDimText(p, pctStr), 5) + " " +
					ofLeft(ofBold(p, formatTokenCount(md.Total)), 8) + " " +
					ofLeft(ofInk(p, formatUsageCost(md.CostUSD), ofGood), 9)
				left := ofMark(p, md.Provider) + " " + ofCut(md.Model, maxInt(8, w-29))
				out = append(out, ofEnds(left, right, w))
			}
			if len(m.snap.ByModel) > limit {
				out = append(out, ofDimText(p, fmt.Sprintf("还有 %d 个模型 · Tab 切换查看全部", len(m.snap.ByModel)-limit)))
			}
			return out
		},
	}
}

func (m *usageWorkbenchModel) renderModelsTab(p pickerPalette, width int, grow float64) []string {
	needle := strings.ToLower(strings.TrimSpace(m.query))
	var rows []ofUsageModelItem
	for _, item := range m.snap.ByModel {
		if needle != "" && !strings.Contains(strings.ToLower(item.Provider+" "+item.Model), needle) {
			continue
		}
		rows = append(rows, item)
	}
	if len(rows) == 0 {
		return ofCard(p, "按模型统计", []string{ofDimText(p, "暂无匹配的模型用量记录")}, width, ofToneDim)
	}
	maxTok := rows[0].Total
	if maxTok <= 0 {
		maxTok = 1
	}
	return ofBeside(p, width, ofCardSpec{
		Title: "模型用量明细 · " + m.periodTitle(),
		Meta:  fmt.Sprintf("%d 项", len(rows)),
		Lines: func(w int) []string {
			showBar := w >= 78
			barW := 0
			if showBar {
				barW = 14
			}
			rightW := 6 + 1 + 8 + 1 + 8 + 1 + 9
			nameW := maxInt(14, w-barW-rightW-4)
			headLeft := ofPad(ofDimText(p, "模型"), nameW)
			if showBar {
				headLeft += ofPad(ofDimText(p, "占比"), barW+2)
			}
			headRight := ofLeft(ofDimText(p, "调用"), 6) + " " + ofLeft(ofDimText(p, "新"), 8) + " " + ofLeft(ofDimText(p, "总计"), 8) + " " + ofLeft(ofDimText(p, "成本"), 9)
			out := []string{ofEnds(headLeft, headRight, w)}
			for _, r := range rows {
				b := ofBrandOf(r.Provider)
				left := ofPad(ofMark(p, r.Provider)+" "+ofCut(r.Model, nameW-3), nameW)
				if showBar {
					pct := float64(r.Total) / float64(maxTok) * 100 * grow
					left += ofMeter(p, pct, barW, b.from, b.to) + "  "
				}
				right := ofLeft(ofDimText(p, fmt.Sprint(r.Calls)), 6) + " " +
					ofLeft(ofDimText(p, formatTokenCount(r.Fresh)), 8) + " " +
					ofLeft(ofBold(p, formatTokenCount(r.Total)), 8) + " " +
					ofLeft(ofInk(p, formatUsageCost(r.CostUSD), ofGood), 9)
				out = append(out, ofEnds(left, right, w))
			}
			return out
		},
	})
}

func (m *usageWorkbenchModel) renderSessionsTab(p pickerPalette, width int, now time.Time) []string {
	needle := strings.ToLower(strings.TrimSpace(m.query))
	var rows []ofUsageSessionItem
	for _, item := range m.snap.TopSessions {
		if needle != "" && !strings.Contains(strings.ToLower(item.Provider+" "+item.Model+" "+item.Project+" "+item.SessionID), needle) {
			continue
		}
		rows = append(rows, item)
	}
	if len(rows) == 0 {
		return ofCard(p, "按会话统计", []string{ofDimText(p, "暂无匹配的会话用量记录")}, width, ofToneDim)
	}
	return ofBeside(p, width, ofCardSpec{
		Title: "高频消耗会话 · " + m.periodTitle(),
		Meta:  fmt.Sprintf("%d 条", len(rows)),
		Lines: func(w int) []string {
			out := make([]string, 0, len(rows)*2)
			for i, r := range rows {
				if i >= 30 {
					break
				}
				age := ""
				if r.LastTS > 0 {
					age = relativeTimeLabel(r.LastTS, now)
				}
				sid := shortSessionID(r.SessionID)
				title := ofMark(p, r.Provider) + " " + ofBold(p, ofCut(r.Project, 22)) + "  " + ofDimText(p, ofCut(r.Model, maxInt(10, w-52)))
				right1 := ofBold(p, formatTokenCount(r.Total)) + "  " + ofInk(p, formatUsageCost(r.CostUSD), ofGood)
				line1 := ofEnds(title, right1, w)
				sub := fmt.Sprintf("  %s · %d 次调用 · 新 %s · 缓存 %s", sid, r.Calls, formatTokenCount(r.Fresh), formatTokenCount(r.Cache))
				line2 := ofEnds(ofDimText(p, ofCut(sub, maxInt(12, w-16))), ofDimText(p, age), w)
				out = append(out, line1, line2)
			}
			return out
		},
	})
}

func (m *usageWorkbenchModel) renderHelp(p pickerPalette, width int) []string {
	keys := [][2]string{
		{"d", "切换统计周期：今日 / 近 7 天 / 近 30 天"},
		{"Tab / 1-4", "切换分栏：概览 / 模型 / 会话 / 额度"},
		{"↑↓ / 滚轮 / Space", "滚动页面与翻页"},
		{"/", "按模型、项目或账号关键词筛选"},
		{"r", "立即重读小时级用量投影（毫秒级）"},
		{"R", "在后台触发全量会话扫描并自动刷新"},
		{"a / w / m", "快捷跳转到 账号池 / 会话雷达 / 模型工作台"},
		{"Ctrl+K", "打开全局快速跳转 / 查找面板"},
		{"Esc / q", "清空筛选、关闭帮助或退出"},
	}
	lines := make([]string, 0, len(keys)+2)
	for _, kv := range keys {
		lines = append(lines, ofPad(ofInk(p, kv[0], ofText), 20)+ofDimText(p, kv[1]))
	}
	lines = append(lines, "", ofDimText(p, "所有指标均来自本机 aih.db 真实记录与账号快照，不含任何模拟数据。"))
	return ofCard(p, "用量看板键位", lines, width, ofTonePink)
}
