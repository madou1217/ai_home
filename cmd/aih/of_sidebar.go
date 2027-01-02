package main

import (
	"fmt"
	"strings"
)

// of_sidebar.go：OpenFactory（AgentlyLabs/OpenFactory screen.mjs sidebar()）风格的统一左侧导航栏。
// 宽终端（>= 100 列）默认常驻，窄终端自动收起，并支持 Ctrl+B 折叠/展开与鼠标直接点击跳转。
// 遵守仓库 UI 铁律：严禁使用左侧粗竖条，选中态通过品牌强调色、抬升底色与 ▸ 游标表达。

type ofViewID string

const (
	ofViewHome     ofViewID = "home"
	ofViewAccounts ofViewID = "accounts"
	ofViewSessions ofViewID = "sessions"
	ofViewUsage    ofViewID = "usage"
	ofViewModels   ofViewID = "models"
	ofViewApps     ofViewID = "apps"
	ofViewServers  ofViewID = "servers"
	ofViewDoctor   ofViewID = "doctor"
	ofViewResume   ofViewID = "resume"
	ofViewCommands ofViewID = "commands"
	ofViewCommand  ofViewID = "command"
)

type ofNavRequest struct {
	View       ofViewID
	Provider   string
	Server     string
	AccountRef string
	Query      string
	Args       []string
}

type ofSidebarSessionItem struct {
	Provider string
	Title    string
	Kind     string // running | waiting | quiet | idle
	QuietMin int
}

type ofSidebarAccountItem struct {
	Provider   string
	Label      string
	AccountRef string
	RemainPct  *float64
	Busy       bool
	State      string // ok | warn | bad | dim
}

type ofSidebarSummary struct {
	Sessions        []ofSidebarSessionItem
	SessionsRunning int
	SessionsWaiting int
	SessionsQuiet   int
	SessionsTotal   int
	SessionsLoaded  bool

	UsageDays7  []float64
	UsageLabel  string
	UsageLoaded bool

	Accounts      []ofSidebarAccountItem
	AccountsOK    int
	AccountsTotal int

	ModelsCount  int
	AppsRunning  int
	ServersCount int
}

type ofSidebarHit struct {
	x, y, width int
	req         ofNavRequest
}

type ofSidebarEntry struct {
	view  ofViewID
	label string
	key   string
	badge string
	dot   [3]int
	has   bool
}

// renderOFSidebar 生成 OpenFactory 风格的左侧导航栏行（不含最底部 2 行品牌签名，由 ofScreen.compose 贴底）。
func renderOFSidebar(
	p pickerPalette,
	active ofViewID,
	snap ofSidebarSummary,
	width, height, animFrame int,
	focused bool,
	focusIdx int,
	startY int,
) ([]string, []ofSidebarHit, []ofViewID) {
	if width <= 0 {
		return nil, nil, nil
	}
	w := width - 1
	lines := make([]string, 0, maxInt(16, height))
	hits := make([]ofSidebarHit, 0, 16)
	stops := make([]ofViewID, 0, 10)
	raised := ofBG(p, ofRaisedRGB(p))

	addRow := func(text string, req *ofNavRequest, isSelected bool) {
		y := startY + len(lines)
		line := ofPad(ofCut(text, w), w)
		if isSelected && raised != "" {
			line = raised + cliKeepBG(line, raised) + "\x1b[49m"
		}
		lines = append(lines, line)
		if req != nil {
			hits = append(hits, ofSidebarHit{x: 3, y: y, width: w, req: *req})
		}
	}

	navRow := func(view ofViewID, title, key, right string, dotRGB *[3]int) {
		idx := len(stops)
		stops = append(stops, view)
		isActive := active == view
		isFocused := focused && idx == focusIdx
		prefix := "  "
		if isFocused {
			prefix = ofInk(p, "▸ ", ofPink)
		} else if isActive {
			prefix = ofInk(p, "● ", ofPink)
		} else if dotRGB != nil {
			prefix = ofInk(p, "· ", *dotRGB)
		}
		label := title
		if isActive || isFocused {
			label = ofBold(p, ofInk(p, title, ofPink))
		} else {
			label = ofInk(p, title, ofText)
		}
		meta := right
		if meta == "" && key != "" {
			meta = ofDimText(p, key)
		}
		req := ofNavRequest{View: view}
		addRow(ofEnds(prefix+label, meta, w), &req, isFocused || (isActive && !focused))
	}

	// 1. 概览 HOME
	navRow(ofViewHome, "概览", "h", "", nil)
	lines = append(lines, "")

	// 2. SESSIONS (w)
	sessReq := ofNavRequest{View: ofViewSessions}
	sessStopIdx := len(stops)
	stops = append(stops, ofViewSessions)
	sessHeadFocused := focused && sessStopIdx == focusIdx
	sessHead := ofHeading(p, "SESSIONS", "w", w, active == ofViewSessions || sessHeadFocused)
	if sessHeadFocused {
		sessHead = ofEnds(ofInk(p, "▸ ", ofPink)+ofBold(p, ofInk(p, "SESSIONS", ofPink)), ofDimText(p, "w"), w)
	}
	addRow(sessHead, &sessReq, sessHeadFocused)
	maxSess := 3
	if height >= 36 {
		maxSess = 4
	}
	if len(snap.Sessions) == 0 {
		msg := "按 w 打开会话雷达"
		if snap.SessionsLoaded {
			msg = "暂无活跃会话"
		}
		addRow("  "+ofDimText(p, msg), &sessReq, false)
	} else {
		for i := 0; i < len(snap.Sessions) && i < maxSess; i++ {
			it := snap.Sessions[i]
			right := ""
			switch it.Kind {
			case "waiting":
				right = ofInk(p, "!", ofWarn)
			case "quiet":
				right = ofInk(p, "quiet", ofWarn)
			case "running":
				right = ofSpinner(p, animFrame)
			}
			left := "  " + ofMark(p, it.Provider) + " " + ofCut(lsCleanLine(it.Title), maxInt(6, w-ofSize(right)-6))
			addRow(ofEnds(left, right, w), &sessReq, false)
		}
	}
	lines = append(lines, "")

	// 3. USAGE (s) + 3 行迷你平滑 Braille 波形
	usageReq := ofNavRequest{View: ofViewUsage}
	usageStopIdx := len(stops)
	stops = append(stops, ofViewUsage)
	usageHeadFocused := focused && usageStopIdx == focusIdx
	usageHead := ofHeading(p, "USAGE", "s", w, active == ofViewUsage || usageHeadFocused)
	if usageHeadFocused {
		usageHead = ofEnds(ofInk(p, "▸ ", ofPink)+ofBold(p, ofInk(p, "USAGE", ofPink)), ofDimText(p, "s"), w)
	}
	addRow(usageHead, &usageReq, usageHeadFocused)
	uLabel := snap.UsageLabel
	if uLabel == "" {
		if snap.UsageLoaded {
			uLabel = "近 7 天暂无记录"
		} else {
			uLabel = "读取用量中…"
		}
	}
	addRow("  "+ofDimText(p, ofCut(uLabel, w-2)), &usageReq, false)
	if height >= 30 && len(snap.UsageDays7) > 0 {
		hasAny := false
		for _, v := range snap.UsageDays7 {
			if v > 0 {
				hasAny = true
				break
			}
		}
		if hasAny {
			sparkW := maxInt(10, w-2)
			for _, row := range ofCurve(p, snap.UsageDays7, sparkW, 3, ofDeep, ofPink, 1.0, 0) {
				addRow("  "+row, &usageReq, false)
			}
		}
	}
	lines = append(lines, "")

	// 4. ACCOUNTS (a) + 彩色细横条
	acctReq := ofNavRequest{View: ofViewAccounts}
	acctStopIdx := len(stops)
	stops = append(stops, ofViewAccounts)
	acctHeadFocused := focused && acctStopIdx == focusIdx
	acctHead := ofHeading(p, "ACCOUNTS", "a", w, active == ofViewAccounts || acctHeadFocused)
	if acctHeadFocused {
		acctHead = ofEnds(ofInk(p, "▸ ", ofPink)+ofBold(p, ofInk(p, "ACCOUNTS", ofPink)), ofDimText(p, "a"), w)
	}
	addRow(acctHead, &acctReq, acctHeadFocused)
	maxAcct := 4
	if height < 30 {
		maxAcct = 3
	}
	if len(snap.Accounts) == 0 {
		addRow("  "+ofDimText(p, "暂无账号"), &acctReq, false)
	} else {
		for i := 0; i < len(snap.Accounts) && i < maxAcct; i++ {
			a := snap.Accounts[i]
			right := ""
			if a.RemainPct != nil {
				from, to := ofHeat(*a.RemainPct, a.Provider)
				right = ofMeter(p, *a.RemainPct, 5, from, to) + " " + ofLeft(ofPercent(p, *a.RemainPct), 4)
			} else if a.Busy {
				right = ofSpinner(p, animFrame)
			} else if a.State == "bad" {
				right = ofInk(p, "失效", ofBad)
			} else if a.State == "warn" {
				right = ofInk(p, "限流", ofWarn)
			}
			availName := maxInt(6, w-ofSize(right)-5)
			acctName := ofSidebarAccountLabel(a.Provider, a.Label, availName)
			left := "  " + ofMark(p, a.Provider) + " " + acctName
			req := ofNavRequest{View: ofViewAccounts, Provider: a.Provider, AccountRef: a.AccountRef}
			addRow(ofEnds(left, right, w), &req, false)
		}
	}
	lines = append(lines, "")

	// 5. WORKBENCH 快捷入口（模型 / 应用 / Server / 诊断 / 命令）
	addRow(ofHeading(p, "工作台", "Ctrl+K", w, false), nil, false)
	modelMeta := ofDimText(p, "m")
	if snap.ModelsCount > 0 {
		modelMeta = ofDimText(p, fmt.Sprintf("%d  m", snap.ModelsCount))
	}
	navRow(ofViewModels, "模型", "m", modelMeta, nil)

	appMeta := ofDimText(p, "p")
	if snap.AppsRunning > 0 {
		appMeta = ofInk(p, fmt.Sprintf("%d", snap.AppsRunning), ofGood) + "  " + ofDimText(p, "p")
	}
	navRow(ofViewApps, "应用看台", "p", appMeta, nil)

	srvMeta := ofDimText(p, "v")
	if snap.ServersCount > 0 {
		srvMeta = ofDimText(p, fmt.Sprintf("%d  v", snap.ServersCount))
	}
	navRow(ofViewServers, "Server", "v", srvMeta, nil)
	navRow(ofViewDoctor, "诊断", "D", ofDimText(p, "D"), nil)
	navRow(ofViewCommands, "命令导航", "/", ofDimText(p, "/"), nil)

	return lines, hits, stops
}

// ofSidebarAccountLabel 在窄侧栏里同时保留 Provider 简称与 #ID，避免多厂商都有 #1 时混淆。
func ofSidebarAccountLabel(provider, label string, maxW int) string {
	id := strings.TrimSpace(label)
	brand := strings.TrimSpace(ofBrandOf(provider).name)
	if brand == "" || strings.Contains(strings.ToLower(id), strings.ToLower(brand)) {
		return ofCut(id, maxW)
	}
	full := brand + " " + id
	if displayWidth(full) <= maxW {
		return full
	}
	idW := displayWidth(id)
	if idW+3 >= maxW {
		return ofCut(full, maxW)
	}
	return ofCut(brand, maxW-idW-1) + " " + id
}
