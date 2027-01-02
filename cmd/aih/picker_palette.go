package main

import (
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/term"
)

type pickerDepth int

const (
	depthNone pickerDepth = iota
	depthBasic
	depth256
	depthTruecolor
)

func detectPickerDepth() pickerDepth {
	if strings.TrimSpace(os.Getenv("NO_COLOR")) != "" {
		return depthNone
	}
	term := strings.ToLower(strings.TrimSpace(os.Getenv("TERM")))
	if term == "dumb" || term == "" {
		return depthNone
	}
	ct := strings.ToLower(os.Getenv("COLORTERM"))
	if ct == "truecolor" || ct == "24bit" {
		return depthTruecolor
	}
	if strings.Contains(term, "256color") {
		return depth256
	}
	return depthBasic
}

// pickerPalette 感知当前终端的真实底色，所有前景色按底色自动做 WCAG 对比度校准，
// 所有底色芯片/选中行都从终端底色派生柔和色调，不再硬铺黑色块（白底终端上尤其干净）。
type pickerPalette struct {
	depth   pickerDepth
	bgRGB   [3]int
	lightBG bool
}

var pickerBGState = struct {
	sync.RWMutex
	rgb   [3]int
	light bool
	set   bool
}{}

func colorFGBGBackground(s string) ([3]int, bool) {
	parts := strings.Split(s, ";")
	for i := len(parts) - 1; i >= 0; i-- {
		t := strings.TrimSpace(parts[i])
		if t == "" || strings.EqualFold(t, "default") {
			continue
		}
		n, err := strconv.Atoi(t)
		if err != nil || n < 0 || n > 15 {
			return [3]int{}, false
		}
		base := [16][3]int{
			{0, 0, 0}, {170, 0, 0}, {0, 170, 0}, {170, 85, 0},
			{0, 0, 170}, {170, 0, 170}, {0, 170, 170}, {205, 205, 205},
			{85, 85, 85}, {255, 85, 85}, {85, 255, 85}, {255, 255, 85},
			{85, 85, 255}, {255, 85, 255}, {85, 255, 255}, {255, 255, 255},
		}
		c := base[n]
		return c, relLuminance(c) > 0.42
	}
	return [3]int{}, false
}

func envThemeOverrideBackground() ([3]int, bool) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("AIH_TUI_THEME"))) {
	case "light":
		return [3]int{248, 249, 251}, true
	case "dark":
		return [3]int{14, 18, 26}, true
	default:
		return [3]int{}, false
	}
}

func setPickerTerminalBackground(bg [3]int, ok bool) {
	if c, ov := envThemeOverrideBackground(); ov {
		bg, ok = c, true
	}
	if !ok {
		if c, okC := colorFGBGBackground(os.Getenv("COLORFGBG")); okC {
			bg, ok = c, true
		}
	}
	if !ok {
		bg = [3]int{14, 18, 26}
	}
	pickerBGState.Lock()
	pickerBGState.rgb = bg
	pickerBGState.light = relLuminance(bg) > 0.42
	pickerBGState.set = true
	pickerBGState.Unlock()
}

func pickerBackgroundResolved() bool {
	pickerBGState.RLock()
	resolved := pickerBGState.set
	pickerBGState.RUnlock()
	return resolved
}

func currentPickerBackground() ([3]int, bool) {
	if c, ov := envThemeOverrideBackground(); ov {
		return c, relLuminance(c) > 0.42
	}
	pickerBGState.RLock()
	rgb, set := pickerBGState.rgb, pickerBGState.set
	pickerBGState.RUnlock()
	if !set {
		if c, okC := colorFGBGBackground(os.Getenv("COLORFGBG")); okC {
			return c, relLuminance(c) > 0.42
		}
		return [3]int{14, 18, 26}, false
	}
	return rgb, relLuminance(rgb) > 0.42
}

func newPickerPalette() pickerPalette {
	bg, light := currentPickerBackground()
	return pickerPalette{depth: detectPickerDepth(), bgRGB: bg, lightBG: light}
}

// staticCommandPalette 给非全屏静态命令（--help、aih provider ls 等）安全探测底色：
// 非 TTY 或 NO_COLOR 下返回 depthNone 纯文本；TTY 下临时 MakeRaw 做一次短超时 OSC 11 探测并立即恢复 termios，
// 避免 canonical 模式把 OSC 回复留在行缓冲里污染用户 shell 输入。
func staticCommandPalette(stdin io.Reader, stdout io.Writer) pickerPalette {
	if !terminalWriterIsTTY(stdout) || detectPickerDepth() == depthNone {
		return pickerPalette{depth: depthNone}
	}
	// A process has one terminal theme. Do not repeat a 90ms OSC probe for
	// every help/HUD component and again when its viewport takes ownership.
	if pickerBackgroundResolved() || ofIsAltScreenHeld() {
		return newPickerPalette()
	}
	if file, ok := stdin.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
		if prev, err := term.MakeRaw(int(file.Fd())); err == nil {
			bg, ok, earlyKeys := queryTerminalBackground(file, stdout)
			stashPickerInput(earlyKeys)
			_ = term.Restore(int(file.Fd()), prev)
			setPickerTerminalBackground(bg, ok)
			return newPickerPalette()
		}
	}
	return newPickerPalette()
}

func (p pickerPalette) bgBase() [3]int {
	if p.bgRGB == [3]int{0, 0, 0} && !p.lightBG {
		return [3]int{14, 18, 26}
	}
	return p.bgRGB
}

func linearizeSRGB(v float64) float64 {
	v /= 255.0
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

func relLuminance(rgb [3]int) float64 {
	r := linearizeSRGB(float64(rgb[0]))
	g := linearizeSRGB(float64(rgb[1]))
	b := linearizeSRGB(float64(rgb[2]))
	return 0.2126*r + 0.7152*g + 0.0722*b
}

func wcagContrast(a, b [3]int) float64 {
	la, lb := relLuminance(a), relLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func rgbToHSL(c [3]int) (h, s, l float64) {
	r, g, b := float64(c[0])/255, float64(c[1])/255, float64(c[2])/255
	maxV := math.Max(r, math.Max(g, b))
	minV := math.Min(r, math.Min(g, b))
	l = (maxV + minV) / 2
	if maxV == minV {
		return 0, 0, l
	}
	d := maxV - minV
	if l > 0.5 {
		s = d / (2 - maxV - minV)
	} else {
		s = d / (maxV + minV)
	}
	switch maxV {
	case r:
		h = (g - b) / d
		if g < b {
			h += 6
		}
	case g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	h /= 6
	return h, s, l
}

func hueChannel(p, q, t float64) float64 {
	if t < 0 {
		t += 1
	}
	if t > 1 {
		t -= 1
	}
	switch {
	case t < 1.0/6.0:
		return p + (q-p)*6.0*t
	case t < 0.5:
		return q
	case t < 2.0/3.0:
		return p + (q-p)*(2.0/3.0-t)*6.0
	default:
		return p
	}
}

func hslToRGB(h, s, l float64) [3]int {
	h, s, l = clamp01(h), clamp01(s), clamp01(l)
	if s == 0 {
		v := int(math.Round(l * 255))
		return [3]int{v, v, v}
	}
	q := l * (1 + s)
	if l >= 0.5 {
		q = l + s - l*s
	}
	p := 2*l - q
	return [3]int{
		int(math.Round(hueChannel(p, q, h+1.0/3.0) * 255)),
		int(math.Round(hueChannel(p, q, h) * 255)),
		int(math.Round(hueChannel(p, q, h-1.0/3.0) * 255)),
	}
}

func mixRGB(a, b [3]int, t float64) [3]int {
	t = clamp01(t)
	return [3]int{
		int(math.Round(float64(a[0])*(1-t) + float64(b[0])*t)),
		int(math.Round(float64(a[1])*(1-t) + float64(b[1])*t)),
		int(math.Round(float64(a[2])*(1-t) + float64(b[2])*t)),
	}
}

// adaptForeground 保留色相语义、柔化刺眼荧光饱和度，并把亮度调到在当前底色上对比度 ≥5.2，
// 保证即使在选中行/胶囊浅底上文本对比度也 ≥4.5。
func (p pickerPalette) adaptForeground(rgb [3]int) [3]int {
	key := [6]int{rgb[0], rgb[1], rgb[2], p.bgBase()[0], p.bgBase()[1], p.bgBase()[2]}
	if v, ok := fgAdaptCache.Load(key); ok {
		return v.([3]int)
	}
	h, s, lOrig := rgbToHSL(rgb)
	maxC := maxInt(rgb[0], maxInt(rgb[1], rgb[2]))
	minC := minInt(rgb[0], minInt(rgb[1], rgb[2]))
	chroma := maxC - minC
	avg := (rgb[0] + rgb[1] + rgb[2]) / 3

	sT := s
	minCR := 5.0
	idealL := 0.70
	if chroma < 28 {
		sT = 0.06
		if p.lightBG {
			if avg >= 150 {
				minCR, idealL = 10.0, 0.18
			} else {
				minCR, idealL = 5.8, 0.35
			}
		} else {
			if avg >= 150 {
				minCR, idealL = 10.0, 0.90
			} else {
				minCR, idealL = 6.0, 0.68
			}
		}
	} else {
		sT = clamp01(math.Min(math.Max(s*1.08, 0.62), 0.88))
		if p.lightBG {
			minCR, idealL = 5.0, 0.33
		} else {
			minCR, idealL = 6.0, 0.72
		}
	}
	base := p.bgBase()
	bestL := idealL
	bestDiff := math.MaxFloat64
	fallbackL := lOrig
	maxCR := 0.0
	for i := 0; i <= 84; i++ {
		l := 0.08 + float64(i)*0.01
		cand := hslToRGB(h, sT, l)
		cr := wcagContrast(cand, base)
		if cr > maxCR {
			maxCR, fallbackL = cr, l
		}
		if cr >= minCR {
			diff := math.Abs(l - idealL)
			if diff < bestDiff {
				bestDiff, bestL = diff, l
			}
		}
	}
	if bestDiff == math.MaxFloat64 {
		bestL = fallbackL
	}
	out := hslToRGB(h, sT, bestL)
	fgAdaptCache.Store(key, out)
	return out
}

var (
	fgAdaptCache sync.Map
	xtermOnce    sync.Once
	xtermPalette [256][3]int
	xterm256Memo sync.Map
)

func buildXtermPalette() {
	base := [16][3]int{
		{0, 0, 0}, {128, 0, 0}, {0, 128, 0}, {128, 128, 0},
		{0, 0, 128}, {128, 0, 128}, {0, 128, 128}, {192, 192, 192},
		{128, 128, 128}, {255, 0, 0}, {0, 255, 0}, {255, 255, 0},
		{0, 0, 255}, {255, 0, 255}, {0, 255, 255}, {255, 255, 255},
	}
	for i := 0; i < 16; i++ {
		xtermPalette[i] = base[i]
	}
	levels := [6]int{0, 95, 135, 175, 215, 255}
	idx := 16
	for r := 0; r < 6; r++ {
		for g := 0; g < 6; g++ {
			for b := 0; b < 6; b++ {
				xtermPalette[idx] = [3]int{levels[r], levels[g], levels[b]}
				idx++
			}
		}
	}
	for i := 0; i < 24; i++ {
		v := 8 + i*10
		xtermPalette[232+i] = [3]int{v, v, v}
	}
}

// nearestXterm256 只在 16–255 固定调色板段里选最近色，避开可被主题重定义的 0–15。
func nearestXterm256(rgb [3]int) int {
	if v, ok := xterm256Memo.Load(rgb); ok {
		return v.(int)
	}
	xtermOnce.Do(buildXtermPalette)
	best, bestD := 16, math.MaxInt64
	for i := 16; i < 256; i++ {
		c := xtermPalette[i]
		dr, dg, db := rgb[0]-c[0], rgb[1]-c[1], rgb[2]-c[2]
		d := dr*dr + dg*dg + db*db
		if d < bestD {
			bestD, best = d, i
		}
	}
	xterm256Memo.Store(rgb, best)
	return best
}

func sgr16ForRGB(rgb [3]int, lightBG bool) int {
	h, s, _ := rgbToHSL(rgb)
	if s < 0.18 {
		if lightBG {
			return 30
		}
		return 97
	}
	idx := int(math.Round(h*6)) % 6
	darkCodes := [6]int{31, 33, 32, 36, 34, 35}
	lightCodes := [6]int{91, 93, 92, 96, 94, 95}
	if lightBG {
		return darkCodes[idx]
	}
	return lightCodes[idx]
}

func (p pickerPalette) fgPrefix(rgb [3]int, c256, c16 int) string {
	if p.depth == depthNone {
		return ""
	}
	adj := p.adaptForeground(rgb)
	switch p.depth {
	case depthTruecolor:
		return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", adj[0], adj[1], adj[2])
	case depth256:
		return fmt.Sprintf("\x1b[38;5;%dm", nearestXterm256(adj))
	case depthBasic:
		if c16 == 0 {
			return ""
		}
		return fmt.Sprintf("\x1b[%dm", sgr16ForRGB(adj, p.lightBG))
	default:
		return ""
	}
}

func (p pickerPalette) bgSGR(rgb [3]int) string {
	switch p.depth {
	case depthTruecolor:
		return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", rgb[0], rgb[1], rgb[2])
	case depth256:
		return fmt.Sprintf("\x1b[48;5;%dm", nearestXterm256(rgb))
	default:
		return ""
	}
}

func (p pickerPalette) surfaceBG() string {
	if p.lightBG {
		return p.bgSGR(mixRGB(p.bgBase(), [3]int{196, 210, 226}, 0.45))
	}
	return p.bgSGR(mixRGB(p.bgBase(), [3]int{70, 92, 122}, 0.30))
}

func (p pickerPalette) chipBG() string {
	if p.lightBG {
		return p.bgSGR(mixRGB(p.bgBase(), [3]int{214, 224, 236}, 0.55))
	}
	return p.bgSGR(mixRGB(p.bgBase(), [3]int{76, 96, 126}, 0.38))
}

func (p pickerPalette) selectedRowBG() string {
	if p.lightBG {
		return p.bgSGR(mixRGB(p.bgBase(), [3]int{2, 132, 199}, 0.18))
	}
	return p.bgSGR(mixRGB(p.bgBase(), [3]int{14, 165, 233}, 0.28))
}

func (p pickerPalette) accentTintBG() string {
	if p.lightBG {
		return p.bgSGR(mixRGB(p.bgBase(), [3]int{125, 211, 252}, 0.24))
	}
	return p.bgSGR(mixRGB(p.bgBase(), [3]int{14, 165, 233}, 0.18))
}

func (p pickerPalette) warnBG() string {
	if p.lightBG {
		return p.bgSGR(mixRGB(p.bgBase(), [3]int{251, 191, 36}, 0.24))
	}
	return p.bgSGR(mixRGB(p.bgBase(), [3]int{245, 158, 11}, 0.20))
}

// borderFg 直接给柔和的边框前景色，不参与正文对比度增强，避免白底上边框变成粗黑线。
func (p pickerPalette) borderFg() string {
	if p.depth == depthNone {
		return ""
	}
	if p.lightBG {
		switch p.depth {
		case depthTruecolor:
			return "\x1b[38;2;148;163;184m"
		case depth256:
			return "\x1b[38;5;247m"
		default:
			return "\x1b[30m"
		}
	}
	switch p.depth {
	case depthTruecolor:
		return "\x1b[38;2;68;94;126m"
	case depth256:
		return "\x1b[38;5;242m"
	default:
		return "\x1b[90m"
	}
}

func (p pickerPalette) border() string {
	if p.depth == depthNone {
		return "│"
	}
	return p.borderFg() + "│" + "\x1b[39m"
}

func (p pickerPalette) borderRunes(r rune, count int) string {
	if count <= 0 {
		return ""
	}
	s := strings.Repeat(string(r), count)
	if p.depth == depthNone {
		return s
	}
	return p.borderFg() + s + "\x1b[39m"
}

func (p pickerPalette) seg(text, fgSGR string, bold bool) string {
	if p.depth == depthNone {
		return text
	}
	prefix := fgSGR
	if bold {
		prefix = "\x1b[1m" + prefix
	}
	if prefix == "" {
		return text
	}
	return prefix + text + "\x1b[22;39m"
}

func (p pickerPalette) dim(text string) string {
	return p.seg(text, p.fgPrefix([3]int{125, 136, 150}, 245, 90), false)
}

func (p pickerPalette) restoreLineBG(bgSGR string) string {
	if p.depth == depthNone {
		return ""
	}
	if bgSGR != "" {
		return "\x1b[22;39;27m" + bgSGR
	}
	return "\x1b[22;39;49;27m"
}

func (p pickerPalette) keycap(key, bgSGR string) string {
	switch p.depth {
	case depthTruecolor, depth256:
		bg := p.chipBG()
		fg := p.fgPrefix([3]int{232, 238, 248}, 0, 0)
		return bg + fg + "\x1b[1m " + key + " " + p.restoreLineBG(bgSGR)
	case depthBasic:
		return "\x1b[7m " + key + " \x1b[27m" + bgSGR
	default:
		return "[" + key + "]"
	}
}

func (p pickerPalette) keycapTone(key, fgSGR string, tone [3]int, bgSGR string) string {
	switch p.depth {
	case depthTruecolor, depth256:
		bg := p.pillTintBG(tone)
		return bg + fgSGR + "\x1b[1m " + key + " " + p.restoreLineBG(bgSGR)
	case depthBasic:
		return "\x1b[7m " + key + " \x1b[27m" + bgSGR
	default:
		return "[" + key + "]"
	}
}

func (p pickerPalette) pillTintBG(tone [3]int) string {
	// 白底终端得到同色相 pastel 浅彩胶囊，深色终端得到宝石色轻底胶囊
	ratio := 0.22
	if p.lightBG {
		ratio = 0.16
	}
	return p.bgSGR(mixRGB(p.bgBase(), tone, ratio))
}

func (p pickerPalette) pill(icon, label string, count int, iconSGR string, warnWhenNonZero bool, bgSGR string) string {
	return p.pillTone(icon, label, count, iconSGR, [3]int{148, 163, 184}, warnWhenNonZero, bgSGR)
}

func (p pickerPalette) pillTone(icon, label string, count int, iconSGR string, tone [3]int, warnWhenNonZero bool, bgSGR string) string {
	if count <= 0 {
		return p.dim(icon + " " + label + " 0")
	}
	text := icon + " " + label + " " + fmt.Sprint(count)
	if p.depth == depth256 || p.depth == depthTruecolor {
		bg := p.pillTintBG(tone)
		return bg + " " + iconSGR + text + " " + p.restoreLineBG(bgSGR)
	}
	return p.seg(text, iconSGR, warnWhenNonZero)
}

func (p pickerPalette) providerRGB(provider string) [3]int {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "codex":
		return [3]int{16, 185, 129}
	case "claude":
		return [3]int{249, 115, 22}
	case "agy":
		return [3]int{168, 85, 247}
	case "gemini":
		return [3]int{56, 189, 248}
	case "kimi":
		return [3]int{99, 102, 241}
	case "qoder", "qodercn":
		return [3]int{245, 158, 11}
	case "opencode":
		return [3]int{20, 184, 166}
	case "grok":
		return [3]int{192, 132, 252}
	case "codebuddy", "codebuddycn":
		return [3]int{59, 130, 246}
	case "workbuddy", "workbuddycn":
		return [3]int{167, 139, 250}
	case "zcode":
		return [3]int{34, 211, 238}
	case "cline":
		return [3]int{94, 234, 212}
	default:
		return [3]int{56, 189, 248}
	}
}

func (p pickerPalette) providerColor(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "claude":
		return p.fgPrefix([3]int{222, 138, 98}, 215, 33)
	case "codex":
		return p.fgPrefix([3]int{74, 204, 158}, 79, 32)
	case "codebuddy", "codebuddycn":
		return p.fgPrefix([3]int{108, 152, 255}, 111, 34)
	case "gemini", "agy":
		return p.fgPrefix([3]int{96, 165, 250}, 75, 34)
	case "grok":
		return p.fgPrefix([3]int{186, 138, 255}, 141, 35)
	case "qoder", "qodercn":
		return p.fgPrefix([3]int{244, 182, 80}, 214, 33)
	case "opencode":
		return p.fgPrefix([3]int{96, 214, 210}, 80, 36)
	case "kimi":
		return p.fgPrefix([3]int{150, 170, 255}, 147, 34)
	default:
		return p.fgPrefix([3]int{170, 185, 205}, 250, 37)
	}
}

// extractOSC11 从字节缓冲里提取完整的 OSC 11 背景色应答（BEL 或 ST 结束），
// 返回解析出的 RGB、该应答是否完整到达、去掉该 OSC 后的剩余输入字节。
func extractOSC11(buf []byte) ([3]int, bool, []byte) {
	s := string(buf)
	lower := strings.ToLower(s)
	for _, prefix := range []string{"\x1b]11;", "\x9d11;"} {
		idx := strings.Index(lower, strings.ToLower(prefix))
		if idx < 0 {
			continue
		}
		bodyStart := idx + len(prefix)
		for end := bodyStart; end < len(s); end++ {
			isEnd := s[end] == 0x07
			isST := s[end] == 0x1b && end+1 < len(s) && s[end+1] == '\\'
			if isEnd || isST {
				adv := 1
				if isST {
					adv = 2
				}
				val := s[bodyStart:end]
				rgb, ok := parseOSCColor(val)
				rest := append([]byte{}, buf[:idx]...)
				rest = append(rest, buf[end+adv:]...)
				if !ok {
					return [3]int{}, false, rest
				}
				return rgb, true, rest
			}
		}
	}
	return [3]int{}, false, append([]byte(nil), buf...)
}

// stripPartialOSC 清掉超时未收全的 OSC 片段，避免半截 \x1b] 泄漏进读键解码器。
func stripPartialOSC(buf []byte) []byte {
	out := make([]byte, 0, len(buf))
	for i := 0; i < len(buf); i++ {
		if buf[i] == 0x1b && i+1 < len(buf) && buf[i+1] == ']' {
			j := i + 2
			for j < len(buf) && buf[j] != 0x07 {
				if buf[j] == 0x1b && j+1 < len(buf) && buf[j+1] == '\\' {
					break
				}
				j++
			}
			if j < len(buf) && buf[j] == 0x07 {
				i = j
				continue
			}
			return out
		}
		out = append(out, buf[i])
	}
	return out
}

func parseOSCColor(v string) ([3]int, bool) {
	v = strings.TrimSpace(strings.ToLower(v))
	if strings.HasPrefix(v, "#") {
		hex := v[1:]
		if len(hex) == 6 {
			r, e1 := strconv.ParseUint(hex[0:2], 16, 8)
			g, e2 := strconv.ParseUint(hex[2:4], 16, 8)
			b, e3 := strconv.ParseUint(hex[4:6], 16, 8)
			if e1 == nil && e2 == nil && e3 == nil {
				return [3]int{int(r), int(g), int(b)}, true
			}
		}
		return [3]int{}, false
	}
	if strings.HasPrefix(v, "rgb:") || strings.HasPrefix(v, "rgba:") {
		colon := strings.Index(v, ":")
		parts := strings.Split(v[colon+1:], "/")
		if len(parts) < 3 {
			return [3]int{}, false
		}
		rgb := [3]int{}
		for i := 0; i < 3; i++ {
			h := parts[i]
			if len(h) < 1 || len(h) > 4 {
				return [3]int{}, false
			}
			n, err := strconv.ParseUint(h, 16, 16)
			if err != nil {
				return [3]int{}, false
			}
			maxV := uint64(1<<(4*len(h))) - 1
			rgb[i] = int(n * 255 / maxV)
		}
		return rgb, true
	}
	return [3]int{}, false
}
