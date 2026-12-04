package usageledger

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/madou1217/ai_home/core/inference"
)

// GatewayToolEvent describes protocol evidence, never tool execution or billing.
// The identity is scoped by authenticated client, run and client protocol.
// Neither arguments, result bodies, raw call IDs nor tool names are persisted.
type GatewayToolEvent struct {
	Run                        AgentRun
	Protocol                   inference.ClientProtocolID
	CallDigest, IdentityDigest string
	Phase                      int
}

const (
	GatewayToolIssued          = 1
	GatewayToolReturned        = 2
	GatewayToolReportedFailure = 4
)

func gatewayToolProtocol(p inference.ClientProtocolID) bool {
	// Gemini results must be sourced from explicit wire IDs, never name fallback.
	return p == inference.ClientProtocolOpenAIResponses || p == inference.ClientProtocolAnthropicMessages || p == inference.ClientProtocolOpenAIChatCompletions || p == inference.ClientProtocolGeminiGenerateContent
}

func toolDigest(domain, value string) string {
	sum := sha256.Sum256([]byte(domain + "\x00" + value))
	return hex.EncodeToString(sum[:])
}

func NewGatewayToolEvent(run AgentRun, p inference.ClientProtocolID, callID string, identity inference.ToolIdentity, phase int) (GatewayToolEvent, bool) {
	if !run.IsValid() || !gatewayToolProtocol(p) || !nativeToolIDPattern.MatchString(callID) {
		return GatewayToolEvent{}, false
	}
	e := GatewayToolEvent{Run: run, Protocol: p, CallDigest: toolDigest("aih-gateway-tool-call:v1", callID), Phase: phase}
	if phase == GatewayToolIssued || (p == inference.ClientProtocolGeminiGenerateContent && phase == GatewayToolReturned) {
		if !identity.IsValid() {
			return GatewayToolEvent{}, false
		}
		ns, _ := identity.Namespace()
		e.IdentityDigest = toolDigest("aih-gateway-tool-identity:v1", ns+"\x00"+identity.Name())
	}
	return e, e.IsValid()
}

func (e GatewayToolEvent) IsValid() bool {
	if !e.Run.IsValid() || !gatewayToolProtocol(e.Protocol) || !agentScopePattern.MatchString(e.CallDigest) {
		return false
	}
	switch e.Phase {
	case GatewayToolIssued:
		return agentScopePattern.MatchString(e.IdentityDigest)
	case GatewayToolReturned:
		if e.Protocol == inference.ClientProtocolGeminiGenerateContent {
			return agentScopePattern.MatchString(e.IdentityDigest)
		}
		return e.IdentityDigest == ""
	case GatewayToolReportedFailure:
		return e.Protocol != inference.ClientProtocolGeminiGenerateContent && e.IdentityDigest == ""
	default:
		return false
	}
}

// GatewayToolUsage counts only issued IDs observed by the canonical executor.
// A client result is not independent proof of execution; missing is unknown.
type GatewayToolUsage struct {
	ClientScope     string `json:"client_scope"`
	Observed        uint64 `json:"observed"`
	AwaitingResult  uint64 `json:"awaiting_result"`
	Returned        uint64 `json:"returned"`
	ReportedFailure uint64 `json:"reported_failure"`
	Conflicted      uint64 `json:"conflicted"`
}
