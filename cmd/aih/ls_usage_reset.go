package main

import (
	"fmt"
	"strings"
	"time"

	agyusage "github.com/madou1217/ai_home/internal/adapters/agy/usage"
)

// Use persisted quota observations only. Missing reset timestamps produce no
// row, and an elapsed timestamp is not proof that fresh quota arrived.
func lsResetRows(p pickerPalette, a *lsAccount, width int, now time.Time) []string {
	if a.APIKeyMode || !a.Configured {
		return nil
	}
	doc := parseLSUsageDocument(a.Account.Snapshot)
	type reset struct {
		label string
		at    int64
	}
	items := []reset{}
	seen := map[string]bool{}
	add := func(label string, at int64) {
		if at <= 0 {
			return
		}
		label = lsCleanLine(label)
		key := fmt.Sprintf("%s:%d", label, at)
		if !seen[key] {
			seen[key] = true
			items = append(items, reset{label, at})
		}
	}
	for _, group := range doc.QuotaGroups {
		for _, bucket := range group.Buckets {
			add(group.Key+" "+humanizeLSWindow(bucket.Window, 0), lsResetAtMS(bucket.ResetAtMS))
		}
	}
	if a.Account.Provider == "agy" && len(items) == 0 && a.Account.Snapshot != nil {
		for _, observation := range agyusage.BuildQuotaObservations(a.Account.Snapshot.Payload, a.Account.Snapshot.CapturedAtMS) {
			label := strings.TrimPrefix(observation.QuotaKey, "rate_limit:")
			if strings.HasPrefix(label, "gemini_") {
				label = "Gemini"
			} else if strings.HasPrefix(label, "claude_gpt_") {
				label = "Claude & GPT"
			} else {
				continue
			}
			window := "5h"
			if observation.WindowMinutes > 360 {
				window = "week"
			}
			add(label+" "+window, observation.ExpectedResetAtMS)
		}
	}
	if len(items) == 0 {
		for _, entry := range a.Account.Usage {
			if entry.ResetAtMS > 0 {
				add(humanizeLSWindow("", int(entry.WindowSeconds/60)), entry.ResetAtMS)
			}
		}
	}
	if len(items) == 0 {
		for _, entry := range doc.Entries {
			add(humanizeLSWindow(entry.Window, entry.WindowMinutes), lsResetAtMS(entry.ResetAtMS))
		}
	}
	if len(items) == 0 {
		return nil
	}
	rows := make([]string, 0, len(items))
	for _, item := range items {
		indent := "        "
		if width < 70 {
			indent = "  "
		}
		text := quotaResetText(item.label, time.UnixMilli(item.at), now)
		for _, line := range terminalWrap(text, maxInt(1, width-ofSize(indent))) {
			rows = append(rows, indent+ofDimText(p, line))
		}
	}
	return rows
}
