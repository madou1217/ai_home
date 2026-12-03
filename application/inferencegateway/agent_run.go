package inferencegateway

import (
	"context"

	"github.com/madou1217/ai_home/core/usageledger"
)

type agentRunContextKey struct{}

// WithAgentRun carries accounting-only metadata across routing and retries.
func WithAgentRun(ctx context.Context, run usageledger.AgentRun) context.Context {
	if ctx == nil || !run.IsValid() {
		return ctx
	}
	return context.WithValue(ctx, agentRunContextKey{}, run)
}

func AgentRunFromContext(ctx context.Context) usageledger.AgentRun {
	if ctx == nil {
		return usageledger.AgentRun{}
	}
	run, _ := ctx.Value(agentRunContextKey{}).(usageledger.AgentRun)
	return run
}
