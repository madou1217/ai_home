// Package chatcompat declares the explicit, invocation-local Chat Completions
// compatibility option shared by gateway clients and the HTTP adapter.
package chatcompat

const (
	// ReasoningHeader is used by clients that cannot express reasoning_effort=none.
	// It is not a routing or authentication header.
	ReasoningHeader = "X-Aih-Chat-Reasoning"
	ReasoningEnv    = "AIH_CHAT_REASONING"
	ReasoningNone   = "none"
	// ContinuityHeader selects an isolated, ephemeral signed-thinking replay
	// scope; its value is a cryptographically random 32-character hex token.
	ContinuityHeader = "X-Aih-Chat-Continuity"
	ContinuityEnv    = "AIH_CHAT_CONTINUITY"
	// ContinuityScopeEnv lets a caller retain a randomly generated scope across
	// native session resume. It is not an authentication credential.
	ContinuityScopeEnv = "AIH_CHAT_CONTINUITY_SCOPE"
	// CheckpointHeader declares client-side compaction into plain history.
	CheckpointHeader = "X-Aih-Chat-Continuity-Checkpoint"
	// ModeHeader explicitly selects a compatible unsigned DeepSeek endpoint.
	ModeHeader       = "X-Aih-Chat-Continuity-Mode"
	DeepSeekUnsigned = "deepseek-unsigned"
)
