package main

import (
	"fmt"
	"io"
	"strconv"

	"github.com/madou1217/ai_home/internal/adapters/accounts/managementapi"
	"github.com/madou1217/ai_home/internal/runtime/shellsetup"
)

type providerHistoryRow struct {
	id        string
	title     string
	path      string
	updatedAt int64
}

func renderShellDoctorHUD(runtime commandRuntime, report shellsetup.DoctorReport) bool {
	h, ok := newCLIHUD(runtime, "Shell Doctor", report.Shell)
	if !ok {
		return false
	}
	passed := 0
	for _, check := range report.Checks {
		if check.OK {
			passed++
		}
	}
	h.Lead(ofBold(h.p, "终端集成诊断") + "  " + ofPill(h.p, fmt.Sprintf("%d/%d 通过", passed, len(report.Checks)), ofPink))
	h.Section("环境", "")
	h.KVGrid([]cliKV{{"Shell", report.Shell}, {"配置文件", report.RcFile}, {"aih", report.AihBinPath}})
	h.Section("检查项", "")
	for _, check := range report.Checks {
		mark, color := "✓", ofGood
		if !check.OK {
			mark, color = "✕", ofBad
		}
		h.Row(ofInk(h.p, mark, color) + " " + ofBold(h.p, check.Name))
		if check.Detail != "" {
			h.Row("  " + ofDimText(h.p, check.Detail))
		}
	}
	if !report.OK {
		h.KeycapFooter([][2]string{{"aih shell plan", "预览修复"}, {"aih shell apply", "安装集成"}})
	}
	h.WriteTo(runtime.stdout)
	return true
}

func renderProviderHistoryHUD(runtime commandRuntime, provider, scope string, rows []providerHistoryRow, total int) bool {
	h, ok := newCLIHUD(runtime, "会话历史", provider+" · "+scope)
	if !ok {
		return false
	}
	h.Section("最近会话", fmt.Sprintf("%d/%d", len(rows), total))
	if len(rows) == 0 {
		h.Empty("当前范围内没有历史会话")
	}
	for _, row := range rows {
		h.Row(ofBold(h.p, row.title))
		h.Row(ofInk(h.p, row.id, ofPink))
		h.Row(ofDimText(h.p, formatSessionTime(row.updatedAt)+" · "+ofTildePath(row.path)))
	}
	h.KeycapFooter([][2]string{{"aih " + provider + " resume <id>", "续接"}, {"--all-projects", "全部项目"}})
	h.WriteTo(runtime.stdout)
	return true
}

func renderAutoSwitchHUD(output io.Writer, provider string, config managementapi.UsageConfig) bool {
	state := "关闭"
	if config.AutoSwitch {
		state = "已开启"
	}
	threshold := "跟随 threshold_pct：剩余 ≤ " + strconv.Itoa(thresholdRemaining(config.ThresholdPct)) + "%"
	if config.AutoSwitchRemainingPct != nil {
		threshold = "剩余 ≤ " + strconv.Itoa(*config.AutoSwitchRemainingPct) + "%"
	}
	return renderOperationHUD(commandRuntime{stdout: output}, "自动换号", "原生模式 · 全局", []cliKV{{"状态", state}, {"额度触发", threshold}}, []string{
		"429 限流且上游给出恢复时刻，或额度/积分已耗尽时，也会触发换号。",
		"aih " + provider + " auto-switch on|off|status [--remaining <0-100>]",
	})
}

func renderAccountDefaultHUD(output io.Writer, title string, result managementapi.ProviderDefaultSnapshot) bool {
	account := result.AccountRef.String()
	if account == "" {
		account = "未设置"
	}
	return renderOperationHUD(commandRuntime{stdout: output}, "默认账号", result.ProviderID, []cliKV{{"结果", title}, {"Provider", result.ProviderID}, {"AccountRef", account}, {"更新时间", accountTimeLabel(result.UpdatedAt)}}, nil)
}
