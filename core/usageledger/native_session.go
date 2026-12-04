package usageledger

import "regexp"

var nativeSessionPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[47][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// NativeSession identifies an existing vendor session, not a launch or a
// gateway run. A resumed session can span launches and transport modes.
func ValidNativeSession(provider, id string) bool {
	return (provider == "codex" || provider == "claude") && nativeSessionPattern.MatchString(id)
}

// NativeSessionUsage is a view of scanner observations, not new ledger facts.
// Input/output include the cache/reasoning subsets. Total preserves the
// scanner's reported total even if a vendor reports inconsistent counters.
type NativeSessionUsage struct {
	Model                    string `json:"model"`
	Observations             uint64 `json:"observations"`
	InputTokens              uint64 `json:"input_tokens"`
	OutputTokens             uint64 `json:"output_tokens"`
	CacheReadInputTokens     uint64 `json:"cache_read_input_tokens"`
	CacheWriteInputTokens    uint64 `json:"cache_write_input_tokens"`
	ReasoningOutputTokens    uint64 `json:"reasoning_output_tokens"`
	TotalTokens              uint64 `json:"total_tokens"`
	FirstAtMS                int64  `json:"first_at_ms"`
	LastAtMS                 int64  `json:"last_at_ms"`
	AccountCount             uint64 `json:"account_count"`
	UnattributedObservations uint64 `json:"unattributed_observations"`
}

// NativeRunTurnUsage includes uniquely claimed, explicitly evidenced native
// observations. The counters describe Codex turns or Claude prompts, depending
// on the source field. A match may cover only part of a prompt or launch.
type NativeRunTurnUsage struct {
	ClaimedTurns    uint64               `json:"claimed_turns"`
	ConflictedTurns uint64               `json:"conflicted_turns"`
	AmbiguousTurns  uint64               `json:"ambiguous_turns"`
	ObservedTurns   uint64               `json:"observed_turns"`
	Models          []NativeSessionUsage `json:"models"`
	Tools           *NativeToolUsage     `json:"tools,omitempty"`
}
