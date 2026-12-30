package main

import (
	"fmt"
	"io"
	"math"
	"strings"
)

// cli_hud.go：全站 CLI 共享的自适应终端 HUD 渲染套件。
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

type cliKV struct {
	Key   string
	Value string
}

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
	titleStyled := p.seg(title, lsFgAccent(p), true)
	metaStyled := ""
	if strings.TrimSpace(meta) != "" {
		metaStyled = p.dim(meta)
	}
	h.lines = append(h.lines, usageRoundedRule(p, w, "╭", "╮", titleStyled, metaStyled))
	return h, true
}

func (h *cliHUD) Section(title, meta string) {
	t := ""
	if strings.TrimSpace(title) != "" {
		t = h.p.seg(title, lsFgHeading(h.p), true)
	}
	m := ""
	if strings.TrimSpace(meta) != "" {
		m = h.p.dim(meta)
	}
	h.lines = append(h.lines, usageRoundedRule(h.p, h.width, "├", "┤", t, m))
}

func (h *cliHUD) Divider() {
	h.lines = append(h.lines, usageRoundedRule(h.p, h.width, "├", "┤", "", ""))
}

func (h *cliHUD) Row(content string) {
	h.lines = append(h.lines, usageRoundedRow(h.p, h.width, content))
}

func (h *cliHUD) Empty(msg string) {
	h.Row(h.p.dim(msg))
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
	switch tone {
	case cliToneAccent:
		return lsFgAccent(h.p), lsToneSky
	case cliToneOK:
		return lsFgOK(h.p), lsToneOK
	case cliToneWarn:
		return lsFgAmber(h.p), lsToneAmber
	case cliToneErr:
		return lsFgRose(h.p), lsToneRose
	case cliToneViolet:
		return lsFgViolet(h.p), lsToneViolet
	case cliToneSky:
		return lsFgSky(h.p), lsToneSky
	default:
		return lsFgHeading(h.p), lsToneMuted
	}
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

// ThermalBar 渲染 Truecolor 热力渐变条（高余量翠绿 -> 中余量琥珀 -> 低余量玫瑰红）。
func (h *cliHUD) ThermalBar(remainPct float64, cells int) string {
	return cliThermalBar(h.p, remainPct, cells, "▰", "▱")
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

func (h *cliHUD) Footer(hints ...string) {
	if len(hints) == 0 {
		return
	}
	h.Divider()
	parts := make([]string, 0, len(hints))
	for _, hint := range hints {
		hint = strings.TrimSpace(hint)
		if hint != "" {
			parts = append(parts, h.p.dim(hint))
		}
	}
	if len(parts) > 0 {
		h.Row(strings.Join(parts, h.p.dim("  ·  ")))
	}
}

func (h *cliHUD) Render() string {
	out := make([]string, len(h.lines), len(h.lines)+1)
	copy(out, h.lines)
	out = append(out, usageRoundedBottom(h.p, h.width))
	return strings.Join(out, "\n") + "\n"
}

func (h *cliHUD) WriteTo(w io.Writer) {
	_, _ = fmt.Fprint(w, h.Render())
}
