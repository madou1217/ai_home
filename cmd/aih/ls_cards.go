package main

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	agyusage "github.com/madou1217/ai_home/internal/adapters/agy/usage"
)

// ls_cards.go：OpenFactory（AgentlyLabs/OpenFactory src/account-cards.mjs）风格的账号双栏卡片网格与详情抽屉。
// 每张卡片展示：厂商图标 + 名称 + 套餐/实时状态、7 日真实用量平滑 Braille 曲线、
// 全宽渐变细线额度条与统一 ↻ 重置时间；选中态高亮完整圆角边框（严禁左侧粗竖条）。

type lsCardHit struct {
	x, y, width, height int
	key                 string
}

type lsQuotaRow struct {
	label     string
	remaining float64
	resetAtMS int64
}

func lsAccountKey(a *lsAccount) string {
	if a == nil {
		return ""
	}
	if strings.TrimSpace(a.Account.AccountRef) != "" {
		return a.Account.Provider + ":" + a.Account.AccountRef
	}
	return fmt.Sprintf("%s:#%d", a.Account.Provider, a.Account.CLIAccountID)
}

// lsStructuredQuotas 提取账号所有真实额度窗口（含对应重置时间戳，缺失时不伪造）。
func lsStructuredQuotas(a *lsAccount) []lsQuotaRow {
	if a == nil || a.APIKeyMode || !a.Configured {
		return nil
	}
	var out []lsQuotaRow
	seen := make(map[string]bool)
	add := func(label string, remaining float64, resetAtMS int64) {
		label = lsCleanLine(label)
		if label == "" {
			label = "quota"
		}
		key := strings.ToLower(label)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, lsQuotaRow{
			label:     label,
			remaining: clampFloat(remaining, 0, 100),
			resetAtMS: resetAtMS,
		})
	}

	doc := parseLSUsageDocument(a.Account.Snapshot)
	for _, group := range doc.QuotaGroups {
		for _, bucket := range group.Buckets {
			if bucket.RemainingPct == nil {
				continue
			}
			win := humanizeLSWindow(bucket.Window, 0)
			label := win
			if strings.TrimSpace(group.Key) != "" && len(doc.QuotaGroups) > 1 {
				label = group.Key + " " + win
			}
			add(label, *bucket.RemainingPct, lsResetAtMS(bucket.ResetAtMS))
		}
	}
	if a.Account.Provider == "agy" && len(out) == 0 && a.Account.Snapshot != nil {
		for _, obs := range agyusage.BuildQuotaObservations(a.Account.Snapshot.Payload, a.Account.Snapshot.CapturedAtMS) {
			if obs.RemainingPct == nil {
				continue
			}
			label := strings.TrimPrefix(obs.QuotaKey, "rate_limit:")
			if strings.HasPrefix(label, "gemini_") {
				label = "Gemini"
			} else if strings.HasPrefix(label, "claude_gpt_") {
				label = "Claude & GPT"
			} else {
				continue
			}
			win := "5h"
			if obs.WindowMinutes > 360 {
				win = "week"
			}
			add(label+" "+win, *obs.RemainingPct, obs.ExpectedResetAtMS)
		}
	}
	if len(out) == 0 {
		for _, entry := range a.Account.Usage {
			if entry.RemainingBPS == nil {
				continue
			}
			label := humanizeLSWindow(entry.Bucket, int(entry.WindowSeconds/60))
			add(label, float64(*entry.RemainingBPS)/100.0, entry.ResetAtMS)
		}
	}
	if len(out) == 0 {
		for _, entry := range doc.Entries {
			if entry.RemainingPct == nil {
				continue
			}
			add(humanizeLSWindow(entry.Window, entry.WindowMinutes), *entry.RemainingPct, lsResetAtMS(entry.ResetAtMS))
		}
	}
	if len(out) == 0 {
		w := lsWindowsOf(a)
		if w.short != nil {
			add("5h", *w.short, 0)
		}
		if w.long != nil {
			add("week", *w.long, 0)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].remaining != out[j].remaining {
			return out[i].remaining < out[j].remaining
		}
		return false
	})
	return out
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func lsLookupAccountUsage(a *lsAccount, byAccount map[string]ofAccountUsageSeries) (ofAccountUsageSeries, bool) {
	if a == nil || len(byAccount) == 0 {
		return ofAccountUsageSeries{}, false
	}
	ref := strings.TrimSpace(a.Account.AccountRef)
	if ref == "" {
		return ofAccountUsageSeries{}, false
	}
	if s, ok := byAccount[strings.ToLower(strings.TrimSpace(a.Account.Provider))+":"+ref]; ok {
		return s, true
	}
	if s, ok := byAccount[ref]; ok {
		return s, true
	}
	return ofAccountUsageSeries{}, false
}

// lsAccountCardSpec 构造 OpenFactory「Accounts」风格单张账号卡片。
func lsAccountCardSpec(
	p pickerPalette,
	a *lsAccount,
	activity lsActivity,
	usageSeries *ofAccountUsageSeries,
	selected, remote bool,
	rotation, frame int,
	grow float64,
	now time.Time,
) ofCardSpec {
	brand := ofBrandOf(a.Account.Provider)
	sign, statusText := lsStatus(p, a, activity, frame)
	bucket := lsStatusBucket(a, activity)
	tone := ofToneDim
	switch bucket {
	case "error":
		tone = ofToneBad
	case "throttled":
		tone = ofToneWarn
	}

	return ofCardSpec{
		Selected: selected,
		Tone:     tone,
		Lines: func(w int) []string {
			// 第 1 行：宋瓷厂商印章 + 名称 + #ID  ...  右侧状态 / 套餐
			idText := ofDimText(p, "#"+strconv.FormatInt(a.Account.CLIAccountID, 10))
			leftHead := sign + " " + ofBrandBadge(p, a.Account.Provider) + " " + ofBold(p, brand.name) + " " + idText
			rightHead := statusText
			if rightHead == "" {
				if a.PlanLabel != "" {
					rightHead = ofDimText(p, lsCleanLine(a.PlanLabel))
				} else if a.APIKeyMode {
					rightHead = ofDimText(p, "API")
				}
			} else if a.PlanLabel != "" && !strings.Contains(stripANSI(rightHead), a.PlanLabel) {
				planStr := ofDimText(p, lsCleanLine(a.PlanLabel))
				if ofSize(leftHead)+ofSize(planStr)+ofSize(rightHead)+5 <= w {
					rightHead = planStr + " · " + rightHead
				}
			}
			rows := []string{ofEnds(leftHead, rightHead, w)}

			// 第 2 行：身份 / 邮箱 / Endpoint
			ident := lsIdentityText(p, a, rotation)
			rows = append(rows, ofCut("  "+ident, w))

			// 第 3–6 行：7 日真实用量平滑 Braille 波形 + 真实摘要（无数据时不造假曲线）
			if usageSeries != nil && usageSeries.TotalTokens > 0 && len(usageSeries.DailyTotal) > 0 {
				curveRows := ofCurve(p, usageSeries.DailyTotal, w, 3, brand.from, brand.to, grow, 0)
				rows = append(rows, curveRows...)
				summary := fmt.Sprintf("7天 %s tokens", formatTokenCount(usageSeries.TotalTokens))
				if usageSeries.TodayTotal > 0 {
					summary += " · 今日 " + formatTokenCount(usageSeries.TodayTotal)
				}
				if usageSeries.CostUSD >= 0.01 && w >= 44 {
					summary += " · " + formatUsageCost(usageSeries.CostUSD)
				}
				rows = append(rows, ofDimText(p, ofCut(summary, w)))
			} else {
				rows = append(rows, ofRaw(p, strings.Repeat("·", w), ofLineRGB(p)))
				switch {
				case a.APIKeyMode:
					note := "API Key 模式"
					if a.MaskedKey != "" {
						note += " · " + a.MaskedKey
					}
					rows = append(rows, ofDimText(p, ofCut(note, w)))
				case !a.Configured:
					rows = append(rows, ofDimText(p, "登录后查询额度与使用记录"))
				case remote:
					rows = append(rows, ofDimText(p, "远端 Server 只读快照"))
				default:
					rows = append(rows, ofDimText(p, "近 7 天暂无本机用量记录"))
				}
			}

			// 额度进度条（最多展示 2 个核心窗口；完整分组在 Enter 详情中查看）
			quotas := lsStructuredQuotas(a)
			if len(quotas) > 0 {
				shown := quotas
				if len(shown) > 2 {
					shown = shown[:2]
				}
				for _, q := range shown {
					resetStr := ""
					if q.resetAtMS > 0 {
						resetStr = ofDimText(p, quotaResetText("", time.UnixMilli(q.resetAtMS), now))
					}
					leftQ := ofPercent(p, q.remaining) + " " + ofDimText(p, q.label)
					rows = append(rows, ofEnds(leftQ, resetStr, w))
					from, to := ofHeat(q.remaining, a.Account.Provider)
					rows = append(rows, ofMeter(p, q.remaining*grow, w, from, to))
				}
				if len(quotas) > 2 {
					rows = append(rows, ofDimText(p, fmt.Sprintf("+%d 个额度窗口 · Enter 查看详情", len(quotas)-2)))
				}
			} else if !a.APIKeyMode && a.Configured {
				rows = append(rows, ofDimText(p, "暂无上报额度窗口"))
			}

			return rows
		},
	}
}

type lsCardRowBlock struct {
	lines []string
	keys  []string
}

// lsRenderAccountCardsPaged 把账号卡片按「完整卡片行」装入整页，确保每一页里的每一张卡片
// 均从上边框到下边框 100% 完整显示，绝不在顶部或底部腰斩卡片。
func lsRenderAccountCardsPaged(
	p pickerPalette,
	m *lsScreenModel,
	accounts []*lsAccount,
	width, room int,
	grow float64,
	now time.Time,
) (pageLines []string, cardRanges map[string][2]int, cols int, pageKeys [][]string, activePage int) {
	cardRanges = make(map[string][2]int, len(accounts))
	if len(accounts) == 0 {
		msg := "当前范围暂无账号"
		if strings.TrimSpace(m.query) != "" {
			msg = "没有匹配「" + truncateDisplay(m.query, 28) + "」的账号，Esc 清空筛选"
		}
		return ofCard(p, "", []string{ofDimText(p, msg)}, width, ofToneDim), cardRanges, 1, nil, 0
	}

	cols = 1
	if width >= ofGridMinTwoCols && len(accounts) > 1 {
		cols = 2
	}
	halfW := (width - ofCardGap) / 2
	if cols == 1 {
		halfW = width
	}
	remote := m.data.Source != nil

	// 1. 先按行构造不可分割的卡片行块（每行 1 或 2 张等高卡片）
	rowBlocks := make([]lsCardRowBlock, 0, (len(accounts)+cols-1)/cols)
	for i := 0; i < len(accounts); i += cols {
		if cols == 2 && i+1 < len(accounts) {
			a1, a2 := accounts[i], accounts[i+1]
			k1, k2 := lsAccountKey(a1), lsAccountKey(a2)
			var u1, u2 *ofAccountUsageSeries
			if s, ok := lsLookupAccountUsage(a1, m.usageByAccount); ok {
				sCopy := s
				u1 = &sCopy
			}
			if s, ok := lsLookupAccountUsage(a2, m.usageByAccount); ok {
				sCopy := s
				u2 = &sCopy
			}
			c1 := lsAccountCardSpec(p, a1, lsAccountActivity(a1, m.activities), u1, k1 == m.selectedKey, remote, lsRotationFor(a1, m.rotationStart, now), m.animFrame, grow, now)
			c2 := lsAccountCardSpec(p, a2, lsAccountActivity(a2, m.activities), u2, k2 == m.selectedKey, remote, lsRotationFor(a2, m.rotationStart, now), m.animFrame, grow, now)
			rowBlocks = append(rowBlocks, lsCardRowBlock{
				lines: ofBeside(p, width, c1, c2),
				keys:  []string{k1, k2},
			})
		} else {
			a1 := accounts[i]
			k1 := lsAccountKey(a1)
			var u1 *ofAccountUsageSeries
			if s, ok := lsLookupAccountUsage(a1, m.usageByAccount); ok {
				sCopy := s
				u1 = &sCopy
			}
			c1 := lsAccountCardSpec(p, a1, lsAccountActivity(a1, m.activities), u1, k1 == m.selectedKey, remote, lsRotationFor(a1, m.rotationStart, now), m.animFrame, grow, now)
			cardW := width
			if cols == 2 && len(accounts) > 1 {
				cardW = halfW
			}
			rowBlocks = append(rowBlocks, lsCardRowBlock{
				lines: ofBeside(p, cardW, c1),
				keys:  []string{k1},
			})
		}
	}

	// 2. 把完整卡片行装入整页：只要下一整行（含行间 1 空行）放不下就换下一页，零半截卡片
	var pages [][]lsCardRowBlock
	var cur []lsCardRowBlock
	curH := 0
	for _, rb := range rowBlocks {
		h := len(rb.lines)
		needed := h
		if len(cur) > 0 {
			needed++ // 卡片行之间的 1 行呼吸留白
		}
		if len(cur) > 0 && curH+needed > room {
			pages = append(pages, cur)
			cur = []lsCardRowBlock{rb}
			curH = h
		} else {
			cur = append(cur, rb)
			curH += needed
		}
	}
	if len(cur) > 0 {
		pages = append(pages, cur)
	}

	pageKeys = make([][]string, len(pages))
	activePage = 0
	foundSelected := false
	for pi, pg := range pages {
		for _, rb := range pg {
			for _, k := range rb.keys {
				pageKeys[pi] = append(pageKeys[pi], k)
				if k == m.selectedKey {
					activePage = pi
					foundSelected = true
				}
			}
		}
	}
	if !foundSelected && m.cardPage >= 0 && m.cardPage < len(pages) {
		activePage = m.cardPage
	}

	// 3. 仅渲染当前整页，并记录当前页每张卡片的精确行区间
	pg := pages[activePage]
	for ri, rb := range pg {
		if ri > 0 {
			pageLines = append(pageLines, "")
		}
		start := len(pageLines)
		pageLines = append(pageLines, rb.lines...)
		end := len(pageLines) - 1
		for _, k := range rb.keys {
			cardRanges[k] = [2]int{start, end}
		}
	}
	return pageLines, cardRanges, cols, pageKeys, activePage
}

// lsDetailView 渲染选中账号的完整详情卡片视图（Enter 打开，Esc 返回）。
func lsDetailView(p pickerPalette, m *lsScreenModel, a *lsAccount, width int, now time.Time) []string {
	if a == nil {
		return ofCard(p, "账号详情", []string{ofDimText(p, "未选中任何账号")}, width, ofToneDim)
	}
	brand := ofBrandOf(a.Account.Provider)
	sign, statusText := lsStatus(p, a, lsAccountActivity(a, m.activities), m.animFrame)
	header := fmt.Sprintf("%s %s #%d", brand.sign, brand.name, a.Account.CLIAccountID)
	inner := maxInt(16, width-4)

	kv := func(k, v string) string {
		if strings.TrimSpace(stripANSI(v)) == "" {
			return ""
		}
		return ofPad(ofDimText(p, k), 14) + ofCut(v, maxInt(6, inner-14))
	}

	overview := []string{
		kv("状态", sign+" "+func() string {
			if statusText != "" {
				return statusText
			}
			return ofInk(p, "正常可用", ofGood)
		}()),
		kv("身份", lsIdentityText(p, a, 0)),
	}
	if a.Account.Email != "" {
		overview = append(overview, kv("邮箱", ofInk(p, a.Account.Email, ofText)))
	}
	if a.PlanLabel != "" {
		overview = append(overview, kv("套餐", ofBold(p, a.PlanLabel)))
	}
	if a.APIKeyMode {
		modeStr := "API Key"
		if a.BaseURL != "" {
			modeStr += " · " + a.BaseURL
		}
		overview = append(overview, kv("认证模式", modeStr))
		if a.MaskedKey != "" {
			overview = append(overview, kv("密钥摘要", ofDimText(p, a.MaskedKey)))
		}
	}
	if a.Account.AccountRef != "" {
		overview = append(overview, kv("AccountRef", ofDimText(p, a.Account.AccountRef)))
	}
	if m.data.Source != nil {
		overview = append(overview, kv("来源 Server", ofInk(p, m.data.Source.Name, ofPink)+" "+ofDimText(p, m.data.Source.ProfileID)))
	} else {
		overview = append(overview, kv("来源", "本机数据库"))
	}
	if len(a.Throttle) > 0 {
		overview = append(overview, kv("限流信息", ofInk(p, strings.Join(a.Throttle, " · "), ofWarn)))
	}

	filtered := make([]string, 0, len(overview))
	for _, row := range overview {
		if row != "" {
			filtered = append(filtered, row)
		}
	}

	out := ofCardMeta(p, header, "Enter / Esc 返回", filtered, width, ofTonePink)

	// 完整额度窗口卡片
	quotas := lsStructuredQuotas(a)
	if len(quotas) > 0 {
		out = append(out, "")
		qLines := make([]string, 0, len(quotas)*2)
		for i, q := range quotas {
			if i > 0 {
				qLines = append(qLines, "")
			}
			resetStr := ""
			if q.resetAtMS > 0 {
				resetStr = ofDimText(p, quotaResetText("", time.UnixMilli(q.resetAtMS), now))
			}
			qLines = append(qLines, ofEnds(ofPercent(p, q.remaining)+"  "+ofBold(p, q.label), resetStr, inner))
			from, to := ofHeat(q.remaining, a.Account.Provider)
			qLines = append(qLines, ofMeter(p, q.remaining, inner, from, to))
		}
		out = append(out, ofCardMeta(p, "额度窗口", fmt.Sprintf("%d 项", len(quotas)), qLines, width, ofToneDim)...)
	}

	// 近 7 天本机用量卡片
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

	// 快捷操作提示卡片
	out = append(out, "")
	actLines := []string{
		ofPill(p, "y", ofPink) + "  " + ofBold(p, "复制账号引用") + "  " + ofDimText(p, a.Account.Provider+" "+strconv.FormatInt(a.Account.CLIAccountID, 10)),
		ofPill(p, "Esc", ofDim) + "  " + ofDimText(p, "返回账号卡片网格"),
	}
	out = append(out, ofCard(p, "可执行动作", actLines, width, ofToneDim)...)
	return out
}
