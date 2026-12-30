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
// 的自适应 HUD 视图渲染层。所有函数仅在彩色 TTY 下返回 true，非 TTY 退回原有纯文本。

func renderRootHelpHUD(runtime commandRuntime) bool {
	h, ok := newCLIHUD(runtime, "AI HOME · COMMAND CENTER", "aih man · 可搜索手册")
	if !ok {
		return false
	}

	entries := completion.RootHelpEntries()
	var cmds, provs []completion.RootHelpEntry
	for _, entry := range entries {
		if entry.Provider {
			provs = append(provs, entry)
		} else {
			cmds = append(cmds, entry)
		}
	}

	// 一级命令：宽屏双列，窄屏单列
	h.Section("一级命令", fmt.Sprintf("%d 项", len(cmds)))
	formatCmd := func(e completion.RootHelpEntry, nameW, descW int) string {
		label := e.Name
		if len(e.Aliases) > 0 {
			label += " (" + strings.Join(e.Aliases, ",") + ")"
		}
		return lsCell(h.p.seg(label, lsFgAccent(h.p), true), nameW) + " " + lsCell(h.p.dim(e.Summary), descW)
	}
	if h.inner >= 92 {
		colW := (h.inner - 3) / 2
		nameW := 20
		descW := maxInt(8, colW-nameW-1)
		for i := 0; i < len(cmds); i += 2 {
			left := formatCmd(cmds[i], nameW, descW)
			if i+1 < len(cmds) {
				right := formatCmd(cmds[i+1], nameW, descW)
				h.Row(lsCell(left, colW) + "   " + right)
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

	// Provider 胶囊坞
	if len(provs) > 0 {
		h.Section("Provider", fmt.Sprintf("%d 个", len(provs)))
		specs := make([]lsChipSpec, 0, len(provs))
		for _, e := range provs {
			specs = append(specs, lsChipSpec{
				label: e.Name,
				fg:    lsProviderAccent(h.p, e.Name),
				tone:  lsToneMuted,
			})
		}
		h.Chips(specs)
	}

	// 高频速查
	h.Section("高频速查", "")
	quick := []cliKV{
		{Key: "aih ss", Value: h.p.dim("交互式会话雷达（? 速查 / 1-9 直达）")},
		{Key: "aih ls", Value: h.p.dim("自适应账号列表 HUD")},
		{Key: "aih usage", Value: h.p.dim("用量 Braille 波形与成本分布")},
		{Key: "aih doctor", Value: h.p.dim("宿主 / DB / 网络健康诊断")},
		{Key: "aih server status", Value: h.p.dim("服务端口、PID 与自启状态")},
		{Key: "aih clip ls", Value: h.p.dim("Lumen 剪贴板历史列表")},
		{Key: "aih <p> models", Value: h.p.dim("只读目标 Server 模型目录")},
		{Key: "aih <cmd> --proxy", Value: h.p.dim("自动经出口代理执行外部命令")},
	}
	h.KVGrid(quick)

	h.Footer("aih man", "aih <cmd> --help", "aih --version", "AIH_HOME_DIR")
	h.WriteTo(runtime.stdout)
	return true
}

func renderDoctorHUD(runtime commandRuntime, report doctor.Report) bool {
	meta := fmt.Sprintf("%s/%s · %s", report.Host.GOOS, report.Host.GOARCH, report.Host.GoVersion)
	h, ok := newCLIHUD(runtime, "AI HOME · SYSTEM DOCTOR", meta)
	if !ok {
		return false
	}

	overallText := "● HEALTHY"
	overallTone := cliToneOK
	if !report.Healthy || report.Summary.Fail > 0 {
		overallText = "✕ UNHEALTHY"
		overallTone = cliToneErr
	} else if report.Summary.Warn > 0 {
		overallText = "▲ DEGRADED"
		overallTone = cliToneWarn
	}

	total := report.Summary.Pass + report.Summary.Warn + report.Summary.Fail
	passPct := 0.0
	if total > 0 {
		passPct = float64(report.Summary.Pass) / float64(total) * 100.0
	}
	h.Chips([]lsChipSpec{
		h.ChipSpec(overallText, overallTone),
		h.ChipSpec(fmt.Sprintf("✓ PASS %d", report.Summary.Pass), cliToneOK),
		h.ChipSpec(fmt.Sprintf("▲ WARN %d", report.Summary.Warn), cliToneWarn),
		h.ChipSpec(fmt.Sprintf("✕ FAIL %d", report.Summary.Fail), cliToneErr),
	})
	h.Row(h.p.dim("健康度 ") + h.ThermalBar(passPct, minInt(24, maxInt(10, h.inner-24))) + " " +
		h.Paint(fmt.Sprintf("%.0f%%", passPct), overallTone, true) +
		h.p.dim(fmt.Sprintf("  ·  %d/%d 通过", report.Summary.Pass, total)))

	h.Section("诊断明细", fmt.Sprintf("%d 项检查", len(report.Checks)))
	idW := 24
	if h.inner < 76 {
		idW = 18
	}
	for _, check := range report.Checks {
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
		h.Row(line)
		if check.Status != doctor.StatusPass && strings.TrimSpace(check.Remediation) != "" {
			h.Row("        " + h.Paint("↳ fix: ", cliToneWarn, false) + h.p.dim(lsCleanLine(check.Remediation)))
		}
	}

	h.Section("环境", "")
	h.KV("AIH_HOME", h.p.dim(report.Host.AIHomeDir), 10)
	h.Footer("aih doctor --strict", "aih doctor --json", "aih server status")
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

	stateChip := h.ChipSpec("○ STOPPED", cliToneErr)
	if ready {
		stateChip = h.ChipSpec("● RUNNING", cliToneOK)
	}
	chips := []lsChipSpec{
		stateChip,
		h.ChipSpec(fmt.Sprintf("PORT %d", port), cliToneSky),
	}
	if ready && pid > 0 {
		chips = append(chips, h.ChipSpec(fmt.Sprintf("PID %d", pid), cliToneViolet))
	}
	autoTone := cliToneNeutral
	if status.Loaded {
		autoTone = cliToneOK
	} else if status.Installed {
		autoTone = cliToneWarn
	}
	chips = append(chips, h.ChipSpec(fmt.Sprintf("AUTOSTART %s", autostartType()), autoTone))
	h.Chips(chips)

	h.Section("运行详情", "")
	pairs := []cliKV{
		{Key: "BASE URL", Value: h.Paint(baseURL, cliToneAccent, false)},
		{Key: "READY", Value: h.Paint(fmt.Sprint(ready), boolTone(ready), true)},
		{Key: "INSTALLED", Value: h.Paint(fmt.Sprint(status.Installed), boolTone(status.Installed), false)},
		{Key: "LOADED", Value: h.Paint(fmt.Sprint(status.Loaded), boolTone(status.Loaded), false)},
	}
	if ready && pid > 0 {
		pairs = append(pairs,
			cliKV{Key: "PID", Value: h.Paint(fmt.Sprint(pid), cliToneViolet, true)},
			cliKV{Key: "PID FILE", Value: h.p.dim(filepath.Join(home, "run", "go-server-runtime.json"))},
		)
	}
	h.KVGrid(pairs)
	h.Footer("aih server restart", "aih server stop --graceful", "aih server ls")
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
		h.Footer("aih server add <name> --url <url> --management-key <key>")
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

	for _, profile := range profiles {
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
		h.Row(lsCell(mark, markW) + "  " +
			lsCell(h.Paint(fmt.Sprint(view["name"]), cliToneNeutral, view["active"] == true), nameW) + "  " +
			lsCell(h.p.dim(fmt.Sprint(view["endpoint"])), endW) + "  " +
			lsCell(h.Badge(strings.ToUpper(state), stTone), stateW) + "  " +
			lsCell(keyBadge, keyW))
	}
	h.Footer("aih server use <name>", "aih server add <name> --url <url>", "aih server ls --json")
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
		h.ChipSpec("READONLY CACHE", cliToneNeutral),
	})
	if len(result.Data) == 0 {
		h.Empty("当前没有可见模型。")
		h.Footer("只读目标 Server 缓存目录", "aih <provider> models --json")
		h.WriteTo(runtime.stdout)
		return true
	}

	h.Section("模型列表", "")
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

	for _, m := range result.Data {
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
		h.Row(row)
	}
	h.Footer("来源: 目标 Server 缓存目录", "aih <provider> models --json")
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
