package inferencegateway

import (
	"context"
	"github.com/madou1217/ai_home/core/usageledger"
)

type geminiToolResultKey struct{}

// WithGeminiExplicitToolResults is supplied only by the validated Gemini wire
// ingress. Canonical name-fallback IDs are not admissible result evidence.
func WithGeminiExplicitToolResults(ctx context.Context, events []usageledger.GatewayToolEvent) context.Context {
	if len(events) == 0 {
		return ctx
	}
	return context.WithValue(ctx, geminiToolResultKey{}, append([]usageledger.GatewayToolEvent(nil), events[:min(len(events), gatewayToolObservationLimit)]...))
}
func geminiExplicitToolResults(ctx context.Context) []usageledger.GatewayToolEvent {
	events, _ := ctx.Value(geminiToolResultKey{}).([]usageledger.GatewayToolEvent)
	return events
}
