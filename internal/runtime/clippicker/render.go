package clippicker

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/madou1217/ai_home/application/clipboard"
)

var (
	clipOFTxt    = [3]int{236, 236, 241}
	clipOFDim    = [3]int{146, 146, 160}
	clipOFPink   = [3]int{34, 211, 238}
	clipOFViolet = [3]int{168, 85, 247}
	clipOFGood   = [3]int{127, 209, 160}
	clipOFWarn   = [3]int{242, 192, 99}
	clipOFBad    = [3]int{242, 116, 96}
	clipOFSky    = [3]int{120, 180, 255}
)

// renderFrame renders the interactive clipboard picker in the OpenFactory visual language:
// top bar (■ AI Home 剪贴板), lead + search bar, rounded fieldset card with raised selected row,
// CJK-width-accurate previews, and a plain-text footer. Emits zero SGR color when s.noColor is set.
func renderFrame(out io.Writer, s *pickerState, width, height int, now time.Time) {
	if width < 40 {
		width = 40
	}
	if height < 10 {
		height = 10
	}
	avail := width - 4
	if avail < 24 {
		avail = 24
	}
	cardInner := avail - 4
	if cardInner < 16 {
		cardInner = 16
	}

	// Helpers bound to palette state.
	bgBase := s.bgRGB
	if bgBase == ([3]int{}) && !s.lightBG {
		bgBase = [3]int{23, 23, 28}
	}
	if bgBase == ([3]int{}) && s.lightBG {
		bgBase = [3]int{248, 250, 252}
	}
	ink := func(text string, rgb [3]int) string {
		if text == "" || s.noColor {
			return text
		}
		if s.lightBG {
			rgb = clipAdaptFG(rgb, bgBase)
		}
		return fmt.Sprintf("\x1b[38;2;%d;%d;%dm%s\x1b[39m", rgb[0], rgb[1], rgb[2], text)
	}
	rawInk := func(text string, rgb [3]int) string {
		if text == "" || s.noColor {
			return text
		}
		return fmt.Sprintf("\x1b[38;2;%d;%d;%dm%s\x1b[39m", rgb[0], rgb[1], rgb[2], text)
	}
	bold := func(text string) string {
		if text == "" || s.noColor {
			return text
		}
		return "\x1b[1m" + text + "\x1b[22m"
	}
	dim := func(text string) string { return ink(text, clipOFDim) }
	lineRGB := clipMixRGB(bgBase, clipOFDim, 0.28)
	raisedRGB := clipMixRGB(bgBase, [3]int{255, 255, 255}, 0.075)
	if s.lightBG {
		lineRGB = clipMixRGB(bgBase, [3]int{96, 100, 116}, 0.32)
		raisedRGB = clipMixRGB(bgBase, [3]int{15, 23, 42}, 0.07)
	}
	pill := func(words string, rgb [3]int) string {
		if s.noColor {
			return "[" + words + "]"
		}
		fg := clipMixRGB(rgb, [3]int{255, 255, 255}, 0.12)
		if s.lightBG {
			fg = clipAdaptFG(rgb, bgBase)
		}
		bg := clipMixRGB(bgBase, rgb, 0.17)
		return fmt.Sprintf("\x1b[48;2;%d;%d;%dm\x1b[38;2;%d;%d;%dm %s \x1b[39m\x1b[49m",
			bg[0], bg[1], bg[2], fg[0], fg[1], fg[2], words)
	}
	frameRow := func(text string) string {
		return "  " + clipPad(clipCut(text, avail), avail) + "  "
	}

	// Top bar: unified AI Home Prism brand header.
	leftTop := ink("◆", clipOFPink) + " " + bold(ink("AI HOME", clipOFViolet)) + " " + dim("剪贴板")
	rightTop := ink("●", clipOFGood) + " " + fmt.Sprintf("%d/%d 条", len(s.filtered), len(s.allRows))
	if s.kindFilter != "" {
		rightTop = pill(string(s.kindFilter), clipOFSky) + "   " + rightTop
	}
	lines := make([]string, 0, height)
	lines = append(lines, frameRow(clipEnds(leftTop, rightTop, avail)), frameRow(""))

	// Lead + search line.
	cur := s.current()
	selInfo := ""
	if cur != nil {
		sid := cur.ID
		if len(sid) > 8 {
			sid = sid[:8]
		}
		selInfo = dim(fmt.Sprintf("#%d · %s · %s", cur.Index, cur.Kind, sid))
	}
	lines = append(lines, frameRow(clipEnds(bold("剪贴板历史"), selInfo, avail)))
	var searchLine string
	switch {
	case s.searching:
		q := clipCut(s.query, maxClipInt(6, avail-24))
		searchLine = clipEnds(ink("❯", clipOFPink)+" "+q+ink("▏", clipOFPink), dim("enter 完成 · esc 取消"), avail)
	case s.query != "":
		q := clipCut(s.query, maxClipInt(6, avail-20))
		searchLine = clipEnds(dim("过滤 ")+ink("❯", clipOFPink)+" "+bold(q), dim("/ 修改"), avail)
	default:
		searchLine = dim("/ 搜索预览")
	}
	lines = append(lines, frameRow(searchLine), frameRow(""))

	// Card viewport: 2 top + 3 head + 2 card border + 2 footer = 9 lines chrome.
	listHeight := height - 9
	if listHeight < 1 {
		listHeight = 1
	}
	if s.selected < s.scroll {
		s.scroll = s.selected
	}
	if s.selected >= s.scroll+listHeight {
		s.scroll = s.selected - listHeight + 1
	}
	if s.scroll < 0 {
		s.scroll = 0
	}

	splitPreview := avail >= 100
	listOuterW := avail
	previewOuterW := 0
	if splitPreview {
		previewOuterW = minClipInt(46, maxClipInt(34, avail*2/5))
		listOuterW = avail - previewOuterW - 2
	}
	listInnerW := maxClipInt(16, listOuterW-4)
	previewInnerW := maxClipInt(12, previewOuterW-4)

	cardTitle := fmt.Sprintf("历史, %d/%d", len(s.filtered), len(s.allRows))
	if s.query != "" || s.searching {
		cardTitle = fmt.Sprintf("搜索结果, %d/%d", len(s.filtered), len(s.allRows))
	}
	edgeRGB := lineRGB
	titleRGB := clipOFDim
	switch {
	case s.confirmDelete:
		edgeRGB = clipMixRGB(clipOFWarn, bgBase, 0.35)
		titleRGB = clipOFWarn
	case s.searching:
		edgeRGB = clipMixRGB(clipOFPink, bgBase, 0.35)
		titleRGB = clipOFPink
	}

	raisedBG := ""
	if !s.noColor {
		raisedBG = fmt.Sprintf("\x1b[48;2;%d;%d;%dm", raisedRGB[0], raisedRGB[1], raisedRGB[2])
	}
	buildCardBox := func(title string, body []string, outerW int, borderRGB, tRGB [3]int, selIdx int) []string {
		innerW := maxClipInt(8, outerW-4)
		hText := " " + clipCut(title, maxClipInt(4, innerW-2)) + " "
		outBox := make([]string, 0, len(body)+2)
		outBox = append(outBox, rawInk("╭─", borderRGB)+ink(hText, tRGB)+rawInk(strings.Repeat("─", maxClipInt(0, outerW-3-clipDisplayWidth(hText)))+"╮", borderRGB))
		for i, text := range body {
			cell := clipPad(clipCut(text, innerW), innerW)
			if i == selIdx && !s.noColor {
				cell = strings.ReplaceAll(cell, "\x1b[49m", raisedBG)
				cell = strings.ReplaceAll(cell, "\x1b[0m", "\x1b[0m"+raisedBG)
				outBox = append(outBox, rawInk("│", borderRGB)+raisedBG+" "+cell+" \x1b[49m"+rawInk("│", borderRGB))
			} else {
				outBox = append(outBox, rawInk("│", borderRGB)+" "+cell+" "+rawInk("│", borderRGB))
			}
		}
		outBox = append(outBox, rawInk("╰"+strings.Repeat("─", outerW-2)+"╯", borderRGB))
		return outBox
	}

	listRows := make([]string, 0, listHeight)
	selectedVisualRow := -1
	if len(s.filtered) == 0 {
		msg := dim("没有匹配的剪贴板记录")
		if len(s.allRows) == 0 {
			msg = dim("剪贴板历史为空")
		}
		listRows = append(listRows, msg)
	} else {
		end := s.scroll + listHeight
		if end > len(s.filtered) {
			end = len(s.filtered)
		}
		for idx := s.scroll; idx < end; idx++ {
			row := s.filtered[idx]
			selected := idx == s.selected
			if selected {
				selectedVisualRow = len(listRows)
			}
			gutter := "  "
			if selected {
				gutter = ink("▸ ", clipOFPink)
			}
			pin := " "
			if row.Pinned {
				pin = ink("★", clipOFWarn)
			}
			kindRGB := clipOFSky
			switch row.Kind {
			case clipboard.KindLink:
				kindRGB = clipOFPink
			case clipboard.KindImage:
				kindRGB = clipOFViolet
			case clipboard.KindFile:
				kindRGB = clipOFGood
			}
			kindLabel := strings.ToUpper(string(row.Kind))
			if kindLabel == "" {
				kindLabel = "TEXT"
			}
			kindBadge := clipPad(pill(kindLabel, kindRGB), 7)
			if s.noColor {
				kindBadge = fmt.Sprintf("%-7s", "["+kindLabel+"]")
			}
			idxText := dim(fmt.Sprintf("#%-3d", row.Index))
			age := dim(fmt.Sprintf("%4s", formatShortAge(now, row.LastSeenAtMs)))
			preview := sanitizeSingleLine(row.Preview)
			if preview == "" {
				preview = dim("—")
			} else if selected {
				preview = bold(preview)
			}
			prefix := gutter + pin + " " + idxText + " " + kindBadge + " " + age + "  "
			listRows = append(listRows, prefix+clipCut(preview, maxClipInt(4, listInnerW-clipDisplayWidth(prefix))))
		}
	}
	for len(listRows) < listHeight {
		listRows = append(listRows, "")
	}

	if splitPreview {
		prevRows := make([]string, 0, listHeight)
		if cur == nil {
			prevRows = append(prevRows, dim("未选中剪贴板条目"))
		} else {
			sid := cur.ID
			if len(sid) > 12 {
				sid = sid[:12]
			}
			kindStr := strings.ToUpper(string(cur.Kind))
			if kindStr == "" {
				kindStr = "TEXT"
			}
			meta := fmt.Sprintf("#%d · %s · %s", cur.Index, formatShortAge(now, cur.LastSeenAtMs), sid)
			prevRows = append(prevRows,
				clipEnds(pill(kindStr, clipOFPink), dim(meta), previewInnerW),
				"",
				dim("完整预览"),
			)
			rawPrev := sanitizeSingleLine(cur.Preview)
			if rawPrev == "" {
				prevRows = append(prevRows, dim("（无文本预览）"))
			} else {
				for _, wl := range clipWrapPlain(rawPrev, previewInnerW, maxClipInt(3, listHeight-8)) {
					prevRows = append(prevRows, ink(wl, clipOFTxt))
				}
			}
			prevRows = append(prevRows, "")
			if cur.Pinned {
				prevRows = append(prevRows, ink("★ 已置顶", clipOFWarn))
			}
			prevRows = append(prevRows, dim("Enter 复制到剪贴板 · y 输出到 stdout"))
		}
		for len(prevRows) < listHeight {
			prevRows = append(prevRows, "")
		}
		if len(prevRows) > listHeight {
			prevRows = prevRows[:listHeight]
		}
		leftBox := buildCardBox(cardTitle, listRows, listOuterW, edgeRGB, titleRGB, selectedVisualRow)
		prevEdge := clipMixRGB(clipOFPink, bgBase, 0.35)
		rightBox := buildCardBox("内容预览", prevRows, previewOuterW, prevEdge, clipOFPink, -1)
		for i := range leftBox {
			lines = append(lines, frameRow(clipPad(leftBox[i], listOuterW)+"  "+clipPad(rightBox[i], previewOuterW)))
		}
	} else {
		leftBox := buildCardBox(cardTitle, listRows, avail, edgeRGB, titleRGB, selectedVisualRow)
		for _, r := range leftBox {
			lines = append(lines, frameRow(r))
		}
	}

	// Footer: plain text key legend + toast/confirm pill on right.
	rightFoot := ""
	switch {
	case s.confirmDelete && cur != nil:
		rightFoot = pill(fmt.Sprintf("删除 #%d？[y/N]", cur.Index), clipOFBad)
	case s.toast != "":
		rightFoot = pill(s.toast, clipOFGood)
	}
	keys := [][2]string{
		{"↑↓", "选择"},
		{"/", "搜索"},
		{"enter", "复制"},
		{"y", "输出"},
		{"p", "置顶"},
		{"d", "删除"},
		{"q", "退出"},
	}
	renderKeys := func(list [][2]string) string {
		parts := make([]string, 0, len(list))
		for _, k := range list {
			parts = append(parts, ink(k[0], clipOFTxt)+" "+dim(k[1]))
		}
		return strings.Join(parts, "   ")
	}
	for len(keys) > 1 && clipDisplayWidth(renderKeys(keys))+clipDisplayWidth(rightFoot)+3 > avail {
		last := keys[len(keys)-1]
		keys = append(keys[:len(keys)-2], last)
	}
	leftFoot := renderKeys(keys)
	if clipDisplayWidth(leftFoot)+clipDisplayWidth(rightFoot)+2 > avail {
		leftFoot = clipCut(leftFoot, maxClipInt(0, avail-clipDisplayWidth(rightFoot)-2))
	}
	lines = append(lines, frameRow(""), frameRow(clipEnds(leftFoot, rightFoot, avail)))

	var buf bytes.Buffer
	buf.Grow(width * len(lines) * 2)
	buf.WriteString("\x1b[?2026h")
	for i, line := range lines {
		fmt.Fprintf(&buf, "\x1b[%d;1H", i+1)
		buf.WriteString(line)
		buf.WriteString("\x1b[K")
	}
	if len(lines) < height {
		fmt.Fprintf(&buf, "\x1b[%d;1H\x1b[J", len(lines)+1)
	}
	buf.WriteString("\x1b[?2026l")
	_, _ = out.Write(buf.Bytes())
}

func sanitizeSingleLine(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := false
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		prevSpace = false
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func formatShortAge(now time.Time, tsMs int64) string {
	if tsMs <= 0 {
		return "-"
	}
	delta := now.Sub(time.UnixMilli(tsMs))
	if delta < 0 {
		delta = 0
	}
	switch {
	case delta < time.Minute:
		return fmt.Sprintf("%ds", int(delta.Seconds()))
	case delta < time.Hour:
		return fmt.Sprintf("%dm", int(delta.Minutes()))
	case delta < 24*time.Hour:
		return fmt.Sprintf("%dh", int(delta.Hours()))
	default:
		return fmt.Sprintf("%dd", int(delta.Hours()/24))
	}
}

// --- Self-contained ANSI/CJK width & OpenFactory color helpers ---

func maxClipInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minClipInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func clipWrapPlain(text string, width, maxLines int) []string {
	if width <= 0 || maxLines <= 0 {
		return nil
	}
	var out []string
	var cur strings.Builder
	curW := 0
	for _, r := range text {
		rw := clipRuneWidth(r)
		if curW+rw > width && curW > 0 {
			out = append(out, cur.String())
			if len(out) >= maxLines {
				return out
			}
			cur.Reset()
			curW = 0
		}
		cur.WriteRune(r)
		curW += rw
	}
	if cur.Len() > 0 && len(out) < maxLines {
		out = append(out, cur.String())
	}
	return out
}

func clipStripANSI(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			i += 2
			for i < len(s) && !((s[i] >= 'A' && s[i] <= 'Z') || (s[i] >= 'a' && s[i] <= 'z')) {
				i++
			}
			if i < len(s) {
				i++
			}
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func clipRuneWidth(r rune) int {
	switch {
	case r < 0x20 || (r >= 0x7f && r < 0xa0):
		return 0
	case r < 0x1100:
		return 1
	case r <= 0x115f || r == 0x2329 || r == 0x232a ||
		(r >= 0x2e80 && r <= 0xa4cf && r != 0x303f) ||
		(r >= 0xac00 && r <= 0xd7a3) || (r >= 0xf900 && r <= 0xfaff) ||
		(r >= 0xfe30 && r <= 0xfe6f) || (r >= 0xff00 && r <= 0xff60) ||
		(r >= 0xffe0 && r <= 0xffe6):
		return 2
	default:
		return 1
	}
}

func clipDisplayWidth(s string) int {
	plain := clipStripANSI(s)
	w := 0
	for _, r := range plain {
		w += clipRuneWidth(r)
	}
	return w
}

func clipCut(s string, maxCols int) string {
	if maxCols <= 0 {
		return ""
	}
	if clipDisplayWidth(s) <= maxCols {
		return s
	}
	limit := maxCols
	if maxCols > 3 {
		limit = maxCols - 1
	}
	var b strings.Builder
	w := 0
	inANSI := false
	for i := 0; i < len(s); {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && !((s[j] >= 'A' && s[j] <= 'Z') || (s[j] >= 'a' && s[j] <= 'z')) {
				j++
			}
			if j < len(s) {
				j++
			}
			b.WriteString(s[i:j])
			inANSI = true
			i = j
			continue
		}
		r, sz := utf8.DecodeRuneInString(s[i:])
		rw := clipRuneWidth(r)
		if w+rw > limit {
			if maxCols > 3 {
				b.WriteRune('…')
			}
			break
		}
		b.WriteRune(r)
		w += rw
		i += sz
	}
	if inANSI {
		b.WriteString("\x1b[0m")
	}
	return b.String()
}

func clipPad(s string, to int) string {
	if pad := to - clipDisplayWidth(s); pad > 0 {
		return s + strings.Repeat(" ", pad)
	}
	return s
}

func clipEnds(left, right string, width int) string {
	rw := clipDisplayWidth(right)
	gap := 0
	if rw > 0 {
		gap = 1
	}
	if rw+gap > width {
		right = ""
		rw, gap = 0, 0
	}
	return clipPad(clipCut(left, width-rw-gap), width-rw) + right
}

func clipMixRGB(a, b [3]int, t float64) [3]int {
	if t < 0 {
		t = 0
	}
	if t > 1 {
		t = 1
	}
	return [3]int{
		int(math.Round(float64(a[0])*(1-t) + float64(b[0])*t)),
		int(math.Round(float64(a[1])*(1-t) + float64(b[1])*t)),
		int(math.Round(float64(a[2])*(1-t) + float64(b[2])*t)),
	}
}

func clipLinearize(v float64) float64 {
	v /= 255
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

func clipRelLuminance(rgb [3]int) float64 {
	return 0.2126*clipLinearize(float64(rgb[0])) +
		0.7152*clipLinearize(float64(rgb[1])) +
		0.0722*clipLinearize(float64(rgb[2]))
}

func clipContrast(a, b [3]int) float64 {
	la, lb := clipRelLuminance(a), clipRelLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func clipAdaptFG(fg, bg [3]int) [3]int {
	c := fg
	target := [3]int{15, 23, 42}
	for i := 0; i < 12 && clipContrast(c, bg) < 4.5; i++ {
		c = clipMixRGB(c, target, 0.2)
	}
	return c
}

func clipColorFGBG(s string) ([3]int, bool) {
	parts := strings.Split(s, ";")
	for i := len(parts) - 1; i >= 0; i-- {
		t := strings.TrimSpace(parts[i])
		if t == "" || strings.EqualFold(t, "default") {
			continue
		}
		n, err := strconv.Atoi(t)
		if err != nil || n < 0 || n > 15 {
			continue
		}
		if n == 7 || n == 15 {
			return [3]int{248, 250, 252}, true
		}
		return [3]int{23, 23, 28}, true
	}
	return [3]int{}, false
}

func extractOSC11RGB(buf []byte) ([3]int, bool, []byte) {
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
				rgb, ok := parseOSCRGB(s[bodyStart:end])
				rest := append([]byte{}, buf[:idx]...)
				rest = append(rest, buf[end+adv:]...)
				return rgb, ok, rest
			}
		}
	}
	return [3]int{}, false, buf
}

func stripPartialOSCBytes(buf []byte) []byte {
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
			if j+1 < len(buf) && buf[j] == 0x1b && buf[j+1] == '\\' {
				i = j + 1
				continue
			}
			return out
		}
		out = append(out, buf[i])
	}
	return out
}

func parseOSCRGB(v string) ([3]int, bool) {
	v = strings.TrimSpace(strings.ToLower(v))
	if !strings.HasPrefix(v, "rgb:") {
		return [3]int{}, false
	}
	parts := strings.Split(strings.TrimPrefix(v, "rgb:"), "/")
	if len(parts) != 3 {
		return [3]int{}, false
	}
	var out [3]int
	for i, part := range parts {
		if part == "" || len(part) > 4 {
			return [3]int{}, false
		}
		val, err := strconv.ParseUint(part, 16, 16)
		if err != nil {
			return [3]int{}, false
		}
		switch len(part) {
		case 1:
			out[i] = int(val * 17)
		case 2:
			out[i] = int(val)
		case 3:
			out[i] = int(val >> 4)
		case 4:
			out[i] = int(val >> 8)
		}
	}
	return out, true
}
