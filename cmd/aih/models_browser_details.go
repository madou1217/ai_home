package main

import (
	"fmt"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/harnessrun"
)

func modelsBrowserDetails(p pickerPalette, m *modelsBrowserModel, model *harnessrun.ListedModel, width int) []string {
	if model == nil {
		return []string{ofDimText(p, "没有匹配的模型"), "", ofDimText(p, "Esc 清空搜索；Tab 切换能力范围")}
	}
	lines := []string{ofBold(p, "模型详情"), ""}
	add := func(label string, values []string) {
		if len(values) == 0 {
			return
		}
		lines = append(lines, ofDimText(p, label))
		for _, value := range values {
			for _, line := range terminalWordWrap(lsCleanLine(value), maxInt(1, width-2)) {
				lines = append(lines, "  "+ofInk(p, line, ofText))
			}
		}
		lines = append(lines, "")
	}
	add("MODEL ID", []string{model.ID})
	// Compact published facts keep the useful capabilities together; long
	// values still wrap without dropping IDs, tiers or source metadata.
	compact := func(label string, values []string, separator string) {
		if len(values) == 0 {
			return
		}
		value := ofInk(p, lsCleanLine(strings.Join(values, separator)), ofText)
		lines = append(lines, cliHUDKVLines(p, cliKV{Key: label, Value: value}, 8, width)...)
		lines = append(lines, "")
	}
	compact("Provider", model.Providers, ", ")
	if model.Modalities != nil {
		compact("输入", model.Modalities.Input, " · ")
		compact("输出", model.Modalities.Output, " · ")
	}
	compact("推理档位", model.ReasoningEfforts, " / ")
	if model.OwnedBy != "" {
		compact("目录归属", []string{model.OwnedBy}, "")
	}
	add("目录账号引用", model.AccountRefs)
	scope := []string{}
	if m.result.Provider != "" {
		scope = append(scope, m.result.Provider)
	}
	if m.result.Harness != "" {
		scope = append(scope, m.result.Harness)
	}
	if m.result.AccountRef != "" {
		scope = append(scope, m.result.AccountRef)
	}
	add("当前读取范围", scope)
	if m.origin != nil {
		add("Server", []string{m.origin.Name, m.origin.ProfileID})
	}
	for _, line := range terminalWordWrap("仅展示目标 Server 的缓存事实；复制不启动模型，不改变默认选择。", width) {
		lines = append(lines, ofDimText(p, line))
	}
	return lines
}

func modelsBrowserHelp(p pickerPalette, width int, back bool) []string {
	exit := "关闭工作台，保留完整目录快照"
	if back {
		exit = "返回 Server 选择页，保留原来的筛选范围"
	}
	items := [][2]string{
		{"↑↓ / j k", "选择模型；滚轮也只移动选择，不执行操作"},
		{"←→ / PageUp PageDown", "按当前窗口翻页；Home / End 到首项 / 末项"},
		{"/ / 粘贴", "按字面搜索 ID、Provider、已提供能力与账号引用"},
		{"Enter", "搜索时确认；列表中打开可滚动的完整详情"},
		{"Tab / Shift+Tab", "循环已提供能力筛选；未提供的能力不生成空标签"},
		{"n / N", "在筛选结果中循环选择下一项 / 上一项"},
		{"y / Ctrl+Y", "明确复制当前模型的完整 ID；不复制搜索词或执行命令"},
		{"鼠标", "点击选择，双击详情；点击标签、底栏或位置细线导航"},
		{"?", "查看本键位；帮助与详情支持滚轮、方向键和翻页"},
		{"Esc / q", "先关闭详情/帮助；Esc 再清搜索；列表中 " + exit},
		{"Ctrl+C", "立即退出整个命令，返回130"},
	}
	lines := []string{ofBold(p, "模型工作台 · 键位"), ""}
	for _, item := range items {
		for _, line := range terminalWordWrap(fmt.Sprintf("%s  %s", item[0], item[1]), width) {
			lines = append(lines, ofInk(p, line, ofText))
		}
		lines = append(lines, "")
	}
	lines = append(lines, ofDimText(p, strings.Repeat("─", maxInt(1, width))))
	return lines
}
