package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/clientkeystats"
	"github.com/madou1217/ai_home/application/clipboard"
	coreclientkeys "github.com/madou1217/ai_home/core/clientkeys"
	"github.com/madou1217/ai_home/internal/adapters/plugintrust"
	"github.com/madou1217/ai_home/internal/runtime/launchprofile"
	"github.com/madou1217/ai_home/internal/runtime/nativeresources"
)

// of_views_ops2.go：resume / clip show / failure-policy hits / effort-binding preview /
// client-keys show & stats / limits preview / agent capabilities / skill available /
// claim results / app profile / plugin trusted 的 OpenFactory 视图。

// renderResumeListHUD：aih resume 的交互候选页，保持 1..N 编号与输入选择完全一致。
func renderResumeListHUD(runtime commandRuntime, sessions []resumeSession, cwd string) bool {
	h, ok := newCLIHUD(runtime, "续聊会话", "")
	if !ok {
		return false
	}
	p := h.p
	var here, other []int
	for i, s := range sessions {
		if sameResumePath(s.ProjectPath, cwd) {
			here = append(here, i)
		} else {
			other = append(other, i)
		}
	}
	h.lines[0] = ofTopMark("续聊会话", ofInk(p, "●", ofPink)+fmt.Sprintf(" %d 条候选", len(sessions)))
	h.Lead(ofBold(p, "选择要续聊的会话") + "  " + ofDimText(p, "输入编号 / ID 前缀 / 关键词，回车取第一条"))

	drawGroup := func(title string, idxs []int, tone ofTone) {
		h.SectionTone(fmt.Sprintf("%s, %d", title, len(idxs)), "", tone)
		for _, i := range idxs {
			s := sessions[i]
			b := ofBrandOf(s.Provider)
			t := strings.TrimSpace(s.Title)
			if t == "" {
				t = "(无标题)"
			}
			when := formatResumeRelativeTime(s.UpdatedAt)
			num := ofBold(p, fmt.Sprintf("%2d", i+1))
			if i == 0 {
				num = ofInk(p, fmt.Sprintf("%2d", i+1), ofPink)
			}
			left := num + " " + ofInk(p, b.sign, b.color) + " " + ofDimText(p, b.name) + "  " + ofBold(p, t)
			h.Row(ofEnds(left, ofDimText(p, when), h.inner))
			sub := strings.TrimSpace(s.Preview)
			if sub == "" {
				sub = ofTildePath(s.ProjectPath)
			}
			sid := s.ID
			if len(sid) > 12 {
				sid = sid[:12]
			}
			h.Row("   " + ofDimText(p, ofCut(sid+" · "+sub, maxInt(8, h.inner-3))))
		}
	}
	if len(here) > 0 {
		drawGroup("当前项目", here, ofTonePink)
	}
	if len(other) > 0 {
		drawGroup("其他项目", other, ofToneDim)
	}
	h.KeycapFooter([][2]string{{"enter", "第一条"}, {"编号/前缀", "选择"}, {"q", "退出"}})
	h.WriteTo(runtime.stdout)
	_, _ = fmt.Fprint(runtime.stdout, "  "+ofInk(p, "❯ ", ofPink))
	return true
}

// renderClipShowHUD：aih clip show <id|#idx> 详情视图。
func renderClipShowHUD(runtime commandRuntime, item clipboard.Item, content clipboard.Content) bool {
	h, ok := newCLIHUD(runtime, "剪贴板详情", "")
	if !ok {
		return false
	}
	p := h.p
	kindRGB := [3]int{120, 180, 255}
	switch item.Kind {
	case clipboard.KindLink:
		kindRGB = ofPink
	case clipboard.KindImage:
		kindRGB = cliPrismCyan
	case clipboard.KindFile:
		kindRGB = ofGood
	}
	topRight := ofPill(p, strings.ToUpper(string(item.Kind)), kindRGB)
	if item.Pinned {
		topRight = ofInk(p, "★", ofWarn) + "  " + topRight
	}
	h.lines[0] = ofTopMark("剪贴板详情", topRight)
	shortID := item.ID
	if len(shortID) > 12 {
		shortID = shortID[:12]
	}
	h.Lead(ofBold(p, "记录 "+shortID) + "  " + ofDimText(p, formatClipBytes(item.ByteSize)+" · "+item.MIME))

	h.Section("元信息", "")
	h.KV("ID", item.ID, 10)
	h.KV("类型", string(item.Kind)+" ("+item.MIME+")", 10)
	h.KV("大小", fmt.Sprintf("%d bytes (%s)", item.ByteSize, formatClipBytes(item.ByteSize)), 10)
	h.KV("SHA-256", ofDimText(p, ofCut(item.SHA256, maxInt(8, h.inner-12))), 10)
	h.KV("置顶", ofBoolText(p, item.Pinned), 10)
	h.KV("出现次数", fmt.Sprint(item.SeenCount), 10)
	h.KV("创建", ofDimText(p, time.UnixMilli(item.CreatedAtMs).Local().Format("2006-01-02 15:04:05")), 10)
	h.KV("最近", ofDimText(p, time.UnixMilli(item.LastSeenAtMs).Local().Format("2006-01-02 15:04:05")), 10)
	if item.SourceDevice != "" {
		h.KV("设备", item.SourceDevice, 10)
	}
	if item.SourceApp != "" {
		h.KV("应用", item.SourceApp, 10)
	}
	if item.Width > 0 && item.Height > 0 {
		h.KV("尺寸", fmt.Sprintf("%dx%d", item.Width, item.Height), 10)
	}
	if content.AbsoluteBlobPath != "" {
		h.KV("文件", ofDimText(p, ofCut(ofTildePath(content.AbsoluteBlobPath), maxInt(8, h.inner-12))), 10)
	}
	if len(item.Files) > 0 {
		h.Section(fmt.Sprintf("文件, %d", len(item.Files)), "")
		for _, f := range item.Files {
			h.Row(ofCut(ofTildePath(f), h.inner))
		}
	}
	if item.Kind == clipboard.KindText || item.Kind == clipboard.KindLink {
		text := strings.ReplaceAll(string(content.Data), "\r\n", "\n")
		rawLines := strings.Split(strings.TrimRight(text, "\n"), "\n")
		h.Section("内容", ofDimText(p, fmt.Sprintf("%d 行", len(rawLines))))
		const maxLines = 40
		shown := 0
		for _, raw := range rawLines {
			for _, w := range ofWrap(raw, h.inner) {
				if shown >= maxLines {
					break
				}
				h.Row(ofInk(p, w, ofText))
				shown++
			}
			if shown >= maxLines {
				break
			}
		}
		if len(rawLines) > maxLines {
			h.Row(ofDimText(p, fmt.Sprintf("… 还有 %d 行（aih clip paste %s 获取全文）", len(rawLines)-maxLines, shortID)))
		}
	}
	h.KeycapFooter([][2]string{
		{"aih clip paste " + shortID, "输出原文"},
		{"aih clip ls", "历史列表"},
		{"aih clip pick", "交互选择"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

// renderFailurePolicyHitsHUD：aih failure-policy hits 视图。
func renderFailurePolicyHitsHUD(runtime commandRuntime, entries []map[string]any, dropped uint64) bool {
	h, ok := newCLIHUD(runtime, "失败命中", "")
	if !ok {
		return false
	}
	p := h.p
	stats := ofInk(p, "●", ofPink) + fmt.Sprintf(" %d 条", len(entries))
	if dropped > 0 {
		stats += "   " + ofDimText(p, fmt.Sprintf("丢弃 %d", dropped))
	}
	h.lines[0] = ofTopMark("失败命中", stats)
	h.Lead(ofBold(p, "最近失败命中") + "  " + ofPill(p, fmt.Sprintf("%d 条", len(entries)), ofPink))
	h.Section(fmt.Sprintf("记录, %d", len(entries)), "")
	if len(entries) == 0 {
		h.Row(ofDimText(p, "暂无失败命中记录"))
	} else {
		for _, entry := range entries {
			ts := failureHitTime(entry["atMs"])
			if len(ts) == 19 {
				ts = ts[5:] // MM-DD HH:MM:SS
			}
			status := fmt.Sprint(entry["httpStatus"])
			semantic := fmt.Sprint(entry["semantic"])
			action := fmt.Sprint(entry["action"])
			left := ofDimText(p, ts) + "  " + ofBold(p, status) + "  " + semantic
			right := ofInk(p, action, failureActionRGB(action))
			h.Row(ofEnds(left, right, h.inner))
			meta := strings.TrimSpace(fmt.Sprintf("%s · %s · %v:%v",
				failureHitString(entry["accountRef"]),
				failureHitString(entry["model"]),
				entry["source"], entry["signalId"]))
			h.Row("  " + ofDimText(p, ofCut(meta, maxInt(8, h.inner-2))))
		}
	}
	h.KeycapFooter([][2]string{{"aih failure-policy list", "全部规则"}, {"aih failure-policy hits --json", "JSON"}})
	h.WriteTo(runtime.stdout)
	return true
}

// renderEffortBindingPreviewHUD：aih effort-binding preview 视图。
func renderEffortBindingPreviewHUD(w io.Writer, spec string, raw map[string]any) bool {
	h, ok := newCLIHUD(commandRuntime{stdin: os.Stdin, stdout: w}, "Effort 预览", "")
	if !ok {
		return false
	}
	p := h.p
	active, _ := raw["active"].(bool)
	pillText, pillColor := "未启用", ofDim
	if active {
		pillText, pillColor = "契约生效", ofGood
	}
	h.lines[0] = ofTopMark("Effort 预览", ofPill(p, pillText, pillColor))
	h.Lead(ofBold(p, "意图 "+strings.TrimSpace(spec)) + "  " + ofPill(p, pillText, pillColor))
	if note, ok := raw["note"].(string); ok && note != "" {
		for _, line := range ofWrap(note, h.inner) {
			h.Lead(ofDimText(p, line))
		}
	}
	if tiers, ok := raw["tiers"].([]any); ok && len(tiers) > 0 {
		h.Section(fmt.Sprintf("分层顺序, %d", len(tiers)), ofDimText(p, "Priority 越大越先"))
		for i, t := range tiers {
			tm, _ := t.(map[string]any)
			h.Row(ofBold(p, fmt.Sprintf("第 %d 层 (P%v)", i+1, tm["priority"])) + "  " + ofDimText(p, ofCut(formatPreviewRules(tm["rules"]), maxInt(8, h.inner-18))))
		}
	}
	candidates, _ := raw["candidates"].([]any)
	h.Section(fmt.Sprintf("候选账号, %d", len(candidates)), "")
	if len(candidates) == 0 {
		h.Row(ofDimText(p, "没有候选账号"))
	} else {
		for _, item := range candidates {
			cm, _ := item.(map[string]any)
			left := ofBold(p, fmt.Sprint(cm["label"])) + "  " + ofDimText(p, fmt.Sprintf("层 %v → %v", cm["firstEligibleTierIndex"], cm["firstWireEffort"]))
			matches, _ := cm["matches"].([]any)
			var parts []string
			for _, m := range matches {
				mm, _ := m.(map[string]any)
				badge := fmt.Sprintf("P%v:%v→%v", mm["priority"], mm["targetEffort"], mm["wireEffort"])
				if mm["eligible"] == true {
					parts = append(parts, ofInk(p, badge+" ✓", ofGood))
				} else {
					parts = append(parts, ofDimText(p, badge+" ×"))
				}
			}
			h.Row(left)
			if len(parts) > 0 {
				h.Row("  " + ofCut(strings.Join(parts, "  "), maxInt(8, h.inner-2)))
			}
		}
	}
	h.WriteTo(w)
	return true
}

// renderClientKeyDetailHUD：aih client-keys show 视图。
func renderClientKeyDetailHUD(runtime commandRuntime, key coreclientkeys.Key) bool {
	h, ok := newCLIHUD(runtime, "客户端 Key", "")
	if !ok {
		return false
	}
	p := h.p
	stText, stColor := "已停用", ofDim
	if key.Active() {
		stText, stColor = "已启用", ofGood
	}
	h.lines[0] = ofTopMark("客户端 Key", ofInk(p, "●", stColor)+" "+stText)
	h.Lead(ofBold(p, key.Name) + "  " + ofPill(p, stText, stColor))
	h.Section("基本信息", "")
	h.KV("ID", key.ID, 10)
	h.KV("前缀", key.Prefix, 10)
	h.KV("创建", ofDimText(p, time.UnixMilli(key.CreatedAtMS).Local().Format("2006-01-02 15:04:05")), 10)
	h.KV("最近使用", ofDimText(p, formatOptionalMS(key.LastUsedAtMS)), 10)
	h.Section("限流配置", ofDimText(p, "未生效"))
	h.KVGrid([]cliKV{
		{Key: "最大并发", Value: fmt.Sprint(key.Limits.MaxConcurrency)},
		{Key: "RPM", Value: fmt.Sprint(key.Limits.RPMLimit)},
		{Key: "TPM", Value: fmt.Sprint(key.Limits.TPMLimit)},
		{Key: "日 Token", Value: fmt.Sprint(key.Limits.DailyTokenLimit)},
	})
	h.KeycapFooter([][2]string{{"aih client-keys list", "列表"}, {"aih client-keys stats --key " + key.ID, "统计"}})
	h.WriteTo(runtime.stdout)
	return true
}

// renderClientKeysStatsHUD：aih client-keys stats 视图。
func renderClientKeysStatsHUD(runtime commandRuntime, requests []clientkeystats.RequestRow, attempts []clientkeystats.Row) bool {
	h, ok := newCLIHUD(runtime, "客户端 Key 统计", "")
	if !ok {
		return false
	}
	p := h.p
	h.lines[0] = ofTopMark("客户端 Key 统计", ofDimText(p, fmt.Sprintf("%d 请求行 · %d 尝试行", len(requests), len(attempts))))
	h.Section(fmt.Sprintf("请求汇总, %d", len(requests)), "")
	if len(requests) == 0 {
		h.Row(ofDimText(p, "暂无请求统计"))
	} else {
		for _, r := range requests {
			left := ofBold(p, r.KeyID) + "  " + ofDimText(p, r.Surface)
			right := fmt.Sprintf("%d req · %d aborted", r.Requests, r.Aborted)
			h.Row(ofEnds(left, right, h.inner))
		}
	}
	h.Section(fmt.Sprintf("尝试明细, %d", len(attempts)), "")
	if len(attempts) == 0 {
		h.Row(ofDimText(p, "暂无尝试统计"))
	} else {
		for _, r := range attempts {
			b := ofBrandOf(r.ProviderID)
			left := ofInk(p, b.sign, b.color) + " " + ofBold(p, r.ModelID) + "  " + ofDimText(p, r.KeyID)
			right := fmt.Sprintf("%d/%d ok · %d tok", r.Successes, r.Attempts, r.TotalTokens)
			h.Row(ofEnds(left, right, h.inner))
		}
	}
	h.WriteTo(runtime.stdout)
	return true
}

// renderLimitsPreviewHUD：aih limits preview 视图。
func renderLimitsPreviewHUD(runtime commandRuntime, result map[string]any) bool {
	h, ok := newCLIHUD(runtime, "并发预览", "")
	if !ok {
		return false
	}
	p := h.p
	effective := fmt.Sprint(result["effective"])
	h.lines[0] = ofTopMark("并发预览", ofPill(p, "生效 "+effective, ofPink))
	h.Lead(ofBold(p, "并发上限预览") + "  " + ofPill(p, "生效 "+effective, ofPink))
	h.Lead(ofDimText(p, "离线预览，实际生效值以运行中网关为准"))
	h.Section("作用域", "")
	h.KVGrid([]cliKV{
		{Key: "Provider", Value: displayOrAll(fmt.Sprint(result["provider"]))},
		{Key: "账号", Value: displayOrAll(fmt.Sprint(result["account"]))},
		{Key: "模型", Value: displayOrAll(fmt.Sprint(result["model"]))},
		{Key: "Key", Value: displayOrAll(fmt.Sprint(result["key"]))},
	})
	h.Section("上限拆解", "")
	h.KVGrid([]cliKV{
		{Key: "系统上限", Value: fmt.Sprint(result["systemMax"])},
		{Key: "账号上限", Value: fmt.Sprint(result["accountMax"])},
		{Key: "模型上限", Value: fmt.Sprint(result["modelMax"])},
		{Key: "Key 上限", Value: fmt.Sprint(result["keyMax"])},
		{Key: "Provider 默认", Value: fmt.Sprint(result["providerDefault"])},
		{Key: "账号默认", Value: fmt.Sprint(result["accountDefault"])},
	})
	h.WriteTo(runtime.stdout)
	return true
}

// renderAgentCapabilitiesHUD：aih agent capabilities <provider> 视图。
func renderAgentCapabilitiesHUD(output io.Writer, view agentProviderView) bool {
	h, ok := newCLIHUD(commandRuntime{stdin: os.Stdin, stdout: output}, "Agent 能力", "")
	if !ok {
		return false
	}
	p := h.p
	b := ofBrandOf(view.Provider)
	h.lines[0] = ofTopMark("Agent 能力", ofPill(p, fmt.Sprintf("phase %d", view.Phase), ofPink))
	h.Lead(ofInk(p, b.sign, b.color) + " " + ofBold(p, view.Label) + "  " + ofDimText(p, view.Provider))
	if strings.TrimSpace(view.Note) != "" {
		for _, w := range ofWrap(view.Note, h.inner) {
			h.Lead(ofDimText(p, w))
		}
	}
	drawSupport := func(label string, s agentSupport) {
		color := ofDim
		switch s.Level {
		case "native", "supported":
			color = ofGood
		case "partial", "fallback", "prompt":
			color = ofWarn
		}
		detail := ""
		if s.Evidence != nil {
			detail = *s.Evidence
		} else if s.Reason != nil {
			detail = *s.Reason
		}
		h.Row(ofEnds(ofPad(ofBold(p, label), 10)+"  "+ofPill(p, s.Level, color), "", h.inner))
		if detail != "" {
			for _, w := range ofWrap(detail, maxInt(8, h.inner-2)) {
				h.Row("  " + ofDimText(p, w))
			}
		}
	}
	for _, c := range view.Candidates {
		state := "planned"
		if c.Implemented {
			state = "ready"
		}
		h.Section(c.AdapterID, ofDimText(p, state))
		if c.Capabilities == nil {
			h.Row(ofDimText(p, "尚未登记交互能力"))
			continue
		}
		drawSupport("审批", c.Capabilities.Interactions.Approval)
		drawSupport("提问", c.Capabilities.Interactions.Question)
		drawSupport("计划确认", c.Capabilities.Interactions.PlanConfirmation)
	}
	h.KeycapFooter([][2]string{{"aih agent", "全部适配器"}, {"aih agent --help", "用法"}})
	h.WriteTo(output)
	return true
}

// renderSkillRepoHUD：aih skill available 视图。
func renderSkillRepoHUD(runtime commandRuntime, entries []nativeresources.SkillRepoEntry) bool {
	h, ok := newCLIHUD(runtime, "Skill 仓库", "")
	if !ok {
		return false
	}
	p := h.p
	h.lines[0] = ofTopMark("Skill 仓库", ofInk(p, "●", ofGood)+fmt.Sprintf(" %d 可用", len(entries)))
	h.Lead(ofBold(p, "Skill 仓库") + "  " + ofPill(p, fmt.Sprintf("%d 个", len(entries)), ofPink))
	h.Section(fmt.Sprintf("可用 Skill, %d", len(entries)), "")
	if len(entries) == 0 {
		h.Row(ofDimText(p, "仓库里没有可用 skill"))
	} else {
		for _, entry := range entries {
			origin := entry.Origin
			if origin == "" {
				origin = "builtin"
			}
			h.Row(ofEnds(ofBold(p, entry.ID)+"  "+ofPill(p, origin, ofDim), ofDimText(p, entry.Source), h.inner))
			if strings.TrimSpace(entry.Description) != "" {
				h.Row("  " + ofDimText(p, ofCut(entry.Description, maxInt(8, h.inner-2))))
			}
			var installed []string
			for _, st := range entry.Providers {
				if !st.Supported {
					continue
				}
				if st.Installed && st.Enabled {
					installed = append(installed, ofInk(p, st.Provider, ofGood))
				} else if st.Installed {
					installed = append(installed, ofInk(p, st.Provider+"(停用)", ofWarn))
				}
			}
			if len(installed) > 0 {
				h.Row("  " + ofDimText(p, "已装: ") + ofCut(strings.Join(installed, " "), maxInt(8, h.inner-8)))
			}
		}
	}
	h.KeycapFooter([][2]string{{"aih skill list", "已装列表"}, {"aih skill install <id>", "安装"}})
	h.WriteTo(runtime.stdout)
	return true
}

// renderClaimResultsHUD：aih claim 结果视图。
func renderClaimResultsHUD(output io.Writer, results []map[string]any, summary map[string]any, options claimOptions) bool {
	h, ok := newCLIHUD(commandRuntime{stdin: os.Stdin, stdout: output}, "福利领取", "")
	if !ok {
		return false
	}
	p := h.p
	title := "福利领取"
	if options.dryRun {
		title += " (预览)"
	}
	h.lines[0] = ofTopMark(title, fmt.Sprintf("%s %v 成功   %s %v 失败",
		ofInk(p, "●", ofGood), summary["claimed"],
		ofInk(p, "●", ofBad), summary["failed"]))
	h.Lead(ofBold(p, title) + "  " + ofDimText(p, fmt.Sprintf("已领 %v · 无可领 %v", summary["alreadyClaimed"], summary["nothingClaimable"])))
	h.Section(fmt.Sprintf("领取结果, %d", len(results)), "")
	for _, r := range results {
		prov := stringValue(r["provider"])
		status := stringValue(r["status"])
		if options.quiet && status != "error" {
			continue
		}
		b := ofBrandOf(prov)
		stColor := ofDim
		switch status {
		case "claimed":
			stColor = ofGood
		case "dry_run":
			stColor = ofPink
		case "error":
			stColor = ofBad
		}
		acct := stringValue(r["accountRef"])
		if status == "no_accounts" {
			acct = "无账号"
		}
		left := ofInk(p, b.sign, b.color) + " " + ofBold(p, b.name) + "  " + ofDimText(p, acct)
		h.Row(ofEnds(left, ofPill(p, status, stColor), h.inner))
		if d := claimDetail(r); d != "" {
			h.Row("  " + ofDimText(p, ofCut(d, maxInt(8, h.inner-2))))
		}
	}
	h.WriteTo(output)
	return true
}

// renderAppProfileHUD：aih app --profile <app> 视图。
func renderAppProfileHUD(runtime commandRuntime, provider, network, proxyText string, profile launchprofile.Profile) bool {
	h, ok := newCLIHUD(runtime, "应用网络配置", "")
	if !ok {
		return false
	}
	p := h.p
	h.lines[0] = ofTopMark("应用网络配置", ofPill(p, network, ofPink))
	h.Section(provider, "")
	h.KV("应用", ofBold(p, provider), 10)
	h.KV("网络模式", ofPill(p, network, ofPink), 10)
	h.KV("代理策略", proxyText, 10)
	if s := strings.TrimSpace(profile.LastProxy); s != "" {
		h.KV("上次代理", s, 10)
	}
	if exit := strings.TrimSpace(strings.TrimSpace(profile.LastRegion) + " " + strings.TrimSpace(profile.LastExitIP)); exit != "" {
		h.KV("上次出口", exit, 10)
	}
	if profile.UpdatedAt > 0 {
		h.KV("更新时间", ofDimText(p, time.UnixMilli(profile.UpdatedAt).Local().Format("2006-01-02 15:04:05")), 10)
	}
	h.KeycapFooter([][2]string{{"aih app --forget-profile " + provider, "重置"}, {"aih app", "运行看台"}})
	h.WriteTo(runtime.stdout)
	return true
}

// renderPluginTrustedHUD：aih plugin trusted 视图。
func renderPluginTrustedHUD(runtime commandRuntime, result map[string]any) bool {
	h, ok := newCLIHUD(runtime, "受信任公钥", "")
	if !ok {
		return false
	}
	p := h.p
	keys, _ := result["keys"].([]plugintrust.TrustedKey)
	h.lines[0] = ofTopMark("受信任公钥", ofInk(p, "●", ofGood)+fmt.Sprintf(" %d 把", len(keys)))
	h.Lead(ofBold(p, "插件信任根") + "  " + ofPill(p, fmt.Sprintf("%d 把公钥", len(keys)), ofPink))
	h.Section(fmt.Sprintf("公钥, %d", len(keys)), "")
	if len(keys) == 0 {
		h.Row(ofDimText(p, "本机尚未添加任何发布公钥（aih plugin trust <public.pem>）"))
	} else {
		for _, k := range keys {
			st := ofPill(p, k.Algorithm, ofGood)
			if k.RevokedAt != "" {
				st = ofPill(p, "已吊销", ofBad)
			}
			h.Row(ofEnds(ofBold(p, k.KeyID), st, h.inner))
			h.Row("  " + ofDimText(p, ofCut(k.Fingerprint, maxInt(8, h.inner-2))))
		}
	}
	h.KeycapFooter([][2]string{{"aih plugin list", "已装插件"}, {"aih plugin --help", "用法"}})
	h.WriteTo(runtime.stdout)
	return true
}
