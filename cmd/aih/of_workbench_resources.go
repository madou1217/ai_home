package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/nativeresources"
)

// of_workbench_resources.go：`aih mcp list`、`aih skill list`、`aih plugin list`
// 与 `aih provider capabilities/doctor` 的 OpenFactory × 宋瓷全屏交互工作台。

func runMCPListWorkbench(ctx context.Context, runtime commandRuntime, revision int, resources []nativeresources.PublicMCPRecord) (bool, error) {
	if !canRunOFWorkbench(runtime) {
		return false, nil
	}
	enabled := 0
	stdioCnt, httpCnt := 0, 0
	items := make([]ofWorkbenchItem, 0, len(resources))
	for _, r := range resources {
		rec := r
		brand := ofBrandOf(rec.Provider)
		icon, iconRGB := "○", ofDim
		badge, badgeRGB := "已停用", ofDim
		cat := "disabled"
		tone := ofToneDim
		if rec.Enabled {
			enabled++
			icon, iconRGB = "●", ofGood
			badge, badgeRGB = "已启用", ofGood
			cat = "enabled"
			tone = ofToneGood
		}
		tr := rec.Transport
		if tr == "" || tr == "stdio" {
			tr = "stdio"
			stdioCnt++
		} else {
			httpCnt++
		}
		endpoint := rec.Command
		if tr != "stdio" && rec.URL != "" {
			endpoint = rec.URL
		}
		items = append(items, ofWorkbenchItem{
			ID:         rec.ID,
			Icon:       icon,
			IconRGB:    iconRGB,
			Title:      rec.ID,
			Subtitle:   brand.name + " · " + tr + " · " + endpoint,
			Badge:      badge,
			BadgeRGB:   badgeRGB,
			Category:   cat,
			SearchText: rec.Provider + " " + brand.name + " " + rec.ID + " " + tr + " " + endpoint,
			CopyText:   fmt.Sprintf("aih mcp test %s --provider %s", rec.ID, rec.Provider),
			Tone:       tone,
			Detail: func(p pickerPalette, w int) []string {
				out := []string{
					ofInk(p, brand.sign, brand.color) + " " + ofBold(p, ofCut(rec.ID, w-3)),
					ofDimText(p, brand.name+" · "+tr),
					"",
					ofDimText(p, "状态"),
					ofInk(p, badge, badgeRGB),
					"",
					ofDimText(p, "入口命令 / URL"),
				}
				for _, line := range terminalWrap(endpoint, maxInt(12, w)) {
					out = append(out, ofInk(p, line, ofText))
				}
				if len(rec.EnvKeys) > 0 {
					out = append(out, "", ofDimText(p, "环境变量键"), ofCut(strings.Join(rec.EnvKeys, ", "), w))
				}
				if len(rec.HeaderKeys) > 0 {
					out = append(out, "", ofDimText(p, "请求头键"), ofCut(strings.Join(rec.HeaderKeys, ", "), w))
				}
				if len(rec.Projections) > 0 {
					out = append(out, "", ofDimText(p, "宿主投影路径"))
					for _, pr := range rec.Projections {
						out = append(out, "  · "+ofCut(ofTildePath(pr), maxInt(8, w-4)))
					}
				}
				out = append(out, "", ofDimText(p, "测试连通性（y 复制）"), ofInk(p, ofCut(fmt.Sprintf("aih mcp test %s --provider %s", rec.ID, rec.Provider), w), ofPink))
				return out
			},
		})
	}

	spec := &ofWorkbenchSpec{
		PageName:    "MCP 服务",
		WindowTitle: "aih · MCP 服务工作台",
		Heading:     "原生 MCP 投影目录 · MCP",
		Subtitle:    fmt.Sprintf("revision %d · 跨 Provider 统一托管与健康检查", revision),
		TopStats: []ofStat{
			{dot: ofPink, words: fmt.Sprintf("rev %d", revision)},
			{dot: ofGood, words: fmt.Sprintf("%d/%d 启用", enabled, len(resources))},
		},
		Tiles: []ofTileSpec{
			{Title: "托管 MCP", Value: fmt.Sprint(len(resources)), Sub: ofDimText(newPickerPalette(), fmt.Sprintf("revision %d", revision)), ValueRGB: ofPink, HasColor: true},
			{Title: "已启用", Value: fmt.Sprint(enabled), Sub: ofDimText(newPickerPalette(), "实时生效"), ValueRGB: ofGood, HasColor: true},
			{Title: "Stdio", Value: fmt.Sprint(stdioCnt), Sub: ofDimText(newPickerPalette(), "本地子进程"), ValueRGB: ofDeep, HasColor: true},
			{Title: "HTTP / SSE", Value: fmt.Sprint(httpCnt), Sub: ofDimText(newPickerPalette(), "远端流式服务"), ValueRGB: [3]int{120, 180, 255}, HasColor: true},
		},
		Tabs: []ofWorkbenchTab{
			{Key: "", Label: "全部"},
			{Key: "enabled", Label: "已启用"},
			{Key: "disabled", Label: "已停用"},
		},
		ListTitle:   "MCP 服务",
		DetailTitle: "服务配置与投影",
		EmptyText:   "暂无托管 MCP 服务（可用 aih mcp add 添加）",
		CopyHint:    "复制测试命令",
		Items:       items,
	}
	return true, runOFWorkbench(ctx, runtime, spec)
}

func runSkillListWorkbench(ctx context.Context, runtime commandRuntime, revision int, resources []nativeresources.ManagedRecord) (bool, error) {
	if !canRunOFWorkbench(runtime) {
		return false, nil
	}
	enabled := 0
	provSeen := map[string]bool{}
	skillSeen := map[string]bool{}
	tabs := []ofWorkbenchTab{{Key: "", Label: "全部"}}
	items := make([]ofWorkbenchItem, 0, len(resources))

	for _, r := range resources {
		rec := r
		brand := ofBrandOf(rec.Provider)
		skillSeen[rec.ID] = true
		if !provSeen[rec.Provider] {
			provSeen[rec.Provider] = true
			if len(tabs) < 6 {
				tabs = append(tabs, ofWorkbenchTab{Key: rec.Provider, Label: ofCut(brand.name, 12)})
			}
		}
		mode := rec.Projection
		if strings.TrimSpace(mode) == "" {
			mode = rec.Mode
		}
		icon, iconRGB := "○", ofDim
		badge, badgeRGB := "停用", ofDim
		tone := ofToneDim
		if rec.Enabled {
			enabled++
			icon, iconRGB = "●", ofGood
			badge, badgeRGB = mode, ofGood
			tone = ofToneGood
		}
		items = append(items, ofWorkbenchItem{
			ID:         rec.ID,
			Icon:       icon,
			IconRGB:    iconRGB,
			Title:      rec.ID + " · " + brand.name,
			Subtitle:   ofTildePath(rec.Target),
			Badge:      badge,
			BadgeRGB:   badgeRGB,
			Category:   rec.Provider,
			SearchText: rec.ID + " " + rec.Provider + " " + brand.name + " " + mode + " " + rec.Target,
			CopyText:   rec.Target,
			Tone:       tone,
			Detail: func(p pickerPalette, w int) []string {
				out := []string{
					ofInk(p, brand.sign, brand.color) + " " + ofBold(p, ofCut(rec.ID, w-3)),
					ofDimText(p, "目标 Provider · "+brand.name),
					"",
					ofDimText(p, "状态与投影方式"),
					ofInk(p, fmt.Sprintf("%s · %s", map[bool]string{true: "已启用", false: "已停用"}[rec.Enabled], mode), iconRGB),
					"",
					ofDimText(p, "目标投影路径（y 复制）"),
				}
				for _, line := range terminalWrap(ofTildePath(rec.Target), maxInt(12, w)) {
					out = append(out, ofInk(p, line, ofPink))
				}
				return out
			},
		})
	}

	spec := &ofWorkbenchSpec{
		PageName:    "Skills",
		WindowTitle: "aih · Skills 投影工作台",
		Heading:     "原生 Skill 与指令投影 · Skills",
		Subtitle:    fmt.Sprintf("revision %d · %d 个 Skill 覆盖 %d 个 Provider", revision, len(skillSeen), len(provSeen)),
		TopStats: []ofStat{
			{dot: ofPink, words: fmt.Sprintf("%d Skill", len(skillSeen))},
			{dot: ofGood, words: fmt.Sprintf("%d/%d 启用", enabled, len(resources))},
		},
		Tiles: []ofTileSpec{
			{Title: "Skill 数量", Value: fmt.Sprint(len(skillSeen)), Sub: ofDimText(newPickerPalette(), fmt.Sprintf("revision %d", revision)), ValueRGB: ofPink, HasColor: true},
			{Title: "投影实例", Value: fmt.Sprint(len(resources)), Sub: ofDimText(newPickerPalette(), fmt.Sprintf("%d 处启用", enabled)), ValueRGB: ofGood, HasColor: true},
			{Title: "覆盖 Provider", Value: fmt.Sprint(len(provSeen)), Sub: ofDimText(newPickerPalette(), "Tab 按厂商筛选"), ValueRGB: ofDeep, HasColor: true},
			{Title: "仓库探索", Value: "available", Sub: ofDimText(newPickerPalette(), "aih skill available"), ValueRGB: [3]int{120, 180, 255}, HasColor: true},
		},
		Tabs:        tabs,
		ListTitle:   "Skill 投影",
		DetailTitle: "投影路径与状态",
		EmptyText:   "暂无受管 Skill（可用 aih skill available 浏览仓库）",
		CopyHint:    "复制路径",
		Items:       items,
	}
	return true, runOFWorkbench(ctx, runtime, spec)
}

func runPluginListWorkbench(ctx context.Context, runtime commandRuntime, result map[string]any) (bool, error) {
	if !canRunOFWorkbench(runtime) {
		return false, nil
	}
	installed, _ := result["installed"].([]any)
	instances, _ := result["instances"].([]any)
	rev := numberText(result["revision"])

	signedCnt, enabledInst := 0, 0
	items := make([]ofWorkbenchItem, 0, len(installed)+len(instances))
	blocks := make([]ofTone, 0, len(installed)+len(instances))

	for _, raw := range installed {
		entry, _ := raw.(map[string]any)
		if entry == nil {
			continue
		}
		pid := stringValue(entry["pluginId"])
		ver := stringValue(entry["version"])
		digest := stringValue(entry["digest"])
		shortDigest := digest
		if len(shortDigest) > 12 {
			shortDigest = shortDigest[:12]
		}
		sigStatus := "unsigned"
		sigKey := "未签名"
		icon, iconRGB := "◐", ofWarn
		badge, badgeRGB := "未签名", ofWarn
		cat := "unsigned"
		tone := ofToneWarn
		if sig, ok := entry["signature"].(map[string]any); ok {
			sigStatus = stringValue(sig["status"])
			if kid := stringValue(sig["keyId"]); kid != "" {
				sigKey = kid
			}
			if sigStatus == "signed" {
				signedCnt++
				icon, iconRGB = "●", ofGood
				badge, badgeRGB = "✓ 已签名", ofGood
				cat = "signed"
				tone = ofToneGood
			}
		}
		blocks = append(blocks, tone)
		pkg := pid + "@" + ver
		items = append(items, ofWorkbenchItem{
			ID:         pid,
			Icon:       icon,
			IconRGB:    iconRGB,
			Title:      pkg,
			Subtitle:   "插件包 · " + shortDigest + " · " + sigKey,
			Badge:      badge,
			BadgeRGB:   badgeRGB,
			Category:   cat,
			SearchText: pid + " " + ver + " " + digest + " " + sigKey + " package 插件包",
			CopyText:   pid,
			Tone:       tone,
			Detail: func(p pickerPalette, w int) []string {
				return []string{
					ofInk(p, icon, iconRGB) + " " + ofBold(p, ofCut(pkg, w-3)),
					ofDimText(p, "已安装插件包"),
					"",
					ofDimText(p, "签名与信任"),
					ofInk(p, fmt.Sprintf("%s · %s", badge, sigKey), badgeRGB),
					"",
					ofDimText(p, "内容摘要 (Digest)"),
					ofCut(digest, w),
					"",
					ofDimText(p, "诊断命令"),
					ofInk(p, "aih plugin doctor", ofPink),
				}
			},
		})
	}

	for _, raw := range instances {
		entry, _ := raw.(map[string]any)
		if entry == nil {
			continue
		}
		instID := stringValue(entry["instanceId"])
		pid := stringValue(entry["pluginId"])
		ver := stringValue(entry["version"])
		en, _ := entry["enabled"].(bool)
		icon, iconRGB := "○", ofDim
		badge, badgeRGB := "已停用", ofDim
		tone := ofToneDim
		if en {
			enabledInst++
			icon, iconRGB = "◆", ofPink
			badge, badgeRGB = "运行实例", ofPink
			tone = ofTonePink
		}
		blocks = append(blocks, tone)
		items = append(items, ofWorkbenchItem{
			ID:         instID,
			Icon:       icon,
			IconRGB:    iconRGB,
			Title:      instID,
			Subtitle:   "实例 → " + pid + "@" + ver,
			Badge:      badge,
			BadgeRGB:   badgeRGB,
			Category:   "instance",
			SearchText: instID + " " + pid + " " + ver + " instance 实例",
			CopyText:   instID,
			Tone:       tone,
			Detail: func(p pickerPalette, w int) []string {
				return []string{
					ofInk(p, icon, iconRGB) + " " + ofBold(p, ofCut(instID, w-3)),
					ofDimText(p, "托管插件运行实例"),
					"",
					ofDimText(p, "绑定插件包"),
					ofBold(p, ofCut(pid+"@"+ver, w)),
					"",
					ofDimText(p, "启用状态"),
					ofInk(p, map[bool]string{true: "● 已启用", false: "○ 已停用"}[en], iconRGB),
				}
			},
		})
	}

	spec := &ofWorkbenchSpec{
		PageName:     "插件",
		WindowTitle:  "aih · 插件管理工作台",
		Heading:      "AIH 插件包与运行实例 · Plugins",
		Subtitle:     pluginInventorySummary(result),
		StatusBlocks: blocks,
		TopStats: []ofStat{
			{dot: ofPink, words: fmt.Sprintf("%d 包", len(installed))},
			{dot: ofGood, words: fmt.Sprintf("%d 实例启用", enabledInst)},
		},
		Tiles: []ofTileSpec{
			{Title: "已安装包", Value: fmt.Sprint(len(installed)), Sub: ofDimText(newPickerPalette(), fmt.Sprintf("%d 个已签名", signedCnt)), ValueRGB: ofPink, HasColor: true},
			{Title: "运行实例", Value: fmt.Sprint(len(instances)), Sub: ofDimText(newPickerPalette(), fmt.Sprintf("%d 个已启用", enabledInst)), ValueRGB: ofGood, HasColor: true},
			{Title: "修订号", Value: rev, Sub: ofDimText(newPickerPalette(), "服务端独占宿主"), ValueRGB: ofDeep, HasColor: true},
			{Title: "健康体检", Value: "doctor", Sub: ofDimText(newPickerPalette(), "aih plugin doctor"), ValueRGB: [3]int{120, 180, 255}, HasColor: true},
		},
		Tabs: []ofWorkbenchTab{
			{Key: "", Label: "全部"},
			{Key: "signed", Label: "已签名"},
			{Key: "unsigned", Label: "未签名"},
			{Key: "instance", Label: "运行实例"},
		},
		ListTitle:   "插件与实例",
		DetailTitle: "插件详情与签名",
		EmptyText:   "暂无已安装插件",
		CopyHint:    "复制 ID",
		Items:       items,
	}
	return true, runOFWorkbench(ctx, runtime, spec)
}

func runProviderCapabilitiesWorkbench(ctx context.Context, runtime commandRuntime, command string, report nativeresources.ReportResponse) (bool, error) {
	if !canRunOFWorkbench(runtime) {
		return false, nil
	}
	page := "Provider 诊断"
	if command == "capabilities" {
		page = "Provider 能力"
	}

	availCnt, mcpCnt, skillCnt := 0, 0, 0
	blocks := make([]ofTone, 0, len(report.Providers))
	items := make([]ofWorkbenchItem, 0, len(report.Providers)+len(report.Hosts))

	resState := func(row nativeresources.ProviderReportRow, kind string) (string, [3]int) {
		st := "unsupported"
		if item, found := row.Resources[kind]; found && strings.TrimSpace(item.State) != "" {
			st = item.State
		}
		switch st {
		case "supported":
			return "支持", ofGood
		case "projection-only":
			return "仅投影", ofWarn
		case "unknown":
			return "未知", ofBad
		default:
			return "不支持", ofDim
		}
	}

	for _, r := range report.Providers {
		row := r
		brand := ofBrandOf(row.Provider)
		if row.Runtime.Available {
			availCnt++
		}
		pText, pRGB := resState(row, "plugin")
		sText, sRGB := resState(row, "skill")
		mText, mRGB := resState(row, "mcp")
		if mText == "支持" || mText == "仅投影" {
			mcpCnt++
		}
		if sText == "支持" || sText == "仅投影" {
			skillCnt++
		}
		icon, iconRGB := "○", ofDim
		badge, badgeRGB := "未安装", ofDim
		cat := "unavailable"
		tone := ofToneDim
		if row.Runtime.Available {
			icon, iconRGB = "●", ofGood
			badge, badgeRGB = "CLI 就绪", ofGood
			cat = "available"
			tone = ofToneGood
		}
		blocks = append(blocks, tone)
		items = append(items, ofWorkbenchItem{
			ID:         row.Provider,
			Icon:       brand.sign,
			IconRGB:    brand.color,
			Title:      brand.name,
			Subtitle:   fmt.Sprintf("plugin:%s · skill:%s · mcp:%s", pText, sText, mText),
			Badge:      badge,
			BadgeRGB:   badgeRGB,
			Category:   cat,
			SearchText: row.Provider + " " + brand.name + " " + pText + " " + sText + " " + mText,
			CopyText:   "aih ls " + row.Provider,
			Tone:       tone,
			Detail: func(p pickerPalette, w int) []string {
				out := []string{
					ofInk(p, brand.sign, brand.color) + " " + ofBold(p, brand.name) + "  " + ofDimText(p, row.Provider),
					"",
					ofDimText(p, "本机运行时"),
					ofInk(p, icon+" "+badge, iconRGB),
				}
				if strings.TrimSpace(row.Runtime.Version) != "" {
					out = append(out, ofEnds(ofDimText(p, "版本"), ofCut(row.Runtime.Version, maxInt(8, w-8)), w))
				}
				if strings.TrimSpace(row.Runtime.Binary) != "" {
					out = append(out, ofEnds(ofDimText(p, "路径"), ofCut(ofTildePath(row.Runtime.Binary), maxInt(8, w-8)), w))
				}
				if strings.TrimSpace(row.Runtime.Reason) != "" {
					out = append(out, ofDimText(p, ofCut(row.Runtime.Reason, w)))
				}
				out = append(out, "", ofDimText(p, "原生资源边界矩阵"))
				out = append(out,
					ofEnds("  Plugin 插件", ofInk(p, pText, pRGB), w),
					ofEnds("  Skill  指令", ofInk(p, sText, sRGB), w),
					ofEnds("  MCP    服务", ofInk(p, mText, mRGB), w),
				)
				out = append(out, "", ofDimText(p, "查看该厂商账号池（y 复制）"), ofInk(p, "aih ls "+row.Provider, ofPink))
				return out
			},
		})
	}

	for _, h := range report.Hosts {
		host := h
		icon, iconRGB := "◇", ofDim
		tone := ofToneDim
		switch host.State {
		case "supported", "available":
			iconRGB, tone = ofGood, ofToneGood
		case "projection-only":
			iconRGB, tone = ofWarn, ofToneWarn
		case "unknown":
			iconRGB, tone = ofBad, ofToneBad
		}
		items = append(items, ofWorkbenchItem{
			ID:         "host/" + host.Host,
			Icon:       icon,
			IconRGB:    iconRGB,
			Title:      "宿主 · " + host.Host,
			Subtitle:   host.Reason,
			Badge:      host.State,
			BadgeRGB:   iconRGB,
			Category:   "host",
			SearchText: "host " + host.Host + " " + host.State + " " + host.Reason,
			CopyText:   host.Host,
			Tone:       tone,
		})
	}

	spec := &ofWorkbenchSpec{
		PageName:     page,
		WindowTitle:  "aih · " + page,
		Heading:      page + "与原生资源矩阵",
		Subtitle:     "本机 CLI 可用性与 plugin / skill / mcp 边界真源",
		StatusBlocks: blocks,
		TopStats: []ofStat{
			{dot: ofGood, words: fmt.Sprintf("%d CLI 就绪", availCnt)},
			{dot: ofPink, words: fmt.Sprintf("%d Provider", len(report.Providers))},
		},
		Tiles: []ofTileSpec{
			{Title: "Provider 总数", Value: fmt.Sprint(len(report.Providers)), Sub: ofDimText(newPickerPalette(), fmt.Sprintf("%d 个导入宿主", len(report.Hosts))), ValueRGB: ofPink, HasColor: true},
			{Title: "本机就绪", Value: fmt.Sprint(availCnt), Sub: ofDimText(newPickerPalette(), "已检测到运行时"), ValueRGB: ofGood, HasColor: true},
			{Title: "支持 MCP", Value: fmt.Sprint(mcpCnt), Sub: ofDimText(newPickerPalette(), "原生/投影支持"), ValueRGB: ofDeep, HasColor: true},
			{Title: "支持 Skill", Value: fmt.Sprint(skillCnt), Sub: ofDimText(newPickerPalette(), "指令投影支持"), ValueRGB: [3]int{120, 180, 255}, HasColor: true},
		},
		Tabs: []ofWorkbenchTab{
			{Key: "", Label: "全部"},
			{Key: "available", Label: "本机就绪"},
			{Key: "unavailable", Label: "未安装"},
			{Key: "host", Label: "宿主"},
		},
		ListTitle:   "Provider 目录",
		DetailTitle: "运行时与能力边界",
		EmptyText:   "无匹配 Provider",
		CopyHint:    "复制查看命令",
		Items:       items,
	}
	return true, runOFWorkbench(ctx, runtime, spec)
}
