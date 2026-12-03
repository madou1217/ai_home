package inferenceapi

import (
	"context"
	"net/http"

	"github.com/madou1217/ai_home/application/inferencegateway"
	"github.com/madou1217/ai_home/core/clientkeys"
	"github.com/madou1217/ai_home/core/usageledger"
)

// ContextWithAgentRun ignores malformed and unauthenticated correlation headers.
// The authenticated identity, not a supplied client ID, scopes the label.
func ContextWithAgentRun(ctx context.Context, headers http.Header) context.Context {
	if ctx == nil {
		return ctx
	}
	identity, ok := clientkeys.IdentityFromContext(ctx)
	if !ok {
		return ctx
	}
	values := headers.Values(usageledger.AgentRunHeader)
	if len(values) != 1 {
		return ctx
	}
	run := usageledger.NewAgentRun(values[0], identity.KeyID)
	if !run.IsValid() {
		return ctx
	}
	return inferencegateway.WithAgentRun(ctx, run)
}
