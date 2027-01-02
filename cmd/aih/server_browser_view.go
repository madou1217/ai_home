package main

import (
	"fmt"
	"strings"
)

// server_browser_view.go：宋瓷风格 Server 集群与节点遥测/配置工作台（Master-Detail 双栏）。
// 实时呈现每台 Server 的系统平台图标（macOS/Ubuntu/Linux/Windows）、AIH/Go 版本、CPU/内存、
// 运行时长、RTT 延迟、账号/模型健康度以及完整非涉密服务配置矩阵；全程无左侧粗装饰竖条。

func buildServerBrowserFrame(m *serverBrowserModel, view serverBrowserView, width, height int) []string {
	p := newPickerPalette()
	s := newOFScreen(p, width)
	inner := s.avail
	m.hits = nil
	m.navHits = nil
	m.detailHits = nil
	m.actionHits = nil
	if width < 28 || height < 10 {
		return []string{s.row("请放大终端窗口"), s.row("q 退出")}
	}
	entries := m.filtered()
	if len(entries) > 0 {
		m.selected = maxInt(0, minInt(m.selected, len(entries)-1))
	} else {
		m.selected = 0
	}

	onlineCnt := 0
	for _, e := range m.entries {
		if t := m.telemetry[ofServerProbeKey(e)]; t != nil && t.Online {
			onlineCnt++
		}
	}
	stats := []ofStat{
		{dot: ofGood, words: fmt.Sprintf("%d/%d 在线", onlineCnt, len(m.entries))},
	}
	if m.probingCount > 0 {
		stats = append(stats, ofStat{dot: ofPink, words: ofSpinnerGlyph(m.frame) + " 探测中", hot: true})
	} else {
		stats = append(stats, ofStat{dot: ofDim, words: view.scope})
	}

	navLine, ruleLine, navHits := ofRenderNavDockWithRule(p, ofViewServers, "", inner, 3, 2)
	m.navHits = navHits
	lines := []string{
		s.row(ofTopBar(p, inner, "Server", stats)),
		s.row(navLine),
		s.row(ruleLine),
	}

	// 标题行 + 筛选状态
	headerLeft := ofHeroInk(p, "Server 集群看台") + "  " + ofWhisperText(p, fmt.Sprintf("共 %d 节点 · Enter 进入%s", len(entries), view.content))
	headerRight := ofDimText(p, "Tab 切详情 · f 设为默认 · r 实时重探")
	if m.editing {
		headerRight = ofInk(p, "❯ ", ofPink) + truncateInputTail(m.query, maxInt(10, inner/3)) + ofInk(p, "▏", ofPink)
	} else if m.query != "" {
		headerRight = ofDimText(p, "筛选 ") + ofBold(p, m.query) + ofWhisperText(p, "  (Esc 清除)")
	}
	lines = append(lines, s.row(ofEnds(headerLeft, headerRight, inner)), "")

	footerRows := 2
	bodyH := maxInt(8, height-len(lines)-footerRows)

	if m.finder != nil && m.finder.open {
		for _, fl := range m.finder.render(p, inner, maxInt(10, bodyH), len(lines)+1) {
			lines = append(lines, s.row(fl))
		}
	} else if len(entries) == 0 {
		for _, cl := range ofCard(p, "节点列表", []string{
			"",
			ofDimText(p, "没有匹配的 Server 节点 · 按 Esc 清空筛选或按 r 重新加载"),
			"",
		}, inner, ofToneDim) {
			lines = append(lines, s.row(cl))
		}
	} else if inner >= 92 {
		// 宽屏主从分栏：左侧节点目录 (~42%) + 右侧系统/配置/能力详情工作台 (~58%)
		leftW := minInt(48, maxInt(36, (inner*42)/100))
		rightW := inner - leftW - 2
		bodyStartY := len(lines) + 1

		leftLines := renderServerMasterPane(p, m, view, entries, leftW, bodyH, 3, bodyStartY)
		rightLines := renderServerDetailPane(p, m, view, entries[m.selected], rightW, bodyH, 3+leftW+2, bodyStartY)

		maxRows := minInt(bodyH, maxInt(len(leftLines), len(rightLines)))
		for i := 0; i < maxRows; i++ {
			lv := ""
			if i < len(leftLines) {
				lv = leftLines[i]
			}
			rv := ""
			if i < len(rightLines) {
				rv = rightLines[i]
			}
			lines = append(lines, s.row(ofPad(ofCut(lv, leftW), leftW)+"  "+ofPad(ofCut(rv, rightW), rightW)))
		}
	} else {
		// 窄屏上下结构：顶部紧凑节点卡片 + 下方完整详情
		listH := minInt(maxInt(7, bodyH*42/100), len(entries)*3+4)
		detailH := maxInt(8, bodyH-listH-1)
		bodyStartY := len(lines) + 1

		leftLines := renderServerMasterPane(p, m, view, entries, inner, listH, 3, bodyStartY)
		for _, l := range leftLines {
			lines = append(lines, s.row(l))
		}
		lines = append(lines, "")
		detailStartY := len(lines) + 1
		rightLines := renderServerDetailPane(p, m, view, entries[m.selected], inner, detailH, 3, detailStartY)
		for _, r := range rightLines {
			lines = append(lines, s.row(r))
		}
	}

	for len(lines) < height-footerRows {
		lines = append(lines, s.row(""))
	}

	msgLine := ofDimText(p, "单击选择节点 · 双击或 Enter 进入"+view.content+" · 点击右侧子标签查看系统信息与服务配置")
	if m.message != "" {
		col := ofWarn
		if m.messageTone == ofToneGood {
			col = ofGood
		} else if m.messageTone == ofTonePink {
			col = ofPink
		}
		msgLine = ofInk(p, "● ", col) + ofInk(p, m.message, col)
	}
	lines = append(lines, s.row(msgLine))
	lines = append(lines, s.row(ofFoot(p, []ofKey{
		{"Enter", "进入" + view.content},
		{"↑↓", "节点"},
		{"1/2/3·Tab", "详情面板"},
		{"f", "设为默认"},
		{"r", "探测"},
		{"/", "筛选"},
		{"q", "退出"},
	}, fmt.Sprintf("%d/%d", minInt(len(entries), m.selected+1), len(entries)), inner)))

	if len(lines) > height {
		lines = lines[:height]
	}
	return lines
}

func renderServerMasterPane(p pickerPalette, m *serverBrowserModel, view serverBrowserView, entries []serverBrowserEntry, width, maxH, originX, originY int) []string {
	innerW := maxInt(20, width-4)
	// 每条节点 3 行内容 + 1 行呼吸留白 = 4 行
	availBody := maxInt(4, maxH-2)
	perPage := maxInt(1, (availBody+1)/4)
	m.pageSize = perPage

	start := (m.selected / perPage) * perPage
	end := minInt(len(entries), start+perPage)

	body := make([]string, 0, availBody)
	for i := start; i < end; i++ {
		if i > start {
			body = append(body, "")
		}
		entry := entries[i]
		selected := i == m.selected
		tel := m.telemetry[ofServerProbeKey(entry)]

		var osFam, osRaw string
		if tel != nil && tel.System != nil {
			osFam = tel.System.OSFamily
			osRaw = tel.System.OS
		}
		brand := ofOSBrandMeta(osFam, osRaw)

		// 状态胶囊
		var pill string
		switch {
		case tel != nil && tel.Probing && !tel.Online:
			pill = ofInk(p, ofSpinnerGlyph(m.frame)+" 探测", ofPink)
		case tel != nil && tel.Online:
			rtt := fmt.Sprintf("%dms", tel.RTTMs)
			if entry.active {
				pill = ofPill(p, "★ "+rtt, ofGood)
			} else if entry.local {
				pill = ofPill(p, "LOCAL · "+rtt, ofGood)
			} else {
				pill = ofPill(p, "● "+rtt, ofGood)
			}
		case entry.local:
			pill = ofPill(p, "LOCAL", ofPink)
		case entry.active:
			pill = ofPill(p, "★ 默认", ofPink)
		case !entry.keyConfigured:
			pill = ofPill(p, "待授权", ofWarn)
		default:
			pill = ofPill(p, "离线", ofDim)
		}

		cursor := "  "
		if selected {
			cursor = ofInk(p, "▸ ", ofPink)
		}
		icon := ofInk(p, brand.Icon, brand.Color)
		nameMax := maxInt(6, innerW-ofSize(pill)-6)
		nameStr := ofCut(lsCleanLine(entry.name), nameMax)
		if selected {
			nameStr = ofBold(p, ofInk(p, nameStr, ofPink))
		} else {
			nameStr = ofBold(p, nameStr)
		}
		row1 := ofEnds(cursor+icon+" "+nameStr, pill, innerW)

		// 第二行：OS + 架构 + AIH 版本 + 硬件规格
		var specParts []string
		if tel != nil && tel.System != nil {
			osShort := tel.System.OSName
			if osShort == "" {
				osShort = brand.Label
			}
			specParts = append(specParts, osShort)
			if tel.System.Arch != "" {
				specParts = append(specParts, tel.System.Arch)
			}
			if tel.System.AIHVersion != "" {
				specParts = append(specParts, "v"+strings.TrimPrefix(tel.System.AIHVersion, "v"))
			}
			if tel.System.CPUCount > 0 {
				hw := fmt.Sprintf("%dC", tel.System.CPUCount)
				if tel.System.MemoryTotalBytes > 0 {
					gb := float64(tel.System.MemoryTotalBytes) / (1024 * 1024 * 1024)
					if gb >= 1 {
						hw += fmt.Sprintf("·%.0fG", gb)
					} else {
						hw += "·" + strings.ReplaceAll(ofFormatBytesCompact(tel.System.MemoryTotalBytes), " ", "")
					}
				}
				specParts = append(specParts, hw)
			}
		} else if entry.local {
			specParts = append(specParts, view.localEndpoint)
		} else {
			specParts = append(specParts, lsCleanLine(entry.endpoint))
		}
		row2 := "    " + ofDimText(p, ofCut(strings.Join(specParts, " · "), maxInt(8, innerW-4)))

		// 第三行：实时遥测摘要（账号 / 模型 / 运行时长）或失败原因
		var row3 string
		switch {
		case tel != nil && tel.Online:
			metaParts := []string{
				fmt.Sprintf("账号 %d/%d", tel.ActiveAccounts, tel.TotalAccounts),
			}
			if tel.ModelsCached > 0 {
				metaParts = append(metaParts, fmt.Sprintf("模型 %d", tel.ModelsCached))
			}
			if tel.UptimeSec > 0 {
				metaParts = append(metaParts, "运行 "+ofFormatUptimeCompact(tel.UptimeSec))
			}
			row3 = "    " + ofInk(p, "● ", ofGood) + ofWhisperText(p, ofCut(strings.Join(metaParts, " · "), maxInt(8, innerW-6)))
		case tel != nil && tel.ErrText != "":
			dotCol := ofWarn
			if entry.local {
				dotCol = ofPink
			}
			row3 = "    " + ofInk(p, "○ ", dotCol) + ofWhisperText(p, ofCut(tel.ErrText, maxInt(8, innerW-6)))
		default:
			row3 = "    " + ofWhisperText(p, ofCut(entry.id, maxInt(8, innerW-4)))
		}

		// 命中区（相对面板顶部 border 占 1 行）
		hitY := originY + 1 + len(body)
		m.hits = append(m.hits, serverBrowserHit{x: originX, y: hitY, width: width, height: 3, index: i})
		body = append(body, row1, row2, row3)
	}

	for len(body) < availBody {
		body = append(body, "")
	}
	if len(body) > availBody {
		body = body[:availBody]
	}

	meta := fmt.Sprintf("第 %d/%d 页", (m.selected/perPage)+1, maxInt(1, (len(entries)+perPage-1)/perPage))
	return ofCardMeta(p, "集群节点", meta, body, width, ofToneDim)
}

func renderServerDetailPane(p pickerPalette, m *serverBrowserModel, view serverBrowserView, entry serverBrowserEntry, width, maxH, originX, originY int) []string {
	innerW := maxInt(24, width-4)
	availBody := maxInt(6, maxH-2)
	tel := m.telemetry[ofServerProbeKey(entry)]

	var osFam, osRaw string
	if tel != nil && tel.System != nil {
		osFam = tel.System.OSFamily
		osRaw = tel.System.OS
	}
	brand := ofOSBrandMeta(osFam, osRaw)

	// 顶部子标签行（支持鼠标点击 + 1/2/3/Tab 切换）
	tabTitles := []string{"1 系统概览", "2 运行配置", "3 通道与能力"}
	tabY := originY + 1 // card top border = originY, body[0] = originY+1
	curX := originX + 2
	var tabParts []string
	for idx, label := range tabTitles {
		var rendered string
		if idx == m.detailTab {
			rendered = ofPill(p, "◆ "+label, ofPink)
		} else {
			rendered = ofDimText(p, " "+label+" ")
		}
		w := ofSize(rendered)
		m.detailHits = append(m.detailHits, serverDetailTabHit{x: curX, y: tabY, width: w, tab: idx})
		tabParts = append(tabParts, rendered)
		curX += w + 2
	}
	tabRow := strings.Join(tabParts, "  ")
	sepRow := ofRaw(p, strings.Repeat("─", innerW), ofLineRGB(p))

	body := []string{tabRow, sepRow}

	// 节点身份横幅（公共头部，2 行）
	verTag := ""
	if tel != nil && tel.System != nil && tel.System.AIHVersion != "" {
		v := "v" + strings.TrimPrefix(tel.System.AIHVersion, "v")
		if tel.System.GitCommit != "" {
			v += " · " + tel.System.GitCommit
		}
		verTag = ofPill(p, v, ofPink)
	}
	heroLeft := ofInk(p, brand.Icon, brand.Color) + "  " + ofHeroInk(p, lsCleanLine(entry.name))
	if entry.active {
		heroLeft += "  " + ofPill(p, "★ 默认", ofPink)
	} else if entry.local {
		heroLeft += "  " + ofPill(p, "LOCAL", ofGood)
	}
	if tel != nil && tel.Online {
		heroLeft += "  " + ofInk(p, fmt.Sprintf("● 在线 %dms", tel.RTTMs), ofGood)
	} else if tel != nil && tel.Probing {
		heroLeft += "  " + ofInk(p, ofSpinnerGlyph(m.frame)+" 探测中…", ofPink)
	} else if tel != nil && tel.ErrText != "" {
		heroLeft += "  " + ofInk(p, "○ "+ofCut(tel.ErrText, 24), ofWarn)
	}
	body = append(body, ofEnds(heroLeft, verTag, innerW))
	body = append(body, "")

	kvRow := func(k, v string) string {
		keyW := 14
		valW := maxInt(8, innerW-keyW-2)
		return ofPad(ofDimText(p, k), keyW) + "  " + ofCut(v, valW)
	}
	boolBadge := func(on bool, yesText, noText string) string {
		if on {
			return ofInk(p, "● "+yesText, ofGood)
		}
		return ofDimText(p, "○ "+noText)
	}

	switch m.detailTab {
	case 0: // 系统概览
		sys := (*struct {
			osName, arch, host, goVer, aihVer, commit, homeDir string
			cpu, pid, goroutines                               int
			memTotal, memProc                                  uint64
		})(nil)
		if tel != nil && tel.System != nil {
			s0 := tel.System
			sys = &struct {
				osName, arch, host, goVer, aihVer, commit, homeDir string
				cpu, pid, goroutines                               int
				memTotal, memProc                                  uint64
			}{
				osName:     nonEmptyOr(s0.OSName, brand.Label),
				arch:       nonEmptyOr(s0.Arch, "—"),
				host:       nonEmptyOr(s0.Hostname, "—"),
				goVer:      nonEmptyOr(s0.GoVersion, "—"),
				aihVer:     nonEmptyOr(s0.AIHVersion, "—"),
				commit:     s0.GitCommit,
				homeDir:    nonEmptyOr(s0.AIHomeDir, "—"),
				cpu:        s0.CPUCount,
				pid:        s0.PID,
				goroutines: s0.Goroutines,
				memTotal:   s0.MemoryTotalBytes,
				memProc:    s0.MemoryProcessBytes,
			}
		}

		body = append(body, ofBold(p, ofInk(p, "宿主机与版本", ofDeep)))
		if sys != nil {
			osDesc := ofInk(p, brand.Icon+" "+sys.osName, brand.Color) + ofDimText(p, "  ("+sys.arch+")")
			hwDesc := fmt.Sprintf("%d 核 CPU", sys.cpu)
			if sys.memTotal > 0 {
				hwDesc += " · " + ofFormatBytesCompact(sys.memTotal) + " 物理内存"
			}
			verDesc := "AIH " + sys.aihVer
			if sys.commit != "" {
				verDesc += " (" + sys.commit + ")"
			}
			verDesc += " · " + sys.goVer
			procDesc := fmt.Sprintf("PID %d · 进程内存 %s · %d 协程", sys.pid, ofFormatBytesCompact(sys.memProc), sys.goroutines)
			if tel != nil && tel.UptimeSec > 0 {
				procDesc = "运行 " + ofFormatUptimeCompact(tel.UptimeSec) + " · " + procDesc
			}
			body = append(body,
				kvRow("操作系统", osDesc),
				kvRow("主机名", ofBold(p, sys.host)),
				kvRow("硬件规格", hwDesc),
				kvRow("运行版本", verDesc),
				kvRow("进程状态", ofDimText(p, procDesc)),
				kvRow("数据目录", ofWhisperText(p, sys.homeDir)),
			)
		} else {
			body = append(body, ofDimText(p, "尚未采集到宿主机信息（目标离线或为旧版 Server，可按 r 重新探测）"))
		}

		body = append(body, "", ofBold(p, ofInk(p, "网关与账号池实时状态", ofDeep)))
		if tel != nil && tel.Online {
			pct := 0.0
			if tel.TotalAccounts > 0 {
				pct = float64(tel.ActiveAccounts) * 100.0 / float64(tel.TotalAccounts)
			}
			barW := minInt(22, maxInt(10, innerW-36))
			bar := ofMeter(p, pct, barW, ofGood, ofPink)
			acctLine := fmt.Sprintf("%s  %d/%d 可用 · %d 冷却", bar, tel.ActiveAccounts, tel.TotalAccounts, tel.CooldownAccounts)
			gwLine := fmt.Sprintf("%s · 策略 %s · 模型目录 %d", nonEmptyOr(tel.Backend, "go-core"), nonEmptyOr(tel.Strategy, "round_robin"), tel.ModelsCached)
			reqLine := fmt.Sprintf("累计 %d 请求 · 成功率 %.1f%% · 超时率 %.1f%%", tel.TotalRequests, tel.SuccessRate*100, tel.TimeoutRate*100)
			body = append(body,
				kvRow("账号健康度", acctLine),
				kvRow("网关引擎", gwLine),
				kvRow("请求统计", ofDimText(p, reqLine)),
			)
		} else {
			body = append(body, ofDimText(p, "当前未建立实时管理面会话；仍可直接按 Enter 查看"+view.content))
		}

	case 1: // 运行配置
		body = append(body, ofBold(p, ofInk(p, "服务运行配置（安全脱敏视图）", ofDeep)))
		if tel != nil && tel.Config != nil {
			cfg := tel.Config
			listenAddr := fmt.Sprintf("%s:%d", nonEmptyOr(cfg.Host, "127.0.0.1"), cfg.Port)
			proxyStr := ofDimText(p, "直连（未配置上游代理）")
			if cfg.ProxyConfigured {
				proxyStr = ofInk(p, "● "+nonEmptyOr(cfg.ProxyURLMasked, "已启用代理"), ofPink)
			}
			retryStr := ofDimText(p, "关闭")
			if cfg.Upstream429RetryEnabled {
				retryStr = ofInk(p, fmt.Sprintf("● 开启（%d 级退避）", maxInt(1, cfg.Upstream429BackoffCount)), ofGood)
			}
			body = append(body,
				kvRow("监听地址", ofBold(p, listenAddr)+"  "+boolBadge(cfg.OpenNetwork, "允许局域网", "仅本机回环")),
				kvRow("鉴权状态", "API Key "+boolBadge(cfg.APIKeyConfigured, "已配置", "未设")+"  ·  管理密钥 "+boolBadge(cfg.ManagementKeyConfigured, "已配置", "未设")),
				kvRow("Go Core 引擎", boolBadge(cfg.GoCoreEnabled, "已启用原生引擎", "兼容模式")),
				kvRow("上游代理", proxyStr),
				kvRow("模型缓存同步", fmt.Sprintf("%s · 探测 %d 账号/厂商", nonEmptyOr(cfg.ModelCacheSync, "background"), maxInt(1, cfg.ModelsProbeAccounts))),
				kvRow("窗口自动激活", boolBadge(cfg.WindowActivation, "已开启", "已关闭")),
				kvRow("429 自动重试", retryStr),
				kvRow("MCP 桥接共享", nonEmptyOr(cfg.MCPBridgeSharing, "global")+"  ·  Relay "+nonEmptyOr(cfg.RelayPortMode, "auto")),
			)
			if cfg.ConcurrencySummary != "" {
				body = append(body, kvRow("并发与限流", ofInk(p, cfg.ConcurrencySummary, ofPink)))
			}
			if cfg.LargePasteChars > 0 {
				body = append(body, kvRow("大粘贴阈值", fmt.Sprintf("%d 字符", cfg.LargePasteChars)))
			}
			if cfg.NoProxy != "" {
				body = append(body, kvRow("NO_PROXY", ofWhisperText(p, cfg.NoProxy)))
			}
			body = append(body, "", ofWhisperText(p, "提示：执行 aih server config --help 或在 WebUI「设置 → Server」修改配置"))
		} else {
			body = append(body,
				"",
				ofDimText(p, "暂未获取到该 Server 的配置快照。"),
				ofWhisperText(p, "请确认已配置 Management Key 且目标服务在线，然后按 r 重新探测。"),
			)
		}

	default: // 通道与能力
		body = append(body, ofBold(p, ofInk(p, "连接通道与身份", ofDeep)))
		ep := lsCleanLine(entry.endpoint)
		if entry.local {
			ep = "本机直读 + http://127.0.0.1:9527"
			if tel != nil && tel.Config != nil && tel.Config.Port > 0 {
				ep = fmt.Sprintf("本机直读 + http://127.0.0.1:%d", tel.Config.Port)
			}
		}
		body = append(body,
			kvRow("Endpoint", ofBold(p, ep)),
			kvRow("Server ID", nonEmptyOr(entry.id, "local")),
			kvRow("节点指纹", nonEmptyOr(entry.stableServerID, "—")),
			kvRow("可用通道数", fmt.Sprintf("%d 条路由通道", maxInt(1, entry.routeCount))),
			kvRow("管理密钥", boolBadge(entry.keyConfigured || entry.local, "已就绪", "未配置")),
		)
		body = append(body, "", ofBold(p, ofInk(p, "Provider 账号池分布", ofDeep)))
		if tel != nil && len(tel.Providers) > 0 {
			rows := ofSortedProviderCounts(tel.Providers)
			if len(rows) == 0 {
				body = append(body, ofDimText(p, "当前尚未导入任何 Provider 账号"))
			} else {
				var chips []string
				for _, r := range rows {
					b := ofBrandOf(r.ID)
					toneCol := ofGood
					if r.Active == 0 {
						toneCol = ofWarn
					}
					chip := ofInk(p, b.sign, b.color) + " " + b.name + " " + ofInk(p, fmt.Sprintf("%d/%d", r.Active, r.Total), toneCol)
					chips = append(chips, chip)
				}
				// 按宽度自动折行排布
				line := ""
				for _, ch := range chips {
					cand := ch
					if line != "" {
						cand = line + "   " + ch
					}
					if ofSize(cand) > innerW && line != "" {
						body = append(body, line)
						line = ch
					} else {
						line = cand
					}
				}
				if line != "" {
					body = append(body, line)
				}
			}
		} else {
			body = append(body, ofDimText(p, "在线探测后自动展示各 Provider 账号分布与可用率"))
		}
	}

	// 底部操作按钮行（始终固定在卡片最底行，支持鼠标直接点击！）
	for len(body) < availBody-2 {
		body = append(body, "")
	}
	if len(body) > availBody-2 {
		body = body[:availBody-2]
	}
	body = append(body, ofRaw(p, strings.Repeat("─", innerW), ofLineRGB(p)))

	actY := originY + 1 + len(body)
	actX := originX + 2
	type actDef struct {
		action string
		label  string
		color  [3]int
	}
	acts := []actDef{
		{action: "open", label: "Enter 进入" + view.content, color: ofPink},
		{action: "refresh", label: "r 重新探测", color: ofDeep},
	}
	if !entry.local && !entry.active {
		acts = append(acts, actDef{action: "activate", label: "f 设为默认", color: ofGood})
	}
	if m.detailTab != 1 {
		acts = append(acts, actDef{action: "config", label: "c 查看配置", color: ofDeep})
	}
	var actParts []string
	for _, a := range acts {
		pill := ofPill(p, a.label, a.color)
		pw := ofSize(pill)
		m.actionHits = append(m.actionHits, serverActionHit{x: actX, y: actY, width: pw, action: a.action})
		actParts = append(actParts, pill)
		actX += pw + 2
	}
	body = append(body, strings.Join(actParts, "  "))

	cardTone := ofToneDim
	if tel != nil && tel.Online {
		cardTone = ofTonePink
	}
	title := brand.Icon + " " + nonEmptyOr(brand.Label, "Server") + " 详情"
	meta := "实时遥测"
	if tel == nil || !tel.Online {
		meta = "离线 / 缓存"
	}
	return ofCardMeta(p, title, meta, body, width, cardTone)
}
