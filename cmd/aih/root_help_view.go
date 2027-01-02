package main

import (
	"fmt"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/completion"
)

var cliHeroWordmark = [3]string{
	"▄▀▀█ ▀█▀   █  █ ▄▀▀▄ █▄ ▄█ █▀▀▀",
	"█▀▀█  █    █▀▀█ █  █ █ ▀ █ █▀▀ ",
	"▀  ▀ ▀▀▀   ▀  ▀  ▀▀  ▀   ▀ ▀▀▀▀",
}

type rootHelpCategory struct {
	title string
	meta  string
	names []string
}

var rootHelpCategories = []rootHelpCategory{
	{
		title: "核心工作台",
		meta:  "日常交互与观测入口",
		names: []string{"ls", "ss", "resume", "models", "usage", "summary", "app", "clip", "todo", "md", "man"},
	},
	{
		title: "账号与治理",
		meta:  "账号池、限额与备份",
		names: []string{"account", "provider", "limits", "client-keys", "effort-binding", "failure-policy", "claim", "import", "export", "backup"},
	},
	{
		title: "网关与远程",
		meta:  "本机服务、出口代理与协同",
		names: []string{"server", "proxy", "exec", "remote", "edge", "workspace", "collab", "harness", "agent", "network", "ssh", "ssh-clipboard", "clip-agent"},
	},
	{
		title: "系统与扩展",
		meta:  "体检、插件、安装与终端集成",
		names: []string{"doctor", "statusline", "mcp", "skill", "plugin", "native", "desktop", "launch", "shell", "toolkit", "bench", "install", "update", "uninstall", "zcode-url", "help"},
	},
}

func groupRootHelpCommands(cmds []completion.RootHelpEntry) []struct {
	title   string
	meta    string
	entries []completion.RootHelpEntry
} {
	byName := make(map[string]completion.RootHelpEntry, len(cmds))
	for _, entry := range cmds {
		byName[strings.ToLower(entry.Name)] = entry
	}
	assigned := make(map[string]bool, len(cmds))
	groups := make([]struct {
		title   string
		meta    string
		entries []completion.RootHelpEntry
	}, 0, len(rootHelpCategories))
	for _, cat := range rootHelpCategories {
		var list []completion.RootHelpEntry
		for _, name := range cat.names {
			key := strings.ToLower(name)
			if entry, ok := byName[key]; ok && !assigned[key] {
				list = append(list, entry)
				assigned[key] = true
			}
		}
		groups = append(groups, struct {
			title   string
			meta    string
			entries []completion.RootHelpEntry
		}{title: cat.title, meta: cat.meta, entries: list})
	}
	// 兜底保留未显式归类的新增命令，确保永远不漏掉任何一级入口。
	var leftovers []completion.RootHelpEntry
	for _, entry := range cmds {
		if !assigned[strings.ToLower(entry.Name)] {
			leftovers = append(leftovers, entry)
		}
	}
	if len(leftovers) > 0 && len(groups) > 0 {
		groups[len(groups)-1].entries = append(groups[len(groups)-1].entries, leftovers...)
	}
	filtered := groups[:0]
	for _, g := range groups {
		if len(g.entries) > 0 {
			filtered = append(filtered, g)
		}
	}
	return filtered
}

func renderRootHelpHUD(runtime commandRuntime) bool {
	h, ok := newCLIHUD(runtime, "命令总览", "")
	if !ok {
		return false
	}
	p := h.p

	entries := completion.RootHelpEntries()
	var cmds, provs []completion.RootHelpEntry
	for _, entry := range entries {
		if entry.Provider {
			provs = append(provs, entry)
		} else {
			cmds = append(cmds, entry)
		}
	}
	h.lines[0] = ofTopMark("命令总览", ofInk(p, "●", ofPink)+fmt.Sprintf(" %d 个命令", len(cmds))+"   "+ofInk(p, "●", ofGood)+fmt.Sprintf(" %d 个 Provider", len(provs)))

	h.Block(func(h *cliHUD) {
		p := h.p
		avail := ofLayoutAvailWidth(h.width)
		// 字符画标题：品牌青 → 紫罗兰；右侧三行页头按可用宽度自适应（中屏自动收束文案，窄屏折叠为一行），绝不截断。
		if avail >= 90 {
			meta := [3]string{
				ofBold(p, "统一的 AI 控制面"),
				ofDimText(p, "多 Provider 网关 · 账号池与额度 · 会话 · 离线手册"),
				ofInk(p, "●", ofGood) + " " + ofDimText(p, "就绪 · aih 交互导航 · aih <命令> --help 查看子命令"),
			}
			for i, line := range cliHeroWordmark {
				h.Lead(cliGradientText(p, line, cliPrismCyan, cliPrismViolet, true) + "    " + meta[i])
			}
		} else if avail >= 70 {
			meta := [3]string{
				ofBold(p, "统一的 AI 控制面"),
				ofDimText(p, "多 Provider 网关 · 账号池与会话"),
				ofInk(p, "●", ofGood) + " " + ofDimText(p, "就绪 · aih <命令> --help"),
			}
			for i, line := range cliHeroWordmark {
				h.Lead(cliGradientText(p, line, cliPrismCyan, cliPrismViolet, true) + "    " + meta[i])
			}
		} else {
			h.Lead(ofInk(p, "◆", ofPink) + " " + ofBold(p, "AI HOME") + "  " + ofDimText(p, "统一的 AI 控制面"))
		}
		h.Lead("")

		h.MetricDeck([]cliMetricCard{
			{Label: "一级命令", Value: fmt.Sprint(len(cmds)), Unit: "个入口", Tone: cliToneSky},
			{Label: "Provider", Value: fmt.Sprint(len(provs)), Unit: "家统一接入", Tone: cliToneViolet},
			{Label: "离线手册", Value: fmt.Sprint(len(completion.DocumentationEntries())), Unit: "条可检索", Tone: cliToneOK},
		})

		for _, group := range groupRootHelpCommands(cmds) {
			h.Section(fmt.Sprintf("%s, %d", group.title, len(group.entries)), group.meta)
			renderRootCommandRows(h, group.entries)
		}

		if len(provs) > 0 {
			h.Section(fmt.Sprintf("Provider, %d", len(provs)), "aih <provider> 启动 · ls · usage · models")
			renderRootProviderGrid(h, provs)
		}

		h.Section("常用", "高频直达命令")
		h.KVGrid([]cliKV{
			{Key: "aih ss", Value: ofDimText(p, "谁在做什么：活跃会话与待你处理")},
			{Key: "aih ls", Value: ofDimText(p, "账号池与额度")},
			{Key: "aih usage", Value: ofDimText(p, "Token 用量、波形与成本")},
			{Key: "aih agy usage", Value: ofDimText(p, "某个 Provider 的账号额度")},
			{Key: "aih doctor", Value: ofDimText(p, "宿主 / 数据库 / 网络体检")},
			{Key: "aih server status", Value: ofDimText(p, "网关端口、PID 与自启")},
			{Key: "aih clip", Value: ofDimText(p, "剪贴板工作台（ls/show/pick）")},
			{Key: "aih todo", Value: ofDimText(p, "待办清单（与 WebUI 实时同步）")},
			{Key: "aih <cmd> --proxy", Value: ofDimText(p, "经出口代理执行命令")},
		})

		h.KeycapFooter([][2]string{
			{"aih", "交互导航"},
			{"aih man", "离线手册"},
			{"aih <cmd> --help", "子命令帮助"},
			{"aih --version", "版本"},
			{"NO_COLOR=1", "无色交互"},
		})
	})
	h.WriteTo(runtime.stdout)
	return true
}

func renderRootProviderGrid(h *cliHUD, provs []completion.RootHelpEntry) {
	p := h.p
	cols := 4
	if h.inner < 68 {
		cols = 2
	}
	gap := 2
	colW := (h.inner - (cols-1)*gap) / cols
	for i := 0; i < len(provs); i += cols {
		parts := make([]string, 0, cols)
		for j := 0; j < cols && i+j < len(provs); j++ {
			e := provs[i+j]
			b := ofBrandOf(e.Name)
			cell := ofInk(p, b.sign, b.color) + " " + ofInk(p, e.Name, ofText)
			if j < cols-1 && i+j+1 < len(provs) {
				cell = ofPad(cell, colW)
			}
			parts = append(parts, cell)
		}
		h.Row(strings.Join(parts, strings.Repeat(" ", gap)))
	}
}

func renderRootCommandRows(h *cliHUD, entries []completion.RootHelpEntry) {
	columns := 1
	if h.inner >= 98 {
		columns = 2
	}
	gap := 3
	cellWidth := (h.inner - (columns-1)*gap) / columns
	format := func(entry completion.RootHelpEntry) []string {
		aliasText := ""
		if len(entry.Aliases) > 0 {
			aliasText = strings.Join(entry.Aliases, ",")
		}
		if cellWidth < 44 {
			head := ofBold(h.p, entry.Name)
			if aliasText != "" {
				head += " " + ofDimText(h.p, aliasText)
			}
			lines := []string{head}
			for _, line := range terminalWordWrap(entry.Summary, maxInt(1, cellWidth-2)) {
				lines = append(lines, "  "+ofDimText(h.p, line))
			}
			return lines
		}
		nameWidth := 16
		var nameLines []string
		if aliasText == "" {
			nameLines = []string{ofBold(h.p, entry.Name)}
		} else if displayWidth(entry.Name)+1+displayWidth(aliasText) <= nameWidth {
			nameLines = []string{ofBold(h.p, entry.Name) + " " + ofDimText(h.p, aliasText)}
		} else {
			nameLines = []string{ofBold(h.p, entry.Name)}
			for _, al := range terminalWordWrap(aliasText, nameWidth) {
				nameLines = append(nameLines, ofDimText(h.p, al))
			}
		}
		descWidth := maxInt(10, cellWidth-nameWidth-2)
		descriptions := terminalWordWrap(entry.Summary, descWidth)
		lines := make([]string, maxInt(len(nameLines), len(descriptions)))
		for i := range lines {
			name, description := "", ""
			if i < len(nameLines) {
				name = nameLines[i]
			}
			if i < len(descriptions) {
				description = ofDimText(h.p, descriptions[i])
			}
			lines[i] = ofPad(name, nameWidth) + "  " + description
		}
		return lines
	}
	for i := 0; i < len(entries); i += columns {
		left := format(entries[i])
		if columns == 1 || i+1 == len(entries) {
			for _, line := range left {
				h.Row(line)
			}
			continue
		}
		right := format(entries[i+1])
		for row := 0; row < maxInt(len(left), len(right)); row++ {
			l, r := "", ""
			if row < len(left) {
				l = left[row]
			}
			if row < len(right) {
				r = right[row]
			}
			h.Row(ofPad(l, cellWidth) + strings.Repeat(" ", gap) + r)
		}
	}
}
