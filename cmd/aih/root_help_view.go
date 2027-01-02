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
		// 字符画标题：品牌粉 → 紫罗兰；右侧三行页头（窄屏折叠为一行）。
		if h.inner >= 72 {
			meta := [3]string{
				ofBold(p, "统一的 AI 控制面"),
				ofDimText(p, "多 Provider 网关 · 账号池与额度 · 会话 · 离线手册"),
				ofInk(p, "●", ofGood) + " " + ofDimText(p, "就绪 · aih <命令> --help 查看子命令"),
			}
			for i, line := range cliHeroWordmark {
				h.Lead(cliGradientText(p, line, cliPrismCyan, cliPrismViolet, true) + "    " + meta[i])
			}
		} else {
			h.Lead(ofInk(p, "■", ofPink) + " " + ofBold(p, "AI Home") + "  " + ofDimText(p, "统一的 AI 控制面"))
		}

		h.MetricDeck([]cliMetricCard{
			{Label: "COMMANDS", Value: fmt.Sprint(len(cmds)), Unit: "一级入口", Tone: cliToneSky},
			{Label: "PROVIDERS", Value: fmt.Sprint(len(provs)), Unit: "统一管理", Tone: cliToneViolet},
			{Label: "REFERENCE", Value: fmt.Sprint(len(completion.DocumentationEntries())), Unit: "手册条目", Tone: cliToneOK},
		})
		h.Section(fmt.Sprintf("一级命令, %d", len(cmds)), "")
		renderRootCommandRows(h, cmds)

		if len(provs) > 0 {
			h.Section(fmt.Sprintf("Provider, %d", len(provs)), ofDimText(p, "aih <provider> 启动 · ls · usage · models"))
			var line []string
			used := 0
			for _, e := range provs {
				b := ofBrandOf(e.Name)
				item := ofInk(p, b.sign, b.color) + " " + e.Name
				w := displayWidth(e.Name) + 2
				if used > 0 && used+3+w > h.inner {
					h.Row(strings.Join(line, "   "))
					line, used = nil, 0
				}
				if used > 0 {
					used += 3
				}
				line = append(line, item)
				used += w
			}
			if len(line) > 0 {
				h.Row(strings.Join(line, "   "))
			}
		}

		h.Section("常用", "")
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
			{"aih", "命令导航"},
			{"aih man", "离线手册"},
			{"aih <cmd> --help", "子命令帮助"},
			{"aih --version", "版本"},
			{"NO_COLOR=1", "无色交互"},
		})
	})
	h.WriteTo(runtime.stdout)
	return true
}

func renderRootCommandRows(h *cliHUD, entries []completion.RootHelpEntry) {
	columns := 1
	if h.inner >= 104 {
		columns = 2
	}
	cellWidth := (h.inner - (columns-1)*3) / columns
	format := func(entry completion.RootHelpEntry) []string {
		label := entry.Name
		if len(entry.Aliases) > 0 {
			label += " " + strings.Join(entry.Aliases, ",")
		}
		if cellWidth < 46 {
			lines := terminalStyledWrap(ofBold(h.p, label), cellWidth)
			for _, line := range terminalWordWrap(entry.Summary, maxInt(1, cellWidth-2)) {
				lines = append(lines, "  "+ofDimText(h.p, line))
			}
			return append(lines, "")
		}
		nameWidth := 16
		names := terminalWordWrap(label, nameWidth)
		descriptions := terminalWordWrap(entry.Summary, cellWidth-nameWidth-1)
		lines := make([]string, maxInt(len(names), len(descriptions)))
		for i := range lines {
			name, description := "", ""
			if i < len(names) {
				name = ofBold(h.p, names[i])
			}
			if i < len(descriptions) {
				description = ofDimText(h.p, descriptions[i])
			}
			lines[i] = ofPad(name, nameWidth) + " " + description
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
			h.Row(ofPad(l, cellWidth) + "   " + r)
		}
	}
}
