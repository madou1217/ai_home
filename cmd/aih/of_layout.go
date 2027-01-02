package main

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// of_layout.go：把共享 HUD 引擎（cliHUD 与 aih usage）产出的「结构标记行」排成 OpenFactory 版式：
// 顶栏（■ AI Home 页名 · 右侧元信息）→ 页头行（KPI 卡片等，不入框）→ 每个分节一张标题内嵌的细线卡片
// → 底栏纯文字键位。视图只描述结构（顶栏 / 分节 / 分隔 / 行 / 底栏），版式统一在这里决定。

const (
	ofMarkTop     = "\x02T"
	ofMarkSection = "\x02S"
	ofMarkDivider = "\x02D"
	ofMarkBottom  = "\x02B"
	ofMarkRow     = "\x02R"
	ofMarkWrap    = "\x02W"
	ofMarkFoot    = "\x02F"
	ofMarkLead    = "\x02L"
	ofMarkTone    = "\x03"
	ofMarkSep     = "\x1f"
)

func ofTopMark(title, meta string) string     { return ofMarkTop + title + ofMarkSep + meta }
func ofSectionMark(title, meta string) string { return ofMarkSection + title + ofMarkSep + meta }
func ofRowMark(content string) string         { return ofMarkRow + content }

// ofWrappedRowMark opts a row into lossless wrapping at the final viewport
// width, including after resize. Indentation is repeated on continuation rows.
func ofWrappedRowMark(content, indent string) string {
	return ofMarkWrap + indent + ofMarkSep + content
}

func ofFootMark(content string) string { return ofMarkFoot + content }
func ofLeadMark(content string) string { return ofMarkLead + content }

// ofSectionMarkTone：带语义色调的分节（需要人处理 / 被选中时卡片边框着色）。
func ofSectionMarkTone(title, meta string, tone ofTone) string {
	if tone == ofToneDim {
		return ofSectionMark(title, meta)
	}
	return ofMarkSection + ofMarkTone + string(rune('0'+int(tone))) + title + ofMarkSep + meta
}

func ofSplitMark(body string) (string, string) {
	title, meta, _ := strings.Cut(body, ofMarkSep)
	return title, meta
}

// ofPageName 把 "AI HOME · SYSTEM DOCTOR" 这类旧标题收敛为页名 "System Doctor"；中文保持原样。
func ofPageName(title string) string {
	t := strings.TrimSpace(stripANSI(title))
	hadPrefix := false
	for _, prefix := range []string{"AI HOME · ", "AI HOME ·", "AI HOME", "AI Home · ", "AI Home"} {
		if strings.HasPrefix(t, prefix) {
			t = strings.TrimSpace(strings.TrimPrefix(t, prefix))
			hadPrefix = true
			break
		}
	}
	t = strings.TrimSpace(strings.TrimPrefix(t, "·"))
	if t == "" {
		return ""
	}
	// 仅把旧版 "AI HOME · ALL CAPS" 标题转成首字母大写；新视图传入的 "MCP" 等缩写保持原样。
	if hadPrefix && strings.ToUpper(t) == t && strings.ToLower(t) != t {
		words := strings.Fields(strings.ToLower(t))
		for i, w := range words {
			r, size := utf8.DecodeRuneInString(w)
			if size == 0 || r == '(' || r == '（' {
				continue
			}
			words[i] = string(unicode.ToUpper(r)) + w[size:]
		}
		t = strings.Join(words, " ")
	}
	return t
}

// ofSectionTitle 去掉旧版分节标题前的装饰符号，卡片标题保持安静。
func ofSectionTitle(title string) string {
	t := strings.TrimSpace(stripANSI(title))
	for _, prefix := range []string{"◈ ", "◆ ", "▸ ", "≡ "} {
		t = strings.TrimPrefix(t, prefix)
	}
	return t
}

// ofCardMeta：带右侧元信息的卡片（元信息嵌在上边框右端）。
func ofCardMeta(p pickerPalette, title, meta string, lines []string, width int, tone ofTone) []string {
	card := ofCard(p, title, lines, width, tone)
	if strings.TrimSpace(stripANSI(meta)) == "" || len(card) == 0 {
		return card
	}
	edge := ofEdgeRGB(p, tone)
	titleRGB, _ := ofToneRGB(tone)
	head := ""
	if strings.TrimSpace(stripANSI(title)) != "" {
		head = " " + ofCut(title, width/2) + " "
	}
	headStyled := head
	if head != "" && !strings.Contains(head, "\x1b[") {
		headStyled = ofInk(p, head, titleRGB)
	}
	metaPart := " " + ofCut(meta, maxInt(4, width-ofSize(head)-8)) + " "
	fill := width - 4 - ofSize(head) - ofSize(metaPart)
	if fill < 1 {
		return card
	}
	if !strings.Contains(metaPart, "\x1b[") {
		metaPart = ofDimText(p, metaPart)
	}
	card[0] = ofRaw(p, "╭─", edge) + headStyled + ofRaw(p, strings.Repeat("─", fill), edge) + metaPart + ofRaw(p, "─╮", edge)
	return card
}

// ofLayoutFrameWidth 返回 OpenFactory 报告版心的安全总宽（含两侧 2 列页边）：
// 宽屏收束至 124 列（兼顾双列命令表舒适度与宋式书卷留白，避免超宽散架），
// 且始终比终端物理列宽至少少 1 列，防止终端缩放或东亚模糊宽字符触发右边框折行。
func ofLayoutFrameWidth(width int) int {
	safeW := width
	if safeW > 124 {
		safeW = 124
	}
	if safeW > 8 && safeW >= width {
		safeW = width - 1
	}
	if safeW < 5 {
		safeW = 5
	}
	return safeW
}

// ofLayoutAvailWidth 返回版心内可用列宽（顶栏 / 卡片外框 / MetricDeck / 底栏与交互报告栏的统一宽度）。
func ofLayoutAvailWidth(width int) int {
	return maxInt(16, ofLayoutFrameWidth(width)-4)
}

// ofLayoutCardInnerWidth 返回卡片内部内容可用列宽（avail - 4：左右边框与 1 格内边距）。
func ofLayoutCardInnerWidth(width int) int {
	return maxInt(16, ofLayoutAvailWidth(width)-4)
}

// ofLayout 把结构标记行排成最终输出；未带标记的行原样保留。
// 静态滚动输出与交互报告共享同一版心收束规则（ofLayoutFrameWidth），确保顶栏、KPI 卡片、
// 分节边框与底栏左右边缘严丝合缝，且清除行尾多余空格避免缩放错位。
func ofLayout(p pickerPalette, width int, lines []string) string {
	s := newOFScreen(p, ofLayoutFrameWidth(width))
	out := make([]string, 0, len(lines)+8)
	type pending struct {
		title, meta string
		tone        ofTone
		rows        []string
	}
	var card *pending
	flush := func() {
		if card == nil {
			return
		}
		if len(card.rows) > 0 || card.title != "" {
			if len(out) > 0 && strings.TrimSpace(stripANSI(out[len(out)-1])) != "" {
				out = append(out, s.row(""))
			}
			for _, l := range ofCardMeta(p, card.title, card.meta, card.rows, s.avail, card.tone) {
				out = append(out, s.row(l))
			}
		}
		card = nil
	}
	for _, line := range lines {
		switch {
		case strings.HasPrefix(line, ofMarkTop):
			flush()
			title, meta := ofSplitMark(strings.TrimPrefix(line, ofMarkTop))
			left := cliGradientText(p, "◆ AI HOME", ofPink, ofDeep, true)
			if page := ofPageName(title); page != "" {
				left += " " + ofDimText(p, page)
			}
			metaStyled := meta
			if metaStyled != "" && !strings.Contains(metaStyled, "\x1b[") {
				metaStyled = ofDimText(p, metaStyled)
			}
			out = append(out, s.row(ofEnds(left, metaStyled, s.avail)), s.row(""))
		case strings.HasPrefix(line, ofMarkSection):
			flush()
			body := strings.TrimPrefix(line, ofMarkSection)
			tone := ofToneDim
			if strings.HasPrefix(body, ofMarkTone) && len(body) >= 2 {
				tone = ofTone(body[1] - '0')
				body = body[2:]
			}
			title, meta := ofSplitMark(body)
			card = &pending{title: ofSectionTitle(title), meta: meta, tone: tone}
		case strings.HasPrefix(line, ofMarkDivider):
			if card != nil && len(card.rows) > 0 {
				card.rows = append(card.rows, "")
			}
		case strings.HasPrefix(line, ofMarkBottom):
			flush()
		case strings.HasPrefix(line, ofMarkRow):
			content := strings.TrimPrefix(line, ofMarkRow)
			rows := []string{content}
			if strings.HasPrefix(content, ofMarkWrap) {
				indent, text, _ := strings.Cut(strings.TrimPrefix(content, ofMarkWrap), ofMarkSep)
				room := s.avail - 2
				if card != nil {
					room = s.avail - 4
				}
				rows = terminalWrap(text, maxInt(1, room-ofSize(indent)))
				for i := range rows {
					rows[i] = indent + rows[i]
				}
			}
			if card != nil {
				card.rows = append(card.rows, rows...)
				continue
			}
			for _, row := range rows {
				out = append(out, s.row("  "+row))
			}
		case strings.HasPrefix(line, ofMarkLead):
			flush()
			out = append(out, s.row(strings.TrimPrefix(line, ofMarkLead)))
		case strings.HasPrefix(line, ofMarkFoot):
			flush()
			if len(out) > 0 && strings.TrimSpace(stripANSI(out[len(out)-1])) != "" {
				out = append(out, s.row(""))
			}
			out = append(out, s.row(strings.TrimPrefix(line, ofMarkFoot)))
		default:
			flush()
			out = append(out, line)
		}
	}
	flush()
	// 去掉尾部空行与每行尾随空格，保持输出紧凑且避免终端缩放回流错位。
	for i := range out {
		out[i] = strings.TrimRight(out[i], " ")
	}
	for len(out) > 0 && strings.TrimSpace(stripANSI(out[len(out)-1])) == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n") + "\n"
}

// ofFootPairs：底栏键位（键名正文色、说明暗色），超宽从右侧丢弃。
func ofFootPairs(p pickerPalette, pairs [][2]string, width int) string {
	keys := make([]ofKey, 0, len(pairs))
	for _, pair := range pairs {
		k := strings.TrimSpace(pair[0])
		if k == "" {
			continue
		}
		keys = append(keys, ofKey{key: k, say: strings.TrimSpace(pair[1])})
	}
	return ofFoot(p, keys, "", width)
}

// ofTiles：一排并列的数值卡片（标题暗色、数值粗体着色、单位暗色）。
func ofTiles(p pickerPalette, width int, cards []cliMetricCard) []string {
	if len(cards) == 0 {
		return nil
	}
	cols := len(cards)
	if cols > 4 {
		cols = 4
	}
	for cols > 1 && (width-(cols-1)*2)/cols < 18 {
		cols--
	}
	if len(cards) == 4 && cols == 3 {
		cols = 2
	}
	out := make([]string, 0, 4*((len(cards)+cols-1)/cols))
	for start := 0; start < len(cards); start += cols {
		end := minInt(start+cols, len(cards))
		batch := cards[start:end]
		n := len(batch)
		availCards := width - 2*(n-1)
		each := availCards / n
		rem := availCards % n
		built := make([][]string, n)
		for i, c := range batch {
			w := each
			if i < rem {
				w++
			}
			rgb, tone := ofToneOfCLI(c.Tone)
			value := ofBold(p, ofInk(p, c.Value, rgb))
			if c.Tone == cliToneNeutral {
				value = ofBold(p, c.Value)
			}
			if strings.TrimSpace(c.Unit) != "" {
				value += " " + ofDimText(p, c.Unit)
			}
			title := strings.TrimSpace(c.Label)
			if strings.TrimSpace(c.Icon) != "" {
				title = c.Icon + " " + title
			}
			built[i] = ofCard(p, title, []string{value}, w, tone)
		}
		for row := range built[0] {
			parts := make([]string, n)
			for i := range built {
				parts[i] = built[i][row]
			}
			out = append(out, strings.Join(parts, "  "))
		}
	}
	return out
}

// ofToneOfCLI 把旧的 cliTone 映射到 OpenFactory 语义色与卡片边框色调。
func ofToneOfCLI(t cliTone) ([3]int, ofTone) {
	switch t {
	case cliToneOK:
		return ofGood, ofToneDim
	case cliToneWarn:
		return ofWarn, ofToneWarn
	case cliToneErr:
		return ofBad, ofToneBad
	case cliToneAccent, cliToneViolet:
		return ofPink, ofToneDim
	case cliToneSky:
		return [3]int{120, 180, 255}, ofToneDim
	default:
		return ofText, ofToneDim
	}
}
