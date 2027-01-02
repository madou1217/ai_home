package main

import (
	"fmt"
	"strings"
)

func navigatorEntryDetails(p pickerPalette, m *commandNavigatorModel, entry *navigatorEntry, width int) []string {
	if entry == nil {
		return []string{ofDimText(p, "输入关键词搜索全部固定命令路径"), ofDimText(p, "Tab 切换常用入口与 Provider")}
	}
	lines := []string{}
	add := func(text string, color [3]int) {
		for _, line := range terminalWordWrap(text, width) {
			lines = append(lines, ofInk(p, line, color))
		}
	}
	for _, line := range terminalWrap("aih "+entry.key, width) {
		lines = append(lines, ofBold(p, line))
	}
	add(entry.doc.Description, ofDim)
	lines = append(lines, "")
	children := len(m.catalog.children[entry.key])
	if children > 0 {
		add(fmt.Sprintf("Enter 浏览 %d 个下级入口", children), ofPink)
	}
	if action := navigatorEntryAction(entry); len(action.args) > 0 {
		key := "Enter"
		if children > 0 {
			key = "Ctrl+O"
		}
		add(key+" 打开"+action.label+"；退出后返回导航", ofPink)
		add("实际运行  aih "+strings.Join(action.args, " "), ofDim)
	} else if children == 0 {
		add("此入口展示用法，不从导航直接执行。", ofDim)
		add("Ctrl+Y 复制固定入口；按用法在命令行执行。", ofDim)
	}
	if entry.doc.Usage != "" {
		lines = append(lines, "", ofBold(p, "用法"))
		add(entry.doc.Usage, ofText)
	}
	if entry.doc.Example != "" {
		lines = append(lines, "", ofBold(p, "示例 · 不会自动运行"))
		add(entry.doc.Example, ofDim)
	}
	aliases := append([]string(nil), entry.doc.Alias...)
	if len(entry.tokens) == 1 {
		for _, alias := range entry.rootAliases {
			aliases = append(aliases, "aih "+alias)
		}
	}
	if len(aliases) > 0 {
		unique, seen := []string{}, map[string]bool{}
		for _, alias := range aliases {
			if !seen[alias] {
				unique, seen[alias] = append(unique, alias), true
			}
		}
		lines = append(lines, "", ofBold(p, "别名"))
		add(strings.Join(unique, " · "), ofDim)
	}
	if len(entry.doc.Flags) > 0 {
		lines = append(lines, "", ofBold(p, "可用选项"))
		add(strings.Join(entry.doc.Flags, "  "), ofDim)
	}
	if len(entry.doc.Detail) > 0 {
		lines = append(lines, "", ofBold(p, "说明"))
		for _, detail := range entry.doc.Detail {
			add(detail, ofDim)
		}
	}
	return lines
}

func navigatorKeyDetails(p pickerPalette, width int) []string {
	paragraphs := []string{
		"命令导航 · 键位",
		"直接输入关键词即可全局搜索命令路径、别名、说明与选项；搜索不是 shell。",
		"Enter 展开子命令；已审核的视图可直接打开。",
		"Tab / Shift+Tab 切换全部、常用、Provider。",
		"↑↓ 选择；PageUp / PageDown 翻页；Home / End 到顶 / 到底。",
		"→ 查看完整用法；← 返回。详情内用 ↑↓ 或页键滚动。",
		"鼠标单击选择，双击打开；点击底栏或面包屑也可导航。",
		"Ctrl+O 打开已审核的默认视图；管理操作只展示说明，不会误执行。",
		"Ctrl+Y 复制固定命令入口；不会复制示例、查询词或自动执行。",
		"Ctrl+U 清空搜索；Esc 先清空、关闭详情、返回上级，顶层再次按退出。",
		"Ctrl+C 退出导航。子视图退出后恢复原来的搜索与选择。",
	}
	lines := []string{}
	for _, paragraph := range paragraphs {
		for _, line := range terminalWordWrap(paragraph, width) {
			lines = append(lines, ofDimText(p, line))
		}
		lines = append(lines, "")
	}
	return lines
}
