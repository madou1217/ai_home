package codexwire

import (
	"context"
	"encoding/json"
	"time"

	"github.com/madou1217/ai_home/application/inferencegateway"
	"github.com/madou1217/ai_home/core/inference"
	"github.com/madou1217/ai_home/core/usageledger"
)

const toolEvidenceLimit = 256

// ToolEvidence is a bounded per-request/turn identity-only observation batch.
// It is owned by one goroutine. The existing store deduplicates across transports.
type ToolEvidence struct {
	run    usageledger.AgentRun
	sink   inferencegateway.GatewayToolObserver
	events []usageledger.GatewayToolEvent
	seen   map[usageledger.GatewayToolEvent]struct{}
}

func NewToolEvidence(ctx context.Context, sink inferencegateway.GatewayToolObserver) *ToolEvidence {
	run := inferencegateway.AgentRunFromContext(ctx)
	if sink == nil || !run.IsValid() {
		return nil
	}
	return &ToolEvidence{run: run, sink: sink, seen: make(map[usageledger.GatewayToolEvent]struct{})}
}

type toolWireItem struct {
	Type      string `json:"type"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Status    string `json:"status"`
}

func (e *ToolEvidence) add(item toolWireItem, phase int) {
	if e == nil || len(e.events) >= toolEvidenceLimit {
		return
	}
	var identity inference.ToolIdentity
	if phase == usageledger.GatewayToolIssued {
		if item.Type != "function_call" && item.Type != "custom_tool_call" {
			return
		}
		if item.Status != "" && item.Status != "completed" {
			return
		}
		var err error
		if item.Namespace != "" {
			identity, err = inference.NewNamespacedToolIdentity(item.Namespace, item.Name)
		} else {
			identity, err = inference.NewToolIdentity(item.Name)
		}
		if err != nil {
			return
		}
	} else if item.Type != "function_call_output" && item.Type != "custom_tool_call_output" {
		return
	}
	event, ok := usageledger.NewGatewayToolEvent(e.run, inference.ClientProtocolOpenAIResponses, item.CallID, identity, phase)
	if !ok {
		return
	}
	if _, ok = e.seen[event]; ok {
		return
	}
	e.seen[event] = struct{}{}
	e.events = append(e.events, event)
}

// ObserveRequest records only results, never assistant calls replayed in history.
func (e *ToolEvidence) ObserveRequest(payload []byte) {
	if e == nil || int64(len(payload)) > MaxRequestBytes {
		return
	}
	var root struct {
		Generate *bool           `json:"generate"`
		Input    json.RawMessage `json:"input"`
	}
	if json.Unmarshal(payload, &root) != nil || (root.Generate != nil && !*root.Generate) {
		return
	}
	var items []toolWireItem
	if json.Unmarshal(root.Input, &items) != nil {
		return
	}
	for i := len(items) - 1; i >= 0 && len(e.events) < toolEvidenceLimit; i-- {
		e.add(items[i], usageledger.GatewayToolReturned)
	}
}

// ObserveEvent recognizes complete output items and completed response snapshots.
// Error and incomplete terminal frames never imply tool failure.
func (e *ToolEvidence) ObserveEvent(payload []byte) {
	if e == nil || int64(len(payload)) > MaxRequestBytes || len(e.events) >= toolEvidenceLimit {
		return
	}
	var frame struct {
		Type     string       `json:"type"`
		Item     toolWireItem `json:"item"`
		Response struct {
			Status string         `json:"status"`
			Output []toolWireItem `json:"output"`
		} `json:"response"`
	}
	if json.Unmarshal(payload, &frame) != nil {
		return
	}
	switch frame.Type {
	case "response.output_item.done":
		e.add(frame.Item, usageledger.GatewayToolIssued)
	case "response.completed":
		if frame.Response.Status != "" && frame.Response.Status != "completed" {
			return
		}
		for _, item := range frame.Response.Output {
			e.add(item, usageledger.GatewayToolIssued)
		}
	}
}
func (e *ToolEvidence) ObserveResponse(payload []byte) {
	if e == nil || int64(len(payload)) > MaxRequestBytes {
		return
	}
	var response struct {
		Status string         `json:"status"`
		Output []toolWireItem `json:"output"`
	}
	if json.Unmarshal(payload, &response) != nil || response.Status != "completed" {
		return
	}
	for _, item := range response.Output {
		e.add(item, usageledger.GatewayToolIssued)
	}
}

// Flush is best effort, bounded, and never changes transport outcomes.
func (e *ToolEvidence) Flush(ctx context.Context) {
	if e == nil || len(e.events) == 0 {
		return
	}
	bounded, cancel := context.WithTimeout(context.WithoutCancel(ctx), 200*time.Millisecond)
	defer cancel()
	_ = e.sink.RecordGatewayToolEvents(bounded, e.events)
	e.events = e.events[:0]
	clear(e.seen)
}
