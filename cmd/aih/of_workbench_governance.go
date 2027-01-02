package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/serverconfig"
	coreclientkeys "github.com/madou1217/ai_home/core/clientkeys"
	failurecontract "github.com/madou1217/ai_home/contracts/upstream-failure"
)

// of_workbench_governance.go：`aih client-keys list`、`aih failure-policy list`
// 与 `aih server config [show|list]` 的 OpenFactory × 宋瓷全屏交互工作台。

func runClientKeysWorkbench(ctx context.Context, runtime commandRuntime, keys []coreclientkeys.Key) (bool, error) {
	if !canRunOFWorkbench(runtime) {
		return false, nil
	}
	now := time.Now()
	activeCnt, limitedCnt := 0, 0
	items := make([]ofWorkbenchItem, 0, len(keys))
	blocks := make([]ofTone, 0, len(keys))

	for _, k := range keys {
		key := k
		active := key.Active()
		icon, iconRGB := "○", ofDim
		badge, badgeRGB := "已停用", ofDim
		cat := "disabled"
		tone := ofToneDim
		if active {
			activeCnt++
			icon, iconRGB = "●", ofGood
			badge, badgeRGB = "启用中", ofGood
			cat = "active"
			tone = ofToneGood
		}
		if key.Limits.MaxConcurrency > 0 || key.Limits.RPMLimit > 0 || key.Limits.TPMLimit > 0 || key.Limits.DailyTokenLimit > 0 {
			limitedCnt++
		}
		blocks = append(blocks, tone)
		lastUsed := "尚未使用"
		if key.LastUsedAtMS > 0 {
			lastUsed = formatChineseDayPeriodClock(time.UnixMilli(key.LastUsedAtMS), now)
		}
		created := "—"
		if key.CreatedAtMS > 0 {
			created = time.UnixMilli(key.CreatedAtMS).In(now.Location()).Format("2006-01-02 15:04")
		}
		name := strings.TrimSpace(key.Name)
		if name == "" {
			name = key.ID
		}
		items = append(items, ofWorkbenchItem{
			ID:         key.ID,
			Icon:       icon,
			IconRGB:    iconRGB,
			Title:      name,
			Subtitle:   key.Prefix + " · " + key.ID + " · " + lastUsed,
			Badge:      badge,
			BadgeRGB:   badgeRGB,
			Category:   cat,
			SearchText: key.ID + " " + name + " " + key.Prefix,
			CopyText:   key.ID,
			Tone:       tone,
			Detail: func(p pickerPalette, w int) []string {
				return []string{
					ofInk(p, icon, iconRGB) + " " + ofBold(p, ofCut(name, w-3)),
					ofDimText(p, key.ID),
					"",
					ofEnds(ofDimText(p, "前缀"), ofInk(p, key.Prefix, ofPink), w),
					ofEnds(ofDimText(p, "状态"), ofInk(p, badge, badgeRGB), w),
					ofEnds(ofDimText(p, "创建时间"), created, w),
					ofEnds(ofDimText(p, "最后使用"), lastUsed, w),
					"",
					ofDimText(p, "限流配额"),
					ofEnds("  最大并发", fmt.Sprint(key.Limits.MaxConcurrency), w),
					ofEnds("  RPM / TPM", fmt.Sprintf("%d / %d", key.Limits.RPMLimit, key.Limits.TPMLimit), w),
					ofEnds("  日 Token 上限", fmt.Sprint(key.Limits.DailyTokenLimit), w),
					"",
					ofDimText(p, "常用运维命令"),
					ofInk(p, ofCut("aih client-keys show "+key.ID, w), ofPink),
					ofDimText(p, ofCut("aih client-keys rotate "+key.ID, w)),
				}
			},
		})
	}

	spec := &ofWorkbenchSpec{
		PageName:     "客户端密钥",
		WindowTitle:  "aih · 客户端 API Key 保险库",
		Heading:      "网关客户端密钥 · Client Keys",
		Subtitle:     "管理外部客户端访问本地网关的凭据与限额（明文仅创建/轮换时展示一次）",
		StatusBlocks: blocks,
		TopStats: []ofStat{
			{dot: ofGood, words: fmt.Sprintf("%d 启用", activeCnt)},
			{dot: ofPink, words: fmt.Sprintf("%d 总数", len(keys))},
		},
		Tiles: []ofTileSpec{
			{Title: "密钥总数", Value: fmt.Sprint(len(keys)), Sub: ofDimText(newPickerPalette(), "本机网关签发"), ValueRGB: ofPink, HasColor: true},
			{Title: "已启用", Value: fmt.Sprint(activeCnt), Sub: ofDimText(newPickerPalette(), "可鉴权请求"), ValueRGB: ofGood, HasColor: true},
			{Title: "含限额规则", Value: fmt.Sprint(limitedCnt), Sub: ofDimText(newPickerPalette(), "并发 / RPM / TPM"), ValueRGB: ofDeep, HasColor: true},
			{Title: "新建密钥", Value: "create", Sub: ofDimText(newPickerPalette(), "aih client-keys create"), ValueRGB: [3]int{120, 180, 255}, HasColor: true},
		},
		Tabs: []ofWorkbenchTab{
			{Key: "", Label: "全部"},
			{Key: "active", Label: "已启用"},
			{Key: "disabled", Label: "已停用"},
		},
		ListTitle:   "客户端密钥",
		DetailTitle: "密钥详情与配额",
		EmptyText:   "暂无客户端密钥（可用 aih client-keys create --name <名称> 创建）",
		CopyHint:    "复制 Key ID",
		Items:       items,
	}
	return true, runOFWorkbench(ctx, runtime, spec)
}

func runFailurePolicyWorkbench(ctx context.Context, runtime commandRuntime, document *failurecontract.Document, signals []failurecontract.Signal) (bool, error) {
	if !canRunOFWorkbench(runtime) {
		return false, nil
	}
	builtinCnt, overrideCnt := 0, 0
	provSet := map[string]bool{}
	items := make([]ofWorkbenchItem, 0, len(signals))

	for _, s := range signals {
		sig := s
		policy, _ := document.Policy(sig.Semantic)
		src := failureSignalSourceText(sig)
		matcher := failureSignalMatcherText(sig)
		provSet[sig.Provider] = true
		if strings.Contains(strings.ToLower(src), "builtin") {
			builtinCnt++
		} else {
			overrideCnt++
		}

		icon, iconRGB := "●", ofDim
		cat := "other"
		tone := ofToneDim
		semLow := strings.ToLower(sig.Semantic)
		switch {
		case strings.Contains(semLow, "quota") || strings.Contains(semLow, "exhaust"):
			icon, iconRGB, cat, tone = "◐", ofWarn, "quota", ofToneWarn
		case strings.Contains(semLow, "auth") || strings.Contains(semLow, "invalid") || strings.Contains(semLow, "ban"):
			icon, iconRGB, cat, tone = "✕", ofBad, "auth", ofToneBad
		case strings.Contains(semLow, "rate") || strings.Contains(semLow, "limit") || strings.Contains(semLow, "cooldown") || strings.Contains(semLow, "overload"):
			icon, iconRGB, cat, tone = "◐", ofPink, "rate", ofTonePink
		}
		if !strings.Contains(strings.ToLower(src), "builtin") {
			cat = "custom"
		}

		provDisp := sig.Provider
		if provDisp != "all" {
			provDisp = ofBrandOf(sig.Provider).name
		} else {
			provDisp = "全局 (all)"
		}

		items = append(items, ofWorkbenchItem{
			ID:         sig.ID,
			Icon:       icon,
			IconRGB:    iconRGB,
			Title:      sig.Semantic,
			Subtitle:   provDisp + " · " + ofCut(matcher, 36),
			Badge:      policy.Action,
			BadgeRGB:   iconRGB,
			Category:   cat,
			SearchText: sig.ID + " " + sig.Provider + " " + provDisp + " " + sig.Semantic + " " + policy.Action + " " + matcher + " " + src,
			CopyText:   sig.ID,
			Tone:       tone,
			Detail: func(p pickerPalette, w int) []string {
				out := []string{
					ofInk(p, icon, iconRGB) + " " + ofBold(p, ofCut(sig.Semantic, w-3)),
					ofDimText(p, ofCut(sig.ID, w)),
					"",
					ofEnds(ofDimText(p, "适用 Provider"), provDisp, w),
					ofEnds(ofDimText(p, "触发动作"), ofInk(p, policy.Action, iconRGB), w),
					ofEnds(ofDimText(p, "规则来源"), src, w),
					ofEnds(ofDimText(p, "优先级"), fmt.Sprint(sig.Priority), w),
					"",
					ofDimText(p, "完整错误匹配模式"),
				}
				for _, line := range terminalWrap(matcher, maxInt(12, w)) {
					out = append(out, ofInk(p, line, ofText))
				}
				out = append(out, "", ofDimText(p, "模拟诊断命令"), ofInk(p, ofCut("aih failure-policy explain "+sig.Provider+" 429", w), ofPink))
				return out
			},
		})
	}

	spec := &ofWorkbenchSpec{
		PageName:    "失败策略",
		WindowTitle: "aih · 上游失败策略浏览器",
		Heading:     "上游失败语义与熔断策略 · Failure Policy",
		Subtitle:    "优先级：账号规则 > 全局覆盖 > 内置合同 · 按 / 搜索任意错误码或关键词",
		TopStats: []ofStat{
			{dot: ofPink, words: fmt.Sprintf("%d 规则", len(signals))},
			{dot: ofWarn, words: fmt.Sprintf("%d 自定义", overrideCnt)},
		},
		Tiles: []ofTileSpec{
			{Title: "规则总数", Value: fmt.Sprint(len(signals)), Sub: ofDimText(newPickerPalette(), fmt.Sprintf("覆盖 %d 范围", len(provSet))), ValueRGB: ofPink, HasColor: true},
			{Title: "内置合同", Value: fmt.Sprint(builtinCnt), Sub: ofDimText(newPickerPalette(), "默认语义映射"), ValueRGB: ofGood, HasColor: true},
			{Title: "自定义覆盖", Value: fmt.Sprint(overrideCnt), Sub: ofDimText(newPickerPalette(), "全局/账号覆盖"), ValueRGB: ofWarn, HasColor: true},
			{Title: "命中推演", Value: "explain", Sub: ofDimText(newPickerPalette(), "aih failure-policy explain"), ValueRGB: ofDeep, HasColor: true},
		},
		Tabs: []ofWorkbenchTab{
			{Key: "", Label: "全部"},
			{Key: "quota", Label: "额度耗尽"},
			{Key: "rate", Label: "限流过载"},
			{Key: "auth", Label: "认证异常"},
			{Key: "custom", Label: "自定义"},
		},
		ListTitle:   "策略规则",
		DetailTitle: "匹配模式与动作",
		EmptyText:   "暂无匹配的失败策略规则",
		CopyHint:    "复制规则 ID",
		Items:       items,
	}
	return true, runOFWorkbench(ctx, runtime, spec)
}

func runServerConfigWorkbench(ctx context.Context, runtime commandRuntime, values map[string]any, filter string, showSecrets bool) (bool, error) {
	if !canRunOFWorkbench(runtime) {
		return false, nil
	}
	keys := sortedKeys(values)
	netCnt, secCnt, upCnt := 0, 0, 0
	items := make([]ofWorkbenchItem, 0, len(keys))

	for _, k := range keys {
		key := k
		if filter != "" && !strings.Contains(strings.ToLower(key), strings.ToLower(filter)) {
			continue
		}
		lk := strings.ToLower(key)
		cat, catLabel := "other", "其他"
		icon, iconRGB := "·", ofDim
		switch {
		case strings.Contains(lk, "host") || strings.Contains(lk, "port") || strings.Contains(lk, "network") || strings.Contains(lk, "listen") || (strings.Contains(lk, "url") && !strings.Contains(lk, "proxy")):
			cat, catLabel = "network", "网络与监听"
			icon, iconRGB = "◈", ofPink
			netCnt++
		case strings.Contains(lk, "key") || strings.Contains(lk, "secret") || strings.Contains(lk, "auth") || strings.Contains(lk, "token"):
			cat, catLabel = "security", "安全与密钥"
			icon, iconRGB = "◆", ofWarn
			secCnt++
		case strings.Contains(lk, "proxy") || strings.Contains(lk, "retry") || strings.Contains(lk, "backoff") || strings.Contains(lk, "timeout") || strings.Contains(lk, "upstream") || strings.Contains(lk, "concurrency") || strings.Contains(lk, "limit"):
			cat, catLabel = "upstream", "并发与上游"
			icon, iconRGB = "●", ofDeep
			upCnt++
		}

		rawVal := values[key]
		compact := strings.TrimSpace(formatConfigValue(rawVal))
		displayCompact := compact
		if displayCompact == "" {
			if cat == "security" && !showSecrets {
				displayCompact = "(已脱敏)"
			} else {
				displayCompact = "(空)"
			}
		}
		badgeRGB := ofDim
		switch displayCompact {
		case "true":
			badgeRGB = ofGood
		case "false", "(empty)", "(not set)", "-", "(空)", "(已脱敏)":
			badgeRGB = ofDim
		default:
			badgeRGB = ofText
		}
		prettyVal := displayCompact
		if b, err := json.MarshalIndent(rawVal, "", "  "); err == nil && (strings.HasPrefix(string(b), "{") || strings.HasPrefix(string(b), "[")) {
			prettyVal = string(b)
		}
		legacy := ""
		if field := serverconfig.FieldByKey(key); field != nil && field.LegacyReason != "" {
			legacy = field.LegacyReason
		}

		items = append(items, ofWorkbenchItem{
			ID:         key,
			Icon:       icon,
			IconRGB:    iconRGB,
			Title:      key,
			Subtitle:   catLabel + " · " + ofCut(displayCompact, 38),
			Badge:      ofCut(displayCompact, 18),
			BadgeRGB:   badgeRGB,
			Category:   cat,
			SearchText: key + " " + catLabel + " " + compact,
			CopyText:   fmt.Sprintf("aih server config get %s", key),
			Tone:       ofToneDim,
			Detail: func(p pickerPalette, w int) []string {
				out := []string{
					ofInk(p, icon, iconRGB) + " " + ofBold(p, ofCut(key, w-3)),
					ofDimText(p, "分组 · "+catLabel),
				}
				if legacy != "" {
					out = append(out, ofInk(p, "⚠ 旧字段："+ofCut(legacy, w-8), ofWarn))
				}
				out = append(out, "", ofDimText(p, "当前生效值"))
				for _, pl := range strings.Split(prettyVal, "\n") {
					for _, wl := range terminalWrap(pl, maxInt(12, w)) {
						out = append(out, ofInk(p, wl, ofText))
					}
				}
				out = append(out,
					"",
					ofDimText(p, "读取 / 修改命令（y 复制）"),
					ofInk(p, ofCut("aih server config get "+key, w), ofPink),
					ofDimText(p, ofCut("aih server config set "+key+" <value>", w)),
				)
				return out
			},
		})
	}

	sub := "本机网关运行时参数（serverconfig 真源）· 按 / 搜索任意配置项"
	if showSecrets {
		sub = "⚠ 已开启明文密钥展示 · " + sub
	}
	spec := &ofWorkbenchSpec{
		PageName:    "Server 配置",
		WindowTitle: "aih · Server 配置浏览器",
		Heading:     "网关运行时配置 · Server Config",
		Subtitle:    sub,
		TopStats: []ofStat{
			{dot: ofPink, words: fmt.Sprintf("%d 项", len(items))},
			{dot: ofGood, words: "只读浏览"},
		},
		Tiles: []ofTileSpec{
			{Title: "配置总数", Value: fmt.Sprint(len(items)), Sub: ofDimText(newPickerPalette(), "serverconfig 真源"), ValueRGB: ofPink, HasColor: true},
			{Title: "网络监听", Value: fmt.Sprint(netCnt), Sub: ofDimText(newPickerPalette(), "端口与地址"), ValueRGB: ofGood, HasColor: true},
			{Title: "并发上游", Value: fmt.Sprint(upCnt), Sub: ofDimText(newPickerPalette(), "重试/代理/并发"), ValueRGB: ofDeep, HasColor: true},
			{Title: "安全密钥", Value: fmt.Sprint(secCnt), Sub: ofDimText(newPickerPalette(), "API/管理密钥"), ValueRGB: ofWarn, HasColor: true},
		},
		Tabs: []ofWorkbenchTab{
			{Key: "", Label: "全部"},
			{Key: "network", Label: "网络"},
			{Key: "upstream", Label: "并发与上游"},
			{Key: "security", Label: "安全"},
			{Key: "other", Label: "其他"},
		},
		ListTitle:   "配置项",
		DetailTitle: "配置值与命令",
		EmptyText:   "没有匹配的配置项",
		CopyHint:    "复制查询命令",
		Items:       items,
	}
	return true, runOFWorkbench(ctx, runtime, spec)
}
