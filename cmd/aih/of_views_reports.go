package main

import "strings"

// renderOperationHUD is the static report boundary for operational commands.
// Callers retain ownership of JSON, plain-text compatibility and exit semantics.
func renderOperationHUD(runtime commandRuntime, title, meta string, pairs []cliKV, notes []string) bool {
	h, ok := newCLIHUD(runtime, title, meta)
	if !ok {
		return false
	}
	h.Section("结果", "")
	h.ReportFields(pairs)
	if len(notes) > 0 {
		h.Section("详情", "")
		for _, note := range notes {
			h.ReportText(note)
		}
	}
	h.WriteTo(runtime.stdout)
	return true
}

// ReportText wraps plain report details without dropping paths, reasons or IDs.
func (h *cliHUD) ReportText(text string) {
	for _, line := range strings.Split(text, "\n") {
		for _, wrapped := range ofWrap(line, h.inner) {
			h.Row(wrapped)
		}
	}
}

// ReportFields keeps long IDs and paths intact even on narrow terminals.
func (h *cliHUD) ReportFields(pairs []cliKV) {
	keyWidth := 10
	for _, pair := range pairs {
		if width := displayWidth(pair.Key); width > keyWidth && width <= 18 {
			keyWidth = width
		}
	}
	for _, pair := range pairs {
		label := ofPad(pair.Key, keyWidth) + "  "
		lines := ofWrap(pair.Value, maxInt(8, h.inner-keyWidth-2))
		if len(lines) == 0 {
			lines = []string{""}
		}
		for index, line := range lines {
			if index == 0 {
				h.Row(ofDimText(h.p, label) + line)
			} else {
				h.Row(strings.Repeat(" ", keyWidth+2) + line)
			}
		}
	}
}
