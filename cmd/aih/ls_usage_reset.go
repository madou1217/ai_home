package main

import (
	"fmt"
	"strings"
	"time"

	agyusage "github.com/madou1217/ai_home/internal/adapters/agy/usage"
)

// Use the same persisted quota observations as the account view. Missing or
// elapsed reset timestamps are explicit; the UI never manufactures a reset.
func lsResetRows(p pickerPalette, a *lsAccount, width int, now time.Time) []string {
	if a.APIKeyMode || !a.Configured {
		return nil
	}
	doc := parseLSUsageDocument(a.Account.Snapshot)
	type reset struct {
		label    string
		at       int64
		relative string
	}
	items := []reset{}
	seen := map[string]bool{}
	add := func(label string, at int64, relative string) {
		label = lsCleanLine(label)
		key := fmt.Sprintf("%s:%d:%s", label, at, relative)
		if !seen[key] {
			seen[key] = true
			items = append(items, reset{label, at, relative})
		}
	}
	for _, group := range doc.QuotaGroups {
		for _, bucket := range group.Buckets {
			add(group.Key+" "+bucket.Window, lsResetAtMS(bucket.ResetAtMS), "")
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
			add(label+" "+window, observation.ExpectedResetAtMS, "")
		}
	}
	if len(items) == 0 {
		for _, entry := range a.Account.Usage {
			if entry.WindowSeconds > 0 || entry.ResetAtMS > 0 {
				add(humanizeLSWindow(entry.Bucket, int(entry.WindowSeconds/60)), entry.ResetAtMS, "")
			}
		}
	}
	if len(items) == 0 {
		for _, entry := range doc.Entries {
			if entry.ResetAtMS != nil || entry.ResetIn != "" {
				add(entry.Window, lsResetAtMS(entry.ResetAtMS), entry.ResetIn)
			}
		}
	}
	if len(items) == 0 {
		return []string{ofDimText(p, "        重置时间：上游未提供")}
	}
	rows := make([]string, 0, len(items))
	for _, item := range items {
		when := "上游未提供"
		switch {
		case item.at > 0:
			at := time.UnixMilli(item.at).In(now.Location())
			when = at.Format("01-02 15:04 MST")
			if at.After(now) {
				when += " · " + usageUntil(at, now)
			} else {
				when += " · 已到时间，待同步"
			}
		case item.relative != "":
			when = item.relative + "（快照值）"
		}
		indent := "        "
		if width < 70 {
			indent = "  "
		}
		text := "↻ " + item.label + "  " + when
		for _, line := range terminalWrap(text, maxInt(1, width-ofSize(indent))) {
			rows = append(rows, indent+ofDimText(p, line))
		}
	}
	return rows
}
