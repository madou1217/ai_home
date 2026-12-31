package main

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/autostart"
)

// cli_hud_views.go：Server 状态与连接配置的共享报告适配。
// 真实 TTY 支持无色导航；非 TTY 保留各命令的纯文本与 JSON 合同。命令总览独立在 root_help_view.go。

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
