package main

import (
	"strings"

	"github.com/rivo/uniseg"
)

// terminalStyledWrap preserves SGR styles across grapheme-safe line breaks.
// Non-SGR controls are removed before processing; no cursor protocol is replayed.
func terminalStyledWrap(text string, width int) []string {
	text = terminalCellText(text)
	width = maxInt(1, width)
	var lines []string
	var line, style strings.Builder
	used := 0
	flush := func() {
		row := line.String()
		if style.Len() > 0 {
			row += "\x1b[0m"
		}
		lines = append(lines, row)
		line.Reset()
		line.WriteString(style.String())
		used = 0
	}
	for i := 0; i < len(text); {
		if text[i] == 0x1b {
			end := ansiSequenceEnd(text, i)
			sequence := text[i:end]
			line.WriteString(sequence)
			if sequence == "\x1b[0m" || sequence == "\x1b[m" {
				style.Reset()
			} else {
				style.WriteString(sequence)
			}
			i = end
			continue
		}
		end := strings.IndexByte(text[i:], 0x1b)
		if end < 0 {
			end = len(text) - i
		}
		graphemes := uniseg.NewGraphemes(text[i : i+end])
		for graphemes.Next() {
			cluster, size := graphemes.Str(), graphemes.Width()
			if used+size > width && used > 0 {
				flush()
			}
			line.WriteString(cluster)
			used += size
		}
		i += end
	}
	if used > 0 || len(lines) == 0 {
		lines = append(lines, line.String())
	}
	return lines
}

// terminalWordWrap uses Unicode line-break opportunities for prose. Latin
// command/model words stay intact when they fit on one line; oversized tokens
// still fall back to grapheme-safe breaks rather than clipping data.
func terminalWordWrap(text string, width int) []string {
	text, width = stripANSI(text), maxInt(1, width)
	lines := []string{}
	line, used, state := "", 0, -1
	flush := func() {
		lines = append(lines, strings.TrimRight(line, " "))
		line, used = "", 0
	}
	for text != "" {
		segment, rest, mustBreak, next := uniseg.FirstLineSegmentInString(text, state)
		text, state = rest, next
		segment = strings.TrimRight(segment, "\r\n")
		if line == "" {
			segment = strings.TrimLeft(segment, " ")
		}
		size := uniseg.StringWidth(segment)
		if used+size > width && used > 0 {
			flush()
			segment = strings.TrimLeft(segment, " ")
			size = uniseg.StringWidth(segment)
		}
		if size > width {
			parts := terminalWrap(segment, width)
			for _, part := range parts[:len(parts)-1] {
				lines = append(lines, part)
			}
			line = parts[len(parts)-1]
			used = uniseg.StringWidth(line)
		} else {
			line += segment
			used += size
		}
		if mustBreak && line != "" {
			flush()
		}
	}
	if line != "" {
		flush()
	}
	return lines
}
