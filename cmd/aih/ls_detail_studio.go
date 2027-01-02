package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/host/aihaccount"
)

// ls_detail_studio.go：账号池内的交互式「账号详情工作室」。
// 支持：
//   - 顶部返回与 ‹ N/M › 连续切换账号（点击或 ← / →）
//   - 真实可执行操作按钮栏（鼠标点击 + 单键快捷键）：
//       r 刷新上游实时额度 · d 设为默认账号 · e 启用/停用（二次确认）· u 用量看板 · m 模型目录 · y 复制引用 · c 复制命令
//   - 全量多池额度明细（显式区分「部分池耗尽」与「整号耗尽」，精确标注每个模型池与窗口及中文恢复时间）
//   - 账号档案、运行态、7 日真实用量曲线。

type lsDetailActionResult struct {
	msg     string
	tone    [3]int
	reload  bool
	isError bool
}

type lsDetailLineHit struct {
	lineIdx int // 相对 body[0] 的行号（应用 scrollOffset 后映射到真实屏幕行 y）
	relX    int // 相对主列起点 mainStartX 的 0-based 列偏移
	width   int
	action  string
}

// lsRenderDetailStudio 渲染完整交互式账号详情工作室，同时返回每个可点击按钮的相对行/列热区。
func lsRenderDetailStudio(
	p pickerPalette,
	m *lsScreenModel,
	a *lsAccount,
	flat []*lsAccount,
	width int,
	now time.Time,
) ([]string, []lsDetailLineHit) {
	if a == nil {
		return ofCard(p, "账号详情", []string{ofDimText(p, "未选中任何账号 · 按 Esc 返回")}, width, ofToneDim), nil
	}

	brand := ofBrandOf(a.Account.Provider)
	activity := lsAccountActivity(a, m.activities)
	sign, statusText := lsStatus(p, a, activity, m.animFrame)
	if statusText == "" {
		statusText = ofInk(p, "正常可用", ofGood)
	}
	inner := maxInt(20, width-4)
	isRemote := m.data != nil && m.data.Source != nil

	// 计算当前账号在可见列表里的位置，便于 ‹ 1/36 › 连续翻阅。
	curIdx := 0
	for i, item := range flat {
		if lsAccountKey(item) == lsAccountKey(a) {
			curIdx = i
			break
		}
	}

	var out []string
	var hits []lsDetailLineHit

	// 1. 顶部操作导航行：‹ 返回列表   ◆ Antigravity #1 · 邮箱 · 套餐 · 状态            ‹ 1/36 ›
	backChip := ofGhostChip(p, "‹ 返回列表 Esc")
	backW := ofSize(backChip)
	titlePart := ofInk(p, brand.sign, brand.color) + " " + ofHeroInk(p, fmt.Sprintf("%s #%d", brand.name, a.Account.CLIAccountID))
	if a.PlanLabel != "" {
		titlePart += " " + ofPill(p, a.PlanLabel, ofDeep)
	}
	if a.Account.IsDefault {
		titlePart += " " + ofPill(p, "★ 默认", ofGood)
	}

	stepLeft := ""
	stepRight := ""
	stepMid := ""
	if len(flat) > 1 {
		stepLeft = ofGhostChip(p, "‹")
		stepMid = ofDimText(p, fmt.Sprintf(" %d/%d ", curIdx+1, len(flat)))
		stepRight = ofGhostChip(p, "›")
	}
	stepper := stepLeft + stepMid + stepRight
	stepperW := ofSize(stepper)

	topLeft := backChip + "  " + titlePart
	topLine := ofEnds(topLeft, stepper, width)
	hits = append(hits, lsDetailLineHit{lineIdx: len(out), relX: 0, width: backW, action: "detail-back"})
	if stepperW > 0 {
		sx := maxInt(0, width-stepperW)
		lw := ofSize(stepLeft)
		mw := ofSize(stepMid)
		rw := ofSize(stepRight)
		hits = append(hits,
			lsDetailLineHit{lineIdx: len(out), relX: sx, width: lw, action: "detail-prev"},
			lsDetailLineHit{lineIdx: len(out), relX: sx + lw + mw, width: rw, action: "detail-next"},
		)
	}
	out = append(out, topLine, "")

	// 2. 快捷可执行操作按钮栏（单行或自动折两行，全部可点击 + 单键响应）
	type actionBtn struct {
		label  string
		action string
		tone   [3]int
		solid  bool
		muted  bool
	}
	refreshLabel := "r 刷新实时额度"
	if m.detailBusy && m.detailBusyLabel != "" {
		refreshLabel = ofSpinnerGlyph(m.animFrame) + " " + m.detailBusyLabel
	}
	defaultLabel := "d 设为默认"
	defaultMuted := isRemote || a.Account.IsDefault
	if a.Account.IsDefault {
		defaultLabel = "★ 已是默认"
	} else if isRemote {
		defaultLabel = "d 默认(远端只读)"
	}
	toggleLabel := "e 停用账号"
	toggleTone := ofWarn
	if !a.Account.Enabled {
		toggleLabel = "e 启用账号"
		toggleTone = ofGood
	}
	if m.detailConfirmAction == "toggle" && now.Before(m.detailConfirmUntil) {
		if a.Account.Enabled {
			toggleLabel = "⚠ 再按 e 确认停用"
			toggleTone = ofBad
		} else {
			toggleLabel = "✓ 再按 e 确认启用"
			toggleTone = ofGood
		}
	}
	if isRemote {
		toggleLabel = "e 启停(远端只读)"
	}

	btns := []actionBtn{
		{label: refreshLabel, action: "detail-refresh-usage", tone: ofPink, solid: true},
		{label: defaultLabel, action: "detail-set-default", tone: ofGood, muted: defaultMuted},
		{label: toggleLabel, action: "detail-toggle-enabled", tone: toggleTone, muted: isRemote},
		{label: "u 用量看板", action: "detail-open-usage", tone: ofDeep},
		{label: "m 模型目录", action: "detail-open-models", tone: ofDeep},
		{label: "y 复制引用", action: "detail-copy-ref", tone: ofDim},
		{label: "c 复制命令", action: "detail-copy-cmd", tone: ofDim},
	}

	// 把按钮排进卡片内行，记录每颗按钮精确相对坐标（卡片左边占 2 列："│ "）
	var btnRows []string
	var btnRowHits [][]lsDetailLineHit
	curRow := ""
	curW := 0
	var curHits []lsDetailLineHit
	for _, b := range btns {
		var chip string
		switch {
		case b.solid:
			chip = ofSolidChip(p, b.label, b.tone)
		case b.muted:
			chip = ofGhostChip(p, b.label)
		default:
			chip = ofPill(p, b.label, b.tone)
		}
		cw := ofSize(chip)
		gap := 0
		if curW > 0 {
			gap = 2
		}
		if curW > 0 && curW+gap+cw > inner {
			btnRows = append(btnRows, curRow)
			btnRowHits = append(btnRowHits, curHits)
			curRow, curW, curHits = "", 0, nil
			gap = 0
		}
		if gap > 0 {
			curRow += "  "
			curW += 2
		}
		curHits = append(curHits, lsDetailLineHit{relX: 2 + curW, width: cw, action: b.action})
		curRow += chip
		curW += cw
	}
	if curW > 0 {
		btnRows = append(btnRows, curRow)
		btnRowHits = append(btnRowHits, curHits)
	}
	if m.detailConfirmAction == "toggle" && now.Before(m.detailConfirmUntil) {
		verb := "停用"
		if !a.Account.Enabled {
			verb = "启用"
		}
		btnRows = append(btnRows, ofInk(p, fmt.Sprintf("⚠ 二次确认：请再按 e 或再次点击按钮以%s %s #%d（5 秒内有效，Esc 取消）", verb, brand.name, a.Account.CLIAccountID), ofWarn))
	}

	actCardStart := len(out)
	actCardMeta := "点击按钮或按首字母键即时执行"
	if isRemote {
		actCardMeta = "远端只读 · 仅开放刷新 / 跳转 / 复制"
	}
	out = append(out, ofCardMeta(p, "可执行操作", actCardMeta, btnRows, width, ofTonePink)...)
	for rowIdx, rowHits := range btnRowHits {
		for _, h := range rowHits {
			h.lineIdx = actCardStart + 1 + rowIdx
			hits = append(hits, h)
		}
	}

	// 3. 多池额度与窗口明细卡片（严谨区分部分池耗尽与整号耗尽）
	quotas := lsStructuredQuotas(a)
	if len(quotas) > 0 {
		out = append(out, "")
		var depletedNames []string
		availCount := 0
		for _, q := range quotas {
			if truncateLSPercent(q.remaining) == 0 {
				depletedNames = append(depletedNames, lsCompactQuotaName(q.label))
			} else {
				availCount++
			}
		}

		qLines := make([]string, 0, len(quotas)*3+2)
		if len(depletedNames) > 0 && availCount > 0 {
			summary := fmt.Sprintf("部分池已耗尽（%s），其余 %d 个窗口仍可正常路由", strings.Join(depletedNames, " · "), availCount)
			qLines = append(qLines, ofInk(p, "◐ ", ofWarn)+ofInk(p, ofCut(summary, maxInt(12, inner-2)), ofText), "")
		} else if len(depletedNames) > 0 && availCount == 0 {
			qLines = append(qLines, ofInk(p, "✕ ", ofBad)+ofInk(p, "全部额度窗口均已耗尽，等待恢复或切换其他账号", ofText), "")
		}

		for i, q := range quotas {
			if i > 0 {
				qLines = append(qLines, "")
			}
			pct := truncateLSPercent(q.remaining)
			dot := ofInk(p, "●", ofGood)
			if pct == 0 {
				dot = ofInk(p, "✕", ofBad)
			} else if pct <= 20 {
				dot = ofInk(p, "◐", ofWarn)
			}
			resetStr := ""
			if q.resetAtMS > 0 {
				resetStr = ofDimText(p, quotaResetText("", time.UnixMilli(q.resetAtMS), now))
			}
			left := dot + " " + ofPercent(p, q.remaining) + "  " + ofBold(p, q.label)
			qLines = append(qLines, ofEnds(left, resetStr, inner))
			from, to := ofHeat(q.remaining, a.Account.Provider)
			qLines = append(qLines, "  "+ofMeter(p, q.remaining, maxInt(10, inner-2), from, to))
		}

		// 若快照含细粒度单模型余量，附紧凑双列参考
		doc := parseLSUsageDocument(a.Account.Snapshot)
		if len(doc.Models) > 0 {
			var mItems []string
			for _, dm := range doc.Models {
				if dm.RemainingPct == nil {
					continue
				}
				mName := strings.TrimSpace(dm.DisplayName)
				if mName == "" {
					mName = strings.TrimSpace(dm.Model)
				}
				if mName == "" {
					continue
				}
				pct := truncateLSPercent(*dm.RemainingPct)
				col := ofGood
				if pct == 0 {
					col = ofBad
				} else if pct <= 20 {
					col = ofWarn
				}
				mItems = append(mItems, ofInk(p, fmt.Sprintf("%3d%%", pct), col)+" "+ofDimText(p, mName))
			}
			if len(mItems) > 0 {
				qLines = append(qLines, "", ofDimText(p, fmt.Sprintf("模型级细项（%d）", len(mItems))))
				colW := (inner - 2) / 2
				for i := 0; i < len(mItems); i += 2 {
					if i+1 < len(mItems) && inner >= 56 {
						qLines = append(qLines, ofPad(ofCut(mItems[i], colW), colW)+"  "+ofCut(mItems[i+1], colW))
					} else {
						qLines = append(qLines, ofCut(mItems[i], inner))
					}
				}
			}
		}

		cardTone := ofToneDim
		if len(depletedNames) > 0 {
			cardTone = ofToneWarn
		}
		out = append(out, ofCardMeta(p, "额度池与窗口明细", fmt.Sprintf("%d 个窗口", len(quotas)), qLines, width, cardTone)...)
	}

	// 4. 账号档案与运行态卡片（双列对齐，信息完整）
	out = append(out, "")
	type kvPair struct{ k, v string }
	pairs := []kvPair{
		{"当前状态", sign + " " + statusText},
		{"账号身份", lsIdentityText(p, a, 0)},
	}
	if a.Account.Email != "" && a.Account.Email != lsPlainIdentity(a) {
		pairs = append(pairs, kvPair{"绑定邮箱", ofInk(p, a.Account.Email, ofText)})
	}
	if a.PlanLabel != "" {
		pairs = append(pairs, kvPair{"订阅套餐", ofBold(p, a.PlanLabel)})
	}
	if a.Account.Enabled {
		pairs = append(pairs, kvPair{"启停状态", ofInk(p, "● 已启用", ofGood)})
	} else {
		pairs = append(pairs, kvPair{"启停状态", ofInk(p, "○ 已停用", ofWarn)})
	}
	if a.Account.IsDefault {
		pairs = append(pairs, kvPair{"默认路由", ofInk(p, "★ Provider 默认账号", ofGood)})
	} else {
		pairs = append(pairs, kvPair{"默认路由", ofDimText(p, "池内普通账号（按 d 设为默认）")})
	}
	if a.Account.AccountRef != "" {
		pairs = append(pairs, kvPair{"AccountRef", ofDimText(p, a.Account.AccountRef)})
	}
	if a.Account.Snapshot != nil && a.Account.Snapshot.CapturedAtMS > 0 {
		ts := time.UnixMilli(a.Account.Snapshot.CapturedAtMS)
		pairs = append(pairs, kvPair{"额度快照", ofDimText(p, ofExactChineseTime(ts, now)+" ("+ofRelativeAgeCN(ts, now)+")")})
	}
	if activity.InFlight > 0 {
		pairs = append(pairs, kvPair{"实时请求", ofInk(p, fmt.Sprintf("● %d 个进行中", activity.InFlight), ofPink)})
	}
	if isRemote {
		pairs = append(pairs, kvPair{"来源节点", ofInk(p, m.data.Source.Name, ofPink)+" "+ofDimText(p, "(只读)")})
	} else {
		pairs = append(pairs, kvPair{"来源节点", ofDimText(p, "本机网关数据库")})
	}
	if a.APIKeyMode {
		modeStr := "API Key"
		if a.BaseURL != "" {
			modeStr += " · " + a.BaseURL
		}
		pairs = append(pairs, kvPair{"认证模式", ofDimText(p, modeStr)})
		if a.MaskedKey != "" {
			pairs = append(pairs, kvPair{"密钥摘要", ofDimText(p, a.MaskedKey)})
		}
	}
	if len(a.Throttle) > 0 {
		pairs = append(pairs, kvPair{"限流明细", ofInk(p, strings.Join(a.Throttle, " · "), ofWarn)})
	}
	if len(a.ClientBindings) > 0 {
		bindNames := make([]string, 0, len(a.ClientBindings))
		for _, b := range a.ClientBindings {
			bindNames = append(bindNames, fmt.Sprintf("%s #%d", ofBrandOf(b.Provider).name, b.CLIAccountID))
		}
		pairs = append(pairs, kvPair{"关联绑定", ofDimText(p, strings.Join(bindNames, " · "))})
	}

	profileLines := make([]string, 0, len(pairs))
	renderKV := func(pair kvPair, colW int) string {
		const kw = 11
		return ofPad(ofDimText(p, pair.k), kw) + ofCut(pair.v, maxInt(6, colW-kw))
	}
	if inner >= 78 {
		colW := (inner - 3) / 2
		for i := 0; i < len(pairs); i += 2 {
			if i+1 < len(pairs) {
				profileLines = append(profileLines, ofPad(renderKV(pairs[i], colW), colW)+"   "+renderKV(pairs[i+1], colW))
			} else {
				profileLines = append(profileLines, renderKV(pairs[i], inner))
			}
		}
	} else {
		for _, pair := range pairs {
			profileLines = append(profileLines, renderKV(pair, inner))
		}
	}
	out = append(out, ofCardMeta(p, "账号档案与运行态", brand.name, profileLines, width, ofToneDim)...)

	// 5. 近 7 天本机用量卡片
	if u, ok := lsLookupAccountUsage(a, m.usageByAccount); ok && u.TotalTokens > 0 {
		out = append(out, "")
		uLines := []string{
			ofEnds(
				ofBold(p, formatTokenCount(u.FreshTotal))+" "+ofDimText(p, "新 tokens")+" · "+ofDimText(p, formatTokenCount(u.CacheTotal)+" 缓存"),
				ofDimText(p, fmt.Sprintf("%d 次调用 · %s", u.Calls, formatUsageCost(u.CostUSD))),
				inner,
			),
			"",
		}
		uLines = append(uLines, ofCurve(p, u.DailyTotal, inner, 4, brand.from, brand.to, 1.0, 0)...)
		out = append(out, ofCardMeta(p, "近 7 天本机用量", "今日 "+formatTokenCount(u.TodayTotal), uLines, width, ofToneDim)...)
	}

	return out, hits
}

// lsExecuteDetailManagementAction 在后台通过 Go 管理 API 执行真实账号操作（刷新额度 / 设默认 / 启停）。
func lsExecuteDetailManagementAction(ctx context.Context, runtime commandRuntime, a *lsAccount, action string) lsDetailActionResult {
	if a == nil {
		return lsDetailActionResult{msg: "未选中账号", tone: ofWarn, isError: true}
	}
	ensureManagementKeyEnv()
	opCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	client, err := newAccountManagementClientWithTimeout(runtime, 25*time.Second)
	if err != nil {
		return lsDetailActionResult{msg: "管理接口不可用（需启动 aih server）", tone: ofWarn, isError: true}
	}

	var ref accountcore.AccountRef
	if strings.TrimSpace(a.Account.AccountRef) != "" {
		ref, err = accountcore.ParseAccountRef(a.Account.AccountRef)
	} else {
		ref, err = resolveManagementAccountRef(opCtx, client, aihaccount.AccountTarget{
			ProviderID:   a.Account.Provider,
			CLIAccountID: a.Account.CLIAccountID,
		})
	}
	if err != nil {
		return lsDetailActionResult{msg: "解析账号标识失败：" + lsCleanLine(err.Error()), tone: ofBad, isError: true}
	}

	brand := ofBrandOf(a.Account.Provider).name
	tag := fmt.Sprintf("%s #%d", brand, a.Account.CLIAccountID)

	switch action {
	case "detail-refresh-usage":
		if _, err := client.RefreshUsage(opCtx, ref); err != nil {
			return lsDetailActionResult{msg: tag + " 额度刷新失败：" + lsCleanLine(err.Error()), tone: ofWarn, isError: true}
		}
		return lsDetailActionResult{msg: "✓ " + tag + " 上游实时额度已刷新", tone: ofGood, reload: true}
	case "detail-set-default":
		if _, err := client.SetProviderDefault(opCtx, a.Account.Provider, ref); err != nil {
			return lsDetailActionResult{msg: "设为默认失败：" + lsCleanLine(err.Error()), tone: ofBad, isError: true}
		}
		return lsDetailActionResult{msg: "★ 已将 " + tag + " 设为 " + brand + " 默认账号", tone: ofGood, reload: true}
	case "detail-toggle-enabled":
		nextEnabled := !a.Account.Enabled
		if _, err := client.SetEnabled(opCtx, ref, nextEnabled); err != nil {
			return lsDetailActionResult{msg: "更新启停状态失败：" + lsCleanLine(err.Error()), tone: ofBad, isError: true}
		}
		if nextEnabled {
			return lsDetailActionResult{msg: "● 已启用 " + tag, tone: ofGood, reload: true}
		}
		return lsDetailActionResult{msg: "○ 已停用 " + tag, tone: ofWarn, reload: true}
	default:
		return lsDetailActionResult{msg: "未知操作", tone: ofWarn, isError: true}
	}
}

func lsDetailCopyCommand(a *lsAccount) string {
	if a == nil {
		return ""
	}
	return fmt.Sprintf("aih account usage refresh %s:%d", a.Account.Provider, a.Account.CLIAccountID)
}

func lsDetailCopyRef(a *lsAccount) string {
	if a == nil {
		return ""
	}
	if strings.TrimSpace(a.Account.AccountRef) != "" {
		return a.Account.AccountRef
	}
	return a.Account.Provider + " " + strconv.FormatInt(a.Account.CLIAccountID, 10)
}
