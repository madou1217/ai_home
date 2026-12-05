package geminiapi

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/madou1217/ai_home/application/inferencegateway"
	"github.com/madou1217/ai_home/core/inference"
	"github.com/madou1217/ai_home/core/usageledger"
)

// Called only after BindWithModel succeeds, including its result-only model-role validation.
func withExplicitToolResults(ctx context.Context, body []byte) context.Context {
	run := inferencegateway.AgentRunFromContext(ctx)
	if !run.IsValid() {
		return ctx
	}
	var root struct {
		Contents []struct {
			Role  string `json:"role"`
			Parts []struct {
				FunctionResponse *struct {
					ID   string `json:"id"`
					Name string `json:"name"`
				} `json:"functionResponse"`
			} `json:"parts"`
		} `json:"contents"`
	}
	if json.Unmarshal(body, &root) != nil {
		return ctx
	}
	events := make([]usageledger.GatewayToolEvent, 0)
	seen := make(map[usageledger.GatewayToolEvent]bool)
	for i := len(root.Contents) - 1; i >= 0 && len(events) < 256; i-- {
		content := root.Contents[i]
		role := strings.ToLower(strings.TrimSpace(content.Role))
		if role != "" && role != "user" && role != "function" && role != "model" {
			continue
		}
		for _, part := range content.Parts {
			r := part.FunctionResponse
			if r == nil || strings.TrimSpace(r.ID) == "" {
				continue
			}
			identity, err := inference.NewToolIdentity(strings.TrimSpace(r.Name))
			if err != nil {
				continue
			}
			event, ok := usageledger.NewGatewayToolEvent(run, inference.ClientProtocolGeminiGenerateContent, strings.TrimSpace(r.ID), identity, usageledger.GatewayToolReturned)
			if ok && !seen[event] {
				seen[event] = true
				events = append(events, event)
			}
			if len(events) == 256 {
				break
			}
		}
	}
	return inferencegateway.WithGeminiExplicitToolResults(ctx, events)
}
