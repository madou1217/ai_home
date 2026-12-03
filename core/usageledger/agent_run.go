package usageledger

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
)

const AgentRunHeader = "X-AIH-Agent-Run-Id"

var agentRunPattern = regexp.MustCompile(`^ar_[0-9a-f]{32}$`)
var agentScopePattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// AgentRun is an advisory correlation, not an authorization or routing key.
// A client-supplied ID is scoped to the authenticated client identity.
type AgentRun struct {
	ID    string
	Scope string
}

func ValidAgentRunID(id string) bool { return agentRunPattern.MatchString(id) }
func NewAgentRun(id, clientID string) AgentRun {
	if !ValidAgentRunID(id) || clientID == "" {
		return AgentRun{}
	}
	digest := sha256.Sum256([]byte("aih-agent-run-client:v1\x00" + clientID))
	return AgentRun{ID: id, Scope: hex.EncodeToString(digest[:])}
}
func (r AgentRun) IsValid() bool {
	return ValidAgentRunID(r.ID) && agentScopePattern.MatchString(r.Scope)
}
func (r AgentRun) IsZero() bool { return r.ID == "" && r.Scope == "" }

// AgentRunStats aggregates existing successful usage facts, never estimates
// attempts, failed calls, tool calls or invoices.
type AgentRunStats struct {
	RunID                 string `json:"run_id"`
	ClientScope           string `json:"client_scope"`
	Calls                 uint64 `json:"recorded_calls"`
	InputTokens           uint64 `json:"input_tokens"`
	OutputTokens          uint64 `json:"output_tokens"`
	CacheReadInputTokens  uint64 `json:"cache_read_input_tokens"`
	CacheWriteInputTokens uint64 `json:"cache_write_input_tokens"`
	ReasoningOutputTokens uint64 `json:"reasoning_output_tokens"`
	TotalTokens           uint64 `json:"total_tokens"`
	FirstAtMS             int64  `json:"first_at_ms"`
	LastAtMS              int64  `json:"last_at_ms"`
	AccountCount          uint64 `json:"account_count"`
}
