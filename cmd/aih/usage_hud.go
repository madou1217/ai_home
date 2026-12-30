package main

import (
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/managementops"
	"golang.org/x/term"
)

// usage_hud.go：aih usage 的 TTY 自适应 HUD 渲染层。
// 视觉语法与 aih ss / aih ls 保持一致（自适应深浅底调色板、圆角线框、KPI 胶囊坞、
// 比例条与堆叠趋势图）；严格保持每行宽度 <= width，绝不折行。
// 所有指标直接来自 managementops 真实查询结果，无任何模拟数据。

func usageTerminalWidth(stdout io.Writer) int {
	width := 100
	if file, ok := stdout.(*os.File); ok {
		if cols, _, err := term.GetSize(int(file.Fd())); err == nil && cols > 0 {
			width = cols
		}
	}
	if width < 64 {
		return 64
	}
	if width > 132 {
		return 132
	}
	return width
}

func usageInnerWidth(width int) int {
	return maxInt(16, width-4)
}

func usageRoundedRule(p pickerPalette, width int, leftCorner, rightCorner, title, meta string) string {
	inner := maxInt(2, width-2)
	titlePart := ""
	if strings.TrimSpace(title) != "" {
		titlePart = p.borderRunes('─', 1) + " " + title + " "
	}
	metaPart := ""
	if strings.TrimSpace(meta) != "" {
		metaPart = " " + meta + " " + p.borderRunes('─', 1)
	}
	titleW := displayWidth(stripANSI(titlePart))
	metaW := displayWidth(stripANSI(metaPart))
	if titleW+metaW > inner {
		// 窄屏优先保留标题，丢弃右侧次要元信息
		metaPart = ""
		metaW = 0
		if titleW > inner {
			titlePart = lsTruncate(titlePart, inner)
			titleW = displayWidth(stripANSI(titlePart))
		}
	}
	fill := maxInt(0, inner-titleW-metaW)
	return p.seg(leftCorner, p.borderFg(), false) +
		titlePart +
		p.borderRunes('─', fill) +
		metaPart +
		p.seg(rightCorner, p.borderFg(), false)
}

func usageRoundedRow(p pickerPalette, width int, content string) string {
	inner := usageInnerWidth(width)
	return p.border() + " " + lsCell(content, inner) + " " + p.border()
}

func usageRoundedBottom(p pickerPalette, width int) string {
	inner := maxInt(2, width-2)
	return p.seg("╰", p.borderFg(), false) + p.borderRunes('─', inner) + p.seg("╯", p.borderFg(), false)
}

func usagePropBar(p pickerPalette, ratio float64, cells int, fillFG string) string {
	return usageGradientBar(p, ratio, cells, fillFG, [3]int{0, 240, 255})
}

// usageGradientBar 在 Truecolor 终端渲染多段 RGB 渐变进度条（起色→主色→亮白高光尖端），
// 256/16 色终端自动优雅退化为单色校准前景。
func usageGradientBar(p pickerPalette, ratio float64, cells int, fallbackFG string, baseRGB [3]int) string {
	if cells <= 0 {
		return ""
	}
	if ratio < 0 {
		ratio = 0
	}
	if ratio > 1 {
		ratio = 1
	}
	filled := int(math.Round(ratio * float64(cells)))
	if ratio > 0 && filled == 0 {
		filled = 1
	}
	if filled > cells {
		filled = cells
	}
	rest := cells - filled
	var b strings.Builder
	if filled > 0 {
		if p.depth == depthTruecolor {
			tip := mixRGB(baseRGB, [3]int{255, 255, 255}, 0.34)
			if p.lightBG {
				tip = mixRGB(baseRGB, [3]int{15, 23, 42}, 0.20)
			}
			tail := mixRGB(baseRGB, p.bgBase(), 0.22)
			for i := 0; i < filled; i++ {
				t := 0.5
				if filled > 1 {
					t = float64(i) / float64(filled-1)
				}
				var c [3]int
				if t < 0.65 {
					c = mixRGB(tail, baseRGB, t/0.65)
				} else {
					c = mixRGB(baseRGB, tip, (t-0.65)/0.35)
				}
				c = p.adaptForeground(c)
				b.WriteString(fmt.Sprintf("\x1b[38;2;%d;%d;%dm━\x1b[39m", c[0], c[1], c[2]))
			}
		} else {
			b.WriteString(p.seg(strings.Repeat("━", filled), fallbackFG, false))
		}
	}
	if rest > 0 {
		b.WriteString(p.dim(strings.Repeat("─", rest)))
	}
	return b.String()
}

func usageProviderBaseRGB(provider string) [3]int {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "codex", "chatgpt", "openai":
		return [3]int{56, 189, 248}
	case "claude", "anthropic":
		return [3]int{251, 146, 60}
	case "gemini", "agy", "antigravity":
		return [3]int{167, 139, 250}
	case "grok", "xai":
		return [3]int{244, 114, 182}
	case "zcode", "codebuddy", "codebuddycn":
		return [3]int{45, 212, 191}
	case "workbuddy", "workbuddycn":
		return [3]int{129, 140, 248}
	default:
		return [3]int{0, 240, 255}
	}
}

func usageCacheHitPct(input, cacheRead int64) (float64, bool) {
	denom := input + cacheRead
	if denom <= 0 {
		return 0, false
	}
	return float64(cacheRead) / float64(denom) * 100.0, true
}

func usageFormatCacheRate(rate *float64, input, cacheRead int64) string {
	if rate != nil {
		return fmt.Sprintf("%.0f%%", *rate*100.0)
	}
	if pct, ok := usageCacheHitPct(input, cacheRead); ok {
		return fmt.Sprintf("%.0f%%", pct)
	}
	return "—"
}

type usageTokenSlice struct {
	label  string
	tokens int64
	fg     string
}

func usageAllocateCells(slices []usageTokenSlice, totalWidth int) []int {
	cells := make([]int, len(slices))
	if totalWidth <= 0 || len(slices) == 0 {
		return cells
	}
	var sum int64
	nonZero := 0
	largestIdx := 0
	for i, s := range slices {
		if s.tokens > 0 {
			sum += s.tokens
			nonZero++
			if s.tokens > slices[largestIdx].tokens {
				largestIdx = i
			}
		}
	}
	if sum <= 0 {
		return cells
	}
	used := 0
	for i, s := range slices {
		if s.tokens <= 0 {
			continue
		}
		n := int(math.Round(float64(s.tokens) / float64(sum) * float64(totalWidth)))
		if n == 0 && totalWidth >= nonZero {
			n = 1
		}
		cells[i] = n
		used += n
	}
	// 将四舍五入误差收敛到占比最大的分段
	diff := totalWidth - used
	cells[largestIdx] += diff
	if cells[largestIdx] < 0 {
		cells[largestIdx] = 0
	}
	return cells
}

func usageRightPad(text string, width int) string {
	t := lsTruncate(text, width)
	pad := maxInt(0, width-displayWidth(stripANSI(t)))
	return strings.Repeat(" ", pad) + t
}

func usageShortModel(model string, width int) string {
	model = strings.TrimSpace(model)
	if model == "" {
		return "unknown"
	}
	return lsTruncate(model, width)
}

func renderUsageDashboardHUD(
	p pickerPalette,
	width int,
	rng managementops.UsageRange,
	query managementops.UsageQuery,
	dash managementops.UsageDashboardPayload,
) string {
	inner := usageInnerWidth(width)
	stats := dash.Stats
	var lines []string

	title := p.seg("AI HOME · MODEL USAGE", lsFgAccent(p), true)
	metaText := fmt.Sprintf("%s ~ %s", rng.From, rng.To)
	if query.Provider != "" {
		metaText = query.Provider + " · " + metaText
	}
	if query.Model != "" {
		metaText = query.Model + " · " + metaText
	}
	meta := p.dim(metaText)
	lines = append(lines, usageRoundedRule(p, width, "╭", "╮", title, meta))

	// KPI 胶囊坞
	specs := []lsChipSpec{
		{label: fmt.Sprintf("● 调用 %d", stats.TotalCalls), fg: lsFgSky(p), tone: lsToneSky},
		{label: fmt.Sprintf("◎ 会话 %d", stats.TotalSessions), fg: lsFgViolet(p), tone: lsToneViolet},
		{label: fmt.Sprintf("◆ Tokens %s", formatTokenCount(stats.TotalTokens)), fg: lsFgAccent(p), tone: lsToneSky},
		{label: fmt.Sprintf("$ 成本 %s", formatUsageCost(stats.TotalCostUSD)), fg: lsFgOK(p), tone: lsToneOK},
	}
	if stats.TotalPrompts > 0 {
		specs = append(specs, lsChipSpec{
			label: fmt.Sprintf("▸ Prompt %d", stats.TotalPrompts),
			fg:    lsFgHeading(p),
			tone:  lsToneMuted,
		})
	}
	if pct, ok := usageCacheHitPct(stats.InputTokens, stats.CacheReadInputTokens); ok {
		specs = append(specs, lsChipSpec{
			label: fmt.Sprintf("⟳ 缓存 %.0f%%", pct),
			fg:    lsFgAmber(p),
			tone:  lsToneAmber,
		})
	}
	lines = append(lines, usageRoundedRow(p, width, lsPackChips(p, specs, inner, "")))

	// Token 组成堆叠条
	lines = append(lines, usageRoundedRule(p, width, "├", "┤", p.seg("Token 组成", lsFgHeading(p), true), p.dim(formatTokenCount(stats.TotalTokens))))
	cacheTotal := stats.CacheReadInputTokens + stats.CacheCreationInputTokens
	slices := []usageTokenSlice{
		{label: "输入", tokens: stats.InputTokens, fg: lsFgSky(p)},
		{label: "输出", tokens: stats.OutputTokens, fg: lsFgOK(p)},
		{label: "缓存", tokens: cacheTotal, fg: lsFgViolet(p)},
	}
	if stats.ReasoningOutputTokens > 0 {
		slices = append(slices, usageTokenSlice{label: "推理", tokens: stats.ReasoningOutputTokens, fg: lsFgAmber(p)})
	}
	var sliceSum int64
	for _, s := range slices {
		if s.tokens > 0 {
			sliceSum += s.tokens
		}
	}
	if sliceSum <= 0 {
		lines = append(lines, usageRoundedRow(p, width, p.dim("当前时间范围内暂无 Token 消耗记录")))
	} else {
		alloc := usageAllocateCells(slices, inner)
		var bar strings.Builder
		for i, s := range slices {
			if alloc[i] > 0 {
				bar.WriteString(p.seg(strings.Repeat("█", alloc[i]), s.fg, false))
			}
		}
		lines = append(lines, usageRoundedRow(p, width, bar.String()))
		var legendParts []string
		for _, s := range slices {
			if s.tokens <= 0 {
				continue
			}
			pct := float64(s.tokens) / float64(sliceSum) * 100.0
			part := p.seg("●", s.fg, false) + " " + p.dim(s.label) + " " + p.seg(formatTokenCount(s.tokens), lsFgHeading(p), false)
			if inner >= 80 {
				part += " " + p.dim(fmt.Sprintf("(%.0f%%)", pct))
			}
			legendParts = append(legendParts, part)
		}
		sep := "  "
		if inner < 80 {
			sep = " "
		}
		lines = append(lines, usageRoundedRow(p, width, strings.Join(legendParts, sep)))
	}

	// 趋势堆叠柱状图（真实 Trend.Points，无数据时省略）
	if trendLines := renderUsageTrendSection(p, width, dash.Trend); len(trendLines) > 0 {
		lines = append(lines, trendLines...)
	}

	// Top 模型比例分布（最多 6 行）
	if len(dash.Models) > 0 {
		limit := len(dash.Models)
		if limit > 6 {
			limit = 6
		}
		rightHint := fmt.Sprintf("Top %d / %d", limit, len(dash.Models))
		lines = append(lines, usageRoundedRule(p, width, "├", "┤", p.seg("模型分布", lsFgHeading(p), true), p.dim(rightHint)))

		var maxTok int64
		for _, row := range dash.Models[:limit] {
			if row.TotalTokens > maxTok {
				maxTok = row.TotalTokens
			}
		}
		showBar := inner >= 78
		provW := 10
		if inner >= 90 {
			provW = 12
		}
		callsW := 6
		tokW := 9
		costW := 8
		barW := 0
		if showBar {
			barW = 14
			if inner >= 96 {
				barW = 18
			}
		}
		gaps := 4
		if showBar {
			gaps = 5
		}
		modelW := maxInt(10, inner-provW-barW-callsW-tokW-costW-gaps*2)

		head := lsCell(p.dim("PROVIDER"), provW) + "  " +
			lsCell(p.dim("MODEL"), modelW)
		if showBar {
			head += "  " + lsCell(p.dim("SHARE"), barW)
		}
		head += "  " + usageRightPad(p.dim("CALLS"), callsW) +
			"  " + usageRightPad(p.dim("TOKENS"), tokW) +
			"  " + usageRightPad(p.dim("COST"), costW)
		lines = append(lines, usageRoundedRow(p, width, head))

		for _, row := range dash.Models[:limit] {
			ratio := 0.0
			if maxTok > 0 {
				ratio = float64(row.TotalTokens) / float64(maxTok)
			}
			provFG := lsProviderAccent(p, row.Provider)
			line := lsCell(p.seg(row.Provider, provFG, true), provW) + "  " +
				lsCell(p.seg(usageShortModel(row.Model, modelW), lsFgHeading(p), false), modelW)
			if showBar {
				line += "  " + usageGradientBar(p, ratio, barW, provFG, usageProviderBaseRGB(row.Provider))
			}
			line += "  " + usageRightPad(p.dim(fmt.Sprint(row.Calls)), callsW) +
				"  " + usageRightPad(p.seg(formatTokenCount(row.TotalTokens), lsFgAccent(p), false), tokW) +
				"  " + usageRightPad(p.seg(formatUsageCost(row.CostUSD), lsFgOK(p), false), costW)
			lines = append(lines, usageRoundedRow(p, width, line))
		}
	}

	// 底部操作提示
	lines = append(lines, usageRoundedRule(p, width, "├", "┤", "", ""))
	hint := p.dim("aih usage models") + p.dim("  ·  ") + p.dim("aih usage sessions") + p.dim("  ·  ") + p.dim("aih usage --json")
	lines = append(lines, usageRoundedRow(p, width, hint))
	lines = append(lines, usageRoundedBottom(p, width))

	return strings.Join(lines, "\n") + "\n"
}

func renderUsageTrendSection(p pickerPalette, width int, trend managementops.UsageTrend) []string {
	if len(trend.Points) == 0 {
		return nil
	}
	inner := usageInnerWidth(width)
	yAxisW := 9
	plotCols := inner - yAxisW - 1
	if plotCols < 12 {
		return nil
	}
	if plotCols > 72 {
		plotCols = 72
	}
	points := trend.Points
	var maxTok, totalFresh, totalCache int64
	peakIdx := 0
	for i, pt := range points {
		if pt.TotalTokens > maxTok {
			maxTok = pt.TotalTokens
			peakIdx = i
		}
		c := pt.CacheReadInputTokens + pt.CacheCreationInputTokens
		f := pt.TotalTokens - c
		if f < 0 {
			f = 0
		}
		totalCache += c
		totalFresh += f
	}
	if maxTok <= 0 {
		return nil
	}

	const chartRows = 6
	subH := chartRows * 4
	subW := plotCols * 2
	// 将真实 Trend.Points 线性采样到 2×4 Braille 子像素网格（无虚构尖峰）
	heights := make([]int, subW)
	for x := 0; x < subW; x++ {
		var val float64
		if len(points) == 1 {
			val = float64(points[0].TotalTokens)
		} else {
			pos := float64(x) / float64(subW-1) * float64(len(points)-1)
			i0 := int(math.Floor(pos))
			i1 := int(math.Ceil(pos))
			if i1 >= len(points) {
				i1 = len(points) - 1
			}
			frac := pos - float64(i0)
			val = float64(points[i0].TotalTokens)*(1-frac) + float64(points[i1].TotalTokens)*frac
		}
		h := int(math.Round(val / float64(maxTok) * float64(subH)))
		if val > 0 && h == 0 {
			h = 1
		}
		if h > subH {
			h = subH
		}
		heights[x] = h
	}

	// OpenFactory 风格垂直 Aurora 渐变：顶峰电青 -> 中部紫罗兰 -> 底部深靛蓝
	auroraStops := [3][3]int{
		{0, 240, 255},
		{168, 85, 247},
		{99, 102, 241},
	}
	rowColor := func(rowFromTop int) string {
		if p.depth == depthTruecolor {
			t := float64(rowFromTop) / float64(chartRows-1)
			var rgb [3]int
			if t <= 0.5 {
				rgb = mixRGB(auroraStops[0], auroraStops[1], t*2)
			} else {
				rgb = mixRGB(auroraStops[1], auroraStops[2], (t-0.5)*2)
			}
			rgb = p.adaptForeground(rgb)
			return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", rgb[0], rgb[1], rgb[2])
		}
		if rowFromTop <= 1 {
			return lsFgAccent(p)
		}
		if rowFromTop <= 3 {
			return lsFgViolet(p)
		}
		return lsFgSky(p)
	}

	// Unicode Braille 位掩码：左列 (0,1,2,6) 右列 (3,4,5,7)
	dotBit := [2][4]rune{
		{0x01, 0x02, 0x04, 0x40},
		{0x08, 0x10, 0x20, 0x80},
	}

	timeFmt := "01-02"
	if trend.BucketMS > 0 && trend.BucketMS < 24*60*60*1000 {
		timeFmt = "15:04"
	}
	peak := points[peakIdx]
	peakDate := time.UnixMilli(peak.BucketStartMS).Format(timeFmt)
	peakLabel := fmt.Sprintf("峰值 %s · %s", peakDate, formatTokenCount(peak.TotalTokens))
	lines := []string{
		usageRoundedRule(p, width, "├", "┤", p.seg("消耗波形", lsFgHeading(p), true), p.dim(peakLabel)),
	}

	for r := 0; r < chartRows; r++ {
		var yText string
		switch r {
		case 0:
			yText = formatTokenCount(maxTok)
		case chartRows / 2:
			yText = formatTokenCount(maxTok / 2)
		case chartRows - 1:
			yText = "0"
		}
		var b strings.Builder
		b.WriteString(usageRightPad(p.dim(yText), yAxisW-2))
		b.WriteString(" ")
		b.WriteString(p.border())
		b.WriteString(" ")
		fg := rowColor(r)
		var cellRunes strings.Builder
		for cx := 0; cx < plotCols; cx++ {
			var mask rune
			for dx := 0; dx < 2; dx++ {
				h := heights[cx*2+dx]
				for dy := 0; dy < 4; dy++ {
					// yFromBottom: 0 在最底，subH-1 在最顶
					yFromTop := r*4 + dy
					yFromBottom := subH - 1 - yFromTop
					if yFromBottom < h {
						mask |= dotBit[dx][dy]
					}
				}
			}
			if mask == 0 {
				cellRunes.WriteRune(' ')
			} else {
				cellRunes.WriteRune(0x2800 + mask)
			}
		}
		b.WriteString(p.seg(cellRunes.String(), fg, false))
		lines = append(lines, usageRoundedRow(p, width, b.String()))
	}

	// X 轴底线
	axisLine := strings.Repeat(" ", yAxisW-1) + p.seg("└", p.borderFg(), false) + p.borderRunes('─', plotCols+1)
	lines = append(lines, usageRoundedRow(p, width, axisLine))

	// X 轴时间刻度（首 / 中 / 尾）
	startDate := time.UnixMilli(points[0].BucketStartMS).Format(timeFmt)
	endDate := time.UnixMilli(points[len(points)-1].BucketStartMS).Format(timeFmt)
	labelBuf := make([]rune, plotCols)
	for i := range labelBuf {
		labelBuf[i] = ' '
	}
	placeDate := func(pos int, text string) {
		if pos < 0 {
			pos = 0
		}
		if pos+len(text) > len(labelBuf) {
			pos = len(labelBuf) - len(text)
		}
		if pos < 0 {
			return
		}
		for i, ch := range text {
			labelBuf[pos+i] = ch
		}
	}
	placeDate(0, startDate)
	if len(points) >= 3 {
		mid := len(points) / 2
		midDate := time.UnixMilli(points[mid].BucketStartMS).Format(timeFmt)
		midPos := plotCols/2 - len(midDate)/2
		if midPos > len(startDate)+2 && midPos+len(midDate)+2 < plotCols-len(endDate) {
			placeDate(midPos, midDate)
		}
	}
	if len(points) >= 2 && plotCols >= len(startDate)+len(endDate)+2 {
		placeDate(plotCols-len(endDate), endDate)
	}
	lines = append(lines, usageRoundedRow(p, width, strings.Repeat(" ", yAxisW+1)+p.dim(string(labelBuf))))

	legend := p.seg("⣿", lsFgAccent(p), false) + " " + p.dim("总消耗波形") +
		"  ·  " + p.seg("●", lsFgSky(p), false) + " " + p.dim("新输入/输出 ") + p.seg(formatTokenCount(totalFresh), lsFgHeading(p), false) +
		"  ·  " + p.seg("●", lsFgViolet(p), false) + " " + p.dim("缓存 ") + p.seg(formatTokenCount(totalCache), lsFgHeading(p), false)
	lines = append(lines, usageRoundedRow(p, width, legend))
	return lines
}

func renderUsageModelsHUD(
	p pickerPalette,
	width int,
	rng managementops.UsageRange,
	models []managementops.UsageModelItem,
) string {
	inner := usageInnerWidth(width)
	var lines []string
	title := p.seg("AI HOME · USAGE BY MODEL", lsFgAccent(p), true)
	lines = append(lines, usageRoundedRule(p, width, "╭", "╮", title, p.dim(rng.From+" ~ "+rng.To)))
	if len(models) == 0 {
		lines = append(lines, usageRoundedRow(p, width, p.dim("无记录")))
		lines = append(lines, usageRoundedBottom(p, width))
		return strings.Join(lines, "\n") + "\n"
	}

	var maxTok, sumTok int64
	var sumCalls int
	var sumCost float64
	for _, r := range models {
		if r.TotalTokens > maxTok {
			maxTok = r.TotalTokens
		}
		sumTok += r.TotalTokens
		sumCalls += r.Calls
		sumCost += r.CostUSD
	}

	showBar := inner >= 82
	showCache := inner >= 72
	provW, callsW, tokW, cacheW, costW, barW := 10, 6, 9, 6, 8, 0
	if inner >= 90 {
		provW = 12
	}
	if !showCache {
		cacheW = 0
	}
	if showBar {
		barW = 12
		if inner >= 100 {
			barW = 16
		}
	}
	cols := 4
	if showBar {
		cols++
	}
	if showCache {
		cols++
	}
	modelW := maxInt(10, inner-provW-barW-callsW-tokW-cacheW-costW-cols*2)

	head := lsCell(p.dim("PROVIDER"), provW) + "  " + lsCell(p.dim("MODEL"), modelW)
	if showBar {
		head += "  " + lsCell(p.dim("SHARE"), barW)
	}
	head += "  " + usageRightPad(p.dim("CALLS"), callsW) +
		"  " + usageRightPad(p.dim("TOKENS"), tokW)
	if showCache {
		head += "  " + usageRightPad(p.dim("CACHE"), cacheW)
	}
	head += "  " + usageRightPad(p.dim("COST"), costW)
	lines = append(lines, usageRoundedRow(p, width, head))

	for _, r := range models {
		ratio := 0.0
		if maxTok > 0 {
			ratio = float64(r.TotalTokens) / float64(maxTok)
		}
		provFG := lsProviderAccent(p, r.Provider)
		row := lsCell(p.seg(r.Provider, provFG, true), provW) + "  " +
			lsCell(p.seg(usageShortModel(r.Model, modelW), lsFgHeading(p), false), modelW)
		if showBar {
			row += "  " + usageGradientBar(p, ratio, barW, provFG, usageProviderBaseRGB(r.Provider))
		}
		row += "  " + usageRightPad(p.dim(fmt.Sprint(r.Calls)), callsW) +
			"  " + usageRightPad(p.seg(formatTokenCount(r.TotalTokens), lsFgAccent(p), false), tokW)
		if showCache {
			row += "  " + usageRightPad(p.seg(usageFormatCacheRate(r.CacheHitRate, r.InputTokens, r.CacheReadInputTokens), lsFgViolet(p), false), cacheW)
		}
		row += "  " + usageRightPad(p.seg(formatUsageCost(r.CostUSD), lsFgOK(p), false), costW)
		lines = append(lines, usageRoundedRow(p, width, row))
	}

	footer := fmt.Sprintf("共 %d 模型  ·  调用 %d  ·  Tokens %s  ·  成本 %s",
		len(models), sumCalls, formatTokenCount(sumTok), formatUsageCost(sumCost))
	lines = append(lines, usageRoundedRule(p, width, "├", "┤", "", ""))
	lines = append(lines, usageRoundedRow(p, width, p.dim(footer)))
	lines = append(lines, usageRoundedBottom(p, width))
	return strings.Join(lines, "\n") + "\n"
}

func renderUsageSessionsHUD(
	p pickerPalette,
	width int,
	rng managementops.UsageRange,
	sessions []managementops.UsageSessionItem,
) string {
	inner := usageInnerWidth(width)
	var lines []string
	title := p.seg("AI HOME · USAGE BY SESSION", lsFgAccent(p), true)
	lines = append(lines, usageRoundedRule(p, width, "╭", "╮", title, p.dim(rng.From+" ~ "+rng.To)))
	if len(sessions) == 0 {
		lines = append(lines, usageRoundedRow(p, width, p.dim("无记录")))
		lines = append(lines, usageRoundedBottom(p, width))
		return strings.Join(lines, "\n") + "\n"
	}

	var maxTok, sumTok int64
	var sumCalls int
	var sumCost float64
	for _, r := range sessions {
		if r.TotalTokens > maxTok {
			maxTok = r.TotalTokens
		}
		sumTok += r.TotalTokens
		sumCalls += r.Calls
		sumCost += r.CostUSD
	}

	showBar := inner >= 92
	provW, sidW, callsW, tokW, costW, barW := 10, 14, 6, 9, 8, 0
	if inner >= 90 {
		provW = 12
	}
	if showBar {
		barW = 12
	}
	cols := 5
	if showBar {
		cols++
	}
	projW := maxInt(8, inner-provW-sidW-barW-callsW-tokW-costW-cols*2)

	head := lsCell(p.dim("PROVIDER"), provW) + "  " +
		lsCell(p.dim("SESSION"), sidW) + "  " +
		lsCell(p.dim("PROJECT"), projW)
	if showBar {
		head += "  " + lsCell(p.dim("SHARE"), barW)
	}
	head += "  " + usageRightPad(p.dim("CALLS"), callsW) +
		"  " + usageRightPad(p.dim("TOKENS"), tokW) +
		"  " + usageRightPad(p.dim("COST"), costW)
	lines = append(lines, usageRoundedRow(p, width, head))

	for _, r := range sessions {
		ratio := 0.0
		if maxTok > 0 {
			ratio = float64(r.TotalTokens) / float64(maxTok)
		}
		provFG := lsProviderAccent(p, r.Provider)
		proj := strings.TrimSpace(r.Project)
		if proj == "" {
			proj = "—"
		}
		row := lsCell(p.seg(r.Provider, provFG, true), provW) + "  " +
			lsCell(p.dim(r.SessionID), sidW) + "  " +
			lsCell(p.seg(proj, lsFgHeading(p), false), projW)
		if showBar {
			row += "  " + usageGradientBar(p, ratio, barW, provFG, usageProviderBaseRGB(r.Provider))
		}
		row += "  " + usageRightPad(p.dim(fmt.Sprint(r.Calls)), callsW) +
			"  " + usageRightPad(p.seg(formatTokenCount(r.TotalTokens), lsFgAccent(p), false), tokW) +
			"  " + usageRightPad(p.seg(formatUsageCost(r.CostUSD), lsFgOK(p), false), costW)
		lines = append(lines, usageRoundedRow(p, width, row))
	}

	footer := fmt.Sprintf("共 %d 会话  ·  调用 %d  ·  Tokens %s  ·  成本 %s",
		len(sessions), sumCalls, formatTokenCount(sumTok), formatUsageCost(sumCost))
	lines = append(lines, usageRoundedRule(p, width, "├", "┤", "", ""))
	lines = append(lines, usageRoundedRow(p, width, p.dim(footer)))
	lines = append(lines, usageRoundedBottom(p, width))
	return strings.Join(lines, "\n") + "\n"
}

func renderUsageSessionDetailHUD(
	p pickerPalette,
	width int,
	sessionID string,
	detail []managementops.UsageSessionModelDetail,
) string {
	inner := usageInnerWidth(width)
	var lines []string
	title := p.seg("AI HOME · SESSION DETAIL", lsFgAccent(p), true)
	lines = append(lines, usageRoundedRule(p, width, "╭", "╮", title, p.dim(lsTruncate(sessionID, 24))))
	if len(detail) == 0 {
		lines = append(lines, usageRoundedRow(p, width, p.dim("无记录")))
		lines = append(lines, usageRoundedBottom(p, width))
		return strings.Join(lines, "\n") + "\n"
	}

	var maxTok, sumTok int64
	var sumCalls int
	var sumCost float64
	for _, r := range detail {
		if r.TotalTokens > maxTok {
			maxTok = r.TotalTokens
		}
		sumTok += r.TotalTokens
		sumCalls += r.Calls
		sumCost += r.CostUSD
	}

	showBar := inner >= 92
	provW, callsW, inW, outW, cacheW, costW, barW := 10, 6, 7, 7, 7, 8, 0
	if showBar {
		barW = 10
	}
	cols := 6
	if showBar {
		cols++
	}
	modelW := maxInt(10, inner-provW-barW-callsW-inW-outW-cacheW-costW-cols*2)

	head := lsCell(p.dim("PROVIDER"), provW) + "  " + lsCell(p.dim("MODEL"), modelW)
	if showBar {
		head += "  " + lsCell(p.dim("SHARE"), barW)
	}
	head += "  " + usageRightPad(p.dim("CALLS"), callsW) +
		"  " + usageRightPad(p.dim("INPUT"), inW) +
		"  " + usageRightPad(p.dim("OUTPUT"), outW) +
		"  " + usageRightPad(p.dim("CACHE"), cacheW) +
		"  " + usageRightPad(p.dim("COST"), costW)
	lines = append(lines, usageRoundedRow(p, width, head))

	for _, r := range detail {
		ratio := 0.0
		if maxTok > 0 {
			ratio = float64(r.TotalTokens) / float64(maxTok)
		}
		provFG := lsProviderAccent(p, r.Provider)
		row := lsCell(p.seg(r.Provider, provFG, true), provW) + "  " +
			lsCell(p.seg(usageShortModel(r.Model, modelW), lsFgHeading(p), false), modelW)
		if showBar {
			row += "  " + usageGradientBar(p, ratio, barW, provFG, usageProviderBaseRGB(r.Provider))
		}
		row += "  " + usageRightPad(p.dim(fmt.Sprint(r.Calls)), callsW) +
			"  " + usageRightPad(p.seg(formatTokenCount(r.InputTokens), lsFgSky(p), false), inW) +
			"  " + usageRightPad(p.seg(formatTokenCount(r.OutputTokens), lsFgOK(p), false), outW) +
			"  " + usageRightPad(p.seg(formatTokenCount(r.CacheReadInputTokens+r.CacheCreationInputTokens), lsFgViolet(p), false), cacheW) +
			"  " + usageRightPad(p.seg(formatUsageCost(r.CostUSD), lsFgOK(p), false), costW)
		lines = append(lines, usageRoundedRow(p, width, row))
	}

	footer := fmt.Sprintf("共 %d 模型  ·  调用 %d  ·  Tokens %s  ·  成本 %s",
		len(detail), sumCalls, formatTokenCount(sumTok), formatUsageCost(sumCost))
	lines = append(lines, usageRoundedRule(p, width, "├", "┤", "", ""))
	lines = append(lines, usageRoundedRow(p, width, p.dim(footer)))
	lines = append(lines, usageRoundedBottom(p, width))
	return strings.Join(lines, "\n") + "\n"
}
