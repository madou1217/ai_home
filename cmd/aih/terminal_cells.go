package main

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

// ansiSequenceEnd recognizes the full ECMA-48 final-byte range, including OSC
// replies terminated by BEL or ST. Only SGR may enter a rendered data cell.
func ansiSequenceEnd(text string, start int) int {
	if start+1 >= len(text) {
		return len(text)
	}
	switch text[start+1] {
	case '[':
		for i := start + 2; i < len(text); i++ {
			if text[i] >= 0x40 && text[i] <= 0x7e {
				return i + 1
			}
		}
	case ']', 'P', '_', '^':
		for i := start + 2; i < len(text); i++ {
			if text[i] == 7 {
				return i + 1
			}
			if text[i] == 0x1b && i+1 < len(text) && text[i+1] == '\\' {
				return i + 2
			}
		}
	default:
		return minInt(start+2, len(text))
	}
	return len(text)
}

func terminalCellText(text string) string {
	var out strings.Builder
	for i := 0; i < len(text); {
		if text[i] == 0x1b {
			end := ansiSequenceEnd(text, i)
			if i+1 < len(text) && text[i+1] == '[' && end > i+2 && text[end-1] == 'm' {
				out.WriteString(text[i:end])
			}
			i = end
			continue
		}
		r, n := utf8.DecodeRuneInString(text[i:])
		if !unicode.IsControl(r) {
			out.WriteString(text[i : i+n])
		}
		i += n
	}
	return out.String()
}

func terminalClip(text string, width int, reset string) string {
	if width <= 0 {
		return ""
	}
	text = terminalCellText(text)
	if displayWidth(text) <= width {
		return text
	}
	var out strings.Builder
	used := 0
	for i := 0; i < len(text); {
		if text[i] == 0x1b {
			end := ansiSequenceEnd(text, i)
			out.WriteString(text[i:end])
			i = end
			continue
		}
		end := strings.IndexByte(text[i:], 0x1b)
		if end < 0 {
			end = len(text) - i
		}
		g := uniseg.NewGraphemes(text[i : i+end])
		for g.Next() {
			cluster := g.Str()
			w := uniseg.StringWidth(cluster)
			if used+w > width-1 {
				return out.String() + "…" + reset
			}
			out.WriteString(cluster)
			used += w
		}
		i += end
	}
	return out.String()
}

// Flags have inconsistent glyph/width support across console fonts. Region
// metadata uses an unambiguous ISO label while retaining the real country.
func terminalRegionLabel(text string) string {
	runes := []rune(text)
	var out strings.Builder
	for i := 0; i < len(runes); i++ {
		if runes[i] >= 0x1f1e6 && runes[i] <= 0x1f1ff && i+1 < len(runes) && runes[i+1] >= 0x1f1e6 && runes[i+1] <= 0x1f1ff {
			out.WriteByte('[')
			out.WriteRune('A' + runes[i] - 0x1f1e6)
			i++
			out.WriteRune('A' + runes[i] - 0x1f1e6)
			out.WriteByte(']')
		} else {
			out.WriteRune(runes[i])
		}
	}
	return out.String()
}

// terminalWrap is for plain data (model names, reset timestamps), not control
// sequences. Unlike truncation it keeps every grapheme available on narrow TTYs.
func terminalWrap(text string, width int) []string {
	width = maxInt(1, width)
	var lines []string
	var line strings.Builder
	used := 0
	g := uniseg.NewGraphemes(stripANSI(text))
	for g.Next() {
		cluster := g.Str()
		w := uniseg.StringWidth(cluster)
		if used+w > width && line.Len() > 0 {
			lines = append(lines, line.String())
			line.Reset()
			used = 0
		}
		line.WriteString(cluster)
		used += w
	}
	if line.Len() > 0 {
		lines = append(lines, line.String())
	}
	return lines
}
