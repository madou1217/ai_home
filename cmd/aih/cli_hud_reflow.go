package main

import (
	"strconv"
	"strings"
)

const cliHUDReflowMark = "\x02H"

// Block retains logical data and recomputes its layout at the physical width.
// It is expanded only while rendering, never while reading input or doing I/O.
func (h *cliHUD) Block(draw func(*cliHUD)) {
	if h.replaying {
		draw(h)
		return
	}
	h.lines = append(h.lines, cliHUDReflowMark+strconv.Itoa(len(h.blocks)))
	h.blocks = append(h.blocks, draw)
}

func (h *cliHUD) expandedLines() []string {
	out := make([]string, 0, len(h.lines))
	for _, line := range h.lines {
		if !strings.HasPrefix(line, cliHUDReflowMark) {
			out = append(out, line)
			continue
		}
		index, err := strconv.Atoi(strings.TrimPrefix(line, cliHUDReflowMark))
		if err != nil || index < 0 || index >= len(h.blocks) {
			continue
		}
		child := *h
		child.lines, child.blocks, child.replaying = nil, nil, true
		child.inner = usageInnerWidth(h.width)
		h.blocks[index](&child)
		out = append(out, child.lines...)
	}
	return out
}

func cliHUDKVLines(p pickerPalette, pair cliKV, keyWidth, width int) []string {
	if displayWidth(pair.Key) > keyWidth || width-keyWidth-2 < 12 {
		lines := terminalStyledWrap(p.dim(pair.Key), width)
		for _, line := range terminalStyledWrap(pair.Value, maxInt(1, width-2)) {
			lines = append(lines, "  "+line)
		}
		return lines
	}
	values := terminalStyledWrap(pair.Value, maxInt(1, width-keyWidth-2))
	lines := make([]string, len(values))
	for i, value := range values {
		key := ""
		if i == 0 {
			key = p.dim(pair.Key)
		}
		lines[i] = lsCell(key, keyWidth) + "  " + value
	}
	return lines
}
