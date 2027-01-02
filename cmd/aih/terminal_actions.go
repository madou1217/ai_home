package main

import "strings"

// terminalAction is a keyboard hint and, when named, an exact mouse target.
// Views never infer actions from broad left/right halves of the screen.
type terminalAction struct{ key, label, action string }
type terminalActionHit struct {
	x, y, width int
	action      string
}

func terminalActionBar(p pickerPalette, items []terminalAction, right string, width, x, y int) (string, []terminalActionHit) {
	selected := append([]terminalAction(nil), items...)
	size := func(list []terminalAction) int {
		n := 0
		for _, item := range list {
			n += displayWidth(item.key+" "+item.label) + 3
		}
		return maxInt(0, n-3)
	}
	for len(selected) > 1 && size(selected)+displayWidth(right)+3 > width {
		last := selected[len(selected)-1]
		selected = append(selected[:len(selected)-2], last)
	}
	if size(selected)+displayWidth(right)+3 > width {
		right = ""
	}
	parts := make([]string, 0, len(selected))
	hits := make([]terminalActionHit, 0, len(selected))
	used := 0
	for _, item := range selected {
		text := ofInk(p, item.key, ofText) + " " + ofDimText(p, item.label)
		w := displayWidth(stripANSI(text))
		if item.action != "" {
			hits = append(hits, terminalActionHit{x + used, y, minInt(w, width-used), item.action})
		}
		parts = append(parts, text)
		used += w + 3
	}
	return ofEnds(strings.Join(parts, "   "), ofDimText(p, right), width), hits
}

func terminalHitAction(hits []terminalActionHit, mouse terminalMouseEvent) string {
	if mouse.release || mouse.wheel != 0 || mouse.button != 0 {
		return ""
	}
	for _, hit := range hits {
		if mouse.y == hit.y && mouse.x >= hit.x && mouse.x < hit.x+hit.width {
			return hit.action
		}
	}
	return ""
}
