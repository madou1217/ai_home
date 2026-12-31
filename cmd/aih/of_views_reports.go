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
	h.KVGrid(pairs)
	if len(notes) > 0 {
		h.Section("详情", "")
		for _, note := range notes {
			for _, line := range strings.Split(note, "\n") {
				h.Row(line)
			}
		}
	}
	h.WriteTo(runtime.stdout)
	return true
}
