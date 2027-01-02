package main

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const terminalQueryLimit = 160

func terminalAppendQuery(query, text string) string {
	runes := []rune(query)
	for _, r := range text {
		if !unicode.IsControl(r) && len(runes) < terminalQueryLimit {
			runes = append(runes, r)
		}
	}
	return string(runes)
}

// terminalHighlight underlines literal, case-insensitive matches without
// discarding provider/status colors or allowing data to inject cursor controls.
func terminalHighlight(text, query string, p pickerPalette) string {
	text = terminalCellText(text)
	if p.depth == depthNone || query == "" {
		return text
	}
	plain := []rune(strings.ToLower(stripANSI(text)))
	needle := []rune(strings.ToLower(query))
	marked := make([]bool, len(plain))
	for i := 0; len(needle) > 0 && i+len(needle) <= len(plain); i++ {
		if string(plain[i:i+len(needle)]) == string(needle) {
			for j := i; j < i+len(needle); j++ {
				marked[j] = true
			}
			i += len(needle) - 1
		}
	}
	var out strings.Builder
	index, active := 0, false
	for i := 0; i < len(text); {
		if text[i] == 0x1b {
			end := ansiSequenceEnd(text, i)
			out.WriteString(text[i:end])
			// A reset inside a match must not silently remove the underline.
			if active {
				out.WriteString("\x1b[4m")
			}
			i = end
			continue
		}
		wanted := index < len(marked) && marked[index]
		if wanted != active {
			if wanted {
				out.WriteString("\x1b[4m")
			} else {
				out.WriteString("\x1b[24m")
			}
			active = wanted
		}
		_, n := utf8.DecodeRuneInString(text[i:])
		out.WriteString(text[i : i+n])
		i += n
		index++
	}
	if active {
		out.WriteString("\x1b[24m")
	}
	return out.String()
}

// terminalReportSearch retains literal matches across soft-wrapped report rows.
// Search data is not tied to the last terminal width: a long model ID remains
// findable after it wraps. Empty rows and card boundaries stop cross-row joins.
func terminalReportSearch(lines []string, query string) ([]int, map[int][]string) {
	matches := []int{}
	pieces := map[int][]string{}
	if query == "" {
		return matches, pieces
	}
	needle := strings.ToLower(query)
	queryRunes := []rune(needle)
	gap := ""
	if strings.Contains(query, " ") {
		gap = " "
	}
	type part struct {
		row, start int
		text       []rune
	}
	content := func(line string) (string, bool) {
		line = strings.TrimSpace(stripANSI(line))
		if strings.HasPrefix(line, "│") && strings.HasSuffix(line, "│") {
			line = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(line, "│"), "│"))
		}
		return line, strings.HasPrefix(line, "╭") || strings.HasPrefix(line, "╰")
	}
	for row := range lines {
		first, boundary := content(lines[row])
		if first == "" {
			continue
		}
		joined := first
		parts := []part{{row: row, text: []rune(first)}}
		firstBytes := len(strings.ToLower(first))
		for last := row; ; last++ {
			lower := strings.ToLower(joined)
			index := strings.Index(lower, needle)
			if index >= 0 && index < firstBytes {
				matches = append(matches, row)
				start := utf8.RuneCountInString(lower[:index])
				end := start + len(queryRunes)
				for _, segment := range parts {
					from := maxInt(start-segment.start, 0)
					to := minInt(end-segment.start, len(segment.text))
					if to > from {
						pieces[segment.row] = append(pieces[segment.row], string(segment.text[from:to]))
					}
				}
				break
			}
			if boundary || last+1 >= len(lines) || utf8.RuneCountInString(joined) >= len([]rune(first))+len(queryRunes) {
				break
			}
			next, stop := content(lines[last+1])
			if next == "" || stop {
				break
			}
			joined += gap
			parts = append(parts, part{row: last + 1, start: utf8.RuneCountInString(joined), text: []rune(next)})
			joined += next
		}
	}
	return matches, pieces
}
