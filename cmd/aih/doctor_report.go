package main

import (
	"fmt"

	"github.com/madou1217/ai_home/internal/runtime/doctor"
)

func renderDoctorHUD(runtime commandRuntime, report doctor.Report) bool {
	h := buildDoctorHUD(runtime, report)
	if h == nil {
		return false
	}
	_, _ = h.WriteTo(runtime.stdout)
	return true
}

// buildDoctorHUD keeps measured pass/warn/fail counts, not a misleading health
// score. This snapshot is also used after leaving the live diagnostic screen.
func buildDoctorHUD(runtime commandRuntime, report doctor.Report) *cliHUD {
	meta := fmt.Sprintf("%s/%s · %s", report.Host.GOOS, report.Host.GOARCH, report.Host.GoVersion)
	h, ok := newCLIHUD(runtime, "诊断报告", meta)
	if !ok {
		return nil
	}
	h.MetricDeck([]cliMetricCard{
		{Label: "已检查", Value: fmt.Sprint(report.Summary.Total), Tone: cliToneNeutral},
		{Icon: "✓", Label: "通过", Value: fmt.Sprint(report.Summary.Pass), Tone: cliToneOK},
		{Icon: "◐", Label: "需留意", Value: fmt.Sprint(report.Summary.Warn), Tone: cliToneWarn},
		{Icon: "✕", Label: "失败", Value: fmt.Sprint(report.Summary.Fail), Tone: boolWarnTone(report.Summary.Fail > 0)},
	})
	h.Section("诊断明细", "只读 · 建议不会自动执行")
	h.Block(func(view *cliHUD) {
		for _, result := range report.Checks {
			check := doctorScreenCheck{id: result.ID, name: result.Name, result: &result}
			sign, tone := doctorCheckSign(check, 0, view.p)
			view.Row(sign + " " + view.Paint(doctorCheckLabel(check), cliToneNeutral, true))
			for _, line := range terminalWordWrap(result.Summary, maxInt(1, view.inner-2)) {
				view.Row("  " + ofInk(view.p, line, tone))
			}
			if result.Remediation != "" {
				view.Row("  " + ofDimText(view.p, "↳ 建议"))
				for _, line := range terminalWordWrap(result.Remediation, maxInt(1, view.inner-4)) {
					view.Row("    " + ofDimText(view.p, line))
				}
			}
			view.Row("")
		}
	})
	h.Section("宿主环境", "")
	h.KV("AIH_HOME", h.p.dim(report.Host.AIHomeDir), 10)
	h.KeycapFooter([][2]string{{"aih doctor --json", "结构化报告"}, {"aih doctor --strict", "严格模式"}})
	return h
}
