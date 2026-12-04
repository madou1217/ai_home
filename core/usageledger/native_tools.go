package usageledger

import "regexp"

var nativeToolIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,240}$`)
var nativeToolNamePattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)

// NativeToolEvent is identity-only hook evidence. It contains no tool
// arguments, command, response, or inferred execution outcome.
type NativeToolEvent struct {
	RunID, Provider, AccountRef, SessionID, TaskID, CallID, Name, Event string
}

func (e NativeToolEvent) Phase() int {
	if !ValidAgentRunID(e.RunID) || !ValidNativeSession(e.Provider, e.SessionID) || !ValidNativeSession(e.Provider, e.TaskID) ||
		!nativeToolIDPattern.MatchString(e.CallID) || !nativeToolNamePattern.MatchString(e.Name) {
		return 0
	}
	switch e.Event {
	case "PreToolUse":
		return 1
	case "PostToolUse":
		return 2
	case "PostToolUseFailure":
		return 4
	default:
		return 0
	}
}

// NativeToolUsage counts distinct observed call IDs, not hook deliveries,
// model requests or successful executions. Missing observations are unknown.
type NativeToolUsage struct {
	Observed   uint64 `json:"observed"`
	PreOnly    uint64 `json:"pre_only"`
	Returned   uint64 `json:"returned"`
	Failed     uint64 `json:"failed"`
	Conflicted uint64 `json:"conflicted"`
}
