package main

import (
	"fmt"
	"math"
	"os"
	"strings"
)

// of_draw.go：OpenFactory（AgentlyLabs/OpenFactory src/draw.mjs）式终端绘制原语。
// 设计语言：全屏无外框、单线圆角卡片且标题嵌在上边框、两端对齐的行、细线额度条、纯文字键位底栏。
// 配色克制：正文 / 暗字 / 单一粉色强调 + good / warn / bad 语义色；边框只在需要人处理或被选中时着色。
// 深色终端直接使用参考色值；浅色终端经 adaptForeground 校准对比度。每行显示宽度严格 <= 指定宽度。

var (
	ofText  = [3]int{222, 228, 238}
	ofDim   = [3]int{130, 140, 158}
	ofPink  = [3]int{34, 211, 238}
	ofDeep  = [3]int{168, 85, 247}
	ofGood  = [3]int{127, 209, 160}
	ofWarn  = [3]int{242, 192, 99}
	ofBad   = [3]int{242, 116, 96}
	ofWhite = [3]int{255, 255, 255}
)

type ofTone int

const (
	ofToneDim ofTone = iota
	ofTonePink
	ofToneWarn
	ofToneBad
	ofToneGood
)

// ofHere 标记卡片内被选中的行（与参考实现的 \u0001 同义，绘制前剥离）。
const ofHere = "\x01"

func ofPick(chosen bool, line string) string {
	if chosen {
		return ofHere + line
	}
	return line
}

// ofRGB 返回在当前终端底色上可读的前景色：
// 深色终端保留墨玉青岚色值；浅色（宣纸）终端映射为宋瓷矿物雅色（松烟墨 / 天青靛 / 紫棠黛 / 翠微竹青 / 赭石琥珀 / 朱砂绛红）。
func ofRGB(p pickerPalette, rgb [3]int) [3]int {
	if !p.lightBG {
		return rgb
	}
	switch rgb {
	case ofText, ofWhite:
		return [3]int{38, 46, 58} // 松烟正文墨（略柔于 L1 深墨标题）
	case ofDim:
		return [3]int{114, 125, 142} // 淡墨退后灰（与主指标拉开视觉字号感）
	case ofPink:
		return [3]int{14, 116, 144} // 天青靛
	case ofDeep:
		return [3]int{109, 40, 217} // 紫棠黛
	case ofGood:
		return [3]int{21, 128, 61} // 翠微竹青
	case ofWarn:
		return [3]int{168, 86, 12} // 赭石琥珀
	case ofBad:
		return [3]int{185, 28, 28} // 朱砂绛红
	default:
		return p.adaptForeground(rgb)
	}
}

func ofFG(p pickerPalette, rgb [3]int) string {
	switch p.depth {
	case depthTruecolor:
		return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", rgb[0], rgb[1], rgb[2])
	case depth256:
		return fmt.Sprintf("\x1b[38;5;%dm", nearestXterm256(rgb))
	case depthBasic:
		return fmt.Sprintf("\x1b[%dm", sgr16ForRGB(rgb, p.lightBG))
	default:
		return ""
	}
}

func ofBG(p pickerPalette, rgb [3]int) string {
	switch p.depth {
	case depthTruecolor:
		return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", rgb[0], rgb[1], rgb[2])
	case depth256:
		return fmt.Sprintf("\x1b[48;5;%dm", nearestXterm256(rgb))
	default:
		return ""
	}
}

// ofInk 给文字上色（语义色，自动适配深浅底）。
func ofInk(p pickerPalette, s string, rgb [3]int) string {
	if s == "" || p.depth == depthNone {
		return s
	}
	return ofFG(p, ofRGB(p, rgb)) + s + "\x1b[39m"
}

// ofRaw 给文字上原始色（不做对比度校准，用于边框 / 空轨道等装饰线）。
func ofRaw(p pickerPalette, s string, rgb [3]int) string {
	if s == "" || p.depth == depthNone {
		return s
	}
	return ofFG(p, rgb) + s + "\x1b[39m"
}

func ofBold(p pickerPalette, s string) string {
	if s == "" || p.depth == depthNone {
		return s
	}
	return "\x1b[1m" + s + "\x1b[22m"
}

func ofDimText(p pickerPalette, s string) string { return ofInk(p, s, ofDim) }

// ofLineRGB 是细线 / 空轨道色：深色用冷灰细线，浅色用宋式素绢淡灰。
func ofLineRGB(p pickerPalette) [3]int {
	if p.lightBG {
		return mixRGB(p.bgBase(), [3]int{118, 126, 142}, 0.34)
	}
	return mixRGB(p.bgBase(), ofDim, 0.28)
}

// ofRaisedRGB 是选中行 / 胶囊的抬升底色：浅色用浅青瓷玉洗，深色用微亮墨底。
func ofRaisedRGB(p pickerPalette) [3]int {
	if p.lightBG {
		return mixRGB(p.bgBase(), [3]int{14, 116, 144}, 0.08)
	}
	return mixRGB(p.bgBase(), ofWhite, 0.075)
}

func ofToneRGB(tone ofTone) ([3]int, bool) {
	switch tone {
	case ofTonePink:
		return ofPink, true
	case ofToneWarn:
		return ofWarn, true
	case ofToneBad:
		return ofBad, true
	case ofToneGood:
		return ofGood, true
	default:
		return ofDim, false
	}
}

// ofEdgeRGB 是卡片边框色：中性卡片用细线色，语义卡片向底色收 35%。
func ofEdgeRGB(p pickerPalette, tone ofTone) [3]int {
	rgb, colored := ofToneRGB(tone)
	if !colored {
		return ofLineRGB(p)
	}
	return mixRGB(ofRGB(p, rgb), p.bgBase(), 0.35)
}

// ofPill 是标签：同色相的安静底色上放彩色文字（浅色端用温和矿物宣纸淡底 + 深雅色字）。
func ofPill(p pickerPalette, words string, rgb [3]int) string {
	if p.depth == depthNone {
		return "[" + words + "]"
	}
	if p.lightBG {
		cal := ofRGB(p, rgb)
		bg := mixRGB(p.bgBase(), cal, 0.11)
		return ofBG(p, bg) + ofFG(p, cal) + " " + words + " \x1b[39m\x1b[49m"
	}
	fg := mixRGB(ofRGB(p, rgb), ofWhite, 0.12)
	bg := mixRGB(p.bgBase(), rgb, 0.17)
	return ofBG(p, bg) + ofFG(p, fg) + " " + words + " \x1b[39m\x1b[49m"
}

func ofSize(s string) int { return displayWidth(stripANSI(strings.ReplaceAll(s, ofHere, ""))) }

func ofCut(s string, most int) string {
	if most <= 0 {
		return ""
	}
	if ofSize(s) <= most {
		return s
	}
	return lsTruncate(s, most)
}

func ofPad(s string, to int) string {
	return s + strings.Repeat(" ", maxInt(0, to-ofSize(s)))
}

func ofLeft(s string, to int) string {
	return strings.Repeat(" ", maxInt(0, to-ofSize(s))) + s
}

// ofEnds 左侧文字 + 右侧文字，恰好 width 宽；放不下时先截断左侧。
func ofEnds(left, right string, width int) string {
	rw := ofSize(right)
	gap := 0
	if rw > 0 {
		gap = 1
	}
	if rw+gap > width {
		right = ""
		rw, gap = 0, 0
	}
	return ofPad(ofCut(left, width-rw-gap), width-rw) + right
}

// ofCard：细圆角线围住内容，标题嵌在上边框。被选中的行整行抬升，并以粉色标记。
func ofCard(p pickerPalette, title string, lines []string, width int, tone ofTone) []string {
	if width < 8 {
		width = 8
	}
	inner := width - 4
	edge := ofEdgeRGB(p, tone)
	titleRGB, _ := ofToneRGB(tone)
	head := ""
	if strings.TrimSpace(stripANSI(title)) != "" {
		head = " " + ofCut(title, inner-2) + " "
	}
	headStyled := head
	if head != "" && !strings.Contains(head, "\x1b[") {
		headStyled = ofInk(p, head, titleRGB)
	}
	out := make([]string, 0, len(lines)+2)
	out = append(out, ofRaw(p, "╭─", edge)+headStyled+ofRaw(p, strings.Repeat("─", maxInt(0, width-3-ofSize(head)))+"╮", edge))
	raised := ofBG(p, ofRaisedRGB(p))
	for _, line := range lines {
		here := strings.HasPrefix(line, ofHere)
		text := strings.TrimPrefix(line, ofHere)
		cell := ofPad(ofCut(text, inner), inner)
		if here && raised != "" {
			cell = strings.ReplaceAll(cell, "\x1b[49m", raised)
			cell = strings.ReplaceAll(cell, "\x1b[0m", "\x1b[0m"+raised)
			out = append(out, ofRaw(p, "│", edge)+raised+" "+cell+" \x1b[49m"+ofRaw(p, "│", edge))
			continue
		}
		out = append(out, ofRaw(p, "│", edge)+" "+cell+" "+ofRaw(p, "│", edge))
	}
	out = append(out, ofRaw(p, "╰"+strings.Repeat("─", width-2)+"╯", edge))
	return out
}

// ofMeter：细线额度条，已填部分 ━ 沿颜色渐变，空轨道 ─ 用细线色（参考 draw.mjs run）。
func ofMeter(p pickerPalette, pct float64, width int, from, to [3]int) string {
	if width <= 0 {
		return ""
	}
	if math.IsNaN(pct) || math.IsInf(pct, 0) {
		pct = 0
	}
	pct = math.Max(0, math.Min(100, pct))
	n := 0
	if pct > 0 {
		n = int(math.Round(pct / 100 * float64(width)))
		if n < 1 {
			n = 1
		}
		if n > width {
			n = width
		}
	}
	if p.depth == depthNone {
		return strings.Repeat("━", n) + strings.Repeat("─", width-n)
	}
	var b strings.Builder
	for i := 0; i < n; i++ {
		t := 1.0
		if n > 1 {
			t = float64(i) / float64(n-1)
		}
		b.WriteString(ofFG(p, ofRGB(p, mixRGB(from, to, t))))
		b.WriteString("━")
	}
	if width-n > 0 {
		b.WriteString(ofFG(p, ofLineRGB(p)))
		b.WriteString(strings.Repeat("─", width-n))
	}
	b.WriteString("\x1b[39m")
	return b.String()
}

// ofHeat 返回额度条颜色：余量充足用厂商色，余量紧张转暖色（参考 talk.mjs heat）。
func ofHeat(remaining float64, provider string) ([3]int, [3]int) {
	switch {
	case remaining <= 10:
		return ofWarn, ofBad
	case remaining <= 25:
		return ofWarn, ofWarn
	default:
		b := ofBrandOf(provider)
		return b.from, b.to
	}
}

// ofPercent 剩余百分比：紧张时转暖色，否则加粗正文。
func ofPercent(p pickerPalette, remaining float64) string {
	text := fmt.Sprintf("%d%%", truncateLSPercent(remaining))
	switch {
	case remaining <= 10:
		return ofInk(p, text, ofBad)
	case remaining <= 25:
		return ofInk(p, text, ofWarn)
	default:
		return ofBold(p, text)
	}
}

type ofBrand struct {
	name     string
	sign     string
	code     string // 2 字符高辨识度品牌印章缩写（如 CL/CX/CB/CN/OC/GM/AG/GK/KM/π）
	color    [3]int
	from, to [3]int
}

// ofBrandOf：每家 AI Provider / Harness 独一无二的语义图标、2 字符印章缩写与专属品牌色，全屏一致。
func ofBrandOf(provider string) ofBrand {
	coral := [3]int{228, 128, 92}    // Claude 陶土珊瑚
	emerald := [3]int{46, 196, 146}  // Codex 翠玉绿
	gblue := [3]int{74, 144, 245}    // Gemini 钴蓝
	indigo := [3]int{116, 124, 255}  // Antigravity 电靛
	slate := [3]int{168, 178, 196}   // Grok 钛银
	cyan := [3]int{34, 211, 238}     // OpenCode 苍青
	cobalt := [3]int{66, 133, 244}   // CodeBuddy 宝蓝
	sky := [3]int{14, 165, 233}      // CodeBuddy CN 天青
	violet := [3]int{156, 108, 250}  // WorkBuddy 紫棠
	amber := [3]int{234, 158, 52}    // WorkBuddy CN / Qoder 琥珀
	orange := [3]int{242, 124, 58}   // Qoder CN / Droid 丹橘
	moon := [3]int{129, 140, 248}    // Kimi 月影靛
	amethyst := [3]int{192, 132, 252} // Kiro 紫晶
	teal := [3]int{20, 184, 166}     // ZCode 碧玉
	mint := [3]int{52, 211, 153}     // Cline 薄荷
	jade := [3]int{45, 212, 191}     // Trae 翡翠
	rose := [3]int{244, 63, 94}      // Pi 绯红
	crimson := [3]int{239, 68, 68}   // Amp 朱砂
	lime := [3]int{132, 204, 22}     // Aider 青柠

	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "claude":
		return ofBrand{"Claude", "✻", "CL", coral, coral, [3]int{255, 184, 140}}
	case "codex":
		return ofBrand{"Codex", "⬡", "CX", emerald, [3]int{46, 170, 136}, emerald}
	case "gemini":
		return ofBrand{"Gemini", "✦", "GM", gblue, gblue, violet}
	case "agy", "antigravity":
		return ofBrand{"Antigravity", "▲", "AG", indigo, indigo, [3]int{160, 196, 255}}
	case "grok":
		return ofBrand{"Grok", "⊘", "GK", slate, ofDim, slate}
	case "opencode":
		return ofBrand{"OpenCode", "▣", "OC", cyan, cyan, sky}
	case "codebuddy":
		return ofBrand{"CodeBuddy", "◈", "CB", cobalt, cobalt, [3]int{160, 196, 255}}
	case "codebuddycn":
		return ofBrand{"CodeBuddy CN", "❖", "CN", sky, sky, violet}
	case "workbuddy":
		return ofBrand{"WorkBuddy", "⊞", "WB", violet, violet, cyan}
	case "workbuddycn":
		return ofBrand{"WorkBuddy CN", "⊠", "WN", amber, amber, orange}
	case "qoder":
		return ofBrand{"Qoder", "◎", "QD", amber, amber, orange}
	case "qodercn":
		return ofBrand{"Qoder CN", "◉", "QN", orange, orange, amber}
	case "kimi":
		return ofBrand{"Kimi", "☾", "KM", moon, moon, violet}
	case "kiro":
		return ofBrand{"Kiro", "◒", "KR", amethyst, amethyst, violet}
	case "zcode":
		return ofBrand{"ZCode", "⟐", "ZC", teal, teal, gblue}
	case "cline":
		return ofBrand{"Cline", "»", "LN", mint, mint, emerald}
	case "trae":
		return ofBrand{"Trae", "◬", "TR", jade, jade, sky}
	case "traecn":
		return ofBrand{"Trae CN", "◭", "TC", teal, teal, jade}
	case "pi":
		return ofBrand{"Pi", "π", "π ", rose, rose, coral}
	case "amp":
		return ofBrand{"Amp", "∆", "AM", crimson, crimson, orange}
	case "aider":
		return ofBrand{"Aider", "⊕", "AD", lime, lime, emerald}
	case "goose":
		return ofBrand{"Goose", "◐", "GS", sky, sky, cyan}
	case "droid":
		return ofBrand{"Droid", "⬟", "DR", orange, orange, amber}
	default:
		name := strings.TrimSpace(provider)
		if name == "" {
			return ofBrand{"—", "•", "--", ofDim, ofDim, slate}
		}
		upper := strings.ToUpper(name)
		code := upper
		if len(code) >= 2 {
			code = code[:2]
		} else if len(code) == 1 {
			code = code + " "
		}
		return ofBrand{name, "•", code, ofDim, ofDim, slate}
	}
}

func ofMark(p pickerPalette, provider string) string {
	b := ofBrandOf(provider)
	return ofInk(p, b.sign, b.color)
}

// ofBrandBadge 渲染高辨识度、严格等宽（4 列）的宋瓷矿物印章缩写（如 CL / CB / CN / OC / CX / GM / AG / GK），
// 无需 Nerd Font、零 Emoji 宽度抖动，一眼区分全部 Provider 与 Harness。
func ofBrandBadge(p pickerPalette, provider string) string {
	b := ofBrandOf(provider)
	code := b.code
	if displayWidth(code) < 2 {
		code = ofPad(code, 2)
	}
	if p.depth == depthNone {
		return "[" + code + "]"
	}
	if p.lightBG {
		cal := ofRGB(p, b.color)
		bg := mixRGB(p.bgBase(), cal, 0.14)
		return ofBG(p, bg) + ofFG(p, cal) + "\x1b[1m " + code + " \x1b[22m\x1b[39m\x1b[49m"
	}
	fg := mixRGB(ofRGB(p, b.color), ofWhite, 0.18)
	bg := mixRGB(p.bgBase(), b.color, 0.22)
	return ofBG(p, bg) + ofFG(p, fg) + "\x1b[1m " + code + " \x1b[22m\x1b[39m\x1b[49m"
}

// ofNamed：厂商符号 + 名字（可加粗）+ 暗色的账号名。
func ofNamed(p pickerPalette, provider, own string, strong bool) string {
	b := ofBrandOf(provider)
	name := b.name
	if strong {
		name = ofBold(p, name)
	}
	out := ofMark(p, provider) + " " + name
	if strings.TrimSpace(own) != "" {
		out += " " + ofDimText(p, own)
	}
	return out
}

type ofKey struct{ key, say string }

// ofFoot：底栏纯文字键位，键名正文色、说明暗色；放不下时从右往左丢，始终保住最后一个（退出）。
func ofFoot(p pickerPalette, keys []ofKey, right string, width int) string {
	render := func(list []ofKey) string {
		parts := make([]string, 0, len(list))
		for _, k := range list {
			parts = append(parts, ofInk(p, k.key, ofText)+" "+ofDimText(p, k.say))
		}
		return strings.Join(parts, "   ")
	}
	list := append([]ofKey(nil), keys...)
	rightStyled := ofDimText(p, right)
	for len(list) > 1 && ofSize(render(list))+ofSize(rightStyled)+3 > width {
		last := list[len(list)-1]
		list = append(list[:len(list)-2], last)
	}
	left := render(list)
	if ofSize(left)+ofSize(rightStyled)+3 > width {
		rightStyled = ""
	}
	return ofEnds(left, rightStyled, width)
}

type ofStat struct {
	dot   [3]int
	words string
	hot   bool
}

// ofTopBar：左上 ◆ AI HOME 品牌 + 轻语页名，右上 ● 状态点计数（层级清晰、不与主标题抢戏）。
func ofTopBar(p pickerPalette, width int, page string, stats []ofStat) string {
	left := cliGradientText(p, "◆ AI HOME", ofPink, ofDeep, true)
	if page != "" {
		left += " " + ofWhisperText(p, page)
	}
	parts := make([]string, 0, len(stats))
	for _, s := range stats {
		words := ofInk(p, s.words, ofText)
		if s.hot {
			words = ofBold(p, ofInk(p, s.words, ofWarn))
		}
		parts = append(parts, ofInk(p, "●", s.dot)+" "+words)
	}
	right := strings.Join(parts, "   ")
	for len(parts) > 0 && ofSize(left)+ofSize(right)+2 > width {
		parts = parts[:len(parts)-1]
		right = strings.Join(parts, "   ")
	}
	return ofEnds(left, right, width)
}

// ofHeading：侧栏分节标题（暗色）+ 右侧热键提示。
func ofHeading(p pickerPalette, title, key string, width int, active bool) string {
	t := ofDimText(p, title)
	if active {
		t = ofInk(p, title, ofPink)
	}
	return ofEnds(t, ofDimText(p, key), width)
}

// ofSpinner：运行中的粉色 Braille 转圈。
func ofSpinner(p pickerPalette, frame int) string {
	return ofInk(p, runningSpinnerFrames[frame%len(runningSpinnerFrames)], ofPink)
}

// ofScreen 把顶栏、可选侧栏、主列与底栏拼成整屏。每行先缩进 2 列，右侧留 2 列防止触边折行。
type ofScreen struct {
	p         pickerPalette
	width     int
	avail     int
	side      int
	main      int
	sideLines []string
}

const ofSideWidth = 30

func newOFScreen(p pickerPalette, width int) ofScreen {
	if width < 5 {
		width = 5
	}
	avail := width - 4
	side := 0
	if width >= 100 {
		side = ofSideWidth
	}
	main := avail
	if side > 0 {
		main = avail - side - 2
	}
	return ofScreen{p: p, width: width, avail: avail, side: side, main: main}
}

func (s ofScreen) row(text string) string {
	return "  " + ofPad(ofCut(terminalCellText(text), s.avail), s.avail)
}

// compose 把主列行与侧栏逐行并排；侧栏的最后两行固定贴在底部（品牌签名）。
func (s ofScreen) compose(mainLines []string, rows int, brand []string) []string {
	if rows < 0 {
		rows = 0
	}
	out := make([]string, 0, rows)
	for i := 0; i < rows; i++ {
		mainText := ""
		if i < len(mainLines) {
			mainText = mainLines[i]
		}
		if s.side == 0 {
			out = append(out, s.row(mainText))
			continue
		}
		sideText := ""
		if i < len(s.sideLines) {
			sideText = s.sideLines[i]
		}
		if bi := i - (rows - len(brand)); bi >= 0 && bi < len(brand) {
			sideText = brand[bi]
		}
		out = append(out, s.row(ofPad(ofCut(sideText, s.side), s.side)+"  "+ofPad(ofCut(mainText, s.main), s.main)))
	}
	return out
}

// ofBrandSignature 侧栏底部签名：粗体名字 + 暗色本机名。
func ofBrandSignature(p pickerPalette, sub string) []string {
	host, _ := os.Hostname()
	host = strings.TrimSuffix(strings.TrimSpace(host), ".local")
	if sub == "" {
		sub = host
	} else if host != "" {
		sub = sub + " · " + host
	}
	return []string{" " + ofBold(p, "AI Home"), " " + ofDimText(p, sub)}
}

// ofWindow 在 body 中取一屏：优先让 [keepFrom, keepTo] 行区间可见，其余按 offset 滚动。
func ofWindow(body []string, room, offset, keepFrom, keepTo int) ([]string, int) {
	if room <= 0 {
		return nil, 0
	}
	if len(body) <= room {
		return body, 0
	}
	maxOffset := len(body) - room
	if keepFrom >= 0 {
		if keepTo < keepFrom {
			keepTo = keepFrom
		}
		if keepFrom < offset {
			offset = keepFrom
		}
		if keepTo >= offset+room {
			offset = keepTo - room + 1
		}
	}
	if offset < 0 {
		offset = 0
	}
	if offset > maxOffset {
		offset = maxOffset
	}
	return body[offset : offset+room], offset
}
