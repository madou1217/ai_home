package accountrouting

import (
	"context"
	"encoding/json"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/inference"
	"strings"
)

type relayEffortContextKey struct{}
type RelayEffortPolicySource interface {
	RelayEffortAllowed(accountcore.AccountRef, runtimecore.ModelID, inference.ReasoningEffort) bool
}

// WithRelayEffort preserves the original request intent across account retries.
func WithRelayEffort(ctx context.Context, effort inference.ReasoningEffort) context.Context {
	return context.WithValue(ctx, relayEffortContextKey{}, effort)
}
func RelayEffort(ctx context.Context) inference.ReasoningEffort {
	if ctx == nil {
		return ""
	}
	value, _ := ctx.Value(relayEffortContextKey{}).(inference.ReasoningEffort)
	return value
}

// WithRelayPayloadEffort recognizes explicit reasoning effort in Responses,
// Chat Completions and Anthropic Messages without rewriting the payload.
func WithRelayPayloadEffort(ctx context.Context, payload []byte) context.Context {
	if RelayEffort(ctx) != "" {
		return ctx
	}
	var body struct {
		Reasoning struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
		ReasoningEffort string `json:"reasoning_effort"`
		OutputConfig    struct {
			Effort string `json:"effort"`
		} `json:"output_config"`
	}
	if json.Unmarshal(payload, &body) != nil {
		return ctx
	}
	for _, value := range []string{body.Reasoning.Effort, body.ReasoningEffort, body.OutputConfig.Effort} {
		if value = strings.TrimSpace(value); value != "" {
			return WithRelayEffort(ctx, inference.ReasoningEffort(value))
		}
	}
	return ctx
}

// RelayEffortAllowed exposes the same admission gate to connection reuse and native relay pins.
func (r *Recruiter) RelayEffortAllowed(ref accountcore.AccountRef, model runtimecore.ModelID, effort inference.ReasoningEffort) bool {
	if r == nil {
		return false
	}
	if policy, ok := r.candidates.(RelayEffortPolicySource); ok {
		return policy.RelayEffortAllowed(ref, model, effort)
	}
	return true
}
