package main

import "fmt"

func renderCodexTakeoverHUD(runtime commandRuntime, thread, state string, holders []int) bool {
	notes := make([]string, 0, len(holders))
	for _, pid := range holders {
		notes = append(notes, fmt.Sprintf("pid=%d %s", pid, processSummary(pid)))
	}
	return renderOperationHUD(runtime, "Codex 会话接管", state, []cliKV{{"Thread", thread}, {"状态", state}, {"持有者", fmt.Sprint(len(holders))}}, notes)
}
