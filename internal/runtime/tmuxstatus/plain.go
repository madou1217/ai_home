package tmuxstatus

import (
	"strings"

	"github.com/rivo/uniseg"
)

// PlainText converts tmux-formatted status content (#[style] tags and ##
// escapes) back to plain display text for copying.
func PlainText(rendered string) string {
	var b strings.Builder
	b.Grow(len(rendered))
	for i := 0; i < len(rendered); i++ {
		if rendered[i] != '#' {
			b.WriteByte(rendered[i])
			continue
		}
		if i+1 < len(rendered) && rendered[i+1] == '[' {
			if end := strings.IndexByte(rendered[i+2:], ']'); end >= 0 {
				i = i + 2 + end
				continue
			}
		}
		if i+1 < len(rendered) && rendered[i+1] == '#' {
			b.WriteByte('#')
			i++
			continue
		}
		b.WriteByte('#')
	}
	return stripControlRunes(b.String())
}

// TextWidth returns the terminal cell width of plain text.
func TextWidth(text string) int {
	width := 0
	g := uniseg.NewGraphemes(text)
	for g.Next() {
		width += g.Width()
	}
	return width
}

// SliceColumns returns the part of plain text whose cells intersect
// [startCol, endCol). Wide graphemes are never split.
func SliceColumns(text string, startCol, endCol int) string {
	if endCol <= startCol || text == "" {
		return ""
	}
	var b strings.Builder
	col := 0
	g := uniseg.NewGraphemes(text)
	for g.Next() {
		w := g.Width()
		start, end := g.Positions()
		if w == 0 {
			continue
		}
		next := col + w
		if next > startCol && col < endCol {
			b.WriteString(text[start:end])
		}
		col = next
		if col >= endCol {
			break
		}
	}
	return b.String()
}
