package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/doctor"
)

func doctorCheckSign(check doctorScreenCheck, frame int, p pickerPalette) (string, [3]int) {
	if check.result == nil {
		if terminalMotionEnabled() {
			return ofSpinner(p, frame), ofPink
		}
		return ofInk(p, "◌", ofPink), ofPink
	}
	switch check.result.Status {
	case doctor.StatusPass:
		return ofInk(p, "✓", ofGood), ofGood
	case doctor.StatusWarn:
		return ofInk(p, "◐", ofWarn), ofWarn
	default:
		return ofInk(p, "✕", ofBad), ofBad
	}
}

func doctorScreenDetail(p pickerPalette, check doctorScreenCheck, width int, now time.Time) []string {
	width = maxInt(1, width-1)
	lines := []string{}
	for _, line := range terminalWordWrap(doctorCheckLabel(check), width) {
		lines = append(lines, ofBold(p, line))
	}
	lines = append(lines, ofDimText(p, check.id), "")
	appendText := func(text string, tone [3]int) {
		for _, line := range terminalWordWrap(lsCleanLine(text), width) {
			lines = append(lines, ofInk(p, line, tone))
		}
	}
	if check.result == nil {
		appendText("正在检查 · "+doctorElapsed(now.Sub(check.started)), ofPink)
		appendText("其他项目会在前项检查结束后继续；可以浏览已完成项。", ofDim)
		return lines
	}
	result := check.result
	_, tone := doctorCheckSign(check, 0, p)
	appendText(result.Summary, tone)
	lines = append(lines, "")
	if result.Remediation != "" {
		lines = append(lines, ofBold(p, "建议 · 仅供查看"))
		appendText(result.Remediation, ofText)
		lines = append(lines, "")
	}
	// Only the doctor's published diagnostic detail map is displayed. Keys and
	// value text pass through the same control-stripping/wrapping path as rows.
	keys := make([]string, 0, len(result.Details))
	for key := range result.Details {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value := result.Details[key]
		text := fmt.Sprint(value)
		switch value.(type) {
		case string, bool, int, int32, int64, uint, uint32, uint64, float32, float64:
		default:
			if encoded, err := json.MarshalIndent(value, "", "  "); err == nil {
				text = string(encoded)
			}
		}
		if strings.TrimSpace(text) != "" {
			appendText(key, ofText)
			for _, part := range strings.Split(text, "\n") {
				for _, wrapped := range terminalWordWrap(part, maxInt(1, width-2)) {
					lines = append(lines, "  "+ofDimText(p, wrapped))
				}
			}
		}
	}
	return lines
}

func doctorScreenKeys(width int) []string {
	text := []string{
		"诊断导航",
		"↑↓ / j k 选择检查项；鼠标点击选择并打开详情。",
		"Tab / Shift+Tab 切换全部、需留意、通过。",
		"Enter 切换详情；窄屏 Esc 返回列表。",
		"PageUp / PageDown、← → 滚动完整详情。",
		"/ 筛选检查名称、ID、结果或修复建议；Esc 清空。",
		"f 跟随正在执行的检查；已完成项目仍可自由浏览。",
		"r 只在检查结束后重新运行诊断，不执行修复。",
		"q 结束浏览；检查中 q / Ctrl+C 取消并返回 130。",
		"完成后退出保留完整报告；未完成退出不会冒充健康。",
	}
	lines := []string{}
	for _, paragraph := range text {
		lines = append(lines, terminalWordWrap(paragraph, width)...)
		lines = append(lines, "")
	}
	return lines
}
