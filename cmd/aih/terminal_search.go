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
