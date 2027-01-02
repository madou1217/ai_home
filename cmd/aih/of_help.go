package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

// of_help.go：子命令帮助文本的 OpenFactory 排版。
// 各命令的帮助仍按原样写纯文本（非 TTY / 管道输出逐字节不变）；NO_COLOR 只去色，不移除 TTY 交互；
// 彩色 TTY 下先收进缓冲区，再排成「顶栏 + 页头 + 分节卡片 + 底栏」：
// 命令行里 aih 暗色、子命令粗体、<参数> 粉色、[可选] 与 --旗标 暗色；说明文字暗色并按宽度折行，绝不截断。

// ofHelpOutput 返回帮助文本应写入的 Writer 与收尾函数（调用方 defer done()）。
func ofHelpOutput(output io.Writer) (io.Writer, func()) {
	if !terminalWriterIsTTY(output) {
		return output, func() {}
	}
	p := staticCommandPalette(os.Stdin, output)
	if p.depth == depthNone && !terminalInteractive(os.Stdin, output) {
		return output, func() {}
	}
	buf := &bytes.Buffer{}
	return buf, func() {
		_, _ = writeTerminalReport(commandRuntime{stdin: os.Stdin, stdout: output}, func(width int) string { return renderOFHelp(p, width, buf.String()) })
	}
}

var (
	ofHelpCmdRE   = regexp.MustCompile(`\baih ([a-z][a-z0-9-]*)`)
	ofHelpSplitRE = regexp.MustCompile(`\S(\s{2,})\S`)
)

type ofHelpLine struct {
	key, desc string
	prose     bool
}

type ofHelpSection struct {
	title string
	lines []ofHelpLine
}

// renderOFHelp 把纯文本帮助解析为分节并排版。
func renderOFHelp(p pickerPalette, width int, text string) string {
	text = stripANSI(text)
	text = strings.ReplaceAll(text, "\t", "    ")
	text = strings.ReplaceAll(text, "\r", "")
	var lead []string
	var sections []*ofHelpSection
	var cur *ofHelpSection
	page := ""
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimRight(raw, " ")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if page == "" {
			if m := ofHelpCmdRE.FindStringSubmatch(line); m != nil {
				page = "aih " + m[1]
			}
		}
		indented := strings.HasPrefix(line, " ")
		if !indented && (strings.HasSuffix(trimmed, ":") || strings.HasSuffix(trimmed, "：")) && displayWidth(trimmed) <= 32 {
			cur = &ofHelpSection{title: strings.TrimRight(trimmed, ":：")}
			sections = append(sections, cur)
			continue
		}
		// 「用法: aih xxx …」同行写法：拆成分节标题 + 第一条命令。
		if !indented {
			if title, rest, ok := ofHelpInlineHeading(trimmed); ok {
				cur = &ofHelpSection{title: title}
				sections = append(sections, cur)
				cur.lines = append(cur.lines, ofHelpParse(rest))
				continue
			}
		}
		// 命令分节之后的顶格说明文字归入「说明」。
		if !indented && cur != nil && cur.title != "说明" {
			parsed := ofHelpParse(trimmed)
			if parsed.prose && ofHelpHasCommands(cur) {
				cur = &ofHelpSection{title: "说明"}
				sections = append(sections, cur)
			}
		}
		if !indented && cur == nil {
			lead = append(lead, trimmed)
			continue
		}
		if cur == nil {
			cur = &ofHelpSection{}
			sections = append(sections, cur)
		}
		cur.lines = append(cur.lines, ofHelpParse(trimmed))
	}
	if page == "" {
		page = "aih"
	}

	h := &cliHUD{p: p, width: width, inner: usageInnerWidth(width)}
	h.lines = append(h.lines, ofTopMark(page, "帮助"))
	leadW := ofLayoutAvailWidth(width)
	for i, l := range lead {
		if i == 0 {
			for _, w := range ofWrap(l, leadW) {
				h.Lead(ofBold(p, w))
			}
			continue
		}
		for _, w := range ofWrap(l, leadW) {
			h.Lead(ofDimText(p, w))
		}
	}
	for _, sec := range sections {
		h.Section(sec.title, "")
		keyW := 0
		for _, l := range sec.lines {
			if l.desc != "" && !l.prose {
				keyW = maxInt(keyW, displayWidth(l.key))
			}
		}
		keyW = minInt(keyW, h.inner*45/100)
		for _, l := range sec.lines {
			for _, row := range ofHelpRows(p, l, keyW, h.inner) {
				h.Row(row)
			}
		}
	}
	h.KeycapFooter([][2]string{{"aih man", "完整手册（可搜索）"}, {"aih --help", "全部命令"}})
	return h.Render()
}

// ofHelpParse 拆出「命令 / 旗标」与说明：优先 # 注释，其次两个以上空格的列间距。
func ofHelpParse(line string) ofHelpLine {
	if i := strings.Index(line, "  #"); i > 0 {
		return ofHelpLine{key: strings.TrimSpace(line[:i]), desc: strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line[i:]), "#"))}
	}
	if loc := ofHelpSplitRE.FindStringSubmatchIndex(line); loc != nil {
		key := strings.TrimSpace(line[:loc[2]])
		desc := strings.TrimSpace(line[loc[3]:])
		if ofHelpLooksLikeKey(key) {
			return ofHelpLine{key: key, desc: desc}
		}
	}
	if ofHelpLooksLikeKey(line) {
		return ofHelpLine{key: line}
	}
	return ofHelpLine{key: line, prose: true}
}

func ofHelpLooksLikeKey(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	for _, prefix := range []string{"aih ", "aih\u00a0", "-", "<", "[", "AIH_", "GET ", "POST ", "PUT ", "DELETE ", "PATCH "} {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	// 单个标识符（子命令名、环境变量、键位）也按命令样式显示。
	if !strings.ContainsAny(s, "，。；：、（）") && displayWidth(s) <= 28 && len(strings.Fields(s)) <= 3 {
		return displayWidth(s) == len(s)
	}
	return false
}

// ofHelpRows 渲染一行帮助（可能折成多行）。
func ofHelpRows(p pickerPalette, l ofHelpLine, keyW, width int) []string {
	if l.prose {
		var out []string
		for _, w := range ofWrap(l.key, width) {
			out = append(out, ofDimText(p, w))
		}
		return out
	}
	if l.desc == "" {
		parts := ofWrapHang(l.key, width, width-4)
		out := make([]string, 0, len(parts))
		for i, part := range parts {
			if i == 0 {
				out = append(out, ofStyleCommand(p, part))
				continue
			}
			out = append(out, "    "+ofStyleCommand(p, part))
		}
		return out
	}
	kw := displayWidth(l.key)
	if kw > keyW || keyW+2+12 > width {
		out := ofHelpRows(p, ofHelpLine{key: l.key}, keyW, width)
		for _, w := range ofWrap(l.desc, width-4) {
			out = append(out, "    "+ofDimText(p, w))
		}
		return out
	}
	descW := width - keyW - 2
	descs := ofWrap(l.desc, descW)
	out := make([]string, 0, len(descs))
	for i, d := range descs {
		left := strings.Repeat(" ", keyW)
		if i == 0 {
			left = ofPad(ofStyleCommand(p, l.key), keyW)
		}
		out = append(out, left+"  "+ofDimText(p, d))
	}
	return out
}

// ofStyleCommand：aih 暗色、子命令词粗体、<参数> 粉色、[可选] / --旗标 暗色。
func ofStyleCommand(p pickerPalette, s string) string {
	words := strings.Split(s, " ")
	var b strings.Builder
	head := true
	depth := 0
	for i, w := range words {
		if i > 0 {
			b.WriteString(" ")
		}
		if w == "" {
			continue
		}
		switch {
		case depth > 0 || strings.HasPrefix(w, "["):
			depth += strings.Count(w, "[") - strings.Count(w, "]")
			if depth < 0 {
				depth = 0
			}
			b.WriteString(ofDimText(p, w))
			head = false
		case strings.HasPrefix(w, "<") || strings.HasPrefix(w, "{"):
			b.WriteString(ofInk(p, w, ofPink))
			head = false
		case strings.HasPrefix(w, "-"):
			b.WriteString(ofInk(p, w, ofText))
			head = false
		case w == "aih" && i == 0:
			b.WriteString(ofDimText(p, w))
		case head:
			b.WriteString(ofBold(p, w))
		default:
			b.WriteString(ofInk(p, w, ofText))
			head = false
		}
	}
	return b.String()
}

// ofWrap 按显示宽度在空格处折行；单词超宽时硬切。
func ofWrap(s string, width int) []string { return ofWrapHang(s, width, width) }

// ofWrapHang 首行宽 first、续行宽 rest（续行由调用方缩进）。
func ofWrapHang(s string, first, rest int) []string {
	if first < 8 {
		first = 8
	}
	if rest < 8 {
		rest = 8
	}
	if displayWidth(s) <= first {
		return []string{s}
	}
	width := first
	var out []string
	cur := ""
	flush := func() {
		if cur != "" {
			out = append(out, cur)
			cur = ""
		}
	}
	for _, word := range ofSplitWords(s) {
		next := word
		if cur != "" {
			next = cur + word
		}
		if displayWidth(strings.TrimRight(next, " ")) <= width {
			cur = next
			continue
		}
		flush()
		width = rest
		for displayWidth(word) > width {
			cut := ofHardCut(word, width)
			out = append(out, cut)
			word = word[len(cut):]
		}
		cur = strings.TrimLeft(word, " ")
	}
	flush()
	for i := range out {
		out[i] = strings.TrimRight(out[i], " ")
	}
	return out
}

// ofSplitWords 把文本切成「词 + 尾随空格」；中日韩字符每个字单独成词，便于在字间折行。
func ofSplitWords(s string) []string {
	var out []string
	var cur strings.Builder
	for _, r := range s {
		switch {
		case r == ' ':
			cur.WriteRune(r)
			out = append(out, cur.String())
			cur.Reset()
		case displayRuneWidth(r) == 2:
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
			out = append(out, string(r))
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func ofHardCut(s string, width int) string {
	w := 0
	for i, r := range s {
		rw := displayRuneWidth(r)
		if w+rw > width {
			return s[:i]
		}
		w += rw
	}
	return s
}

func ofHelpInlineHeading(line string) (string, string, bool) {
	for _, head := range []string{"用法:", "用法：", "Usage:", "usage:"} {
		if strings.HasPrefix(line, head) {
			rest := strings.TrimSpace(strings.TrimPrefix(line, head))
			if rest != "" {
				return "用法", rest, true
			}
		}
	}
	return "", "", false
}

func ofHelpHasCommands(sec *ofHelpSection) bool {
	for _, l := range sec.lines {
		if !l.prose {
			return true
		}
	}
	return false
}

// ofFlagUsage 让 flag.FlagSet 的 -h 输出在彩色 TTY 下走 OpenFactory 帮助排版；
// 非 TTY 保持 Go 标准库原样输出（Usage of …: + PrintDefaults）。
func ofFlagUsage(fs *flag.FlagSet, usageLine string) {
	fs.Usage = func() {
		output := fs.Output()
		if !terminalWriterIsTTY(output) {
			if fs.Name() == "" {
				_, _ = fmt.Fprintf(output, "Usage:\n")
			} else {
				_, _ = fmt.Fprintf(output, "Usage of %s:\n", fs.Name())
			}
			fs.PrintDefaults()
			return
		}
		out, done := ofHelpOutput(output)
		defer done()
		if usageLine == "" {
			usageLine = strings.TrimSpace("aih " + fs.Name() + " [选项]")
		}
		_, _ = fmt.Fprintf(out, "用法:\n  %s\n选项:\n", usageLine)
		fs.VisitAll(func(f *flag.Flag) {
			name, usage := flag.UnquoteUsage(f)
			key := "--" + f.Name
			if name != "" {
				key += " <" + name + ">"
			}
			desc := strings.ReplaceAll(strings.TrimSpace(usage), "\n", " ")
			if f.DefValue != "" && f.DefValue != "false" && f.DefValue != "0" && f.DefValue != "[]" {
				desc += "（默认 " + f.DefValue + "）"
			}
			if desc == "" {
				desc = "—"
			}
			_, _ = fmt.Fprintf(out, "  %s  %s\n", key, desc)
		})
	}
}
