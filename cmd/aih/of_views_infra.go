package main

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/launcher"
	"github.com/madou1217/ai_home/application/serverconfig"
	"github.com/madou1217/ai_home/internal/adapters/accounts/managementapi"
	"github.com/madou1217/ai_home/internal/adapters/remoteexecutionapi"
	connectorapi "github.com/madou1217/ai_home/internal/adapters/workspaceconnectorapi"
	"github.com/madou1217/ai_home/internal/remoteexecution"
	"github.com/madou1217/ai_home/internal/runtime/autostart"
	"github.com/madou1217/ai_home/internal/runtime/codexpreferences"
	"github.com/madou1217/ai_home/internal/runtime/edgeproxy"
	"github.com/madou1217/ai_home/internal/runtime/nativeresources"
	"github.com/madou1217/ai_home/internal/runtime/remotebackup"
	"github.com/madou1217/ai_home/internal/runtime/shellsetup"
)

// of_views_infra.go：Server / Proxy Service / Provider 诊断与偏好 / Shell / Remote /
// Workspace / Backup / Edge / Launch / Update / Bench 的 OpenFactory 视图。
// 全部经 newCLIHUD 门控：非 TTY、NO_COLOR、--json 与单元测试缓冲区原样回退纯文本。

// renderServerConfigHUD：aih server config [show|list] 分组配置视图。
func renderServerConfigHUD(runtime commandRuntime, values map[string]any, filter string, showSecrets bool) bool {
	h, ok := newCLIHUD(runtime, "Server 配置", "")
	if !ok {
		return false
	}
	p := h.p
	keys := sortedKeys(values)
	groups := map[string][]string{}
	order := []string{"网络与监听", "安全与密钥", "上游与代理", "其他"}
	total := 0
	for _, key := range keys {
		if filter != "" && !strings.Contains(strings.ToLower(key), strings.ToLower(filter)) {
			continue
		}
		total++
		cat := "其他"
		lk := strings.ToLower(key)
		switch {
		case strings.Contains(lk, "host") || strings.Contains(lk, "port") || strings.Contains(lk, "network") || strings.Contains(lk, "listen") || strings.Contains(lk, "url") && !strings.Contains(lk, "proxy"):
			cat = "网络与监听"
		case strings.Contains(lk, "key") || strings.Contains(lk, "secret") || strings.Contains(lk, "auth") || strings.Contains(lk, "token"):
			cat = "安全与密钥"
		case strings.Contains(lk, "proxy") || strings.Contains(lk, "retry") || strings.Contains(lk, "backoff") || strings.Contains(lk, "timeout") || strings.Contains(lk, "upstream"):
			cat = "上游与代理"
		}
		groups[cat] = append(groups[cat], key)
	}
	h.lines[0] = ofTopMark("Server 配置", ofInk(p, "●", ofPink)+fmt.Sprintf(" %d 项", total))
	lead := ofBold(p, "Server 配置")
	if showSecrets {
		lead += "  " + ofPill(p, "含明文密钥", ofWarn)
	}
	if filter != "" {
		lead += "  " + ofPill(p, "筛选 "+filter, ofPink)
	}
	h.Lead(lead)
	h.Lead(ofDimText(p, "本机网关运行时参数（serverconfig 真源）"))
	if total == 0 {
		h.Section("配置, 0", "")
		h.Row(ofDimText(p, "没有匹配的配置项"))
	} else {
		keyW := 26
		if h.inner < 76 {
			keyW = 20
		}
		for _, cat := range order {
			list := groups[cat]
			if len(list) == 0 {
				continue
			}
			h.Section(fmt.Sprintf("%s, %d", cat, len(list)), "")
			for _, key := range list {
				rawVal := formatConfigValue(values[key])
				valStyled := ofInk(p, rawVal, ofText)
				switch rawVal {
				case "true":
					valStyled = ofInk(p, rawVal, ofGood)
				case "false":
					valStyled = ofDimText(p, rawVal)
				case "(empty)", "(not set)", "-", "":
					valStyled = ofDimText(p, rawVal)
				}
				suffix := ""
				if field := serverconfig.FieldByKey(key); field != nil && field.LegacyReason != "" {
					suffix = " " + ofDimText(p, "[legacy]")
				}
				valRoom := maxInt(8, h.inner-keyW-2)
				valStyled = ofCut(valStyled+suffix, valRoom)
				h.Row(ofPad(ofCut(ofDimText(p, key), keyW), keyW) + "  " + valStyled)
			}
		}
	}
	h.KeycapFooter([][2]string{
		{"aih server config set", "修改配置"},
		{"aih server config --help", "用法"},
		{"aih server status", "服务状态"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

// renderAutostartStatusHUD：aih server autostart status 视图。
func renderAutostartStatusHUD(runtime commandRuntime, role autostart.ServiceRole, status autostart.Status) bool {
	h, ok := newCLIHUD(runtime, "服务自启", "")
	if !ok {
		return false
	}
	p := h.p
	stateText, stateColor := "未加载", ofDim
	if status.Loaded {
		stateText, stateColor = "已加载", ofGood
	} else if status.Installed {
		stateText, stateColor = "已安装未加载", ofWarn
	}
	h.lines[0] = ofTopMark("服务自启", ofInk(p, "●", stateColor)+" "+stateText)
	h.Lead(ofBold(p, string(role)+" 自启") + "  " + ofPill(p, stateText, stateColor))
	backend := status.Backend
	if backend == "" {
		backend = autostartType()
	}
	h.Lead(ofDimText(p, "托管后端 "+backend))
	h.Section("托管状态", "")
	h.KV("后台", backend, 10)
	h.KV("已安装", ofBoolText(p, status.Installed), 10)
	h.KV("已加载", ofBoolText(p, status.Loaded), 10)
	if status.PID > 0 {
		h.KV("PID", ofBold(p, fmt.Sprint(status.PID)), 10)
	}
	h.KV("Label", ofCut(status.Label, maxInt(10, h.inner-12)), 10)
	h.KV("配置", ofDimText(p, ofCut(ofTildePath(status.File), maxInt(10, h.inner-12))), 10)
	if status.LingerStatus != "" {
		h.KV("Linger", status.LingerStatus, 10)
	}
	if status.Remediation != "" {
		for _, w := range ofWrap(status.Remediation, maxInt(10, h.inner-12)) {
			h.KV("修复建议", ofInk(p, w, ofWarn), 10)
		}
	}
	h.KeycapFooter([][2]string{
		{"aih server autostart install|uninstall", "管理自启"},
		{"aih server status", "服务状态"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

func ofBoolText(p pickerPalette, v bool) string {
	if v {
		return ofInk(p, "是", ofGood)
	}
	return ofDimText(p, "否")
}

// renderProxyServiceStatusHUD：aih proxy service 状态（基础 Status）。
func renderProxyServiceStatusHUD(runtime commandRuntime, status autostart.Status, logFile string) bool {
	h, ok := newCLIHUD(runtime, "代理服务", "")
	if !ok {
		return false
	}
	p := h.p
	stateText, stateColor := "未加载", ofDim
	if status.Loaded {
		stateText, stateColor = "已加载", ofGood
	} else if status.Installed {
		stateText, stateColor = "已安装", ofWarn
	}
	h.lines[0] = ofTopMark("代理服务", ofInk(p, "●", stateColor)+" "+stateText)
	h.Lead(ofBold(p, "代理托管服务") + "  " + ofPill(p, stateText, stateColor))
	h.Section("状态", "")
	h.KV("Label", ofCut(status.Label, maxInt(10, h.inner-12)), 10)
	h.KV("已安装", ofBoolText(p, status.Installed), 10)
	h.KV("已加载", ofBoolText(p, status.Loaded), 10)
	if status.PID > 0 {
		h.KV("PID", ofBold(p, fmt.Sprint(status.PID)), 10)
	}
	h.KV("配置", ofDimText(p, ofCut(ofTildePath(status.File), maxInt(10, h.inner-12))), 10)
	h.KV("日志", ofDimText(p, ofCut(ofTildePath(logFile), maxInt(10, h.inner-12))), 10)
	h.KeycapFooter([][2]string{
		{"aih proxy service start|stop|restart", "进程控制"},
		{"aih proxy pool", "节点池"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

// renderProxyServiceControlHUD：aih proxy service status（ServiceControlInfo）。
func renderProxyServiceControlHUD(runtime commandRuntime, info autostart.ServiceControlInfo, logFile string) bool {
	h, ok := newCLIHUD(runtime, "代理服务", "")
	if !ok {
		return false
	}
	p := h.p
	stateText, stateColor := "已停止", ofDim
	if info.Running {
		stateText, stateColor = "运行中", ofGood
	}
	autoText, autoColor := "自启关闭", ofDim
	if info.AutoStartEnabled {
		autoText, autoColor = "自启开启", ofGood
	}
	h.lines[0] = ofTopMark("代理服务", ofInk(p, "●", stateColor)+" "+stateText+"   "+ofDimText(p, info.Platform+" / "+info.Backend))
	h.Lead(ofBold(p, "代理托管服务") + "  " + ofPill(p, stateText, stateColor) + "  " + ofPill(p, autoText, autoColor))
	h.Section("状态", "")
	h.KV("Label", ofCut(info.Label, maxInt(10, h.inner-12)), 10)
	h.KV("运行", ofBoolText(p, info.Running), 10)
	h.KV("已加载", ofBoolText(p, info.Loaded), 10)
	if info.PID > 0 {
		h.KV("PID", ofBold(p, fmt.Sprint(info.PID)), 10)
	}
	h.KV("自启", ofInk(p, autoText, autoColor), 10)
	h.KV("配置", ofDimText(p, ofCut(ofTildePath(info.File), maxInt(10, h.inner-12))), 10)
	h.KV("日志", ofDimText(p, ofCut(ofTildePath(logFile), maxInt(10, h.inner-12))), 10)
	h.KeycapFooter([][2]string{
		{"aih proxy service start|stop|restart", "进程控制"},
		{"aih proxy service enable|disable", "开关自启"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

// renderProviderDoctorHUD：aih provider doctor|capabilities 视图。
func renderProviderDoctorHUD(output io.Writer, command string, report nativeresources.ReportResponse) bool {
	page := "Provider 诊断"
	if command == "capabilities" {
		page = "Provider 能力"
	}
	h, ok := newCLIHUD(commandRuntime{stdin: os.Stdin, stdout: output}, page, "")
	if !ok {
		return false
	}
	p := h.p
	avail := 0
	for _, row := range report.Providers {
		if row.Runtime.Available {
			avail++
		}
	}
	stats := ofInk(p, "●", ofGood) + fmt.Sprintf(" %d 运行时可用", avail)
	if len(report.Hosts) > 0 {
		stats += "   " + ofInk(p, "●", ofDim) + fmt.Sprintf(" %d 宿主", len(report.Hosts))
	}
	h.lines[0] = ofTopMark(page, stats)
	h.Lead(ofBold(p, page) + "  " + ofPill(p, fmt.Sprintf("%d 个 Provider", len(report.Providers)), ofPink))
	h.Lead(ofDimText(p, "运行时可用性与原生资源投影边界（plugin / skill / mcp）"))

	resState := func(row nativeresources.ProviderReportRow, kind string) string {
		st := "unsupported"
		if item, found := row.Resources[kind]; found && strings.TrimSpace(item.State) != "" {
			st = item.State
		}
		short := st
		rgb := ofDim
		switch st {
		case "supported":
			rgb = ofGood
			if h.inner < 80 {
				short = "ok"
			}
		case "projection-only":
			rgb = ofWarn
			if h.inner < 80 {
				short = "proj"
			}
		case "unknown":
			rgb = ofBad
			if h.inner < 80 {
				short = "?"
			}
		default:
			if h.inner < 80 {
				short = "—"
			}
		}
		return ofInk(p, kind+":"+short, rgb)
	}
	h.Section(fmt.Sprintf("Provider, %d", len(report.Providers)), "")
	nameW := 18
	if h.inner < 76 {
		nameW = 14
	}
	for _, row := range report.Providers {
		b := ofBrandOf(row.Provider)
		dot := ofInk(p, "○", ofDim)
		if row.Runtime.Available {
			dot = ofInk(p, "●", ofGood)
		}
		left := dot + " " + ofInk(p, b.sign, b.color) + " " + ofPad(ofCut(b.name, nameW), nameW)
		right := resState(row, "plugin") + "  " + resState(row, "skill") + "  " + resState(row, "mcp")
		h.Row(ofEnds(left, right, h.inner))
	}
	if len(report.Hosts) > 0 {
		h.Section(fmt.Sprintf("导入宿主, %d", len(report.Hosts)), "")
		for _, row := range report.Hosts {
			stColor := ofDim
			switch row.State {
			case "supported", "available":
				stColor = ofGood
			case "unknown":
				stColor = ofBad
			case "projection-only":
				stColor = ofWarn
			}
			reason := row.Reason
			if reason == "" {
				reason = "host_runtime_unavailable"
			}
			left := ofInk(p, "◇", ofDim) + " host/" + ofBold(p, row.Host)
			right := ofInk(p, row.State, stColor)
			if h.inner >= 92 {
				h.Row(ofEnds(left+"  "+right, ofDimText(p, ofCut(reason, maxInt(16, h.inner-ofSize(left)-ofSize(right)-4))), h.inner))
			} else {
				h.Row(ofEnds(left, right, h.inner))
				h.Row("  " + ofDimText(p, ofCut(reason, maxInt(8, h.inner-2))))
			}
		}
	}
	h.KeycapFooter([][2]string{
		{"aih provider ls", "账号目录"},
		{"aih provider " + command + " --json", "JSON"},
	})
	h.WriteTo(output)
	return true
}

type ofPathRow struct {
	label  string
	path   string
	exists bool
}

// renderProviderHomeHUD：aih <provider> home 投影诊断视图。
func renderProviderHomeHUD(
	runtime commandRuntime,
	providerID string,
	cliID int64,
	strategy string,
	root string,
	rootExists bool,
	hostHome string,
	envPairs []cliKV,
	paths []ofPathRow,
) bool {
	b := ofBrandOf(providerID)
	h, ok := newCLIHUD(runtime, b.name+" 投影诊断", "")
	if !ok {
		return false
	}
	p := h.p
	h.lines[0] = ofTopMark(b.name+" 投影诊断", ofDimText(p, fmt.Sprintf("#%d · %s", cliID, strategy)))
	h.Lead(ofInk(p, b.sign, b.color) + " " + ofBold(p, fmt.Sprintf("%s #%d", b.name, cliID)) + "  " + ofPill(p, strategy, ofPink))
	h.Section("概览", "")
	rootTag := ofPill(p, "missing", ofDim)
	if rootExists {
		rootTag = ofPill(p, "exists", ofGood)
	}
	h.KV("策略", strategy, 10)
	h.Row(ofEnds(ofPad(ofDimText(p, "投影目录"), 10)+"  "+ofCut(ofTildePath(root), maxInt(10, h.inner-24)), rootTag, h.inner))
	h.KV("宿主目录", ofDimText(p, ofCut(ofTildePath(hostHome), maxInt(10, h.inner-12))), 10)

	if len(envPairs) > 0 {
		h.Section(fmt.Sprintf("环境变量, %d", len(envPairs)), "")
		for _, kv := range envPairs {
			h.Row(ofBold(p, kv.Key) + ofDimText(p, "=") + ofDimText(p, ofCut(ofTildePath(kv.Value), maxInt(8, h.inner-displayWidth(kv.Key)-1))))
		}
	}
	if len(paths) > 0 {
		h.Section(fmt.Sprintf("认证与共享路径, %d", len(paths)), "")
		for _, row := range paths {
			tag := ofDimText(p, "missing")
			if row.exists {
				tag = ofInk(p, "exists", ofGood)
			}
			left := ofBold(p, row.label) + "  " + ofDimText(p, ofCut(ofTildePath(row.path), maxInt(8, h.inner-displayWidth(row.label)-12)))
			h.Row(ofEnds(left, tag, h.inner))
		}
	}
	h.KeycapFooter([][2]string{
		{"aih " + providerID + " usage " + fmt.Sprint(cliID), "额度"},
		{"aih ls", "账号池"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

// renderProviderVersionHUD：aih <provider> version 视图。
func renderProviderVersionHUD(runtime commandRuntime, providerID, version, binaryPath string) bool {
	b := ofBrandOf(providerID)
	h, ok := newCLIHUD(runtime, b.name+" 版本", "")
	if !ok {
		return false
	}
	p := h.p
	h.lines[0] = ofTopMark(b.name+" 版本", ofInk(p, "●", ofGood)+" 已安装")
	h.Lead(ofInk(p, b.sign, b.color) + " " + ofBold(p, b.name) + "  " + ofPill(p, version, ofPink))
	h.Section("官方 CLI", "")
	h.KV("版本", ofBold(p, version), 8)
	h.KV("二进制", ofDimText(p, ofCut(ofTildePath(binaryPath), maxInt(8, h.inner-10))), 8)
	h.WriteTo(runtime.stdout)
	return true
}

// renderProviderDetectHUD：aih <provider> detect 本机账号扫描视图。
func renderProviderDetectHUD(runtime commandRuntime, result managementapi.DetectResult) bool {
	h, ok := newCLIHUD(runtime, "本机账号扫描", "")
	if !ok {
		return false
	}
	p := h.p
	h.lines[0] = ofTopMark("本机账号扫描", ofInk(p, "●", ofGood)+fmt.Sprintf(" 新增/更新 %d", result.Updated))
	h.Lead(ofBold(p, "本机账号扫描") + "  " + ofPill(p, fmt.Sprintf("扫描 %d 来源", result.Scanned), ofPink))
	if len(result.Accounts) > 0 {
		keys := make([]string, 0, len(result.Accounts))
		for k, n := range result.Accounts {
			if n > 0 {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		if len(keys) > 0 {
			h.Section(fmt.Sprintf("已入库, %d", len(keys)), "")
			for _, k := range keys {
				b := ofBrandOf(k)
				h.Row(ofEnds(ofInk(p, b.sign, b.color)+" "+ofBold(p, b.name), ofInk(p, fmt.Sprintf("%d 个", result.Accounts[k]), ofGood), h.inner))
			}
		}
	}
	if len(result.Skipped) > 0 {
		h.SectionTone(fmt.Sprintf("跳过, %d", len(result.Skipped)), "", ofToneWarn)
		for _, item := range result.Skipped {
			prov := item.Provider
			if prov == "" {
				prov = "?"
			}
			src := item.Source
			if src == "" {
				src = "?"
			}
			h.Row(ofEnds(ofBold(p, prov)+" "+ofDimText(p, src), ofInk(p, item.Reason, ofWarn), h.inner))
		}
	}
	if result.Reloaded {
		h.Lead(ofDimText(p, "账号集合有变化：运行中的 server 会在下一轮同步（≤5s）自动重载账号池"))
	}
	h.KeycapFooter([][2]string{{"aih ls", "查看账号池"}})
	h.WriteTo(runtime.stdout)
	return true
}

// renderCodexPrefsHUD：aih codex model / effort 只读偏好视图。
func renderCodexPrefsHUD(runtime commandRuntime, prefs codexpreferences.Snapshot) bool {
	h, ok := newCLIHUD(runtime, "Codex 偏好", "")
	if !ok {
		return false
	}
	p := h.p
	b := ofBrandOf("codex")
	h.lines[0] = ofTopMark("Codex 偏好", ofInk(p, b.sign, b.color)+" "+b.name)
	h.Section("Codex 偏好", "")
	h.KV("模型", ofBold(p, prefs.Model), 10)
	h.KV("推理强度", ofPill(p, prefs.Effort, ofPink), 10)
	h.KV("服务档位", prefs.Tier, 10)
	h.KV("配置文件", ofDimText(p, ofCut(ofTildePath(prefs.Path), maxInt(8, h.inner-12))), 10)
	h.KeycapFooter([][2]string{
		{"aih codex model <id>", "改模型"},
		{"aih codex effort <level>", "改强度"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

// renderHistoryScopeHUD：aih codex history-scope 视图。
func renderHistoryScopeHUD(runtime commandRuntime, accountRef, label, accountMode, globalMode, defaultMode, effective, source, envOverride string) bool {
	h, ok := newCLIHUD(runtime, "会话历史作用域", "")
	if !ok {
		return false
	}
	p := h.p
	h.lines[0] = ofTopMark("会话历史作用域", ofPill(p, effective, ofPink))
	h.Section("作用域", "")
	h.KV("生效", ofBold(p, effective)+"  "+ofDimText(p, "来源 "+source), 8)
	if accountRef != "" {
		h.KV("账号", ofCut(label+" ("+accountRef+"): "+accountMode, maxInt(8, h.inner-10)), 8)
	} else if label != "" {
		h.KV("账号", ofDimText(p, label+"（未设置）"), 8)
	}
	h.KV("全局", globalMode, 8)
	h.KV("默认", defaultMode, 8)
	if envOverride != "" {
		h.Row("")
		h.Row(ofInk(p, "注意：当前 shell 设置了 "+envOverride+"，会覆盖以上结果", ofWarn))
	}
	h.WriteTo(runtime.stdout)
	return true
}

// renderExecPolicyHUD：aih <provider> exec-policy 视图。
func renderExecPolicyHUD(runtime commandRuntime, policy execPolicy) bool {
	h, ok := newCLIHUD(runtime, "执行沙箱策略", "")
	if !ok {
		return false
	}
	p := h.p
	effective := effectiveExecSandbox(policy)
	h.lines[0] = ofTopMark("执行沙箱策略", ofPill(p, effective, ofPink))
	h.Section("策略", "")
	h.KV("默认沙箱", policy.Exec.DefaultSandbox, 14)
	h.KV("允许完全访问", ofBoolText(p, policy.Exec.AllowDangerFullAccess), 14)
	h.KV("实际生效", ofBold(p, effective), 14)
	h.WriteTo(runtime.stdout)
	return true
}

// renderShellStatusHUD：aih shell status 视图。
func renderShellStatusHUD(runtime commandRuntime, status shellsetup.Status, all []shellsetup.Describe) bool {
	h, ok := newCLIHUD(runtime, "终端集成", "")
	if !ok {
		return false
	}
	p := h.p
	shLabel := status.Shell
	if !status.OK {
		shLabel = "未识别"
	}
	h.lines[0] = ofTopMark("终端集成", ofInk(p, "●", ofGood)+" "+shLabel)
	lead := ofBold(p, "终端集成") + "  " + ofPill(p, shLabel, ofPink)
	if status.OK {
		feat := func(name string, on bool) string {
			if on {
				return ofPill(p, name, ofGood)
			}
			return ofPill(p, name+" 关", ofDim)
		}
		lead += "  " + feat("补全", status.Features.Completion) + " " + feat("纠错", status.Features.Typo) + " " + feat("包装", status.Features.Wrapper)
	}
	h.Lead(lead)
	if status.OK && status.AihBinPath != "" {
		h.Lead(ofDimText(p, "aih "+ofTildePath(status.AihBinPath)))
	} else if !status.OK {
		h.Lead(ofDimText(p, "支持："+strings.Join(shellsetup.SupportedShells(), " / ")+" · 指定：aih shell apply --shell zsh"))
	}
	if len(all) > 0 {
		h.Section(fmt.Sprintf("各 Shell 状态, %d", len(all)), "")
		for _, entry := range all {
			stateText, stColor := "未装", ofDim
			switch {
			case entry.Installed && entry.UpToDate:
				stateText, stColor = "已装", ofGood
			case entry.Installed:
				stateText, stColor = "待更新", ofWarn
			case !entry.RcExists:
				stateText, stColor = "无 rc", ofDim
			}
			name := ofPad(ofBold(p, entry.Shell), 10)
			if entry.Shell == status.Shell {
				name += " " + ofInk(p, "← 当前", ofPink)
			}
			left := name + "  " + ofDimText(p, ofCut(ofTildePath(entry.RcFile), maxInt(8, h.inner-28)))
			h.Row(ofEnds(left, ofInk(p, stateText, stColor), h.inner))
		}
	}
	h.KeycapFooter([][2]string{
		{"aih shell plan", "预览改动"},
		{"aih shell apply", "写入集成"},
		{"aih shell doctor", "诊断"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

// renderShellPlanHUD：aih shell plan 视图。
func renderShellPlanHUD(runtime commandRuntime, plan shellsetup.Plan) bool {
	h, ok := newCLIHUD(runtime, "终端集成方案", "")
	if !ok {
		return false
	}
	p := h.p
	if !plan.OK {
		reason := plan.Reason
		if reason == "" {
			reason = "unsupported_shell"
		}
		h.lines[0] = ofTopMark("终端集成方案", ofInk(p, "●", ofWarn)+" 不可用")
		h.SectionTone("错误", "", ofToneWarn)
		h.Row(ofInk(p, "无法生成方案："+reason, ofWarn))
		h.WriteTo(runtime.stdout)
		return true
	}
	action := "新增块"
	if plan.Installed {
		action = "替换已有块"
	}
	h.lines[0] = ofTopMark("终端集成方案", ofPill(p, action, ofPink))
	h.Lead(ofBold(p, "将要写入") + "  " + ofDimText(p, ofTildePath(plan.RcFile)))
	if plan.SnippetFile != "" {
		h.Lead(ofDimText(p, "片段文件："+ofTildePath(plan.SnippetFile)))
	}
	h.Section("片段预览", ofDimText(p, "# >>> aih:shell >>>"))
	for _, raw := range strings.Split(strings.TrimRight(plan.Content, "\n"), "\n") {
		if raw == "" {
			h.Row("")
			continue
		}
		for _, w := range ofWrap(raw, h.inner) {
			if strings.HasPrefix(strings.TrimSpace(w), "#") {
				h.Row(ofDimText(p, w))
			} else {
				h.Row(ofInk(p, w, ofText))
			}
		}
	}
	h.KeycapFooter([][2]string{
		{"aih shell apply", "执行写入"},
		{"aih shell status", "当前状态"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

// renderShellTypoHUD：aih shell typo 纠正列表视图。
func renderShellTypoHUD(runtime commandRuntime, filePath string, entries []cliKV) bool {
	h, ok := newCLIHUD(runtime, "拼写纠正", "")
	if !ok {
		return false
	}
	p := h.p
	h.lines[0] = ofTopMark("拼写纠正", ofDimText(p, fmt.Sprintf("%d 条记录", len(entries))))
	h.Lead(ofBold(p, "已学习的纠正") + "  " + ofPill(p, fmt.Sprintf("%d 条", len(entries)), ofPink))
	h.Lead(ofDimText(p, ofTildePath(filePath)))
	h.Section(fmt.Sprintf("映射, %d", len(entries)), "")
	if len(entries) == 0 {
		h.Row(ofDimText(p, "还没有学习到任何纠正。命令打错时选择候选运行，就会记下来。"))
	} else {
		for _, e := range entries {
			h.Row(ofInk(p, e.Key, ofWarn) + ofDimText(p, "  →  ") + ofBold(p, e.Value))
		}
	}
	h.KeycapFooter([][2]string{{"aih shell typo --forget <cmd>", "遗忘一条"}})
	h.WriteTo(runtime.stdout)
	return true
}

// renderRemoteTargetListHUD：aih remote target ls 视图。
func renderRemoteTargetListHUD(runtime commandRuntime, serverID string, inventory remoteexecutionapi.InventorySummary) bool {
	h, ok := newCLIHUD(runtime, "远端目标", "")
	if !ok {
		return false
	}
	p := h.p
	effectiveModels := 0
	for _, m := range inventory.Models {
		if m.Effective {
			effectiveModels++
		}
	}
	stats := fmt.Sprintf("%s %d 工作区   %s %d Runner   %s %d 账号",
		ofInk(p, "●", ofGood), len(inventory.Workspaces),
		ofInk(p, "●", ofPink), len(inventory.Runners),
		ofInk(p, "●", ofDim), len(inventory.Accounts))
	h.lines[0] = ofTopMark("远端目标", stats)
	h.Lead(ofBold(p, "Server "+serverID) + "  " + ofPill(p, fmt.Sprintf("%d 可用模型", effectiveModels), ofPink))
	h.Lead(ofDimText(p, fmt.Sprintf("总计 %d 个模型事实 · 使用 --json 查看完整目录", len(inventory.Models))))

	h.Section(fmt.Sprintf("工作区, %d", len(inventory.Workspaces)), "")
	if len(inventory.Workspaces) == 0 {
		h.Row(ofDimText(p, "没有已登记工作区"))
	} else {
		for _, ws := range inventory.Workspaces {
			root := strings.TrimSpace(ws.RemoteRoot)
			if root == "" {
				root = strings.TrimSpace(ws.RootLabel)
			}
			transport := strings.TrimSpace(ws.Transport)
			if transport == "" {
				transport = remoteexecution.TransportSSH
			}
			stColor := ofDim
			if ws.State == "connected" || ws.State == "ready" || ws.State == "online" {
				stColor = ofGood
			}
			left := ofInk(p, "●", stColor) + " " + ofBold(p, ws.Label) + "  " + ofDimText(p, transport)
			h.Row(ofEnds(left, ofInk(p, ws.State, stColor), h.inner))
			h.Row("  " + ofDimText(p, ofCut(ws.ID+" · "+root, maxInt(8, h.inner-2))))
		}
	}
	h.Section(fmt.Sprintf("Runner, %d", len(inventory.Runners)), "")
	if len(inventory.Runners) == 0 {
		h.Row(ofDimText(p, "没有可用 Runner"))
	} else {
		for _, r := range inventory.Runners {
			b := ofBrandOf(r.Provider)
			stColor := ofDim
			if r.Status == "ready" || r.Status == "available" || r.Status == "online" {
				stColor = ofGood
			}
			left := ofInk(p, b.sign, b.color) + " " + ofBold(p, r.ID) + "  " + ofDimText(p, r.Kind)
			if r.SupportsRemoteTools {
				left += "  " + ofPill(p, "远程工具", ofGood)
			}
			h.Row(ofEnds(left, ofInk(p, r.Status, stColor), h.inner))
		}
	}
	h.Section(fmt.Sprintf("账号, %d", len(inventory.Accounts)), "")
	if len(inventory.Accounts) == 0 {
		h.Row(ofDimText(p, "没有可用账号"))
	} else {
		for _, a := range inventory.Accounts {
			b := ofBrandOf(a.Provider)
			dot := ofInk(p, "●", ofGood)
			if !a.Enabled {
				dot = ofInk(p, "○", ofDim)
			}
			cred := ofDimText(p, "无凭据")
			if a.CredentialKnown {
				cred = ofInk(p, "凭据就绪", ofGood)
			}
			left := dot + " " + ofInk(p, b.sign, b.color) + " " + b.name + "  " + ofDimText(p, a.AccountRef)
			right := cred + " · " + fmt.Sprintf("%d 模型", a.EffectiveModels)
			h.Row(ofEnds(left, right, h.inner))
		}
	}
	h.KeycapFooter([][2]string{
		{"aih remote target resolve", "解析目标"},
		{"aih remote target ls --json", "完整模型 JSON"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

// renderRemoteTargetResolveHUD：aih remote target resolve|doctor 视图。
func renderRemoteTargetResolveHUD(runtime commandRuntime, response remoteexecutionapi.ResolutionResponse) bool {
	h, ok := newCLIHUD(runtime, "远端目标解析", "")
	if !ok {
		return false
	}
	p := h.p
	pfStatus := string(response.Resolution.Preflight.Status())
	stColor, tone := ofGood, ofToneDim
	if pfStatus != string(remoteexecution.StatusOK) {
		stColor, tone = ofWarn, ofToneWarn
	}
	target := response.Resolution.Target
	h.lines[0] = ofTopMark("远端目标解析", ofInk(p, "●", stColor)+" "+pfStatus)
	h.Lead(ofBold(p, "执行目标") + "  " + ofPill(p, pfStatus, stColor))
	h.Section("目标", "")
	h.KV("ID", ofCut(target.ID, maxInt(8, h.inner-12)), 10)
	h.KV("Server", ofCut(target.ServerID, maxInt(8, h.inner-12)), 10)
	h.KV("工作区", target.WorkspaceID, 10)
	h.KV("Harness", target.Harness, 10)
	h.KV("Provider", target.Provider, 10)
	h.KV("账号", target.AccountRef, 10)
	h.KV("模型", ofBold(p, displayTargetModel(target)), 10)

	stages := response.Resolution.Preflight.Stages
	h.SectionTone(fmt.Sprintf("预检阶段, %d", len(stages)), "", tone)
	for _, stage := range stages {
		if stage.Status == remoteexecution.StatusOK {
			detail := ofDimText(p, stage.Detail)
			h.Row(ofEnds(ofInk(p, "●", ofGood)+" "+ofBold(p, stage.Name)+"  "+detail, ofInk(p, "ok", ofGood), h.inner))
			continue
		}
		h.Row(ofEnds(ofInk(p, "✕", ofBad)+" "+ofBold(p, stage.Name)+"  "+ofDimText(p, stage.Code), ofInk(p, string(stage.Status), ofWarn), h.inner))
		if stage.Detail != "" {
			h.Row("  " + ofDimText(p, ofCut(stage.Detail, maxInt(8, h.inner-2))))
		}
	}
	h.WriteTo(runtime.stdout)
	return true
}

// renderWorkspaceListHUD：aih workspace ls 视图。
func renderWorkspaceListHUD(runtime commandRuntime, response connectorapi.ListResponse) bool {
	h, ok := newCLIHUD(runtime, "工作区 Connector", "")
	if !ok {
		return false
	}
	p := h.p
	online := 0
	for _, ws := range response.Workspaces {
		if ws.State == "connected" || ws.State == "online" {
			online++
		}
	}
	h.lines[0] = ofTopMark("工作区 Connector", ofInk(p, "●", ofGood)+fmt.Sprintf(" %d 在线", online)+"   "+ofDimText(p, fmt.Sprintf("共 %d", len(response.Workspaces))))
	h.Lead(ofBold(p, "工作区 Connector") + "  " + ofPill(p, fmt.Sprintf("%d 个", len(response.Workspaces)), ofPink))
	h.Section(fmt.Sprintf("工作区, %d", len(response.Workspaces)), "")
	if len(response.Workspaces) == 0 {
		h.Row(ofDimText(p, "还没有已登记的工作区 Connector"))
		h.Row(ofDimText(p, "使用 aih workspace enroll / connect 添加"))
	} else {
		for _, ws := range response.Workspaces {
			stColor := ofDim
			if ws.State == "connected" || ws.State == "online" {
				stColor = ofGood
			}
			left := ofInk(p, "●", stColor) + " " + ofBold(p, ws.Label) + "  " + ofDimText(p, ws.Platform)
			h.Row(ofEnds(left, ofInk(p, ws.State, stColor), h.inner))
			meta := ws.ID + " · " + ws.RootLabel
			ts := ws.LiveLastSeenAt
			if ts <= 0 {
				ts = ws.LastSeenAt
			}
			if ts > 0 {
				meta += " · " + usageAgo(time.UnixMilli(ts), time.Now())
			}
			h.Row("  " + ofDimText(p, ofCut(meta, maxInt(8, h.inner-2))))
		}
	}
	h.KeycapFooter([][2]string{
		{"aih workspace enroll", "创建注册码"},
		{"aih workspace --help", "用法"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

// renderWorkspaceApprovalsHUD：aih workspace approvals ls 视图。
func renderWorkspaceApprovalsHUD(runtime commandRuntime, response connectorapi.ApprovalsResponse) bool {
	h, ok := newCLIHUD(runtime, "命令审批", "")
	if !ok {
		return false
	}
	p := h.p
	tone := ofToneDim
	if len(response.Approvals) > 0 {
		tone = ofToneWarn
	}
	h.lines[0] = ofTopMark("命令审批", ofPill(p, response.Mode, ofPink))
	h.Lead(ofBold(p, "待审批命令") + "  " + ofPill(p, fmt.Sprintf("%d 条", len(response.Approvals)), ofWarn))
	h.SectionTone(fmt.Sprintf("审批队列, %d", len(response.Approvals)), "", tone)
	if len(response.Approvals) == 0 {
		h.Row(ofDimText(p, "当前没有待审批命令"))
	} else {
		for _, a := range response.Approvals {
			h.Row(ofEnds(ofBold(p, a.ID)+"  "+ofDimText(p, ofCut(a.Cwd, maxInt(8, h.inner-24))), ofInk(p, a.State, ofWarn), h.inner))
			h.Row("  " + ofInk(p, ofCut(a.Command, maxInt(8, h.inner-2)), ofText))
		}
	}
	h.WriteTo(runtime.stdout)
	return true
}

// renderBackupStatusHUD：aih backup list|status 视图。
func renderBackupStatusHUD(output io.Writer, config remotebackup.BackupConfig, state remotebackup.BackupState) bool {
	h, ok := newCLIHUD(commandRuntime{stdin: os.Stdin, stdout: output}, "远程备份", "")
	if !ok {
		return false
	}
	p := h.p
	enText, enColor := "已暂停", ofDim
	if config.Enabled {
		enText, enColor = "已开启", ofGood
	}
	h.lines[0] = ofTopMark("远程备份", ofInk(p, "●", enColor)+" "+enText)
	h.Lead(ofBold(p, "自动备份") + "  " + ofPill(p, enText, enColor))
	h.Lead(ofDimText(p, fmt.Sprintf("周期 %d 分钟 · 去抖 %ds", config.IntervalMinutes, config.DebounceSeconds)))
	h.Section(fmt.Sprintf("备份目标, %d", len(config.Targets)), "")
	if len(config.Targets) == 0 {
		h.Row(ofDimText(p, "还没有远程备份目标"))
		h.Row(ofDimText(p, "使用 aih backup add <user@host> 添加"))
	} else {
		for _, target := range config.Targets {
			entry := state.Targets[target.ID]
			stText, stColor := "尚未备份", ofDim
			switch {
			case !target.Enabled:
				stText, stColor = "已暂停", ofDim
			case entry.LastError != "":
				stText, stColor = "失败: "+entry.LastError, ofBad
			case entry.LastOkAt != "":
				stText, stColor = fmt.Sprintf("正常 · 上传 %d / 未变 %d · rev %d", entry.Uploaded, entry.Unchanged, entry.Revision), ofGood
			}
			dest := fmt.Sprintf("%s@%s:%d %s", target.Username, target.Host, target.Port, target.RemoteDir)
			h.Row(ofEnds(ofBold(p, target.ID)+"  "+ofPill(p, target.Strategy, ofDim), ofInk(p, stText, stColor), h.inner))
			h.Row("  " + ofDimText(p, ofCut(dest+" · 上次成功 "+backupTimestamp(entry.LastOkAt), maxInt(8, h.inner-2))))
		}
	}
	h.KeycapFooter([][2]string{
		{"aih backup add <user@host>", "添加目标"},
		{"aih backup run", "立即备份"},
		{"aih backup --help", "用法"},
	})
	h.WriteTo(output)
	return true
}

// renderEdgePlanHUD：aih edge plan 视图。
func renderEdgePlanHUD(output io.Writer, plan *edgeproxy.Plan) bool {
	if plan == nil {
		return false
	}
	h, ok := newCLIHUD(commandRuntime{stdin: os.Stdin, stdout: output}, "入口转发方案", "")
	if !ok {
		return false
	}
	p := h.p
	h.lines[0] = ofTopMark("入口转发方案", ofPill(p, plan.Kind, ofPink))
	h.Lead(ofBold(p, plan.Summary))
	if len(plan.Notes) > 0 || len(plan.Entries) > 0 {
		h.Section("说明与端口", "")
		for _, note := range plan.Notes {
			for _, w := range ofWrap("· "+note, h.inner) {
				h.Row(ofDimText(p, w))
			}
		}
		for _, e := range plan.Entries {
			h.Row(ofBold(p, e.Type) + "  " + ofInk(p, fmt.Sprintf("127.0.0.1:%d", e.LocalPort), ofText) + ofDimText(p, " → 远端 ") + ofBold(p, fmt.Sprint(e.RemotePort)))
		}
	}
	for _, f := range plan.Files {
		h.Section(ofTildePath(f.Path), "")
		for _, raw := range strings.Split(strings.TrimRight(f.Content, "\n"), "\n") {
			for _, w := range ofWrap(raw, h.inner) {
				h.Row(ofInk(p, w, ofText))
			}
		}
	}
	h.WriteTo(output)
	return true
}

// renderLaunchStatusHUD：aih launch status 视图。
func renderLaunchStatusHUD(runtime commandRuntime, status launcher.Status, linuxExtra []cliKV) bool {
	h, ok := newCLIHUD(runtime, "启动器状态", "")
	if !ok {
		return false
	}
	p := h.p
	h.lines[0] = ofTopMark("启动器状态", ofInk(p, "●", ofGood)+fmt.Sprintf(" %d 个应用", status.Count))
	h.Lead(ofBold(p, "Launcher") + "  " + ofPill(p, status.Platform, ofPink))
	h.Section("状态", "")
	h.KV("平台", status.Platform, 12)
	h.KV("支持", ofBoolText(p, status.Supported), 12)
	h.KV("应用数量", ofBold(p, fmt.Sprint(status.Count)), 12)
	gen := "-"
	if status.GeneratedAt > 0 {
		gen = time.UnixMilli(status.GeneratedAt).Local().Format("2006-01-02 15:04:05")
	}
	h.KV("生成时间", ofDimText(p, gen), 12)
	for _, kv := range linuxExtra {
		h.KV(kv.Key, kv.Value, 12)
	}
	if status.LastError != "" {
		h.KV("最近错误", ofInk(p, ofCut(status.LastError, maxInt(8, h.inner-14)), ofBad), 12)
	}
	h.KeycapFooter([][2]string{
		{"aih launch apps", "应用列表"},
		{"aih app", "应用看台"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

// renderLaunchAppsHUD：aih launch apps 视图。
func renderLaunchAppsHUD(runtime commandRuntime, result launcher.ListResult) bool {
	h, ok := newCLIHUD(runtime, "启动器应用", "")
	if !ok {
		return false
	}
	p := h.p
	h.lines[0] = ofTopMark("启动器应用", ofInk(p, "●", ofPink)+fmt.Sprintf(" %d 个", len(result.Apps)))
	h.Lead(ofBold(p, "应用目录") + "  " + ofPill(p, result.Platform, ofDim))
	h.Section(fmt.Sprintf("应用, %d", len(result.Apps)), "")
	if len(result.Apps) == 0 {
		h.Row(ofDimText(p, "没有找到应用"))
	} else {
		for i, app := range result.Apps {
			shortID := app.ID
			if len(shortID) > 8 {
				shortID = shortID[:8]
			}
			badge := ofPill(p, string(app.Kind), ofDim)
			left := ofDimText(p, fmt.Sprintf("#%-3d", i+1)) + " " + ofBold(p, ofCut(app.Name, maxInt(10, h.inner/3))) + "  " + ofDimText(p, shortID)
			h.Row(ofEnds(left, badge, h.inner))
			if sub := strings.TrimSpace(app.Subtitle); sub != "" {
				h.Row("     " + ofDimText(p, ofCut(ofTildePath(sub), maxInt(8, h.inner-5))))
			}
		}
		if result.Truncated {
			h.Row(ofDimText(p, fmt.Sprintf("(已截断到 %d 个应用)", len(result.Apps))))
		}
	}
	h.KeycapFooter([][2]string{
		{"aih launch open <id>", "打开应用"},
		{"aih launch status", "状态"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

// renderUpdateStatusHUD：aih update [--check] 状态卡片。
func renderUpdateStatusHUD(runtime commandRuntime, current, source, latest, root, commit, note string, hasUpdate bool) bool {
	h, ok := newCLIHUD(runtime, "AIH 更新", "")
	if !ok {
		return false
	}
	p := h.p
	pillText, pillColor := source, ofDim
	if latest != "" {
		if hasUpdate {
			pillText, pillColor = "有新版本 "+latest, ofPink
		} else {
			pillText, pillColor = "已是最新", ofGood
		}
	}
	h.lines[0] = ofTopMark("AIH 更新", ofPill(p, current, ofDim))
	h.Lead(ofBold(p, "AIH 更新") + "  " + ofPill(p, pillText, pillColor))
	h.Section("版本信息", "")
	h.KV("当前版本", ofBold(p, current), 10)
	h.KV("安装来源", ofPill(p, source, ofDim), 10)
	if latest != "" {
		h.KV("最新版本", ofBold(p, latest), 10)
	}
	if root != "" {
		h.KV("源码路径", ofDimText(p, ofCut(ofTildePath(root), maxInt(8, h.inner-12))), 10)
	}
	if commit != "" {
		h.KV("提交", ofDimText(p, commit), 10)
	}
	if note != "" {
		for _, w := range ofWrap(note, h.inner) {
			h.Row(ofDimText(p, w))
		}
	}
	h.WriteTo(runtime.stdout)
	return true
}

// renderBenchFSHUD：aih bench fs 视图。
func renderBenchFSHUD(out io.Writer, r benchFSReport) bool {
	h, ok := newCLIHUD(commandRuntime{stdin: os.Stdin, stdout: out}, "文件系统基准", "")
	if !ok {
		return false
	}
	p := h.p
	h.lines[0] = ofTopMark("文件系统基准", ofDimText(p, fmt.Sprintf("%s/%s · %d CPUs", r.Host.GOOS, r.Host.GOARCH, r.Host.NumCPU)))
	h.Lead(ofBold(p, "文件系统基准") + "  " + ofDimText(p, ofTildePath(r.Dir)))
	h.MetricDeck([]cliMetricCard{
		{Label: "SEQ WRITE", Value: fmt.Sprintf("%.1f", r.Sequential.WriteMiBPerS), Unit: "MiB/s", Tone: cliToneAccent},
		{Label: "SEQ READ", Value: fmt.Sprintf("%.1f", r.Sequential.ReadMiBPerS), Unit: "MiB/s", Tone: cliToneOK},
		{Label: "CONCURRENT", Value: fmt.Sprintf("%.1f", r.Concurrent.AggregateMiBPerSec), Unit: "MiB/s", Tone: cliToneSky},
		{Label: "ELAPSED", Value: fmt.Sprintf("%.0f", r.Resources.ElapsedMs), Unit: "ms", Tone: cliToneNeutral},
	})
	h.Section("延迟分位 (ms)", "")
	rows := []struct {
		name string
		s    struct {
			Count              uint64
			P50, P95, P99, Max float64
		}
	}{
		{"stat (cold)", struct {
			Count              uint64
			P50, P95, P99, Max float64
		}{r.StatCold.Count, r.StatCold.P50Ms, r.StatCold.P95Ms, r.StatCold.P99Ms, r.StatCold.MaxMs}},
		{"stat (hot)", struct {
			Count              uint64
			P50, P95, P99, Max float64
		}{r.StatHot.Count, r.StatHot.P50Ms, r.StatHot.P95Ms, r.StatHot.P99Ms, r.StatHot.MaxMs}},
		{fmt.Sprintf("dir enum (%d)", r.DirEnum.Files), struct {
			Count              uint64
			P50, P95, P99, Max float64
		}{r.DirEnum.Latency.Count, r.DirEnum.Latency.P50Ms, r.DirEnum.Latency.P95Ms, r.DirEnum.Latency.P99Ms, r.DirEnum.Latency.MaxMs}},
		{"write 4KiB + fsync", struct {
			Count              uint64
			P50, P95, P99, Max float64
		}{r.Write4KFSync.Count, r.Write4KFSync.P50Ms, r.Write4KFSync.P95Ms, r.Write4KFSync.P99Ms, r.Write4KFSync.MaxMs}},
		{"read 4KiB", struct {
			Count              uint64
			P50, P95, P99, Max float64
		}{r.Read4K.Count, r.Read4K.P50Ms, r.Read4K.P95Ms, r.Read4K.P99Ms, r.Read4K.MaxMs}},
		{"editor atomic-save", struct {
			Count              uint64
			P50, P95, P99, Max float64
		}{r.AtomicSave.Count, r.AtomicSave.P50Ms, r.AtomicSave.P95Ms, r.AtomicSave.P99Ms, r.AtomicSave.MaxMs}},
	}
	for _, row := range rows {
		vals := fmt.Sprintf("n=%d  p50=%.2f  p95=%.2f  p99=%.2f  max=%.2f", row.s.Count, row.s.P50, row.s.P95, row.s.P99, row.s.Max)
		h.Row(ofEnds(ofBold(p, row.name), ofDimText(p, vals), h.inner))
	}
	h.Section("完整性与资源", "")
	h.KV("顺序校验", ofBoolText(p, r.Sequential.IntegrityOK), 10)
	h.KV("并发校验", fmt.Sprintf("%d/%d · %s", r.Concurrent.VerifiedFiles, r.Concurrent.Writers, ofBoolText(p, r.Concurrent.IntegrityOK)), 10)
	h.KV("内存", fmt.Sprintf("heap %.1f MiB · sys %.1f MiB · gc %d", r.Resources.HeapAllocMiB, r.Resources.SysMemMiB, r.Resources.NumGC), 10)
	h.WriteTo(out)
	return true
}

// renderBenchNetHUD：aih bench net 视图。
func renderBenchNetHUD(out io.Writer, r benchNetReport) bool {
	h, ok := newCLIHUD(commandRuntime{stdin: os.Stdin, stdout: out}, "网络基准", "")
	if !ok {
		return false
	}
	p := h.p
	h.lines[0] = ofTopMark("网络基准", ofDimText(p, r.Proto+" · "+r.Duration))
	h.Lead(ofBold(p, "网络基准") + "  " + ofDimText(p, r.Target))
	if r.UDP != nil {
		u := r.UDP
		h.Section("UDP 探测", "")
		h.KV("RTT", fmt.Sprintf("p50=%.2f  p95=%.2f  p99=%.2f  max=%.2f ms", u.RTT.P50Ms, u.RTT.P95Ms, u.RTT.P99Ms, u.RTT.MaxMs), 10)
		h.KV("丢包/抖动", fmt.Sprintf("%.2f%% (%d/%d) · jitter %.2f ms", u.PacketLossPct, u.ProbesReceived, u.ProbesSent, u.JitterMs), 10)
		h.KV("吞吐", fmt.Sprintf("tx %.1f Mbps · rx %.1f Mbps · loss %.2f%%", u.TxMbps, u.GoodputMbps, u.FloodLossPct), 10)
	}
	if r.TCP != nil {
		t := r.TCP
		h.Section("TCP 双向", "")
		h.KV("建连", fmt.Sprintf("%.2f ms", t.ConnectRTTMs), 10)
		h.KV("吞吐", fmt.Sprintf("tx %.1f · rx %.1f · 合计 %.1f Mbps", t.TxMbps, t.RxMbps, t.CombinedMbps), 10)
	}
	h.WriteTo(out)
	return true
}
