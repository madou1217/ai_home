package main

import (
	"strings"
)

// of_tabs.go：全站统一的高级终端排版层级、分段标签轨道与分段视图切换控件。
//
// 视觉层级严格区分四档，杜绝全屏同权重堆叠：
//   - L1 标题 / 核心大指标（ofHeroInk）：高对比松烟深墨 / 宣纸亮白 + 粗体
//   - L2 交互焦点（ofSolidChip / 激活 Tab）：高对比天青靛 / 墨蓝实色印章 + 纯白粗体
//   - L3 正文数据（ofText）：沉静易读正文色
//   - L4 辅助元信息 / 快捷键 / 分隔线（ofDim / ofWhisperText）：退后低干扰灰
//
// 控件体系严格区分三类，严禁混用：
//   1. 全局导航栏（ofRenderNavDockWithRule）：无杂音纯标签 + 精准对齐激活项的 ━━━ 底部重线（横贯细线分隔）
//   2. 页内分段筛选标签轨（ofRenderTabRail）：连续素瓷/深墨轨道 + 实色激活分段 + 1px 控件分隔线 │ + 超宽 ‹ › 滑动窗口
//   3. 视图模式分段开关（ofRenderModeSwitch）：紧凑图标分段开关（⊞ 卡片 │ ☰ 列表 / ◫ 分栏 │ ⊞ 卡片），独立深石板激活态

func ofHeroRGB(p pickerPalette) [3]int {
	if p.lightBG {
		return [3]int{15, 23, 42} // 深松烟墨
	}
	return [3]int{248, 250, 252} // 莹润亮白
}

func ofWhisperRGB(p pickerPalette) [3]int {
	if p.lightBG {
		return [3]int{148, 160, 176}
	}
	return [3]int{94, 104, 126}
}

func ofNavIdleRGB(p pickerPalette) [3]int {
	if p.lightBG {
		return [3]int{78, 90, 108}
	}
	return [3]int{148, 160, 182}
}

func ofTrackBGRGB(p pickerPalette) [3]int {
	if p.lightBG {
		return mixRGB(p.bgBase(), [3]int{148, 163, 184}, 0.13)
	}
	return mixRGB(p.bgBase(), [3]int{148, 163, 184}, 0.11)
}

func ofTrackDivRGB(p pickerPalette) [3]int {
	if p.lightBG {
		return mixRGB(p.bgBase(), [3]int{100, 116, 139}, 0.30)
	}
	return mixRGB(p.bgBase(), [3]int{148, 163, 184}, 0.28)
}

func ofGhostChipBGRGB(p pickerPalette) [3]int {
	if p.lightBG {
		return mixRGB(p.bgBase(), [3]int{100, 116, 139}, 0.11)
	}
	return mixRGB(p.bgBase(), [3]int{148, 163, 184}, 0.14)
}

func ofActiveTabBGRGB(p pickerPalette, rgb [3]int) [3]int {
	if p.lightBG {
		return ofRGB(p, rgb)
	}
	// 深色端使用沉稳高饱和矿物色底，保证纯白文字 WCAG 对比度清晰锐利。
	switch rgb {
	case ofPink:
		return [3]int{14, 116, 144} // 曜青靛
	case ofDeep:
		return [3]int{109, 40, 217} // 紫棠
	case ofGood:
		return [3]int{21, 128, 61} // 翠微
	case ofWarn:
		return [3]int{161, 98, 7} // 琥珀
	default:
		return mixRGB(rgb, [3]int{12, 16, 24}, 0.35)
	}
}

func ofModeActiveBGRGB(p pickerPalette) [3]int {
	if p.lightBG {
		return [3]int{30, 41, 59} // 墨石板，与天青主筛选 Tab 区分层级
	}
	return [3]int{43, 56, 78} // 亮石板抬升面
}

// ofHeroInk：L1 标题与核心大指标（极高对比度 + 粗体）。
func ofHeroInk(p pickerPalette, s string) string {
	if s == "" || p.depth == depthNone {
		return s
	}
	return ofBold(p, ofRaw(p, s, ofHeroRGB(p)))
}

// ofWhisperText：L4 轻语退后字（快捷键提示、单位、微分隔点）。
func ofWhisperText(p pickerPalette, s string) string {
	if s == "" || p.depth == depthNone {
		return s
	}
	return ofRaw(p, s, ofWhisperRGB(p))
}

// ofRuleLine：整行素瓷细线分隔条（─）。
func ofRuleLine(p pickerPalette, width int) string {
	if width <= 0 {
		return ""
	}
	return ofRaw(p, strings.Repeat("─", width), ofLineRGB(p))
}

// ofGhostChip：克制的次级工具按钮（用于顶栏 `≡ 菜单 ^K` 等，不喧宾夺主）。
func ofGhostChip(p pickerPalette, words string) string {
	if p.depth == depthNone {
		return "[" + words + "]"
	}
	bg := ofGhostChipBGRGB(p)
	fg := ofNavIdleRGB(p)
	if !p.lightBG {
		fg = [3]int{203, 213, 225}
	}
	return ofBG(p, bg) + ofFG(p, fg) + " " + words + " \x1b[39m\x1b[49m"
}

// ofSolidChip：高对比实色印章胶囊（纯白粗体文字，用于激活态标签与主焦点提示）。
func ofSolidChip(p pickerPalette, words string, rgb [3]int) string {
	if p.depth == depthNone {
		return "[" + words + "]"
	}
	bg := ofActiveTabBGRGB(p, rgb)
	return ofBG(p, bg) + ofFG(p, ofWhite) + "\x1b[1m " + words + " \x1b[22m\x1b[39m\x1b[49m"
}

// ofTabItem 描述分段筛选轨道中的一个标签项。
type ofTabItem struct {
	Key      string
	Icon     string
	IconRGB  [3]int
	HasIcon  bool
	Label    string
	Count    string
	HasCount bool
	ActiveBG [3]int // 可选定制激活底色，默认 ofPink
	HasBG    bool
}

// ofRenderTabRail 渲染连续素瓷/深墨分段标签轨道（支持自动滑动窗口与 ‹ › 翻页箭头）。
// 点击标签触发 actionPrefix + ":" + index；点击左右溢出箭头触发 actionPrefix + ":prev" / ":next"。
func ofRenderTabRail(
	p pickerPalette,
	items []ofTabItem,
	activeIdx int,
	width, startX, y int,
	actionPrefix string,
) (string, []terminalActionHit) {
	if len(items) == 0 || width < 8 {
		return "", nil
	}
	if activeIdx < 0 || activeIdx >= len(items) {
		activeIdx = 0
	}

	trackBG := ofTrackBGRGB(p)
	divRGB := ofTrackDivRGB(p)
	idleFG := ofNavIdleRGB(p)
	if p.lightBG {
		idleFG = [3]int{51, 65, 85}
	} else {
		idleFG = [3]int{194, 204, 222}
	}
	countIdleFG := ofWhisperRGB(p)
	countActiveFG := [3]int{207, 250, 254} // 冰青淡白

	renderSeg := func(idx int, active bool) (string, int) {
		it := items[idx]
		lbl := lsCleanLine(it.Label)
		cnt := strings.TrimSpace(it.Count)
		iconPart := ""
		iconW := 0
		if it.HasIcon && strings.TrimSpace(it.Icon) != "" {
			iconW = displayWidth(it.Icon) + 1
		}
		cntW := 0
		if it.HasCount && cnt != "" {
			cntW = displayWidth(cnt) + 1
		}
		plainW := 2 + iconW + displayWidth(lbl) + cntW
		if p.depth == depthNone {
			inner := lbl
			if it.HasIcon && it.Icon != "" {
				inner = it.Icon + " " + inner
			}
			if it.HasCount && cnt != "" {
				inner += " " + cnt
			}
			if active {
				return "[" + inner + "]", displayWidth(inner) + 2
			}
			return " " + inner + " ", displayWidth(inner) + 2
		}
		if active {
			tone := ofPink
			if it.HasBG {
				tone = it.ActiveBG
			}
			bg := ofActiveTabBGRGB(p, tone)
			var b strings.Builder
			b.WriteString(ofBG(p, bg))
			b.WriteString(" ")
			if it.HasIcon && it.Icon != "" {
				b.WriteString(ofFG(p, countActiveFG))
				b.WriteString(it.Icon)
				b.WriteByte(' ')
			}
			b.WriteString(ofFG(p, ofWhite))
			b.WriteString("\x1b[1m")
			b.WriteString(lbl)
			b.WriteString("\x1b[22m")
			if it.HasCount && cnt != "" {
				b.WriteByte(' ')
				b.WriteString(ofFG(p, countActiveFG))
				b.WriteString(cnt)
			}
			b.WriteString(" \x1b[39m\x1b[49m")
			return b.String(), plainW
		}
		var b strings.Builder
		b.WriteString(ofBG(p, trackBG))
		b.WriteString(" ")
		if it.HasIcon && it.Icon != "" {
			iconPart = ofFG(p, ofRGB(p, it.IconRGB)) + it.Icon + " "
			b.WriteString(iconPart)
		}
		b.WriteString(ofFG(p, idleFG))
		b.WriteString(lbl)
		if it.HasCount && cnt != "" {
			b.WriteByte(' ')
			b.WriteString(ofFG(p, countIdleFG))
			b.WriteString(cnt)
		}
		b.WriteString(" \x1b[39m\x1b[49m")
		return b.String(), plainW
	}

	// 计算所有项的宽度，判断是否需要滑动窗口
	segs := make([]string, len(items))
	widths := make([]int, len(items))
	totalW := 0
	for i := range items {
		segs[i], widths[i] = renderSeg(i, i == activeIdx)
		totalW += widths[i]
		if i > 0 && i != activeIdx && i-1 != activeIdx {
			totalW++ // 1 列轨道细分隔线 │
		}
	}

	start, end := 0, len(items)
	if totalW > width {
		// 以 activeIdx 为锚点向左右尽量多装标签，预留 ‹ / › 箭头宽度
		start, end = activeIdx, activeIdx+1
		budget := width - 6 // 两侧最多各 3 列箭头
		if budget < widths[activeIdx] {
			budget = maxInt(8, width-6)
		}
		used := widths[activeIdx]
		for {
			grew := false
			if end < len(items) {
				sep := 0
				if end != activeIdx && end-1 != activeIdx {
					sep = 1
				}
				if used+sep+widths[end] <= budget {
					used += sep + widths[end]
					end++
					grew = true
				}
			}
			if start > 0 {
				sep := 0
				if start != activeIdx && start-1 != activeIdx {
					sep = 1
				}
				if used+sep+widths[start-1] <= budget {
					used += sep + widths[start-1]
					start--
					grew = true
				}
			}
			if !grew {
				break
			}
		}
	}

	renderArrow := func(glyph string) string {
		if p.depth == depthNone {
			return " " + glyph + " "
		}
		return ofBG(p, trackBG) + ofFG(p, ofRGB(p, ofPink)) + "\x1b[1m " + glyph + " \x1b[22m\x1b[39m\x1b[49m"
	}
	renderDiv := func() string {
		if p.depth == depthNone {
			return "|"
		}
		return ofBG(p, trackBG) + ofFG(p, divRGB) + "│\x1b[39m\x1b[49m"
	}

	var out strings.Builder
	var hits []terminalActionHit
	curX := startX

	if start > 0 {
		arr := renderArrow("‹")
		out.WriteString(arr)
		hits = append(hits, terminalActionHit{x: curX, y: y, width: 3, action: actionPrefix + ":prev"})
		curX += 3
		if start != activeIdx {
			out.WriteString(renderDiv())
			curX++
		}
	}
	for i := start; i < end; i++ {
		if i > start && i != activeIdx && i-1 != activeIdx {
			out.WriteString(renderDiv())
			curX++
		}
		seg := segs[i]
		w := widths[i]
		if curX-startX+w > width {
			seg = ofCut(seg, maxInt(1, width-(curX-startX)))
			w = ofSize(seg)
		}
		out.WriteString(seg)
		hits = append(hits, terminalActionHit{x: curX, y: y, width: w, action: actionPrefix + ":" + itoaSimple(i)})
		curX += w
	}
	if end < len(items) && curX-startX+3 <= width {
		if end-1 != activeIdx && curX-startX+4 <= width {
			out.WriteString(renderDiv())
			curX++
		}
		out.WriteString(renderArrow("›"))
		hits = append(hits, terminalActionHit{x: curX, y: y, width: 3, action: actionPrefix + ":next"})
	}
	return out.String(), hits
}

func itoaSimple(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// ofModeOpt 描述双态分段视图开关的一项（如 ⊞ 卡片 / ☰ 列表，或 ◫ 分栏 / ⊞ 卡片）。
type ofModeOpt struct {
	Icon   string
	Label  string
	Action string
}

// ofRenderModeSwitch 渲染紧凑分段视图开关（返回渲染串与右对齐后的精确点击热区）。
// rightEdgeX 为整行内容右边缘 1-based 屏幕列坐标（通常为 startX + width）。
func ofRenderModeSwitch(
	p pickerPalette,
	opts [2]ofModeOpt,
	activeIdx int,
	hotkey string,
	rightEdgeX, y int,
) (string, []terminalActionHit) {
	trackBG := ofTrackBGRGB(p)
	actBG := ofModeActiveBGRGB(p)
	idleFG := ofNavIdleRGB(p)
	if p.lightBG {
		idleFG = [3]int{71, 85, 105}
	} else {
		idleFG = [3]int{148, 163, 184}
	}

	renderOpt := func(opt ofModeOpt, active bool) (string, int) {
		txt := opt.Label
		if opt.Icon != "" {
			txt = opt.Icon + " " + opt.Label
		}
		w := displayWidth(txt) + 2
		if p.depth == depthNone {
			if active {
				return "[" + txt + "]", w
			}
			return " " + txt + " ", w
		}
		if active {
			if p.lightBG {
				return ofBG(p, actBG) + ofFG(p, ofWhite) + "\x1b[1m " + txt + " \x1b[22m\x1b[39m\x1b[49m", w
			}
			iconStr := ""
			if opt.Icon != "" {
				iconStr = ofFG(p, ofPink) + opt.Icon + " "
			}
			return ofBG(p, actBG) + " " + iconStr + ofFG(p, ofWhite) + "\x1b[1m" + opt.Label + " \x1b[22m\x1b[39m\x1b[49m", w
		}
		return ofBG(p, trackBG) + ofFG(p, idleFG) + " " + txt + " \x1b[39m\x1b[49m", w
	}

	s0, w0 := renderOpt(opts[0], activeIdx == 0)
	s1, w1 := renderOpt(opts[1], activeIdx == 1)
	tail := ""
	tailW := 0
	if hotkey != "" {
		tail = " " + ofWhisperText(p, hotkey)
		tailW = 1 + displayWidth(hotkey)
	}
	rendered := s0 + s1 + tail
	totalW := w0 + w1 + tailW
	sx := rightEdgeX - totalW
	hits := []terminalActionHit{
		{x: sx, y: y, width: w0, action: opts[0].Action},
		{x: sx + w0, y: y, width: w1 + tailW, action: opts[1].Action},
	}
	return rendered, hits
}

// ofFilterChip 描述可多选或单点切换的微型能力/排序芯片（如 ✦ 视觉 185 · ◈ 推理 135）。
type ofFilterChip struct {
	Icon   string
	Label  string
	Count  string
	Action string
	Active bool
	RGB    [3]int
}

// ofRenderFilterChips 渲染一排精致的能力筛选/操作芯片（返回渲染串与从 leftX 起的点击热区）。
func ofRenderFilterChips(p pickerPalette, chips []ofFilterChip, leftX, y int) (string, []terminalActionHit) {
	if len(chips) == 0 {
		return "", nil
	}
	var parts []string
	var hits []terminalActionHit
	cx := leftX
	for _, ch := range chips {
		lbl := ch.Label
		if ch.Icon != "" {
			lbl = ch.Icon + " " + lbl
		}
		if ch.Count != "" {
			lbl += " " + ch.Count
		}
		var seg string
		if ch.Active {
			tone := ch.RGB
			if tone == ([3]int{}) {
				tone = ofPink
			}
			seg = ofSolidChip(p, lbl, tone)
		} else {
			seg = ofGhostChip(p, lbl)
		}
		w := ofSize(seg)
		hits = append(hits, terminalActionHit{x: cx, y: y, width: w, action: ch.Action})
		parts = append(parts, seg)
		cx += w + 1
	}
	return strings.Join(parts, " "), hits
}
