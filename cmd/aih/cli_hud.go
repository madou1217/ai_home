package main

import (
	"fmt"
	"io"
	"math"
	"strings"
	"unicode/utf8"
)

// cli_hud.go：全站 CLI 共享的 Cyber HUD × OpenBot Prism × OpenFactory 自适应光学终端引擎。
// 统一复用 picker_palette.go 的 OSC 11 / COLORFGBG 深浅底色检测与 WCAG 对比度校准；
// 仅在真实 TTY 且非 NO_COLOR 下启用，非 TTY 管道 / --json 始终回退纯文本或 JSON。
// 严格约束每一行显示宽度 <= width，绝不折行。

type cliTone int

const (
	cliToneNeutral cliTone = iota
	cliToneAccent
	cliToneOK
	cliToneWarn
	cliToneErr
	cliToneViolet
	cliToneSky
)

type cliPrismMode int

const (
	cliPrismTop cliPrismMode = iota
	cliPrismSection
	cliPrismBottom
	cliPrismSub
)

type cliKV struct {
	Key   string
	Value string
}

type cliMetricCard struct {
	Icon  string
	Label string
	Value string
	Unit  string
	Tone  cliTone
}

var (
	cliPrismCyan    = [3]int{0, 240, 255}
	cliPrismViolet  = [3]int{168, 85, 247}
	cliPrismMagenta = [3]int{244, 63, 94}
	cliPrismEmerald = [3]int{16, 185, 129}
	cliPrismSlate   = [3]int{78, 98, 126}
)

type cliHUD struct {
	p     pickerPalette
	width int
	inner int
	lines []string
}

func newCLIHUD(runtime commandRuntime, title, meta string) (*cliHUD, bool) {
	if !terminalWriterIsTTY(runtime.stdout) {
		return nil, false
	}
	p := staticCommandPalette(runtime.stdin, runtime.stdout)
	if p.depth == depthNone {
		return nil, false
	}
	w := usageTerminalWidth(runtime.stdout)
	h := &cliHUD{
		p:     p,
		width: w,
		inner: usageInnerWidth(w),
	}
	titleStyled := cliGradientText(p, title, cliPrismCyan, cliPrismViolet, true)
	metaStyled := ""
	if strings.TrimSpace(meta) != "" {
		metaStyled = p.dim(meta)
	}
	h.lines = append(h.lines, cliPrismRule(p, w, "╭", "╮", titleStyled, metaStyled, cliPrismTop))
	return h, true
}

func (h *cliHUD) Section(title, meta string) {
	t := ""
	if strings.TrimSpace(title) != "" {
		t = h.p.seg("◈ ", lsFgAccent(h.p), false) + h.p.seg(title, lsFgHeading(h.p), true)
	}
	m := ""
	if strings.TrimSpace(meta) != "" {
		m = h.p.dim(meta)
	}
	h.lines = append(h.lines, cliPrismRule(h.p, h.width, "├", "┤", t, m, cliPrismSection))
}

func (h *cliHUD) Divider() {
	h.lines = append(h.lines, cliPrismRule(h.p, h.width, "├", "┤", "", "", cliPrismSub))
}

func (h *cliHUD) Row(content string) {
	h.lines = append(h.lines, cliPrismRow(h.p, h.width, content))
}

// ZebraRow 对奇数行叠加极其柔和的底色抬升（按当前终端真实底色派生），
// 在右边框前显式还原默认背景，杜绝浅色终端黑块与错位。
func (h *cliHUD) ZebraRow(index int, content string) {
	if index%2 == 1 && h.p.depth == depthTruecolor {
		bg := cliSubtleRowBG(h.p)
		truncated := lsCell(content, h.inner)
		if bg != "" {
			// 在内容内部的 \x1b[49m / \x1b[0m 后补回行底色，或直接用柔和 bg 包裹整行内部
			row := h.p.border() + bg + " " + cliKeepBG(truncated, bg) + " \x1b[49m" + h.p.border()
			h.lines = append(h.lines, row)
			return
		}
	}
	h.Row(content)
}

func cliSubtleRowBG(p pickerPalette) string {
	base := p.bgBase()
	var tinted [3]int
	if p.lightBG {
		tinted = mixRGB(base, [3]int{15, 23, 42}, 0.045)
	} else {
		tinted = mixRGB(base, [3]int{120, 190, 255}, 0.055)
	}
	return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", tinted[0], tinted[1], tinted[2])
}

func cliKeepBG(s, bg string) string {
	if bg == "" || !strings.Contains(s, "\x1b[") {
		return s
	}
	out := strings.ReplaceAll(s, "\x1b[0m", "\x1b[0m"+bg)
	out = strings.ReplaceAll(out, "\x1b[49m", bg)
	out = strings.ReplaceAll(out, "\x1b[22;39;49;27m", "\x1b[22;39;27m"+bg)
	return out
}

func (h *cliHUD) Empty(msg string) {
	h.Row(h.p.dim(msg))
}

// cliGradientText 按 rune 渲染平滑 Truecolor 渐变文字，256/16 色优雅回退。
func cliGradientText(p pickerPalette, text string, fromRGB, toRGB [3]int, bold bool) string {
	if text == "" {
		return ""
	}
	if p.depth != depthTruecolor {
		return p.seg(text, lsFgAccent(p), bold)
	}
	runes := []rune(text)
	var b strings.Builder
	if bold {
		b.WriteString("\x1b[1m")
	}
	n := len(runes)
	for i, r := range runes {
		if r == ' ' {
			b.WriteRune(' ')
			continue
		}
		t := 0.5
		if n > 1 {
			t = float64(i) / float64(n-1)
		}
		c := p.adaptForeground(mixRGB(fromRGB, toRGB, t))
		b.WriteString(fmt.Sprintf("\x1b[38;2;%d;%d;%dm%c", c[0], c[1], c[2], r))
	}
	b.WriteString("\x1b[39m")
	if bold {
		b.WriteString("\x1b[22m")
	}
	return b.String()
}

// cliTriGradientText 三段棱镜渐变（Cyan -> Violet -> endRGB）。
func cliTriGradientText(p pickerPalette, text string, c1, c2, c3 [3]int, bold bool) string {
	if text == "" {
		return ""
	}
	if p.depth != depthTruecolor {
		return p.seg(text, lsFgAccent(p), bold)
	}
	runes := []rune(text)
	var b strings.Builder
	if bold {
		b.WriteString("\x1b[1m")
	}
	n := len(runes)
	for i, r := range runes {
		if r == ' ' {
			b.WriteRune(' ')
			continue
		}
		t := 0.5
		if n > 1 {
			t = float64(i) / float64(n-1)
		}
		var raw [3]int
		if t <= 0.5 {
			raw = mixRGB(c1, c2, t*2)
		} else {
			raw = mixRGB(c2, c3, (t-0.5)*2)
		}
		c := p.adaptForeground(raw)
		b.WriteString(fmt.Sprintf("\x1b[38;2;%d;%d;%dm%c", c[0], c[1], c[2], r))
	}
	b.WriteString("\x1b[39m")
	if bold {
		b.WriteString("\x1b[22m")
	}
	return b.String()
}

func cliPrismColorAt(p pickerPalette, t float64, mode cliPrismMode) [3]int {
	t = clamp01(t)
	var raw [3]int
	switch mode {
	case cliPrismTop:
		if t < 0.45 {
			raw = mixRGB(cliPrismCyan, cliPrismViolet, t/0.45)
		} else if t < 0.80 {
			raw = mixRGB(cliPrismViolet, cliPrismMagenta, (t-0.45)/0.35)
		} else {
			raw = mixRGB(cliPrismMagenta, cliPrismSlate, (t-0.80)/0.20)
		}
		if p.lightBG {
			return mixRGB(raw, p.bgBase(), 0.14)
		}
		return mixRGB(raw, p.bgBase(), 0.05)
	case cliPrismSection:
		if t < 0.35 {
			raw = mixRGB(cliPrismCyan, cliPrismViolet, t/0.35)
		} else {
			raw = mixRGB(cliPrismViolet, cliPrismSlate, (t-0.35)/0.65)
		}
		if p.lightBG {
			return mixRGB(raw, p.bgBase(), 0.26)
		}
		return mixRGB(raw, p.bgBase(), 0.18)
	case cliPrismBottom:
		if t < 0.5 {
			raw = mixRGB(cliPrismSlate, cliPrismCyan, t/0.5)
		} else {
			raw = mixRGB(cliPrismCyan, cliPrismViolet, (t-0.5)/0.5)
		}
		if p.lightBG {
			return mixRGB(raw, p.bgBase(), 0.22)
		}
		return mixRGB(raw, p.bgBase(), 0.14)
	default:
		if p.lightBG {
			return mixRGB(cliPrismSlate, p.bgBase(), 0.45)
		}
		return mixRGB(cliPrismSlate, p.bgBase(), 0.42)
	}
}

func cliPrismSpan(p pickerPalette, glyph rune, startCol, count, total int, mode cliPrismMode) string {
	if count <= 0 {
		return ""
	}
	if p.depth != depthTruecolor {
		return p.borderRunes(glyph, count)
	}
	denom := float64(maxInt(1, total-1))
	var b strings.Builder
	for i := 0; i < count; i++ {
		c := cliPrismColorAt(p, float64(startCol+i)/denom, mode)
		b.WriteString(fmt.Sprintf("\x1b[38;2;%d;%d;%dm%c", c[0], c[1], c[2], glyph))
	}
	b.WriteString("\x1b[39m")
	return b.String()
}

func cliPrismChar(p pickerPalette, ch string, col, total int, mode cliPrismMode) string {
	if p.depth != depthTruecolor {
		return p.seg(ch, p.borderFg(), false)
	}
	c := cliPrismColorAt(p, float64(col)/float64(maxInt(1, total-1)), mode)
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm%s\x1b[39m", c[0], c[1], c[2], ch)
}

func cliPrismRule(p pickerPalette, width int, leftCorner, rightCorner, title, meta string, mode cliPrismMode) string {
	inner := maxInt(2, width-2)
	titleW := 0
	titlePart := ""
	if strings.TrimSpace(stripANSI(title)) != "" {
		titlePart = cliPrismSpan(p, '─', 1, 1, width, mode) + " " + title + " "
		titleW = displayWidth(stripANSI(titlePart))
	}
	metaW := 0
	metaPart := ""
	if strings.TrimSpace(stripANSI(meta)) != "" {
		metaPart = " " + meta + " " + cliPrismSpan(p, '─', width-2, 1, width, mode)
		metaW = displayWidth(stripANSI(metaPart))
	}
	if titleW+metaW > inner {
		metaPart = ""
		metaW = 0
		if titleW > inner {
			titlePart = lsTruncate(titlePart, inner)
			titleW = displayWidth(stripANSI(titlePart))
		}
	}
	fill := maxInt(0, inner-titleW-metaW)
	return cliPrismChar(p, leftCorner, 0, width, mode) +
		titlePart +
		cliPrismSpan(p, '─', 1+titleW, fill, width, mode) +
		metaPart +
		cliPrismChar(p, rightCorner, width-1, width, mode)
}

func cliPrismRow(p pickerPalette, width int, content string) string {
	inner := usageInnerWidth(width)
	return p.border() + " " + lsCell(content, inner) + " " + p.border()
}

func cliPrismBottomRule(p pickerPalette, width int) string {
	return cliPrismRule(p, width, "╰", "╯", "", "", cliPrismBottom)
}

func cliAccentColorAt(p pickerPalette, t float64, startRGB, endRGB [3]int, soft bool) [3]int {
	t = clamp01(t)
	var raw [3]int
	if soft {
		if t < 0.5 {
			raw = mixRGB(cliPrismSlate, startRGB, t/0.5)
		} else {
			raw = mixRGB(startRGB, endRGB, (t-0.5)/0.5)
		}
		if p.lightBG {
			return mixRGB(raw, p.bgBase(), 0.30)
		}
		return mixRGB(raw, p.bgBase(), 0.28)
	}
	if t < 0.42 {
		raw = mixRGB(startRGB, endRGB, t/0.42)
	} else {
		raw = mixRGB(endRGB, cliPrismSlate, (t-0.42)/0.58)
	}
	if p.lightBG {
		return mixRGB(raw, p.bgBase(), 0.18)
	}
	return mixRGB(raw, p.bgBase(), 0.10)
}

func cliAccentSpan(p pickerPalette, glyph rune, startCol, count, total int, startRGB, endRGB [3]int, soft bool) string {
	if count <= 0 {
		return ""
	}
	if p.depth != depthTruecolor {
		return p.borderRunes(glyph, count)
	}
	denom := float64(maxInt(1, total-1))
	var b strings.Builder
	for i := 0; i < count; i++ {
		c := cliAccentColorAt(p, float64(startCol+i)/denom, startRGB, endRGB, soft)
		b.WriteString(fmt.Sprintf("\x1b[38;2;%d;%d;%dm%c", c[0], c[1], c[2], glyph))
	}
	b.WriteString("\x1b[39m")
	return b.String()
}

func cliAccentChar(p pickerPalette, ch string, col, total int, startRGB, endRGB [3]int, soft bool) string {
	if p.depth != depthTruecolor {
		return p.seg(ch, p.borderFg(), false)
	}
	c := cliAccentColorAt(p, float64(col)/float64(maxInt(1, total-1)), startRGB, endRGB, soft)
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm%s\x1b[39m", c[0], c[1], c[2], ch)
}

func cliAccentRule(p pickerPalette, width int, leftCorner, rightCorner, title, meta string, startRGB, endRGB [3]int) string {
	inner := maxInt(2, width-2)
	titleW := 0
	titlePart := ""
	if strings.TrimSpace(stripANSI(title)) != "" {
		titlePart = cliAccentSpan(p, '─', 1, 1, width, startRGB, endRGB, false) + " " + title + " "
		titleW = displayWidth(stripANSI(titlePart))
	}
	metaW := 0
	metaPart := ""
	if strings.TrimSpace(stripANSI(meta)) != "" {
		metaPart = " " + meta + " " + cliAccentSpan(p, '─', width-2, 1, width, startRGB, endRGB, false)
		metaW = displayWidth(stripANSI(metaPart))
	}
	if titleW+metaW > inner {
		metaPart = ""
		metaW = 0
		if titleW > inner {
			titlePart = lsTruncate(titlePart, inner)
			titleW = displayWidth(stripANSI(titlePart))
		}
	}
	fill := maxInt(0, inner-titleW-metaW)
	return cliAccentChar(p, leftCorner, 0, width, startRGB, endRGB, false) +
		titlePart +
		cliAccentSpan(p, '─', 1+titleW, fill, width, startRGB, endRGB, false) +
		metaPart +
		cliAccentChar(p, rightCorner, width-1, width, startRGB, endRGB, false)
}

func cliAccentBottomRule(p pickerPalette, width int, startRGB, endRGB [3]int) string {
	inner := maxInt(2, width-2)
	return cliAccentChar(p, "╰", 0, width, startRGB, endRGB, true) +
		cliAccentSpan(p, '─', 1, inner, width, startRGB, endRGB, true) +
		cliAccentChar(p, "╯", width-1, width, startRGB, endRGB, true)
}

func cliToneStyleFor(p pickerPalette, tone cliTone) (string, [3]int) {
	switch tone {
	case cliToneAccent:
		return lsFgAccent(p), lsToneSky
	case cliToneOK:
		return lsFgOK(p), lsToneOK
	case cliToneWarn:
		return lsFgAmber(p), lsToneAmber
	case cliToneErr:
		return lsFgRose(p), lsToneRose
	case cliToneViolet:
		return lsFgViolet(p), lsToneViolet
	case cliToneSky:
		return lsFgSky(p), lsToneSky
	default:
		return lsFgHeading(p), lsToneMuted
	}
}

// renderMetricDeckLines 渲染并排对称的迷你 KPI 瓦片矩阵（供 cliHUD / aih ls / aih ss 共用）。
func renderMetricDeckLines(p pickerPalette, innerWidth int, cards []cliMetricCard) []string {
	if len(cards) == 0 {
		return nil
	}
	if innerWidth < 68 {
		specs := make([]lsChipSpec, 0, len(cards))
		for _, c := range cards {
			val := c.Value
			if c.Unit != "" {
				val += " " + c.Unit
			}
			fg, bgTone := cliToneStyleFor(p, c.Tone)
			specs = append(specs, lsChipSpec{label: strings.TrimSpace(c.Icon + " " + c.Label + " " + val), fg: fg, tone: bgTone})
		}
		return []string{lsPackChips(p, specs, innerWidth, "")}
	}

	cols := len(cards)
	if cols > 4 {
		cols = 4
	}
	for cols > 2 && (innerWidth-(cols-1)*2)/cols < 16 {
		cols--
	}
	gap := 2
	out := make([]string, 0, ((len(cards)+cols-1)/cols)*3)
	for start := 0; start < len(cards); start += cols {
		end := start + cols
		if end > len(cards) {
			end = len(cards)
		}
		batch := cards[start:end]
		n := len(batch)
		tileW := (innerWidth - (n-1)*gap) / n
		if tileW < 12 {
			specs := make([]lsChipSpec, 0, len(batch))
			for _, c := range batch {
				fg, bgTone := cliToneStyleFor(p, c.Tone)
				specs = append(specs, lsChipSpec{label: strings.TrimSpace(c.Icon + " " + c.Label + " " + c.Value), fg: fg, tone: bgTone})
			}
			out = append(out, lsPackChips(p, specs, innerWidth, ""))
			continue
		}
		rem := innerWidth - (n*tileW + (n-1)*gap)

		topParts := make([]string, 0, n)
		midParts := make([]string, 0, n)
		botParts := make([]string, 0, n)
		for idx, c := range batch {
			w := tileW
			if idx == n-1 && rem > 0 {
				w += rem
			}
			innerW := maxInt(6, w-4)
			fg, bgTone := cliToneStyleFor(p, c.Tone)
			bdrSGR := fg
			if p.depth == depthTruecolor {
				bc := mixRGB(bgTone, p.bgBase(), 0.34)
				if p.lightBG {
					bc = mixRGB(bgTone, p.bgBase(), 0.28)
				}
				bdrSGR = fmt.Sprintf("\x1b[38;2;%d;%d;%dm", bc[0], bc[1], bc[2])
			}
			headLabel := strings.TrimSpace(c.Icon + " " + c.Label)
			headStyled := p.seg(headLabel, fg, false)
			headW := displayWidth(headLabel)
			if headW > w-4 {
				headStyled = lsTruncate(headStyled, w-4)
				headW = displayWidth(stripANSI(headStyled))
			}
			topFill := maxInt(0, w-2-2-headW)
			var topLine string
			if w-2 >= headW+3 {
				topLine = p.seg("╭─", bdrSGR, false) + " " + headStyled + " " + p.seg(strings.Repeat("─", maxInt(0, topFill-1))+"╮", bdrSGR, false)
			} else {
				topLine = p.seg("╭"+strings.Repeat("─", maxInt(0, w-2))+"╮", bdrSGR, false)
			}

			valText := p.seg(c.Value, lsFgHeading(p), true)
			if strings.TrimSpace(c.Unit) != "" {
				valText += " " + p.dim(c.Unit)
			}
			valCell := lsCell(valText, innerW)
			if p.depth == depthTruecolor {
				bg := p.pillTintBG(bgTone)
				midParts = append(midParts, p.seg("│", bdrSGR, false)+bg+" "+cliKeepBG(valCell, bg)+" \x1b[49m"+p.seg("│", bdrSGR, false))
			} else {
				midParts = append(midParts, p.seg("│", bdrSGR, false)+" "+valCell+" "+p.seg("│", bdrSGR, false))
			}
			topParts = append(topParts, topLine)
			botParts = append(botParts, p.seg("╰"+strings.Repeat("─", maxInt(0, w-2))+"╯", bdrSGR, false))
		}
		sep := strings.Repeat(" ", gap)
		out = append(out, strings.Join(topParts, sep), strings.Join(midParts, sep), strings.Join(botParts, sep))
	}
	return out
}

// MetricDeck 渲染并排对称的迷你 KPI 瓦片矩阵（宽屏 4 列 / 中屏 3 或 2 列 / 窄屏自动折叠为胶囊）。
func (h *cliHUD) MetricDeck(cards []cliMetricCard) {
	if len(cards) == 0 {
		return
	}
	if h.inner < 68 {
		specs := make([]lsChipSpec, 0, len(cards))
		for _, c := range cards {
			val := c.Value
			if c.Unit != "" {
				val += " " + c.Unit
			}
			specs = append(specs, h.ChipSpec(strings.TrimSpace(c.Icon+" "+c.Label+" "+val), c.Tone))
		}
		h.Chips(specs)
		return
	}
	for _, line := range renderMetricDeckLines(h.p, h.inner, cards) {
		h.Row(line)
	}
}

// Chips 按行宽度自动换行装填对称胶囊徽章，确保关键 KPI 永不丢失或截断。
func (h *cliHUD) Chips(specs []lsChipSpec) {
	if len(specs) == 0 {
		return
	}
	var line []lsChipSpec
	used := 0
	flush := func() {
		if len(line) == 0 {
			return
		}
		h.Row(lsPackChips(h.p, line, h.inner, ""))
		line = nil
		used = 0
	}
	for _, spec := range specs {
		cw := displayWidth(spec.label) + 2
		need := cw
		if len(line) > 0 {
			need += 2
		}
		if len(line) > 0 && used+need > h.inner {
			flush()
			need = cw
		}
		line = append(line, spec)
		used += need
	}
	flush()
}

func (h *cliHUD) KV(key, value string, keyWidth int) {
	if keyWidth < 4 {
		keyWidth = 10
	}
	h.Row(lsCell(h.p.dim(key), keyWidth) + "  " + value)
}

// KVGrid 宽屏（>=84 内宽）双列对齐，窄屏自动堆叠为单列。
func (h *cliHUD) KVGrid(pairs []cliKV) {
	if len(pairs) == 0 {
		return
	}
	keyW := 10
	for _, pair := range pairs {
		kw := displayWidth(pair.Key)
		if kw > keyW && kw <= 18 {
			keyW = kw
		}
	}
	if h.inner < 84 || len(pairs) < 2 {
		for _, pair := range pairs {
			h.KV(pair.Key, pair.Value, keyW)
		}
		return
	}
	colW := (h.inner - 4) / 2
	for i := 0; i < len(pairs); i += 2 {
		left := lsCell(h.p.dim(pairs[i].Key), keyW) + "  " + lsCell(pairs[i].Value, maxInt(6, colW-keyW-2))
		if i+1 < len(pairs) {
			right := lsCell(h.p.dim(pairs[i+1].Key), keyW) + "  " + lsCell(pairs[i+1].Value, maxInt(6, colW-keyW-2))
			h.Row(lsCell(left, colW) + "    " + right)
		} else {
			h.Row(left)
		}
	}
}

func (h *cliHUD) toneStyle(tone cliTone) (string, [3]int) {
	return cliToneStyleFor(h.p, tone)
}

func (h *cliHUD) Badge(text string, tone cliTone) string {
	fg, bgTone := h.toneStyle(tone)
	return lsChip(h.p, text, fg, bgTone, "")
}

func (h *cliHUD) Paint(text string, tone cliTone, bold bool) string {
	fg, _ := h.toneStyle(tone)
	return h.p.seg(text, fg, bold)
}

func (h *cliHUD) ChipSpec(text string, tone cliTone) lsChipSpec {
	fg, bgTone := h.toneStyle(tone)
	return lsChipSpec{label: text, fg: fg, tone: bgTone}
}

// cliHighResBar 使用 1/8 字符块精度（▏▎▍▌▋▊▉█）渲染 Truecolor 平滑渐变进度条。
func cliHighResBar(p pickerPalette, ratio float64, cells int, fromRGB, toRGB [3]int) string {
	if cells < 3 {
		cells = 3
	}
	if math.IsNaN(ratio) || math.IsInf(ratio, 0) {
		ratio = 0
	}
	ratio = clamp01(ratio)
	eighths := int(math.Round(ratio * float64(cells*8)))
	if ratio > 0 && eighths == 0 {
		eighths = 1
	}
	full := eighths / 8
	rem := eighths % 8
	partials := [8]rune{' ', '▏', '▎', '▍', '▌', '▋', '▊', '▉'}

	colorAt := func(pos int) [3]int {
		t := 0.5
		if cells > 1 {
			t = float64(pos) / float64(cells-1)
		}
		return p.adaptForeground(mixRGB(fromRGB, toRGB, t))
	}

	var b strings.Builder
	for i := 0; i < full; i++ {
		if p.depth == depthTruecolor {
			c := colorAt(i)
			b.WriteString(fmt.Sprintf("\x1b[38;2;%d;%d;%dm█\x1b[39m", c[0], c[1], c[2]))
		} else {
			b.WriteString(p.seg("█", lsFgAccent(p), false))
		}
	}
	drawn := full
	if rem > 0 && full < cells {
		if p.depth == depthTruecolor {
			c := colorAt(full)
			b.WriteString(fmt.Sprintf("\x1b[38;2;%d;%d;%dm%c\x1b[39m", c[0], c[1], c[2], partials[rem]))
		} else {
			b.WriteString(p.seg(string(partials[rem]), lsFgAccent(p), false))
		}
		drawn++
	}
	if rest := cells - drawn; rest > 0 {
		emptySGR := p.fgPrefix([3]int{92, 108, 128}, 240, 90)
		b.WriteString(p.seg(strings.Repeat("·", rest), emptySGR, false))
	}
	return b.String()
}

// ThermalBar 渲染高精度 1/8 块 Truecolor 热力渐变条（高余量翠绿 -> 中余量琥珀 -> 低余量玫瑰红）。
func (h *cliHUD) ThermalBar(remainPct float64, cells int) string {
	return cliThermalBar(h.p, remainPct, cells, "█", "·")
}

func cliThermalBar(p pickerPalette, remainPct float64, cells int, fillGlyph, emptyGlyph string) string {
	if cells < 3 {
		cells = 3
	}
	if math.IsNaN(remainPct) || math.IsInf(remainPct, 0) {
		remainPct = 0
	}
	if remainPct < 0 {
		remainPct = 0
	}
	if remainPct > 100 {
		remainPct = 100
	}
	if p.depth == depthTruecolor && fillGlyph == "█" {
		okRGB := [3]int{16, 185, 129}
		warnRGB := [3]int{245, 158, 11}
		errRGB := [3]int{244, 63, 94}
		var base [3]int
		switch {
		case remainPct >= 50:
			base = mixRGB(warnRGB, okRGB, (remainPct-50)/50.0)
		case remainPct >= 20:
			base = mixRGB(errRGB, warnRGB, (remainPct-20)/30.0)
		default:
			base = errRGB
		}
		tip := mixRGB(base, [3]int{255, 255, 255}, 0.28)
		if p.lightBG {
			tip = mixRGB(base, [3]int{15, 23, 42}, 0.16)
		}
		return cliHighResBar(p, remainPct/100.0, cells, mixRGB(base, p.bgBase(), 0.20), tip)
	}

	filled := int(math.Round(remainPct / 100.0 * float64(cells)))
	if remainPct > 0 && filled == 0 {
		filled = 1
	}
	if filled > cells {
		filled = cells
	}
	var b strings.Builder
	if filled > 0 {
		if p.depth == depthTruecolor {
			okRGB := [3]int{74, 222, 128}
			warnRGB := [3]int{251, 191, 36}
			errRGB := [3]int{251, 113, 133}
			var base [3]int
			switch {
			case remainPct >= 50:
				base = mixRGB(warnRGB, okRGB, (remainPct-50)/50.0)
			case remainPct >= 20:
				base = mixRGB(errRGB, warnRGB, (remainPct-20)/30.0)
			default:
				base = errRGB
			}
			tip := mixRGB(base, [3]int{255, 255, 255}, 0.34)
			if p.lightBG {
				tip = mixRGB(base, [3]int{15, 23, 42}, 0.20)
			}
			tail := mixRGB(base, p.bgBase(), 0.22)
			for i := 0; i < filled; i++ {
				t := 0.5
				if filled > 1 {
					t = float64(i) / float64(filled-1)
				}
				var c [3]int
				if t < 0.65 {
					c = mixRGB(tail, base, t/0.65)
				} else {
					c = mixRGB(base, tip, (t-0.65)/0.35)
				}
				c = p.adaptForeground(c)
				b.WriteString(fmt.Sprintf("\x1b[38;2;%d;%d;%dm%s\x1b[39m", c[0], c[1], c[2], fillGlyph))
			}
		} else {
			barSGR := p.fgPrefix([3]int{248, 113, 113}, 203, 31)
			switch {
			case remainPct >= 50:
				barSGR = p.fgPrefix([3]int{74, 222, 128}, 78, 32)
			case remainPct >= 20:
				barSGR = p.fgPrefix([3]int{251, 191, 36}, 214, 33)
			}
			b.WriteString(p.seg(strings.Repeat(fillGlyph, filled), barSGR, false))
		}
	}
	if rest := cells - filled; rest > 0 {
		emptySGR := p.fgPrefix([3]int{108, 118, 132}, 240, 90)
		b.WriteString(p.seg(strings.Repeat(emptyGlyph, rest), emptySGR, false))
	}
	return b.String()
}

// KeycapFooter 渲染 OpenFactory 风格键帽底栏（自动按宽换行）。
func (h *cliHUD) KeycapFooter(pairs [][2]string) {
	if len(pairs) == 0 {
		return
	}
	h.Divider()
	var parts []string
	used := 0
	flush := func() {
		if len(parts) == 0 {
			return
		}
		h.Row(strings.Join(parts, "  "))
		parts = nil
		used = 0
	}
	tones := []cliTone{cliToneAccent, cliToneViolet, cliToneOK, cliToneErr}
	toneIdx := 0
	for _, pair := range pairs {
		key := strings.TrimSpace(pair[0])
		label := strings.TrimSpace(pair[1])
		if key == "" {
			continue
		}
		fg, bgTone := h.toneStyle(tones[toneIdx%len(tones)])
		toneIdx++
		capStr := h.p.keycapTone(key, fg, bgTone, "")
		item := capStr
		w := displayWidth(key) + 2
		if label != "" {
			item += " " + h.p.dim(label)
			w += 1 + displayWidth(label)
		}
		need := w
		if len(parts) > 0 {
			need += 2
		}
		if len(parts) > 0 && used+need > h.inner {
			flush()
			need = w
		}
		parts = append(parts, item)
		used += need
	}
	flush()
}

// Footer 兼容已有调用，自动将命令提示渲染为雕塑感键帽胶囊。
func (h *cliHUD) Footer(hints ...string) {
	if len(hints) == 0 {
		return
	}
	pairs := make([][2]string, 0, len(hints))
	for _, hint := range hints {
		hint = strings.TrimSpace(hint)
		if hint != "" {
			pairs = append(pairs, [2]string{hint, ""})
		}
	}
	h.KeycapFooter(pairs)
}

func (h *cliHUD) Render() string {
	out := make([]string, len(h.lines), len(h.lines)+1)
	copy(out, h.lines)
	out = append(out, cliPrismBottomRule(h.p, h.width))
	return strings.Join(out, "\n") + "\n"
}

func (h *cliHUD) WriteTo(w io.Writer) {
	_, _ = fmt.Fprint(w, h.Render())
}

// cliPadRightCenter 辅助检查多字节字符安全宽度。
func cliSafeRunesWidth(s string) int {
	w := 0
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if size <= 0 {
			size = 1
		}
		w += displayRuneWidth(r)
		i += size
	}
	return w
}
