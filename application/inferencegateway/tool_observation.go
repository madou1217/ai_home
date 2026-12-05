package inferencegateway

import (
	"context"
	"time"

	"github.com/madou1217/ai_home/core/inference"
	"github.com/madou1217/ai_home/core/usageledger"
)

const gatewayToolObservationLimit = 256

type GatewayToolObserver interface {
	RecordGatewayToolEvents(context.Context, []usageledger.GatewayToolEvent) error
}

type toolObservationExecutor struct {
	next     Executor
	observer GatewayToolObserver
}

// ObserveGatewayTools wraps only the canonical executor. Observation failures
// cannot affect routing, response delivery, retry or usage settlement.
func ObserveGatewayTools(next Executor, observer GatewayToolObserver) Executor {
	if next == nil || observer == nil {
		return next
	}
	return &toolObservationExecutor{next, observer}
}

func (x *toolObservationExecutor) persist(ctx context.Context, events []usageledger.GatewayToolEvent) {
	if len(events) == 0 {
		return
	}
	bounded, cancel := context.WithTimeout(context.WithoutCancel(ctx), 200*time.Millisecond)
	defer cancel()
	_ = x.observer.RecordGatewayToolEvents(bounded, events)
}

func (x *toolObservationExecutor) Execute(ctx context.Context, req inference.Request, emit EventSink) error {
	run := AgentRunFromContext(ctx)
	protocol := req.ClientProtocol()
	if !run.IsValid() || emit == nil {
		return x.next.Execute(ctx, req, emit)
	}
	// Replayed assistant calls in input are not new output observations.
	// Record result references before execution; unmatched IDs cannot create rows.
	results := make([]usageledger.GatewayToolEvent, 0)
	seen := make(map[usageledger.GatewayToolEvent]struct{})
	collect := func(e usageledger.GatewayToolEvent, ok bool) {
		if !ok || len(results) >= gatewayToolObservationLimit {
			return
		}
		if _, exists := seen[e]; exists {
			return
		}
		seen[e] = struct{}{}
		results = append(results, e)
	}
	if protocol == inference.ClientProtocolGeminiGenerateContent {
		for _, event := range geminiExplicitToolResults(ctx) {
			collect(event, event.Run == run && event.Protocol == protocol && event.Phase == usageledger.GatewayToolReturned && event.IsValid())
		}
	} else {
		messages := req.Messages()
		for i := len(messages) - 1; i >= 0; i-- {
			message := messages[i]
			if message.Role() != inference.RoleUser {
				continue
			}
			for _, content := range message.Contents() {
				if len(results) >= gatewayToolObservationLimit {
					break
				}
				result, ok := content.(inference.ToolResultContent)
				if !ok {
					continue
				}
				phase := usageledger.GatewayToolReturned
				if result.IsError() {
					phase = usageledger.GatewayToolReportedFailure
				}
				collect(usageledger.NewGatewayToolEvent(run, protocol, result.CallID(), inference.ToolIdentity{}, phase))
			}
			if len(results) >= gatewayToolObservationLimit {
				break
			}
		}
	}
	x.persist(ctx, results)
	results = results[:0]
	clear(seen)
	// A completed tool-call event is model output evidence, not tool execution.
	// Only accept events handed successfully to the downstream sink.
	err := x.next.Execute(ctx, req, func(event inference.StreamEvent) error {
		// Flush accepted call evidence before the terminal event can make a
		// follow-up request visible. A failed observation remains non-fatal.
		if event != nil && (event.Kind() == inference.EventResponseCompleted || event.Kind() == inference.EventResponseFailed) {
			x.persist(ctx, results)
			results = results[:0]
			clear(seen)
		}
		if err := emit(event); err != nil {
			return err
		}
		if call, ok := event.(inference.ToolCallCompletedEvent); ok {
			identity := call.Identity()
			if protocol == inference.ClientProtocolGeminiGenerateContent {
				// Gemini renderer exposes the local function name, not namespace.
				// The ID is explicitly emitted to the client by that renderer.
				identity, _ = inference.NewToolIdentity(call.Name())
			}
			collect(usageledger.NewGatewayToolEvent(run, protocol, call.CallID(), identity, usageledger.GatewayToolIssued))
		}
		return nil
	})
	x.persist(ctx, results)
	return err
}
