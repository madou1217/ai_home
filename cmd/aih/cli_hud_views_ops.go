package main

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
	coreclientkeys "github.com/madou1217/ai_home/core/clientkeys"
	"github.com/madou1217/ai_home/core/concurrency"
	"github.com/madou1217/ai_home/internal/adapters/accounts/managementapi"
	"github.com/madou1217/ai_home/internal/adapters/managementproxy"
	"github.com/madou1217/ai_home/internal/host/aihaccount"
	"github.com/madou1217/ai_home/internal/runtime/proxyregion"
)

// cli_hud_views_ops.go：运维与日常管理类 CLI 命令
// （account show/usage、clip status/ls、limits show、client-keys list、plugin list/doctor、proxy pool/regions）
// 的自适应 HUD 视图渲染层。所有函数仅在彩色 TTY 下返回 true。

func renderAccountDetailHUD(runtime commandRuntime, account aihaccount.AccountView) bool {
	title := "AI HOME · ACCOUNT PROFILE"
	meta := fmt.Sprintf("%s:%d", account.ProviderID, account.CLIAccountID)
	h, ok := newCLIHUD(runtime, title, meta)
	if !ok {
		return false
	}

	userTone := cliToneWarn
	userLabel := "○ 已停用"
	if account.Enabled {
		userTone = cliToneOK
		userLabel = "● 已启用"
	}
	credTone := cliToneWarn
	credLabel := "○ 凭据缺失"
	if account.HasCredential {
		credTone = cliToneOK
		credLabel = "✓ 凭据已配"
	}
	h.MetricDeck([]cliMetricCard{
		{Icon: "◈", Label: "PROVIDER", Value: strings.ToUpper(account.ProviderID), Tone: cliToneSky},
		{Icon: "●", Label: "STATUS", Value: userLabel, Tone: userTone},
		{Icon: "✓", Label: "CREDENTIAL", Value: credLabel, Tone: credTone},
		{Icon: "◆", Label: "AUTH", Value: accountAuthLabel(account), Tone: cliToneViolet},
	})

	h.Section("身份与资料", "")
	h.KVGrid([]cliKV{
		{Key: "AccountRef", Value: h.Paint(account.AccountRef, cliToneAccent, false)},
		{Key: "账号别名", Value: h.Paint(strconv.FormatInt(account.CLIAccountID, 10), cliToneNeutral, true)},
		{Key: "展示名称", Value: h.Paint(accountOptionalLabel(account.DisplayName), cliToneNeutral, false)},
		{Key: "登录邮箱", Value: h.Paint(accountOptionalLabel(account.Email), cliToneNeutral, false)},
		{Key: "订阅分类", Value: h.Paint(accountSubscriptionLabel(account), cliToneSky, false)},
		{Key: "原始订阅", Value: h.p.dim(accountOptionalLabel(account.SubscriptionRaw))},
		{Key: "资料状态", Value: h.p.dim(accountPresenceLabel(account.HasProfile))},
		{Key: "资料更新", Value: h.p.dim(accountTimeLabel(account.ProfileUpdatedAt))},
		{Key: "创建时间", Value: h.p.dim(accountTimeLabel(account.CreatedAt))},
		{Key: "更新时间", Value: h.p.dim(accountTimeLabel(account.UpdatedAt))},
	})
	h.Footer("aih account usage show "+account.AccountRef, "aih ls")
	h.WriteTo(runtime.stdout)
	return true
}

func renderAccountUsageHUD(runtime commandRuntime, refreshed bool, result managementapi.UsageResult) bool {
	snapshot := result.Snapshot()
	title := "AI HOME · ACCOUNT QUOTA"
	if refreshed {
		title = "AI HOME · ACCOUNT QUOTA (REFRESHED)"
	}
	meta := fmt.Sprintf("%s · %s", snapshot.ProviderID(), snapshot.AccountRef())
	h, ok := newCLIHUD(runtime, title, meta)
	if !ok {
		return false
	}

	staleChip := h.ChipSpec("● FRESH", cliToneOK)
	if result.Stale() {
		staleChip = h.ChipSpec("▲ STALE", cliToneWarn)
	}
	chips := []lsChipSpec{
		h.ChipSpec(strings.ToUpper(snapshot.ProviderID()), cliToneSky),
		staleChip,
		h.ChipSpec("src "+string(snapshot.Source()), cliToneNeutral),
	}
	if plan := snapshot.PlanType(); plan != "" {
		chips = append(chips, h.ChipSpec("plan "+plan, cliToneViolet))
	}
	h.Chips(chips)

	entries := snapshot.Entries()
	if len(entries) == 0 {
		h.Empty("当前快照没有额度条目")
		h.Footer("captured "+accountTimeLabel(snapshot.CapturedAt()), "aih account usage refresh "+string(snapshot.AccountRef()))
		h.WriteTo(runtime.stdout)
		return true
	}

	h.Section("额度明细", "captured "+accountTimeLabel(snapshot.CapturedAt()))
	barW := 16
	if h.inner < 80 {
		barW = 10
	}
	winW, availW, pctW := 10, 10, 8
	resetW := 0
	if h.inner >= 92 {
		resetW = 20
	}
	fixed := barW + winW + availW + pctW + resetW + 8
	if resetW > 0 {
		fixed += 2
	}
	nameW := maxInt(14, h.inner-fixed)

	head := lsCell(h.p.dim("LIMIT / SCOPE"), nameW) + "  " +
		lsCell(h.p.dim("REMAINING"), barW) + "  " +
		usageRightPad(h.p.dim("PCT"), pctW) + "  " +
		lsCell(h.p.dim("WINDOW"), winW) + "  " +
		lsCell(h.p.dim("STATE"), availW)
	if resetW > 0 {
		head += "  " + lsCell(h.p.dim("RESET_AT"), resetW)
	}
	h.Row(head)

	for i, entry := range entries {
		label := accountUsageLimitLabel(entry)
		if scope := accountUsageScopeLabel(entry); scope != "" && scope != label {
			label += " · " + scope
		}
		bar := h.p.dim(strings.Repeat("·", barW))
		pctText := h.p.dim("unknown")
		if bp, known := entry.RemainingBasisPoints(); known {
			pct := float64(bp) / 100.0
			bar = h.ThermalBar(pct, barW)
			tone := cliToneOK
			if pct < 20 {
				tone = cliToneErr
			} else if pct < 50 {
				tone = cliToneWarn
			}
			pctText = h.Paint(accountUsageRemainingLabel(entry), tone, true)
		}
		avail := string(entry.Availability())
		availTone := cliToneNeutral
		if strings.EqualFold(avail, "available") {
			availTone = cliToneOK
		} else if strings.Contains(strings.ToLower(avail), "limit") || strings.Contains(strings.ToLower(avail), "exhaust") {
			availTone = cliToneErr
		}
		row := lsCell(h.Paint(label, cliToneNeutral, true), nameW) + "  " +
			bar + "  " +
			usageRightPad(pctText, pctW) + "  " +
			lsCell(h.p.dim(accountUsageWindowLabel(entry.WindowSeconds())), winW) + "  " +
			lsCell(h.Badge(avail, availTone), availW)
		if resetW > 0 {
			row += "  " + lsCell(h.p.dim(accountTimeLabel(entry.ResetAt())), resetW)
		}
		h.ZebraRow(i, row)
	}
	h.Footer("aih account usage refresh "+string(snapshot.AccountRef()), "aih ls")
	h.WriteTo(runtime.stdout)
	return true
}

func renderClipStatusHUD(runtime commandRuntime, status clipboard.Status) bool {
	meta := fmt.Sprintf("%s · %s", status.Platform, status.DeviceName)
	h, ok := newCLIHUD(runtime, "AI HOME · LUMEN CLIPBOARD", meta)
	if !ok {
		return false
	}

	capVal, capTone := "PAUSED", cliToneWarn
	if !status.Capture.Supported {
		capVal, capTone = "UNSUPPORTED", cliToneErr
	} else if status.Capture.Running {
		capVal, capTone = "RUNNING", cliToneOK
	} else if status.Capture.Enabled {
		capVal, capTone = "ENABLED", cliToneSky
	}
	syncVal, syncTone := "OFF", cliToneNeutral
	if status.Sync.Enabled {
		syncVal, syncTone = "ENCRYPTED", cliToneAccent
	}
	h.MetricDeck([]cliMetricCard{
		{Icon: "●", Label: "CAPTURE", Value: capVal, Tone: capTone},
		{Icon: "◈", Label: "SYNC", Value: syncVal, Tone: syncTone},
		{Icon: "◆", Label: "ITEMS", Value: fmt.Sprint(status.ItemCount), Tone: cliToneSky},
		{Icon: "★", Label: "PINNED", Value: fmt.Sprint(status.PinnedCount), Tone: cliToneViolet},
	})

	h.Section("设备与密钥", "")
	pairs := []cliKV{
		{Key: "PLATFORM", Value: h.Paint(status.Platform, cliToneNeutral, false)},
		{Key: "DEVICE", Value: h.Paint(status.DeviceName, cliToneNeutral, true)},
		{Key: "DEVICE ID", Value: h.p.dim(status.DeviceID)},
		{Key: "SYNC TARGET", Value: h.Paint(defaultDash(status.Sync.TargetProfileID), cliToneAccent, false)},
	}
	if status.KeyFingerprint != "" {
		pairs = append(pairs, cliKV{Key: "KEY FP", Value: h.Paint(status.KeyFingerprint, cliToneViolet, false)})
	}
	if status.Capture.Reason != "" {
		pairs = append(pairs, cliKV{Key: "CAPTURE NOTE", Value: h.Paint(status.Capture.Reason, cliToneWarn, false)})
	}
	h.KVGrid(pairs)
	h.Footer("aih clip ls", "aih clip pick", "aih clip status --json")
	h.WriteTo(runtime.stdout)
	return true
}

func renderClipListHUD(runtime commandRuntime, items []clipboard.Item, kind clipboard.Kind) bool {
	meta := fmt.Sprintf("%d 条记录", len(items))
	if kind != "" {
		meta = string(kind) + " · " + meta
	}
	h, ok := newCLIHUD(runtime, "AI HOME · LUMEN HISTORY", meta)
	if !ok {
		return false
	}
	if len(items) == 0 {
		h.Empty("(no clipboard items)")
		h.Footer("aih clip status", "aih clip copy")
		h.WriteTo(runtime.stdout)
		return true
	}

	now := time.Now()
	idxW, pinW, kindW, ageW, sizeW := 9, 2, 8, 8, 8
	prevW := maxInt(12, h.inner-idxW-pinW-kindW-ageW-sizeW-10)
	h.Row(lsCell(h.p.dim("REF"), idxW) + "  " +
		lsCell("", pinW) + "  " +
		lsCell(h.p.dim("KIND"), kindW) + "  " +
		lsCell(h.p.dim("AGE"), ageW) + "  " +
		usageRightPad(h.p.dim("SIZE"), sizeW) + "  " +
		lsCell(h.p.dim("PREVIEW"), prevW))
	h.Divider()

	for i, item := range items {
		shortID := item.ID
		if len(shortID) > 8 {
			shortID = shortID[:8]
		}
		ref := "#" + strconv.Itoa(i+1)
		if kind != "" {
			ref = shortID
		}
		pin := "  "
		if item.Pinned {
			pin = h.Paint("★ ", cliToneWarn, true)
		}
		kindTone := cliToneSky
		switch item.Kind {
		case clipboard.KindLink:
			kindTone = cliToneAccent
		case clipboard.KindImage:
			kindTone = cliToneViolet
		case clipboard.KindFile:
			kindTone = cliToneOK
		}
		preview := lsCleanLine(item.Preview)
		if preview == "" {
			preview = "—"
		}
		h.ZebraRow(i, lsCell(h.Paint(ref, cliToneAccent, false), idxW)+"  "+
			pin+"  "+
			lsCell(h.Badge(strings.ToUpper(string(item.Kind)), kindTone), kindW)+"  "+
			lsCell(h.p.dim(formatRelativeTime(now, item.LastSeenAtMs)), ageW)+"  "+
			usageRightPad(h.p.dim(formatClipBytes(item.ByteSize)), sizeW)+"  "+
			lsCell(h.Paint(preview, cliToneNeutral, false), prevW))
	}
	h.Footer("aih clip show #1", "aih clip paste #1", "aih clip pick")
	h.WriteTo(runtime.stdout)
	return true
}

func renderLimitsHUD(runtime commandRuntime, config concurrency.Config) bool {
	h, ok := newCLIHUD(runtime, "AI HOME · CONCURRENCY LIMITS", "OFFLINE CONFIG")
	if !ok {
		return false
	}

	h.MetricDeck([]cliMetricCard{
		{Icon: "◆", Label: "SYSTEM MAX", Value: fmt.Sprint(config.SystemMax), Tone: cliToneAccent},
		{Icon: "◈", Label: "QUEUE", Value: fmt.Sprint(config.QueueLimit), Unit: fmt.Sprintf("%dms", config.QueueWaitTimeoutMS), Tone: cliToneSky},
		{Icon: "⟳", Label: "RETRY", Value: fmt.Sprintf("%ds", config.RetryAfterSeconds), Tone: cliToneWarn},
		{Icon: "●", Label: "ACCOUNT DEF", Value: fmt.Sprint(config.AccountDefault), Tone: cliToneOK},
	})

	providers := sortedProviderDefaults(config.ProviderDefaults)
	h.Section("Provider 默认并发", fmt.Sprintf("%d 个覆盖", len(providers)))
	if len(providers) == 0 {
		h.Empty("未设置 Provider 级覆盖（继承 AccountDefault）")
	} else {
		maxVal := config.AccountDefault
		for _, prov := range providers {
			if config.ProviderDefaults[prov] > maxVal {
				maxVal = config.ProviderDefaults[prov]
			}
		}
		if maxVal < 1 {
			maxVal = 1
		}
		barW := minInt(24, maxInt(10, h.inner-28))
		for i, prov := range providers {
			v := config.ProviderDefaults[prov]
			ratio := float64(v) / float64(maxVal)
			h.ZebraRow(i, lsCell(h.p.seg(prov, lsProviderAccent(h.p, prov), true), 14)+"  "+
				cliHighResBar(h.p, ratio, barW, usageProviderBaseRGB(prov), cliPrismCyan)+"  "+
				h.Paint(fmt.Sprint(v), cliToneAccent, true))
		}
	}
	h.Footer("离线配置（实际生效值以运行中网关为准）", "aih limits show --json")
	h.WriteTo(runtime.stdout)
	return true
}

func renderClientKeysHUD(runtime commandRuntime, keys []coreclientkeys.Key) bool {
	active := 0
	for _, k := range keys {
		if k.Active() {
			active++
		}
	}
	h, ok := newCLIHUD(runtime, "AI HOME · CLIENT API KEYS", fmt.Sprintf("%d total · %d active", len(keys), active))
	if !ok {
		return false
	}
	if len(keys) == 0 {
		h.Empty("暂无客户端 API Key")
		h.Footer("aih client-keys create --name <name>")
		h.WriteTo(runtime.stdout)
		return true
	}

	stateW, concW, lastW := 8, 6, 12
	prefixW := 18
	idW := 16
	if h.inner < 82 {
		idW = 12
		prefixW = 14
	}
	nameW := maxInt(10, h.inner-stateW-idW-prefixW-concW-lastW-10)
	h.Row(lsCell(h.p.dim("STATE"), stateW) + "  " +
		lsCell(h.p.dim("NAME"), nameW) + "  " +
		lsCell(h.p.dim("PREFIX"), prefixW) + "  " +
		lsCell(h.p.dim("KEY ID"), idW) + "  " +
		usageRightPad(h.p.dim("CONC"), concW) + "  " +
		lsCell(h.p.dim("LAST USED"), lastW))
	h.Divider()

	for i, key := range keys {
		badge := h.Badge("○ OFF", cliToneWarn)
		if key.Active() {
			badge = h.Badge("● ON", cliToneOK)
		}
		lastUsed := "—"
		if key.LastUsedAtMS > 0 {
			lastUsed = time.UnixMilli(key.LastUsedAtMS).Format("01-02 15:04")
		}
		h.ZebraRow(i, lsCell(badge, stateW)+"  "+
			lsCell(h.Paint(key.Name, cliToneNeutral, key.Active()), nameW)+"  "+
			lsCell(h.p.dim(key.Prefix), prefixW)+"  "+
			lsCell(h.Paint(key.ID, cliToneSky, false), idW)+"  "+
			usageRightPad(h.p.dim(fmt.Sprint(key.Limits.MaxConcurrency)), concW)+"  "+
			lsCell(h.p.dim(lastUsed), lastW))
	}
	h.Footer("aih client-keys show <id>", "aih client-keys create --name <n>", "aih client-keys list --json")
	h.WriteTo(runtime.stdout)
	return true
}

func renderPluginListHUD(runtime commandRuntime, result map[string]any) bool {
	installed, _ := result["installed"].([]any)
	instances, _ := result["instances"].([]any)
	enabledCount := 0
	for _, item := range instances {
		entry, _ := item.(map[string]any)
		if enabled, _ := entry["enabled"].(bool); enabled {
			enabledCount++
		}
	}
	h, ok := newCLIHUD(runtime, "AI HOME · PLUGINS", fmt.Sprintf("%d pkg · %d inst", len(installed), len(instances)))
	if !ok {
		return false
	}
	h.MetricDeck([]cliMetricCard{
		{Icon: "◆", Label: "INSTALLED", Value: fmt.Sprint(len(installed)), Unit: "pkg", Tone: cliToneSky},
		{Icon: "●", Label: "ENABLED", Value: fmt.Sprint(enabledCount), Unit: "inst", Tone: cliToneOK},
		{Icon: "◈", Label: "INSTANCES", Value: fmt.Sprint(len(instances)), Unit: "total", Tone: cliToneViolet},
	})

	h.Section("已安装插件包", pluginInventorySummary(result))
	if len(installed) == 0 {
		h.Empty("（没有已安装的插件）")
	} else {
		for _, item := range installed {
			entry, _ := item.(map[string]any)
			sigBadge := h.Badge("未签名", cliToneWarn)
			if sig, okSig := entry["signature"].(map[string]any); okSig {
				switch sig["status"] {
				case "signed":
					sigBadge = h.Badge("✓ "+stringValue(sig["keyId"]), cliToneOK)
				case "untrusted":
					sigBadge = h.Badge("▲ "+stringValue(sig["keyId"]), cliToneWarn)
				}
			}
			digest := stringValue(entry["digest"])
			if len(digest) > 12 {
				digest = digest[:12]
			}
			pkg := stringValue(entry["pluginId"]) + "@" + stringValue(entry["version"])
			h.Row(lsCell(h.Paint(pkg, cliToneNeutral, true), maxInt(20, h.inner-34)) + "  " +
				lsCell(h.p.dim(digest), 14) + "  " + sigBadge)
		}
	}

	if len(instances) > 0 {
		h.Section("运行实例", "")
		for _, item := range instances {
			entry, _ := item.(map[string]any)
			stateBadge := h.Badge("○ 已停用", cliToneNeutral)
			if enabled, _ := entry["enabled"].(bool); enabled {
				stateBadge = h.Badge("● 已启用", cliToneOK)
			}
			pkg := stringValue(entry["pluginId"]) + "@" + stringValue(entry["version"])
			h.Row(lsCell(stateBadge, 11) + "  " +
				lsCell(h.Paint(stringValue(entry["instanceId"]), cliToneAccent, false), 22) + "  " +
				h.p.dim("→ "+pkg))
		}
	}
	h.Footer("aih plugin doctor", "aih plugin install <path>", "aih plugin list --json")
	h.WriteTo(runtime.stdout)
	return true
}

func renderPluginDoctorHUD(runtime commandRuntime, result map[string]any) bool {
	rev := numberText(result["revision"])
	h, ok := newCLIHUD(runtime, "AI HOME · PLUGIN DOCTOR", "revision "+rev)
	if !ok {
		return false
	}
	healthy, _ := result["healthy"].(bool)
	issues, _ := result["issues"].([]any)
	warnings, _ := result["warnings"].([]any)

	overallVal, overallIcon, overallTone := "HEALTHY", "●", cliToneOK
	if !healthy {
		overallVal, overallIcon, overallTone = "ISSUES", "✕", cliToneErr
	}
	h.MetricDeck([]cliMetricCard{
		{Icon: overallIcon, Label: "STATUS", Value: overallVal, Tone: overallTone},
		{Icon: "✕", Label: "ISSUES", Value: fmt.Sprint(len(issues)), Tone: boolErrTone(len(issues) > 0)},
		{Icon: "▲", Label: "WARNINGS", Value: fmt.Sprint(len(warnings)), Tone: boolWarnTone(len(warnings) > 0)},
		{Icon: "◈", Label: "REVISION", Value: rev, Tone: cliToneSky},
	})

	if summary := pluginHostSummary(result); summary != "" {
		h.Section("宿主运行时", "")
		h.Row(h.p.dim(lsCleanLine(summary)))
	}
	if len(issues) > 0 {
		h.Section("发现问题", "")
		for _, item := range issues {
			entry, _ := item.(map[string]any)
			h.Row(h.Badge("FAIL", cliToneErr) + "  " +
				h.Paint(stringValue(entry["code"]), cliToneErr, true) + "  " +
				h.p.dim(firstString(entry, "pluginId", "instanceId")+" "+stringValue(entry["detail"])))
		}
	}
	if len(warnings) > 0 {
		h.Section("警告", "")
		for _, item := range warnings {
			entry, _ := item.(map[string]any)
			h.Row(h.Badge("WARN", cliToneWarn) + "  " +
				h.Paint(stringValue(entry["code"]), cliToneWarn, true) + "  " +
				h.p.dim(stringValue(entry["pluginId"])+" "+stringValue(entry["detail"])))
		}
	}
	if pricing, okP := result["pricing"].(map[string]any); okP {
		sources, _ := pricing["sources"].([]any)
		meta := fmt.Sprintf("%d 源 · %s 条生效 · %s 待复核", len(sources), numberText(pricing["records"]), numberText(pricing["pendingReviews"]))
		h.Section("价格源", meta)
		for _, item := range sources {
			entry, _ := item.(map[string]any)
			h.Row(lsCell(h.Paint(stringValue(entry["sourceId"]), cliToneSky, true), 20) + "  " +
				lsCell(h.p.dim(stringValue(entry["kind"])), 12) + "  " +
				lsCell(h.p.dim(stringValue(entry["fetchedAt"])), 24) + "  " +
				h.Paint(fmt.Sprintf("%v 条", entry["quotes"]), cliToneAccent, false))
		}
	}
	h.Footer("aih plugin list", "aih plugin doctor --json")
	h.WriteTo(runtime.stdout)
	return true
}

func renderProxyPoolHUD(runtime commandRuntime, view *managementproxy.PoolPage) bool {
	h, ok := newCLIHUD(runtime, "AI HOME · PROXY POOL", fmt.Sprintf("%d pools · %d nodes", len(view.Pools), len(view.Nodes)))
	if !ok {
		return false
	}

	chips := make([]lsChipSpec, 0, 4)
	if !view.Available {
		chips = append(chips, h.ChipSpec("○ 暂无节点", cliToneWarn))
	} else if view.Status == nil || !view.Status.Ready {
		chips = append(chips, h.ChipSpec("▲ 内核未运行", cliToneWarn))
	} else if view.Status.ActiveNodeID == "" {
		chips = append(chips, h.ChipSpec("○ 未选定全局出口", cliToneNeutral))
	} else {
		chips = append(chips, h.ChipSpec("● 出口 "+displayEgressName(view.Status.ActiveNodeLabel), cliToneOK))
	}
	if s := view.Status; s != nil && s.Ready && s.LaneCount != nil && s.LaneSlots != nil {
		chips = append(chips, h.ChipSpec(fmt.Sprintf("车道 %d/%d", *s.LaneCount, *s.LaneSlots), cliToneSky))
	}
	h.Chips(chips)

	if s := view.Status; s != nil && s.Ready && s.LaneCount != nil && s.LaneSlots != nil && *s.LaneSlots > 0 {
		pct := float64(*s.LaneCount) / float64(*s.LaneSlots) * 100.0
		h.Row(h.p.dim("全局车道 ") + usageGradientBar(h.p, pct/100.0, minInt(24, maxInt(10, h.inner-24)), lsFgSky(h.p), [3]int{56, 189, 248}) +
			" " + h.Paint(fmt.Sprintf("%d/%d", *s.LaneCount, *s.LaneSlots), cliToneAccent, true))
	}

	labels := make(map[string]string, len(view.Pools))
	if len(view.Pools) > 0 {
		h.Section("代理池", "")
		maxNodes := 1
		for _, pool := range view.Pools {
			if pool.NodeCount > maxNodes {
				maxNodes = pool.NodeCount
			}
		}
		barW := minInt(16, maxInt(8, h.inner-48))
		for _, pool := range view.Pools {
			label := displayEgressName(pool.Name)
			if pool.GroupName != "" {
				label = displayEgressName(pool.GroupName) + " / " + label
			}
			labels[pool.ID] = label
			st := h.Badge("● ON", cliToneOK)
			if !pool.Enabled {
				st = h.Badge("○ OFF", cliToneWarn)
			}
			h.Row(lsCell(st, 8) + "  " +
				lsCell(h.Paint(label, cliToneNeutral, pool.Enabled), maxInt(16, h.inner-barW-26)) + "  " +
				usageGradientBar(h.p, float64(pool.NodeCount)/float64(maxNodes), barW, lsFgAccent(h.p), [3]int{0, 240, 255}) + "  " +
				usageRightPad(h.Paint(fmt.Sprintf("%d", pool.NodeCount), cliToneSky, true), 4))
		}
	}

	if len(view.Nodes) > 0 {
		meta := ""
		if pg := view.Pagination; pg != nil {
			meta = fmt.Sprintf("第 %d/%d 页 · 共 %d 节点", pg.Page, pg.PageCount, pg.Total)
		}
		h.Section("节点列表", meta)
		for i, n := range view.Nodes {
			st := h.Badge("READY", cliToneOK)
			if n.Blocked {
				st = h.Badge("BLOCK", cliToneErr)
			} else if n.Cooling {
				st = h.Badge("COOL", cliToneWarn)
			}
			var names []string
			for _, id := range n.PoolIDs {
				if lbl := labels[id]; lbl != "" {
					names = append(names, lbl)
				}
			}
			poolText := "—"
			if len(names) > 0 {
				poolText = strings.Join(names, "、")
			}
			h.ZebraRow(i, lsCell(st, 7)+"  "+
				lsCell(h.Paint(displayEgressName(n.Label), cliToneNeutral, true), 26)+"  "+
				h.p.dim(poolText))
		}
	}
	h.Footer("aih proxy regions", "aih proxy pool --json")
	h.WriteTo(runtime.stdout)
	return true
}

func renderProxyRegionsHUD(
	runtime commandRuntime,
	countries []string,
	cityCodes []string,
	countryCounts map[string]int,
	cityCounts map[string]int,
	candidatesAvailable bool,
	candidateCount int,
) bool {
	meta := "ISO 国家码 · IATA 城市码"
	if candidatesAvailable {
		meta = fmt.Sprintf("%d 个可用候选", candidateCount)
	}
	h, ok := newCLIHUD(runtime, "AI HOME · PROXY REGIONS", meta)
	if !ok {
		return false
	}
	if !candidatesAvailable {
		h.Row(h.Badge("OFFLINE", cliToneWarn) + "  " + h.p.dim("未连接 AIH Server：仅显示码表；出口数需要管理密钥"))
	}

	renderGrid := func(items []string, colMin int) {
		cols := h.inner / colMin
		if cols < 1 {
			cols = 1
		}
		if cols > 3 {
			cols = 3
		}
		colW := (h.inner - (cols-1)*2) / cols
		for i := 0; i < len(items); i += cols {
			var parts []string
			for j := 0; j < cols && i+j < len(items); j++ {
				parts = append(parts, lsCell(items[i+j], colW))
			}
			h.Row(strings.Join(parts, "  "))
		}
	}

	sort.Strings(countries)
	h.Section("国家码", fmt.Sprintf("%d 项", len(countries)))
	cItems := make([]string, 0, len(countries))
	for _, code := range countries {
		text := h.Paint(strings.ToLower(code), cliToneAccent, true) + " " + h.p.dim(proxyregion.CountryLabel(code))
		if candidatesAvailable && countryCounts[code] > 0 {
			text += " " + h.Paint(fmt.Sprintf("(%d)", countryCounts[code]), cliToneOK, false)
		}
		cItems = append(cItems, text)
	}
	renderGrid(cItems, 24)

	h.Section("城市码 (IATA)", fmt.Sprintf("%d 项", len(cityCodes)))
	if len(cityCodes) == 0 {
		h.Empty("当前候选没有解析到城市；用 --all 查看完整城市码表")
	} else {
		mItems := make([]string, 0, len(cityCodes))
		for _, code := range cityCodes {
			text := h.Paint(strings.ToLower(code), cliToneViolet, true) + " " + h.p.dim(proxyregion.CityLabel(code))
			if candidatesAvailable && cityCounts[code] > 0 {
				text += " " + h.Paint(fmt.Sprintf("(%d)", cityCounts[code]), cliToneOK, false)
			}
			mItems = append(mItems, text)
		}
		renderGrid(mItems, 28)
	}
	h.Footer("--proxy us,sg", "--proxy lax", "--proxy exclude:cn", "aih proxy regions --all")
	h.WriteTo(runtime.stdout)
	return true
}

func defaultDash(v string) string {
	if strings.TrimSpace(v) == "" {
		return "—"
	}
	return v
}

func boolErrTone(bad bool) cliTone {
	if bad {
		return cliToneErr
	}
	return cliToneOK
}

func boolWarnTone(warn bool) cliTone {
	if warn {
		return cliToneWarn
	}
	return cliToneOK
}
