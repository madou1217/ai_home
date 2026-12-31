package main

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/autostart"
	"github.com/madou1217/ai_home/internal/runtime/completion"
	"github.com/madou1217/ai_home/internal/runtime/doctor"
	"github.com/madou1217/ai_home/internal/runtime/harnessrun"
)

// cli_hud_views.go：核心高频 CLI 命令（root help / doctor / server status / server ls / models）
// 的旗舰 Cyber HUD × OpenBot Prism 视图渲染层。仅在彩色 TTY 下返回 true，非 TTY 退回纯文本。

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
	formatCmd := func(e completion.RootHelpEntry, nameW, descW int) string {
		label := ofBold(p, e.Name)
		plain := e.Name
		if len(e.Aliases) > 0 {
			label += " " + ofDimText(p, strings.Join(e.Aliases, ","))
			plain += " " + strings.Join(e.Aliases, ",")
		}
		_ = plain
		return ofPad(ofCut(label, nameW), nameW) + " " + ofPad(ofCut(ofDimText(p, e.Summary), descW), descW)
	}
	if h.inner >= 92 {
		colW := (h.inner - 3) / 2
		nameW := 20
		descW := maxInt(8, colW-nameW-1)
		for i := 0; i < len(cmds); i += 2 {
			left := formatCmd(cmds[i], nameW, descW)
			if i+1 < len(cmds) {
				h.Row(ofPad(left, colW) + "   " + formatCmd(cmds[i+1], nameW, descW))
			} else {
				h.Row(left)
			}
		}
	} else {
		nameW := 22
		descW := maxInt(8, h.inner-nameW-1)
		for _, e := range cmds {
			h.Row(formatCmd(e, nameW, descW))
		}
	}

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
		{Key: "aih clip ls", Value: ofDimText(p, "剪贴板历史")},
		{Key: "aih <cmd> --proxy", Value: ofDimText(p, "经出口代理执行命令")},
	})

	h.KeycapFooter([][2]string{
		{"aih man", "离线手册"},
		{"aih <cmd> --help", "子命令帮助"},
		{"aih --version", "版本"},
		{"NO_COLOR=1", "纯文本"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

func renderDoctorHUD(runtime commandRuntime, report doctor.Report) bool {
	meta := fmt.Sprintf("%s/%s · %s", report.Host.GOOS, report.Host.GOARCH, report.Host.GoVersion)
	h, ok := newCLIHUD(runtime, "AI HOME · SYSTEM DOCTOR", meta)
	if !ok {
		return false
	}

	overallText := "HEALTHY"
	overallTone := cliToneOK
	overallIcon := "●"
	if !report.Healthy || report.Summary.Fail > 0 {
		overallText = "UNHEALTHY"
		overallTone = cliToneErr
		overallIcon = "✕"
	} else if report.Summary.Warn > 0 {
		overallText = "DEGRADED"
		overallTone = cliToneWarn
		overallIcon = "▲"
	}

	total := report.Summary.Pass + report.Summary.Warn + report.Summary.Fail
	passPct := 0.0
	if total > 0 {
		passPct = float64(report.Summary.Pass) / float64(total) * 100.0
	}
	h.MetricDeck([]cliMetricCard{
		{Icon: overallIcon, Label: "STATUS", Value: overallText, Tone: overallTone},
		{Icon: "◈", Label: "SCORE", Value: fmt.Sprintf("%.0f%%", passPct), Unit: fmt.Sprintf("%d/%d", report.Summary.Pass, total), Tone: overallTone},
		{Icon: "✓", Label: "PASS", Value: fmt.Sprint(report.Summary.Pass), Tone: cliToneOK},
		{Icon: "▲", Label: "WARN/FAIL", Value: fmt.Sprintf("%d/%d", report.Summary.Warn, report.Summary.Fail), Tone: boolWarnTone(report.Summary.Warn > 0 || report.Summary.Fail > 0)},
	})

	gaugeW := minInt(48, maxInt(16, h.inner-24))
	h.Row(h.p.dim("健康度  ") + h.ThermalBar(passPct, gaugeW) + "  " +
		h.Paint(fmt.Sprintf("%.0f%%", passPct), overallTone, true))

	h.Section("诊断明细", fmt.Sprintf("%d 项检查", len(report.Checks)))
	idW := 24
	if h.inner < 76 {
		idW = 18
	}
	for i, check := range report.Checks {
		var badge string
		switch check.Status {
		case doctor.StatusPass:
			badge = h.Badge("PASS", cliToneOK)
		case doctor.StatusWarn:
			badge = h.Badge("WARN", cliToneWarn)
		default:
			badge = h.Badge("FAIL", cliToneErr)
		}
		line := lsCell(badge, 6) + "  " +
			lsCell(h.Paint(check.ID, cliToneNeutral, true), idW) + "  " +
			h.p.dim(lsCleanLine(check.Summary))
		h.ZebraRow(i, line)
		if check.Status != doctor.StatusPass && strings.TrimSpace(check.Remediation) != "" {
			h.Row("        " + h.Paint("↳ fix: ", cliToneWarn, true) + h.p.dim(lsCleanLine(check.Remediation)))
		}
	}

	h.Section("宿主环境", "")
	h.KV("AIH_HOME", h.p.dim(report.Host.AIHomeDir), 10)
	h.KeycapFooter([][2]string{
		{"aih doctor --strict", "严格模式"},
		{"aih doctor --json", "JSON 输出"},
		{"aih server status", "服务状态"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

func renderServerStatusHUD(
	runtime commandRuntime,
	port int,
	ready bool,
	status autostart.Status,
	home string,
	pid int,
) bool {
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	h, ok := newCLIHUD(runtime, "AI HOME · SERVER STATUS", baseURL)
	if !ok {
		return false
	}

	stateVal, stateIcon, stateTone := "STOPPED", "○", cliToneErr
	if ready {
		stateVal, stateIcon, stateTone = "RUNNING", "●", cliToneOK
	}
	pidVal := "—"
	if ready && pid > 0 {
		pidVal = fmt.Sprint(pid)
	}
	autoVal, autoTone := "OFF", cliToneNeutral
	if status.Loaded {
		autoVal, autoTone = "ACTIVE", cliToneOK
	} else if status.Installed {
		autoVal, autoTone = "INSTALLED", cliToneWarn
	}

	h.MetricDeck([]cliMetricCard{
		{Icon: stateIcon, Label: "STATE", Value: stateVal, Tone: stateTone},
		{Icon: "◈", Label: "PORT", Value: fmt.Sprint(port), Unit: "loopback", Tone: cliToneSky},
		{Icon: "▸", Label: "PID", Value: pidVal, Tone: cliToneViolet},
		{Icon: "⟳", Label: "AUTOSTART", Value: autoVal, Unit: autostartType(), Tone: autoTone},
	})

	h.Section("运行详情", "")
	pairs := []cliKV{
		{Key: "BASE URL", Value: h.Paint(baseURL, cliToneAccent, false)},
		{Key: "READY", Value: h.Paint(fmt.Sprint(ready), boolTone(ready), true)},
		{Key: "INSTALLED", Value: h.Paint(fmt.Sprint(status.Installed), boolTone(status.Installed), false)},
		{Key: "LOADED", Value: h.Paint(fmt.Sprint(status.Loaded), boolTone(status.Loaded), false)},
	}
	if ready && pid > 0 {
		pairs = append(pairs,
			cliKV{Key: "WEBUI", Value: h.Paint(baseURL+"/ui/", cliToneSky, false)},
			cliKV{Key: "PID FILE", Value: h.p.dim(filepath.Join(home, "run", "go-server-runtime.json"))},
		)
	}
	h.KVGrid(pairs)
	h.KeycapFooter([][2]string{
		{"aih server restart", "重启"},
		{"aih server stop --graceful", "优雅停止"},
		{"aih server ls", "配置列表"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

func renderServerProfilesHUD(runtime commandRuntime, profiles []map[string]any, active string) bool {
	h, ok := newCLIHUD(runtime, "AI HOME · SERVER PROFILES", fmt.Sprintf("%d 个配置", len(profiles)))
	if !ok {
		return false
	}
	if len(profiles) == 0 {
		h.Empty("暂无已保存的 Server 配置")
		h.KeycapFooter([][2]string{{"aih server add <name> --url <url> --management-key <key>", "添加 Server"}})
		h.WriteTo(runtime.stdout)
		return true
	}

	nameW, stateW, keyW := 16, 10, 11
	markW := 8
	endW := maxInt(16, h.inner-markW-nameW-stateW-keyW-8)
	head := lsCell(h.p.dim("ACTIVE"), markW) + "  " +
		lsCell(h.p.dim("NAME"), nameW) + "  " +
		lsCell(h.p.dim("ENDPOINT"), endW) + "  " +
		lsCell(h.p.dim("STATE"), stateW) + "  " +
		lsCell(h.p.dim("KEY"), keyW)
	h.Row(head)
	h.Divider()

	for i, profile := range profiles {
		view := sanitizeServerProfile(profile, active)
		mark := h.p.dim("  —")
		if view["active"] == true {
			mark = h.Badge("★ 当前", cliToneAccent)
		}
		state := fmt.Sprint(view["state"])
		stTone := cliToneNeutral
		if strings.EqualFold(state, "ready") {
			stTone = cliToneOK
		} else if strings.Contains(strings.ToLower(state), "err") {
			stTone = cliToneErr
		}
		keyBadge := h.Badge("MISSING", cliToneWarn)
		if view["managementKeyConfigured"] == true {
			keyBadge = h.Badge("✓ KEY", cliToneOK)
		}
		h.ZebraRow(i, lsCell(mark, markW)+"  "+
			lsCell(h.Paint(fmt.Sprint(view["name"]), cliToneNeutral, view["active"] == true), nameW)+"  "+
			lsCell(h.p.dim(fmt.Sprint(view["endpoint"])), endW)+"  "+
			lsCell(h.Badge(strings.ToUpper(state), stTone), stateW)+"  "+
			lsCell(keyBadge, keyW))
	}
	h.KeycapFooter([][2]string{
		{"aih server use <name>", "切换目标"},
		{"aih server add <name> --url <url>", "新增"},
		{"aih server ls --json", "JSON"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

func renderModelsHUD(runtime commandRuntime, result harnessrun.ModelsList) bool {
	provider := result.Provider
	if provider == "" {
		provider = "pool"
	}
	scope := provider
	if result.Harness != "" {
		scope = result.Harness + " / " + provider
	}
	if result.AccountRef != "" {
		scope += " / " + result.AccountRef
	}
	h, ok := newCLIHUD(runtime, "AI HOME · MODEL CATALOG", scope)
	if !ok {
		return false
	}
	h.Chips([]lsChipSpec{
		h.ChipSpec(fmt.Sprintf("◆ 模型 %d", len(result.Data)), cliToneAccent),
		h.ChipSpec("◈ "+strings.ToUpper(provider), cliToneViolet),
		h.ChipSpec("READONLY CACHE", cliToneNeutral),
	})
	if len(result.Data) == 0 {
		h.Empty("当前没有可见模型。")
		h.KeycapFooter([][2]string{{"aih <provider> models --json", "JSON"}})
		h.WriteTo(runtime.stdout)
		return true
	}

	h.Section("模型列表", fmt.Sprintf("%d 项", len(result.Data)))
	showMod := h.inner >= 92
	provW, modW, reasonW := 18, 0, 18
	if showMod {
		modW = 16
	}
	cols := 2
	if showMod {
		cols = 3
	}
	modelW := maxInt(16, h.inner-provW-modW-reasonW-cols*2)
	head := lsCell(h.p.dim("MODEL"), modelW) + "  " + lsCell(h.p.dim("PROVIDERS"), provW)
	if showMod {
		head += "  " + lsCell(h.p.dim("MODALITIES"), modW)
	}
	head += "  " + lsCell(h.p.dim("REASONING"), reasonW)
	h.Row(head)

	for i, m := range result.Data {
		provText := modelListLabel(m.Providers)
		provFG := lsFgSky(h.p)
		if len(m.Providers) == 1 {
			provFG = lsProviderAccent(h.p, m.Providers[0])
		}
		row := lsCell(h.Paint(m.ID, cliToneNeutral, true), modelW) + "  " +
			lsCell(h.p.seg(provText, provFG, false), provW)
		if showMod {
			mod := "-"
			if m.Modalities != nil {
				mod = modelListLabel(m.Modalities.Input) + "→" + modelListLabel(m.Modalities.Output)
			}
			row += "  " + lsCell(h.p.dim(mod), modW)
		}
		reason := modelListLabel(m.ReasoningEfforts)
		if reason == "-" {
			row += "  " + lsCell(h.p.dim(reason), reasonW)
		} else {
			row += "  " + lsCell(h.Paint(reason, cliToneViolet, false), reasonW)
		}
		h.ZebraRow(i, row)
	}
	h.KeycapFooter([][2]string{
		{"aih <provider> models --json", "导出 JSON"},
		{"aih ls", "账号池"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

func boolTone(v bool) cliTone {
	if v {
		return cliToneOK
	}
	return cliToneWarn
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
