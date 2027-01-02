package main

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// of_finder.go：OpenFactory（AgentlyLabs/OpenFactory src/find.mjs）风格的全局 Ctrl+K 查找面板。
// 在任意交互视图按 Ctrl+K 即可唤出，支持多词实时搜索视图、账号、Server 与 49 个 CLI 命令。

type ofFinderItem struct {
	Sign     string
	Title    string
	Sub      string
	Kind     string
	KindTone ofTone
	Req      ofNavRequest
}

type ofFinderModel struct {
	open     bool
	query    string
	selected int
	items    []ofFinderItem
	rowHits  map[int]int
}

func newOFFinder(items []ofFinderItem) *ofFinderModel {
	return &ofFinderModel{
		open:    true,
		items:   items,
		rowHits: make(map[int]int),
	}
}

func (f *ofFinderModel) filtered() []ofFinderItem {
	if f == nil {
		return nil
	}
	words := strings.Fields(strings.ToLower(strings.TrimSpace(f.query)))
	if len(words) == 0 {
		return f.items
	}
	out := make([]ofFinderItem, 0, len(f.items))
	for _, it := range f.items {
		hay := strings.ToLower(it.Title + " " + it.Sub + " " + it.Kind + " " + string(it.Req.View) + " " + it.Req.Provider + " " + it.Req.Server)
		ok := true
		for _, w := range words {
			if !strings.Contains(hay, w) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, it)
		}
	}
	return out
}

func (f *ofFinderModel) handleKey(key string) (chosen *ofFinderItem, closed bool) {
	if f == nil || !f.open {
		return nil, false
	}
	list := f.filtered()
	switch key {
	case "esc":
		if f.query != "" {
			f.query = ""
			f.selected = 0
			return nil, false
		}
		f.open = false
		return nil, true
	case "ctrl-k":
		f.open = false
		return nil, true
	case "ctrl-u":
		f.query = ""
		f.selected = 0
	case "backspace":
		if f.query != "" {
			_, size := utf8.DecodeLastRuneInString(f.query)
			if size <= 0 {
				size = 1
			}
			f.query = f.query[:len(f.query)-size]
			f.selected = 0
		}
	case "up":
		if len(list) > 0 {
			f.selected = (f.selected - 1 + len(list)) % len(list)
		}
	case "down", "tab":
		if len(list) > 0 {
			f.selected = (f.selected + 1) % len(list)
		}
	case "shift-tab":
		if len(list) > 0 {
			f.selected = (f.selected - 1 + len(list)) % len(list)
		}
	case "pgup":
		f.selected = maxInt(0, f.selected-8)
	case "pgdown":
		if len(list) > 0 {
			f.selected = minInt(len(list)-1, f.selected+8)
		}
	case "home":
		f.selected = 0
	case "end":
		if len(list) > 0 {
			f.selected = len(list) - 1
		}
	case "enter":
		if len(list) > 0 && f.selected >= 0 && f.selected < len(list) {
			it := list[f.selected]
			f.open = false
			return &it, true
		}
	default:
		if len([]rune(key)) == 1 {
			f.query = terminalAppendQuery(f.query, key)
			f.selected = 0
		}
	}
	return nil, false
}

func (f *ofFinderModel) appendPaste(text string) {
	if f == nil || !f.open {
		return
	}
	f.query = terminalAppendQuery(f.query, text)
	f.selected = 0
}

// renderOFFinder 渲染 OpenFactory「Go to, or do」风格查找卡片。
func (f *ofFinderModel) render(p pickerPalette, width, height, startY int) []string {
	f.rowHits = make(map[int]int)
	list := f.filtered()
	if f.selected >= len(list) {
		f.selected = maxInt(0, len(list)-1)
	}
	cardW := minInt(width, 96)
	inner := maxInt(16, cardW-4)
	maxRows := maxInt(3, height-7)
	from := 0
	if f.selected >= maxRows {
		from = f.selected - maxRows + 1
	}
	if from+maxRows > len(list) {
		from = maxInt(0, len(list)-maxRows)
	}
	end := minInt(len(list), from+maxRows)

	inputText := ofDimText(p, "输入视图、账号、Server 或命令关键词…")
	if f.query != "" {
		inputText = ofBold(p, ofCut(f.query, maxInt(8, inner-6))) + ofInk(p, "▏", ofPink)
	} else {
		inputText = ofInk(p, "▏", ofPink) + inputText
	}
	lines := make([]string, 0, maxRows+4)
	lines = append(lines, ofEnds(ofInk(p, "❯ ", ofPink)+inputText, ofDimText(p, fmt.Sprintf("%d 项", len(list))), inner), "")
	if len(list) == 0 {
		lines = append(lines, ofDimText(p, "没有匹配项 · Esc 清空搜索"))
	} else {
		for idx := from; idx < end; idx++ {
			it := list[idx]
			sel := idx == f.selected
			kindText := ofDimText(p, it.Kind)
			if it.KindTone != ofToneDim {
				rgb, _ := ofToneRGB(it.KindTone)
				kindText = ofInk(p, it.Kind, rgb)
			}
			leftRoom := maxInt(8, inner-ofSize(kindText)-6)
			title := it.Title
			if sel {
				title = ofBold(p, title)
			}
			if it.Sub != "" && leftRoom > ofSize(it.Title)+8 {
				title += "  " + ofDimText(p, ofCut(it.Sub, leftRoom-ofSize(it.Title)-2))
			}
			row := ofCursor(p, sel) + it.Sign + " " + title
			bodyIdx := len(lines)
			f.rowHits[startY+1+bodyIdx] = idx
			lines = append(lines, ofPick(sel, ofEnds(row, kindText, inner)))
		}
	}
	return ofCardMeta(p, "快速跳转 / 查找", "Ctrl+K", lines, cardW, ofTonePink)
}

// buildDefaultFinderItems 组装通用快捷跳转条目（所有视图共享基础入口，可由调用方追加实时实体）。
func buildDefaultFinderItems(p pickerPalette, snap ofSidebarSummary, servers []serverBrowserEntry) []ofFinderItem {
	acctSub := "卡片/列表视图、额度波形与账号详情"
	if snap.AccountsTotal > 0 {
		acctSub = fmt.Sprintf("%d/%d 可用 · 卡片/列表视图与额度波形", snap.AccountsOK, snap.AccountsTotal)
	}
	sessSub := "按待处理 / 运行中 / 空闲分区的活跃持久会话"
	if snap.SessionsLoaded {
		sessSub = fmt.Sprintf("%d 运行中 · 活跃持久会话", snap.SessionsRunning)
	}
	appSub := "本机代理入口与应用运行实例看台"
	if snap.AppsRunning > 0 {
		appSub = fmt.Sprintf("%d 运行中 · 本机代理与应用实例", snap.AppsRunning)
	}
	items := []ofFinderItem{
		{Sign: ofInk(p, "◆", ofPink), Title: "概览 Cockpit", Sub: "实时总览与快速入口", Kind: "视图 · h", KindTone: ofTonePink, Req: ofNavRequest{View: ofViewHome}},
		{Sign: ofInk(p, "●", ofGood), Title: "账号池 Accounts", Sub: acctSub, Kind: "视图 · a", KindTone: ofTonePink, Req: ofNavRequest{View: ofViewAccounts}},
		{Sign: ofInk(p, "◈", ofPink), Title: "会话雷达 Sessions", Sub: sessSub, Kind: "视图 · w", KindTone: ofTonePink, Req: ofNavRequest{View: ofViewSessions}},
		{Sign: ofInk(p, "⣿", ofDeep), Title: "用量看板 Usage", Sub: "7日/30日波形、分时热力图与额度估算", Kind: "视图 · s", KindTone: ofTonePink, Req: ofNavRequest{View: ofViewUsage}},
		{Sign: ofInk(p, "✦", ofPink), Title: "模型工作台 Models", Sub: "缓存模型目录、能力筛选与详情复制", Kind: "视图 · m", KindTone: ofTonePink, Req: ofNavRequest{View: ofViewModels}},
		{Sign: ofInk(p, "◉", ofGood), Title: "应用看台 Apps", Sub: appSub, Kind: "视图 · p", KindTone: ofTonePink, Req: ofNavRequest{View: ofViewApps}},
		{Sign: ofInk(p, "⬡", ofPink), Title: "Server 浏览 Servers", Sub: "切换查看本机与远端 Server 账号/模型", Kind: "视图 · v", KindTone: ofTonePink, Req: ofNavRequest{View: ofViewServers}},
		{Sign: ofInk(p, "✓", ofGood), Title: "系统诊断 Doctor", Sub: "宿主、数据库、网络与服务实时体检", Kind: "视图 · D", KindTone: ofTonePink, Req: ofNavRequest{View: ofViewDoctor}},
		{Sign: ofInk(p, "↺", ofPink), Title: "历史续聊 Resume", Sub: "跨 Provider 选择并续接历史会话", Kind: "视图", KindTone: ofTonePink, Req: ofNavRequest{View: ofViewResume}},
		{Sign: ofInk(p, "⌕", ofPink), Title: "命令导航 Commands", Sub: "搜索全部命令、别名与用法", Kind: "视图 · /", KindTone: ofTonePink, Req: ofNavRequest{View: ofViewCommands}},
		{Sign: ofInk(p, "◎", ofPink), Title: "代理池 Proxy Pool", Sub: "浏览出口节点、代理池状态与快捷命令", Kind: "工作台 · g", KindTone: ofToneGood, Req: ofNavRequest{View: ofViewCommand, Args: []string{"proxy", "pool"}}},
		{Sign: ofInk(p, "⊕", ofDeep), Title: "代理地区码 Proxy Regions", Sub: "ISO 国家码、IATA 城市码与可用出口数", Kind: "工作台", KindTone: ofToneGood, Req: ofNavRequest{View: ofViewCommand, Args: []string{"proxy", "regions"}}},
		{Sign: ofInk(p, "◈", ofPink), Title: "MCP 服务目录", Sub: "跨 Provider 托管 MCP 服务与投影路径", Kind: "工作台", KindTone: ofToneGood, Req: ofNavRequest{View: ofViewCommand, Args: []string{"mcp", "list"}}},
		{Sign: ofInk(p, "✦", ofDeep), Title: "Skills 投影工作台", Sub: "原生 Skill 与指令投影状态管理", Kind: "工作台", KindTone: ofToneGood, Req: ofNavRequest{View: ofViewCommand, Args: []string{"skill", "list"}}},
		{Sign: ofInk(p, "❖", ofPink), Title: "插件管理 Plugins", Sub: "已安装插件包、签名信任与运行实例", Kind: "工作台", KindTone: ofToneGood, Req: ofNavRequest{View: ofViewCommand, Args: []string{"plugin", "list"}}},
		{Sign: ofInk(p, "◉", ofGood), Title: "Provider 能力矩阵", Sub: "16 家 Provider 运行时与 plugin/skill/mcp 边界", Kind: "工作台", KindTone: ofToneGood, Req: ofNavRequest{View: ofViewCommand, Args: []string{"provider", "capabilities"}}},
		{Sign: ofInk(p, "⚿", ofWarn), Title: "客户端密钥 Client Keys", Sub: "本地网关 API Key 列表、限额与轮换", Kind: "工作台", KindTone: ofToneGood, Req: ofNavRequest{View: ofViewCommand, Args: []string{"client-keys", "list"}}},
		{Sign: ofInk(p, "◐", ofWarn), Title: "上游失败策略 Failure Policy", Sub: "错误语义分类、熔断动作与匹配模式", Kind: "工作台", KindTone: ofToneGood, Req: ofNavRequest{View: ofViewCommand, Args: []string{"failure-policy", "list"}}},
		{Sign: ofInk(p, "⚙", ofDeep), Title: "网关配置 Server Config", Sub: "本机网关监听、并发、代理与安全参数", Kind: "工作台", KindTone: ofToneGood, Req: ofNavRequest{View: ofViewCommand, Args: []string{"server", "config", "list"}}},
		{Sign: ofInk(p, "✓", ofGood), Title: "待办清单 TodoList", Sub: "aih todo · 与 WebUI Markdown 编辑器双向实时同步", Kind: "工作台", KindTone: ofToneGood, Req: ofNavRequest{View: ofViewCommand, Args: []string{"todo"}}},
		{Sign: ofInk(p, "▤", ofPink), Title: "剪贴板工作台 Clip Studio", Sub: "aih clip · 跨设备剪贴板实时预览、置顶与一键复制", Kind: "工作台", KindTone: ofToneGood, Req: ofNavRequest{View: ofViewCommand, Args: []string{"clip"}}},
	}
	for _, srv := range servers {
		if srv.local {
			continue
		}
		items = append(items, ofFinderItem{
			Sign:     ofInk(p, "⬡", ofDeep),
			Title:    "Server · " + srv.name,
			Sub:      srv.endpoint,
			Kind:     "远端账号池",
			KindTone: ofToneGood,
			Req:      ofNavRequest{View: ofViewAccounts, Server: srv.id},
		})
	}
	for _, acct := range snap.Accounts {
		sub := acct.Provider
		if acct.RemainPct != nil {
			sub += fmt.Sprintf(" · 余 %d%%", truncateLSPercent(*acct.RemainPct))
		}
		items = append(items, ofFinderItem{
			Sign: ofMark(p, acct.Provider),
			Title: ofBrandOf(acct.Provider).name + " " + acct.Label,
			Sub:  sub,
			Kind: "账号",
			Req:  ofNavRequest{View: ofViewAccounts, Provider: acct.Provider, AccountRef: acct.AccountRef},
		})
	}
	return items
}
