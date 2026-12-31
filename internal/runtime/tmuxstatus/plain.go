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

// HighlightColumns wraps the graphemes of a tmux-formatted status string
// intersecting [startCol, endCol) in reverse video. Style tags stay intact and
// the highlight is re-asserted after any tag so resets cannot drop it.
func HighlightColumns(rendered string, startCol, endCol int) string {
	if endCol <= startCol || rendered == "" {
		return rendered
	}
	var b strings.Builder
	b.Grow(len(rendered) + 32)
	col := 0
	highlighting := false
	emit := func(text string, width int) {
		selected := width > 0 && col+width > startCol && col < endCol
		if selected && !highlighting {
			b.WriteString("#[reverse]")
			highlighting = true
		} else if !selected && highlighting {
			b.WriteString("#[noreverse]")
			highlighting = false
		}
		b.WriteString(text)
		col += width
	}
	for i := 0; i < len(rendered); {
		if rendered[i] == '#' {
			if i+1 < len(rendered) && rendered[i+1] == '[' {
				if end := strings.IndexByte(rendered[i+2:], ']'); end >= 0 {
					tagEnd := i + 2 + end + 1
					b.WriteString(rendered[i:tagEnd])
					if highlighting {
						b.WriteString("#[reverse]")
					}
					i = tagEnd
					continue
				}
			}
			if i+1 < len(rendered) && rendered[i+1] == '#' {
				emit("##", 1)
				i += 2
				continue
			}
			emit("#", 1)
			i++
			continue
		}
		next := strings.IndexByte(rendered[i:], '#')
		if next < 0 {
			next = len(rendered) - i
		}
		chunk := rendered[i : i+next]
		g := uniseg.NewGraphemes(chunk)
		for g.Next() {
			start, end := g.Positions()
			emit(chunk[start:end], g.Width())
		}
		i += next
	}
	if highlighting {
		b.WriteString("#[noreverse]")
	}
	return b.String()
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
