package main

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/launcher"
	failurecontract "github.com/madou1217/ai_home/contracts/upstream-failure"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	"github.com/madou1217/ai_home/internal/host/aihaccount"
	"github.com/madou1217/ai_home/internal/runtime/applaunch"
	"github.com/madou1217/ai_home/internal/runtime/appsessions"
	"github.com/madou1217/ai_home/internal/runtime/nativeresources"
	"github.com/madou1217/ai_home/internal/runtime/proxyregion"
	"github.com/madou1217/ai_home/internal/runtime/tmuxstatus"
)

// of_views_extra.go：statusline / effort-binding / desktop / mcp / skill doctor /
// native plugin / failure-policy / account models / app --list / app --history 的 OpenFactory 视图。
// 所有函数均经 newCLIHUD 判定彩色 TTY；非 TTY、NO_COLOR 或缓冲区输出自动返回 false，保留纯文本输出。

// renderStatuslineHUD：aih statusline 生效配置视图。
func renderStatuslineHUD(runtime commandRuntime, cfg tmuxstatus.Config) bool {
	h, ok := newCLIHUD(runtime, "状态栏", "")
	if !ok {
		return false
	}
	p := h.p
	stateText, stateDot, stateColor := "已关闭", "○", ofDim
	if cfg.Enabled {
		stateText, stateDot, stateColor = "已开启", "●", ofGood
	}
	h.lines[0] = ofTopMark("状态栏", ofInk(p, stateDot, stateColor)+" "+stateText)
	h.Lead(ofBold(p, "状态栏") + "  " + ofPill(p, stateText, stateColor) + "  " + ofPill(p, cfg.Theme, ofPink))
	h.Lead(ofDimText(p, fmt.Sprintf("刷新间隔 %ds · 模式 %s", cfg.Interval, cfg.Type)))

	leftDesc := cfg.Left
	if strings.TrimSpace(leftDesc) == "" {
		leftDesc = "(内置布局)"
	}
	rightDesc := cfg.Right
	if strings.TrimSpace(rightDesc) == "" {
		rightDesc = "(内置布局)"
	}
	h.Section("配置", "")
	h.KV("主题", ofBold(p, cfg.Theme), 6)
	h.KV("模式", ofInk(p, string(cfg.Type), ofText), 6)
	h.KV("间隔", fmt.Sprintf("%ds", cfg.Interval), 6)
	h.KV("左栏", ofDimText(p, ofCut(leftDesc, maxInt(10, h.inner-8))), 6)
	h.KV("右栏", ofDimText(p, ofCut(rightDesc, maxInt(10, h.inner-8))), 6)
	if cfg.Type == tmuxstatus.TypeCommand && strings.TrimSpace(cfg.Command) != "" {
		h.KV("命令", ofInk(p, ofCut(cfg.Command, maxInt(10, h.inner-8)), ofPink), 6)
	}
	h.KeycapFooter([][2]string{
		{"aih statusline --help", "模板与定制"},
		{"aih statusline on|off", "开关"},
		{"aih statusline reset", "恢复默认"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

// renderEffortBindingListHUD：aih effort-binding 规则列表视图。
func renderEffortBindingListHUD(output io.Writer, rules []effortRuleDTO, generation int64, labels map[string]string) bool {
	h, ok := newCLIHUD(commandRuntime{stdin: os.Stdin, stdout: output}, "Effort 绑定", "")
	if !ok {
		return false
	}
	p := h.p
	dotColor := ofDim
	if len(rules) > 0 {
		dotColor = ofGood
	}
	h.lines[0] = ofTopMark("Effort 绑定", ofDimText(p, fmt.Sprintf("gen %d", generation))+"   "+ofInk(p, "●", dotColor)+fmt.Sprintf(" %d 条", len(rules)))
	pill := ofPill(p, "默认阶梯对齐", ofDim)
	if len(rules) > 0 {
		pill = ofPill(p, fmt.Sprintf("%d 条规则", len(rules)), ofPink)
	}
	h.Lead(ofBold(p, "Effort 绑定") + "  " + pill)
	h.Lead(ofDimText(p, "客户端档位 → 目标档位 / Provider / 账号分层映射"))

	h.Section(fmt.Sprintf("规则, %d", len(rules)), "")
	if len(rules) == 0 {
		for _, w := range ofWrap("当前没有 effort 绑定规则（所有档位走现有自动阶梯对齐）。", h.inner) {
			h.Row(ofDimText(p, w))
		}
		for _, w := range ofWrap("可用 aih effort-binding add 添加，或在 WebUI「设置 → Effort 绑定」连线配置。", h.inner) {
			h.Row(ofDimText(p, w))
		}
	} else {
		sorted := append([]effortRuleDTO(nil), rules...)
		sort.Slice(sorted, func(i, j int) bool {
			if sorted[i].Source != sorted[j].Source {
				return sorted[i].Source < sorted[j].Source
			}
			if sorted[i].Priority != sorted[j].Priority {
				return sorted[i].Priority > sorted[j].Priority
			}
			return sorted[i].ID < sorted[j].ID
		})
		for _, rule := range sorted {
			dot := ofInk(p, "●", ofGood)
			if !rule.Enabled {
				dot = ofInk(p, "○", ofDim)
			}
			provider := rule.TargetProvider
			provLabel := ofDimText(p, "auto")
			if provider != "" {
				b := ofBrandOf(provider)
				provLabel = ofInk(p, b.sign, b.color) + " " + b.name
			}
			accountText := "* (池)"
			if rule.AccountRef != "" {
				if label, found := labels[rule.AccountRef]; found && strings.TrimSpace(label) != "" {
					accountText = label
				} else {
					accountText = rule.AccountRef
				}
			}
			left := dot + " " + ofBold(p, rule.Source+" → "+rule.TargetEffort) + "  " + provLabel + "  " + ofDimText(p, accountText)
			right := ofDimText(p, fmt.Sprintf("p=%d", rule.Priority))
			h.Row(ofEnds(left, right, h.inner))
			if note := strings.TrimSpace(rule.Note); note != "" {
				h.Row("  " + ofDimText(p, ofCut(note, maxInt(8, h.inner-2))))
			}
		}
	}
	h.KeycapFooter([][2]string{
		{"aih effort-binding add", "添加规则"},
		{"aih effort-binding --help", "用法"},
	})
	h.WriteTo(output)
	return true
}

// renderDesktopStatusHUD：aih desktop 桌面端版本总览视图。
func renderDesktopStatusHUD(output io.Writer, status desktopStatus) bool {
	h, ok := newCLIHUD(commandRuntime{stdin: os.Stdin, stdout: output}, "桌面端版本", "")
	if !ok {
		return false
	}
	p := h.p
	rows := make([]desktopStatusApp, 0)
	for _, app := range status.Apps {
		if app.Installed {
			rows = append(rows, app)
		}
	}
	dotColor := ofDim
	if len(rows) > 0 {
		dotColor = ofGood
	}
	stats := ofInk(p, "●", dotColor) + fmt.Sprintf(" %d 个应用", len(rows))
	if len(status.Drift) > 0 {
		stats += "   " + ofInk(p, "●", ofWarn) + " " + ofInk(p, fmt.Sprintf("%d 项漂移", len(status.Drift)), ofWarn)
	}
	h.lines[0] = ofTopMark("桌面端版本", stats)

	lead := ofBold(p, "桌面端")
	if len(rows) > 0 {
		if len(status.Drift) > 0 {
			lead += "  " + ofPill(p, fmt.Sprintf("%d 项需关注", len(status.Drift)), ofWarn)
		} else {
			lead += "  " + ofPill(p, "全部一致", ofGood)
		}
	}
	h.Lead(lead)
	h.Lead(ofDimText(p, "canonical 本体 · 影子副本 · 运行中实例"))

	tone := ofToneDim
	if len(status.Drift) > 0 {
		tone = ofToneWarn
	}
	h.SectionTone(fmt.Sprintf("已安装应用, %d", len(rows)), "", tone)
	if len(rows) == 0 {
		for _, w := range ofWrap("没有找到 aih 管理的桌面端应用（/Applications 与 ~/Applications）。", h.inner) {
			h.Row(ofDimText(p, w))
		}
	} else {
		driftByKey := make(map[string]desktopDrift, len(status.Drift))
		for _, item := range status.Drift {
			driftByKey[item.Key] = item
		}
		for _, app := range rows {
			shadowLabels := make([]string, 0)
			for _, shadow := range status.Shadows {
				if shadow.Key == app.Key {
					fp := shadow.Fingerprint
					if len(fp) > 8 {
						fp = fp[:8]
					}
					shadowLabels = append(shadowLabels, desktopVersionLabel(shadow.Version)+" "+fp)
				}
			}
			runningLabels := make([]string, 0)
			for _, item := range status.Running {
				if item.Key != app.Key {
					continue
				}
				src := "本体"
				if item.Source == "shadow" {
					src = "影子"
				}
				runningLabels = append(runningLabels, fmt.Sprintf("%s×%d %s", desktopVersionLabel(item.Version), item.Count, src))
			}
			conclusion := ofInk(p, "一致", ofGood)
			if drift, hasDrift := driftByKey[app.Key]; hasDrift {
				parts := make([]string, 0, 2)
				if len(drift.RunningBehind) > 0 {
					vers := make([]string, 0, len(drift.RunningBehind))
					for _, item := range drift.RunningBehind {
						vers = append(vers, desktopVersionLabel(item.Version))
					}
					parts = append(parts, "运行落后 "+strings.Join(vers, ","))
				}
				if len(drift.StaleShadows) > 0 {
					vers := make([]string, 0, len(drift.StaleShadows))
					for _, item := range drift.StaleShadows {
						vers = append(vers, desktopVersionLabel(item.Version))
					}
					parts = append(parts, "旧影子 "+strings.Join(vers, ","))
				}
				conclusion = ofInk(p, strings.Join(parts, " · "), ofWarn)
			}
			b := ofBrandOf(app.Key)
			left := ofInk(p, b.sign, b.color) + " " + ofBold(p, app.Key) + "  " + ofInk(p, desktopVersionLabel(app.Version), ofText)
			h.Row(ofEnds(left, conclusion, h.inner))
			meta := "影子 " + emptyDesktopLabel(strings.Join(shadowLabels, ", ")) + " · 运行 " + emptyDesktopLabel(strings.Join(runningLabels, ", "), "未运行")
			h.Row("  " + ofDimText(p, ofCut(meta, maxInt(8, h.inner-2))))
		}
		h.Row("")
		for _, w := range ofWrap("升级只影响 canonical；影子副本按指纹重建，旧影子等 7 天自动回收。", h.inner) {
			h.Row(ofDimText(p, w))
		}
	}
	h.KeycapFooter([][2]string{
		{"aih desktop --json", "导出 JSON"},
		{"aih desktop --help", "用法"},
	})
	h.WriteTo(output)
	return true
}

// renderMCPListHUD：aih mcp list 视图。
func renderMCPListHUD(runtime commandRuntime, revision int, resources []nativeresources.PublicMCPRecord) bool {
	h, ok := newCLIHUD(runtime, "MCP", "")
	if !ok {
		return false
	}
	p := h.p
	enabled := 0
	for _, r := range resources {
		if r.Enabled {
			enabled++
		}
	}
	h.lines[0] = ofTopMark("MCP", ofDimText(p, fmt.Sprintf("revision %d", revision)))
	h.Lead(ofBold(p, "MCP 服务器") + "  " + ofPill(p, fmt.Sprintf("%d 个", len(resources)), ofPink))
	h.Lead(ofDimText(p, fmt.Sprintf("%d 个已启用 · 受管投影列表", enabled)))

	h.Section(fmt.Sprintf("服务器, %d", len(resources)), "")
	if len(resources) == 0 {
		h.Row(ofDimText(p, "当前没有受管 MCP 服务器"))
	} else {
		for _, r := range resources {
			b := ofBrandOf(r.Provider)
			dot := ofInk(p, "●", ofGood)
			if !r.Enabled {
				dot = ofInk(p, "○", ofDim)
			}
			transport := r.Transport
			if transport == "" {
				transport = "stdio"
			}
			detail := r.URL
			if transport == "stdio" {
				detail = r.Command
			}
			left := dot + " " + ofInk(p, b.sign, b.color) + " " + ofBold(p, r.ID) + "  " + ofDimText(p, b.name)
			h.Row(ofEnds(left, ofPill(p, transport, ofDim), h.inner))
			if detail != "" {
				h.Row("  " + ofDimText(p, ofCut(detail, maxInt(8, h.inner-2))))
			}
		}
	}
	h.KeycapFooter([][2]string{
		{"aih mcp doctor", "体检"},
		{"aih mcp --help", "全部用法"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

// renderMCPDoctorHUD：aih mcp doctor 视图。
func renderMCPDoctorHUD(runtime commandRuntime, report nativeresources.MCPDoctorResponse) bool {
	h, ok := newCLIHUD(runtime, "MCP 体检", "")
	if !ok {
		return false
	}
	p := h.p
	stateText, stateColor, tone := "全部健康", ofGood, ofToneDim
	if !report.Healthy {
		stateText, stateColor, tone = "需要处理", ofWarn, ofToneWarn
	}
	h.lines[0] = ofTopMark("MCP 体检", ofInk(p, "●", stateColor)+" "+stateText+"   "+ofDimText(p, fmt.Sprintf("rev %d", report.Revision)))
	h.Lead(ofBold(p, "MCP 体检") + "  " + ofPill(p, stateText, stateColor))
	h.Lead(ofDimText(p, fmt.Sprintf("%d 个受管服务器 · revision %d", len(report.Resources), report.Revision)))

	h.SectionTone(fmt.Sprintf("检查结果, %d", len(report.Resources)), "", tone)
	if len(report.Resources) == 0 {
		h.Row(ofDimText(p, "当前没有受管 MCP 服务器"))
	} else {
		for _, r := range report.Resources {
			b := ofBrandOf(r.Provider)
			sign, pill := ofInk(p, "●", ofGood), ofPill(p, "健康", ofGood)
			if !r.Healthy {
				sign, pill = ofInk(p, "✕", ofBad), ofPill(p, "异常", ofBad)
			}
			left := sign + " " + ofInk(p, b.sign, b.color) + " " + ofBold(p, r.ID) + "  " + ofDimText(p, b.name)
			h.Row(ofEnds(left, pill, h.inner))
			for _, proj := range r.Projections {
				ps, pc := "ok", ofGood
				if !proj.Healthy {
					ps, pc = "bad", ofBad
				}
				sub := ofInk(p, ps, pc) + "  " + ofDimText(p, ofTildePath(proj.Target))
				if strings.TrimSpace(proj.Error) != "" {
					sub += "  " + ofInk(p, proj.Error, ofBad)
				}
				h.Row("  " + ofCut(sub, maxInt(8, h.inner-2)))
			}
		}
	}
	h.KeycapFooter([][2]string{
		{"aih mcp list", "列表"},
		{"aih mcp --help", "全部用法"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

// renderSkillDoctorHUD：aih skill doctor 视图。异常项排在前并用暖色卡片突出。
func renderSkillDoctorHUD(runtime commandRuntime, report nativeresources.SkillDoctorResponse, providers []map[string]any) bool {
	h, ok := newCLIHUD(runtime, "Skills 体检", "")
	if !ok {
		return false
	}
	p := h.p
	var bad, good []nativeresources.SkillHealthRecord
	for _, r := range report.Resources {
		if r.Healthy {
			good = append(good, r)
		} else {
			bad = append(bad, r)
		}
	}
	stateText, stateColor := "全部健康", ofGood
	if !report.Healthy {
		stateText, stateColor = "需要处理", ofWarn
	}
	stats := ofInk(p, "●", ofGood) + fmt.Sprintf(" %d 正常", len(good))
	if len(bad) > 0 {
		stats += "   " + ofInk(p, "●", ofWarn) + " " + ofInk(p, fmt.Sprintf("%d 异常", len(bad)), ofWarn)
	}
	h.lines[0] = ofTopMark("Skills 体检", stats)
	h.Lead(ofBold(p, "Skills 体检") + "  " + ofPill(p, stateText, stateColor))
	h.Lead(ofDimText(p, fmt.Sprintf("revision %d · %d 处投影", report.Revision, len(report.Resources))))

	renderRows := func(list []nativeresources.SkillHealthRecord, healthy bool) {
		for _, r := range list {
			b := ofBrandOf(r.Provider)
			pill := ofPill(p, "正常", ofGood)
			if !healthy {
				pill = ofPill(p, "异常", ofBad)
			}
			left := ofInk(p, b.sign, b.color) + " " + ofBold(p, r.ID) + "  " + ofDimText(p, b.name)
			h.Row(ofEnds(left, pill, h.inner))
			if strings.TrimSpace(r.Target) != "" {
				h.Row("  " + ofDimText(p, ofCut(ofTildePath(r.Target), maxInt(8, h.inner-2))))
			}
		}
	}
	if len(report.Resources) == 0 {
		h.Section("Skills", "")
		h.Row(ofDimText(p, "没有受管 skill"))
	} else {
		if len(bad) > 0 {
			h.SectionTone(fmt.Sprintf("需要处理, %d", len(bad)), "", ofToneWarn)
			renderRows(bad, false)
		}
		if len(good) > 0 {
			h.Section(fmt.Sprintf("正常, %d", len(good)), "")
			renderRows(good, true)
		}
	}
	if len(providers) > 0 {
		h.Section("Provider 能力", "")
		for _, prov := range providers {
			id := stringValue(prov["provider"])
			state := stringValue(prov["state"])
			reason := stringValue(prov["reason"])
			b := ofBrandOf(id)
			st := ofInk(p, state, ofGood)
			if state != "supported" {
				st = ofInk(p, state, ofWarn)
			}
			right := st
			if reason != "" {
				right = ofDimText(p, reason+" · ") + st
			}
			h.Row(ofEnds(ofInk(p, b.sign, b.color)+" "+b.name, right, h.inner))
		}
	}
	h.KeycapFooter([][2]string{
		{"aih skill list", "列表"},
		{"aih skill --help", "全部用法"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

func ofNativeOwner(p pickerPalette, provider, host string) string {
	if strings.TrimSpace(provider) != "" {
		b := ofBrandOf(provider)
		return ofInk(p, b.sign, b.color) + " " + b.name
	}
	label := strings.TrimSpace(host)
	if label == "" {
		label = "host"
	}
	return ofInk(p, "◇", ofDim) + " " + ofDimText(p, label)
}

// renderNativePluginListHUD：aih native plugin list 视图。
func renderNativePluginListHUD(runtime commandRuntime, revision int, resources []nativeresources.ManagedRecord) bool {
	h, ok := newCLIHUD(runtime, "原生插件", "")
	if !ok {
		return false
	}
	p := h.p
	enabled := 0
	for _, r := range resources {
		if r.Enabled {
			enabled++
		}
	}
	h.lines[0] = ofTopMark("原生插件", ofDimText(p, fmt.Sprintf("revision %d", revision)))
	h.Lead(ofBold(p, "原生插件") + "  " + ofPill(p, fmt.Sprintf("%d 个", len(resources)), ofPink))
	h.Lead(ofDimText(p, fmt.Sprintf("%d 个已启用 · 宿主投影目录", enabled)))

	h.Section(fmt.Sprintf("插件, %d", len(resources)), "")
	if len(resources) == 0 {
		h.Row(ofDimText(p, "没有受管原生插件"))
	} else {
		for _, r := range resources {
			dot, pill := ofInk(p, "●", ofGood), ofPill(p, "启用", ofGood)
			if !r.Enabled {
				dot, pill = ofInk(p, "○", ofDim), ofDimText(p, "停用")
			}
			left := dot + " " + ofBold(p, r.ID) + "  " + ofNativeOwner(p, r.Provider, r.Host)
			h.Row(ofEnds(left, pill, h.inner))
			if strings.TrimSpace(r.Target) != "" {
				h.Row("  " + ofDimText(p, ofCut(ofTildePath(r.Target), maxInt(8, h.inner-2))))
			}
		}
	}
	h.KeycapFooter([][2]string{
		{"aih native plugin doctor", "体检"},
		{"aih native plugin --help", "用法"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

// renderNativePluginDoctorHUD：aih native plugin doctor 视图。
func renderNativePluginDoctorHUD(runtime commandRuntime, report nativeresources.NativePluginDoctorResponse) bool {
	h, ok := newCLIHUD(runtime, "原生插件体检", "")
	if !ok {
		return false
	}
	p := h.p
	var bad, good []nativeresources.NativePluginHealthRecord
	for _, r := range report.Resources {
		if r.Healthy {
			good = append(good, r)
		} else {
			bad = append(bad, r)
		}
	}
	stateText, stateColor := "全部健康", ofGood
	if !report.Healthy {
		stateText, stateColor = "需要处理", ofWarn
	}
	stats := ofInk(p, "●", ofGood) + fmt.Sprintf(" %d 正常", len(good))
	if len(bad) > 0 {
		stats += "   " + ofInk(p, "●", ofWarn) + " " + ofInk(p, fmt.Sprintf("%d 异常", len(bad)), ofWarn)
	}
	h.lines[0] = ofTopMark("原生插件体检", stats)
	h.Lead(ofBold(p, "原生插件体检") + "  " + ofPill(p, stateText, stateColor))
	h.Lead(ofDimText(p, fmt.Sprintf("revision %d · %d 个受管插件", report.Revision, len(report.Resources))))

	draw := func(list []nativeresources.NativePluginHealthRecord, healthy bool) {
		for _, r := range list {
			pill := ofPill(p, "健康", ofGood)
			if !healthy {
				pill = ofPill(p, "异常", ofBad)
			}
			proj := strings.TrimSpace(r.Projection)
			if proj != "" {
				pill = ofDimText(p, proj+"  ") + pill
			}
			left := ofBold(p, r.ID) + "  " + ofNativeOwner(p, r.Provider, r.Host)
			h.Row(ofEnds(left, pill, h.inner))
		}
	}
	if len(report.Resources) == 0 {
		h.Section("插件", "")
		h.Row(ofDimText(p, "没有受管原生插件"))
	} else {
		if len(bad) > 0 {
			h.SectionTone(fmt.Sprintf("需要处理, %d", len(bad)), "", ofToneWarn)
			draw(bad, false)
		}
		if len(good) > 0 {
			h.Section(fmt.Sprintf("正常, %d", len(good)), "")
			draw(good, true)
		}
	}
	h.KeycapFooter([][2]string{
		{"aih native plugin list", "列表"},
		{"aih native plugin --help", "用法"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

func failureActionRGB(action string) [3]int {
	switch action {
	case "quota_block", "credential_block":
		return ofBad
	case "model_cooldown", "policy_block":
		return ofWarn
	default:
		return ofDim
	}
}

// renderFailurePolicyListHUD：aih failure-policy list 按 Provider 分卡片。
func renderFailurePolicyListHUD(runtime commandRuntime, document *failurecontract.Document, signals []failurecontract.Signal) bool {
	h, ok := newCLIHUD(runtime, "失败语义策略", "")
	if !ok {
		return false
	}
	p := h.p
	byProv := map[string][]failurecontract.Signal{}
	order := []string{}
	for _, s := range signals {
		key := strings.TrimSpace(s.Provider)
		if key == "" {
			key = "all"
		}
		if _, seen := byProv[key]; !seen {
			order = append(order, key)
		}
		byProv[key] = append(byProv[key], s)
	}
	sort.Slice(order, func(i, j int) bool {
		if order[i] == "all" {
			return true
		}
		if order[j] == "all" {
			return false
		}
		return order[i] < order[j]
	})
	h.lines[0] = ofTopMark("失败语义策略", ofInk(p, "●", ofPink)+fmt.Sprintf(" %d 条信号", len(signals)))
	h.Lead(ofBold(p, "上游失败语义") + "  " + ofPill(p, fmt.Sprintf("%d 个分组", len(order)), ofPink))
	h.Lead(ofDimText(p, "账号规则 > 全局覆盖 > 内置合同"))

	if len(signals) == 0 {
		h.Section("信号", "")
		h.Row(ofDimText(p, "没有匹配的失败语义信号"))
	}
	for _, prov := range order {
		list := byProv[prov]
		title := fmt.Sprintf("全部 Provider, %d", len(list))
		if prov != "all" {
			b := ofBrandOf(prov)
			title = fmt.Sprintf("%s %s, %d", b.sign, b.name, len(list))
		}
		h.Section(title, "")
		actionW := 16
		semW := 18
		if h.inner < 80 {
			actionW = 14
			semW = 14
		}
		matchW := maxInt(12, h.inner-actionW-semW-4)
		for _, sig := range list {
			policy, _ := document.Policy(sig.Semantic)
			matcher := failureSignalMatcherText(sig)
			left := ofPad(ofCut(ofInk(p, matcher, ofText), matchW), matchW) + "  " +
				ofPad(ofCut(ofDimText(p, sig.Semantic), semW), semW) + "  " +
				ofPad(ofCut(ofInk(p, policy.Action, failureActionRGB(policy.Action)), actionW), actionW)
			h.Row(left)
			src := failureSignalSourceText(sig)
			if src != "builtin_contract" {
				h.Row("  " + ofPill(p, src, ofPink) + "  " + ofDimText(p, sig.ID))
			}
		}
	}
	h.KeycapFooter([][2]string{
		{"aih failure-policy explain <p> <status>", "诊断匹配"},
		{"aih failure-policy list --json", "JSON"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

// renderFailurePolicyExplainHUD：aih failure-policy explain 诊断结果卡片。
func renderFailurePolicyExplainHUD(
	runtime commandRuntime,
	provider string,
	status int,
	match failurecontract.Match,
	policy failurecontract.Policy,
	found bool,
) bool {
	h, ok := newCLIHUD(runtime, "失败语义诊断", "")
	if !ok {
		return false
	}
	p := h.p
	b := ofBrandOf(provider)
	h.lines[0] = ofTopMark("失败语义诊断", ofDimText(p, fmt.Sprintf("%s · %d", b.name, status)))
	if !found {
		h.Lead(ofBold(p, "未命中信号") + "  " + ofPill(p, "内置分类器", ofDim))
		h.Section("结论", "")
		h.Row(ofDimText(p, "回落到 Provider 内置分类器"))
	} else {
		h.Lead(ofInk(p, b.sign, b.color) + " " + ofBold(p, match.Semantic) + "  " + ofPill(p, policy.Action, failureActionRGB(policy.Action)))
		h.Section("命中详情", "")
		h.KV("信号", ofBold(p, match.SignalID), 10)
		h.KV("来源", ofDimText(p, match.Source), 10)
		h.KV("Provider", b.name, 10)
		h.KV("语义", match.Semantic, 10)
		h.KV("动作", ofInk(p, policy.Action, failureActionRGB(policy.Action)), 10)
		if policy.Action == string(runtimecore.ActionModelCooldown) {
			h.KV("阈值", fmt.Sprintf("%d 次 / %s", policy.Threshold, time.Duration(policy.FailureWindowMS)*time.Millisecond), 10)
			h.KV("冷却", (time.Duration(policy.DefaultCooldownMS) * time.Millisecond).String(), 10)
		}
		if match.BlockScope != "" {
			h.KV("阻塞范围", ofInk(p, match.BlockScope, ofWarn), 10)
		}
	}
	h.KeycapFooter([][2]string{
		{"aih failure-policy list", "全部规则"},
		{"aih failure-policy --help", "用法"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

// renderAccountModelsHUD：aih account models list|refresh|set-policy 视图。
func renderAccountModelsHUD(output io.Writer, result aihaccount.AccountModelsResult) bool {
	h, ok := newCLIHUD(commandRuntime{stdin: os.Stdin, stdout: output}, "账号模型", "")
	if !ok {
		return false
	}
	p := h.p
	enabled := 0
	for _, m := range result.Models {
		if m.Effective {
			enabled++
		}
	}
	disabled := len(result.Models) - enabled
	stats := ofInk(p, "●", ofGood) + fmt.Sprintf(" %d 可用", enabled)
	if disabled > 0 {
		stats += "   " + ofInk(p, "●", ofDim) + fmt.Sprintf(" %d 停用", disabled)
	}
	h.lines[0] = ofTopMark("账号模型", stats)
	h.Lead(ofBold(p, result.AccountRef) + "  " + ofPill(p, fmt.Sprintf("%d 个模型", len(result.Models)), ofPink))
	h.Lead(ofDimText(p, "上游目录与人工策略合并后的最终路由状态"))

	if len(result.Models) == 0 {
		h.Section("模型, 0", "")
		h.Row(ofDimText(p, "当前没有已物化模型"))
	} else {
		groups := map[string][]aihaccount.AccountModelView{}
		order := []string{}
		for _, m := range result.Models {
			fam := modelFamilyKey(m.ModelID)
			if _, seen := groups[fam]; !seen {
				order = append(order, fam)
			}
			groups[fam] = append(groups[fam], m)
		}
		sort.SliceStable(order, func(i, j int) bool {
			if order[i] == "other" {
				return false
			}
			if order[j] == "other" {
				return true
			}
			return order[i] < order[j]
		})
		for _, fam := range order {
			list := groups[fam]
			title := fmt.Sprintf("其他, %d", len(list))
			if fam != "other" {
				b := ofBrandOf(fam)
				title = fmt.Sprintf("%s %s, %d", b.sign, b.name, len(list))
			}
			h.Section(title, "")
			for _, m := range list {
				dot := ofInk(p, "●", ofGood)
				if !m.Effective {
					dot = ofInk(p, "○", ofDim)
				}
				left := dot + " " + ofBold(p, m.ModelID)
				if m.ManualPolicy == "force_enable" {
					left += "  " + ofPill(p, "强制启用", ofGood)
				} else if m.ManualPolicy == "force_disable" {
					left += "  " + ofPill(p, "强制禁用", ofBad)
				}
				up := ofDimText(p, "available")
				if !m.UpstreamAvailable {
					up = ofInk(p, "missing", ofWarn)
				}
				when := ""
				if !m.UpdatedAt.IsZero() && h.inner >= 72 {
					when = "  " + ofDimText(p, m.UpdatedAt.Local().Format("01-02 15:04"))
				}
				h.Row(ofEnds(left, up+when, h.inner))
			}
		}
	}
	h.KeycapFooter([][2]string{
		{"aih account models refresh " + result.AccountRef, "刷新"},
		{"aih account models --help", "用法"},
	})
	h.WriteTo(output)
	return true
}

func modelFamilyKey(modelID string) string {
	head, _, found := strings.Cut(strings.ToLower(strings.TrimSpace(modelID)), "-")
	if !found {
		return "other"
	}
	switch head {
	case "claude", "gemini", "grok", "kimi", "qwen", "deepseek", "glm":
		return head
	case "gpt", "o3", "o4":
		return "codex"
	default:
		return "other"
	}
}

// renderAppListHUD：aih app --list 本机应用目录视图。
func renderAppListHUD(runtime commandRuntime, result launcher.ListResult) bool {
	h, ok := newCLIHUD(runtime, "本机应用", "")
	if !ok {
		return false
	}
	p := h.p
	h.lines[0] = ofTopMark("本机应用", ofInk(p, "●", ofPink)+fmt.Sprintf(" %d 个", len(result.Apps)))
	h.Lead(ofBold(p, "本机应用") + "  " + ofPill(p, result.Platform, ofDim))
	h.Lead(ofDimText(p, "aih app <名称> 按需启动并记忆网络设置"))

	h.Section(fmt.Sprintf("目录, %d", len(result.Apps)), "")
	if len(result.Apps) == 0 {
		h.Row(ofDimText(p, "没有找到本机应用"))
	} else {
		nameW := 0
		for _, app := range result.Apps {
			nameW = maxInt(nameW, displayWidth(app.Name))
		}
		nameW = minInt(nameW, maxInt(14, h.inner/3))
		for _, app := range result.Apps {
			mode := applaunch.ProxyModeFor(app)
			modeColor := ofDim
			switch mode {
			case applaunch.ProxyModeChromium:
				modeColor = ofGood
			case applaunch.ProxyModeSystem:
				modeColor = ofWarn
			}
			badge := ofPill(p, mode.Label(), modeColor)
			left := ofPad(ofCut(ofBold(p, app.Name), nameW), nameW)
			pathRoom := h.inner - nameW - ofSize(badge) - 4
			if pathRoom >= 12 {
				left += "  " + ofDimText(p, ofCut(ofTildePath(app.Path), pathRoom))
			}
			h.Row(ofEnds(left, badge, h.inner))
		}
		if result.Truncated {
			h.Row(ofDimText(p, fmt.Sprintf("(已截断到 %d 个应用)", len(result.Apps))))
		}
	}
	h.KeycapFooter([][2]string{
		{"aih app <名称> --proxy", "挂代理启动"},
		{"aih app", "运行看台"},
		{"aih app --history", "历史"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

// renderAppHistoryHUD：aih app --history 已结束实例视图。
func renderAppHistoryHUD(output io.Writer, history []appsessions.Instance) bool {
	h, ok := newCLIHUD(commandRuntime{stdin: os.Stdin, stdout: output}, "应用历史", "")
	if !ok {
		return false
	}
	p := h.p
	h.lines[0] = ofTopMark("应用历史", ofDimText(p, fmt.Sprintf("%d 条记录", len(history))))
	h.Lead(ofBold(p, "已结束实例") + "  " + ofPill(p, fmt.Sprintf("%d 条", len(history)), ofDim))
	h.Section(fmt.Sprintf("历史, %d", len(history)), "")
	if len(history) == 0 {
		h.Row(ofDimText(p, "历史里还没有已结束的实例"))
	} else {
		for _, instance := range history {
			proxyText := "直连"
			if instance.ProxyMode == string(applaunch.ProxyModeSystem) {
				proxyText = applaunch.ProxyModeSystem.Label()
			}
			if instance.Proxied {
				proxyText = "代理"
				if port := proxyPort(instance.ProxyURL); port != "" {
					proxyText = ":" + port
				}
				if instance.ProxyRegion != "" {
					if flag := proxyregion.Flag(instance.ProxyCountry); flag != "" {
						proxyText += " · " + flag
					}
					proxyText += " " + instance.ProxyRegion
				}
			}
			ended := instance.ExitedAtMs
			if ended <= 0 {
				ended = instance.StartedAtMs
			}
			duration := time.Duration(0)
			if instance.ExitedAtMs > instance.StartedAtMs {
				duration = time.UnixMilli(instance.ExitedAtMs).Sub(time.UnixMilli(instance.StartedAtMs))
			}
			left := ofBold(p, instance.Name) + "  " + ofDimText(p, proxyText)
			right := ofDimText(p, time.UnixMilli(ended).Format("01-02 15:04")+" · "+formatDeskDuration(duration))
			h.Row(ofEnds(left, right, h.inner))
		}
	}
	h.KeycapFooter([][2]string{
		{"aih app", "运行看台"},
		{"aih app --list", "应用列表"},
		{"aih app --history --json", "JSON"},
	})
	h.WriteTo(output)
	return true
}
