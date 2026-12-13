package pluginhost

import (
	"context"
	"encoding/json"
	"time"

	appplugins "github.com/madou1217/ai_home/application/pluginruntime"
	adapterplugins "github.com/madou1217/ai_home/internal/adapters/pluginruntime"
	"github.com/madou1217/ai_home/internal/pluginerr"
)

// Translation uses the existing binary RPC payload so even a large document
// does not compete with the 64 KiB metadata budget. Process plugins retain
// their existing JSON-lines protocol.
type translationTransport interface {
	invokeTranslation(context.Context, int64, string, map[string]any, time.Duration, appplugins.ReverseCall, bool) (json.RawMessage, error)
}

func (r *Runtime) invokeTranslation(ctx context.Context, generation int64, id string, value map[string]any, timeout time.Duration, onCall appplugins.ReverseCall) (raw json.RawMessage, err error) {
	started := time.Now()
	defer func() { r.recordInvocation(id, started, err) }()
	lease := r.acquireForGeneration(generation)
	if lease == nil {
		return nil, pluginerr.New(CodeRuntimeUnavailable, "目标代次未就绪或已卸载")
	}
	defer lease.Release()
	r.mu.Lock()
	host := r.host
	r.mu.Unlock()
	if host == nil || !host.Running() {
		return nil, pluginerr.New(CodeRuntimeUnavailable, "插件宿主未运行")
	}
	if specialized, ok := host.(translationTransport); ok {
		return specialized.invokeTranslation(ctx, generation, id, value, timeout, onCall, lease.Snapshot.ProcessContributions[id])
	}
	if onCall != nil {
		if reverse, ok := host.(HostReverseClient); ok {
			return reverse.InvokeReverse(ctx, generation, id, value, timeout, onCall)
		}
		return nil, pluginerr.New(CodeRuntimeUnavailable, "插件宿主不支持流式翻译")
	}
	return host.Invoke(ctx, generation, id, value, timeout)
}

func translationBindingLive(host HostClient, generation int64, id string, process bool) bool {
	if hybrid, ok := host.(*HybridHost); ok {
		if process {
			return hybrid.translationProcess(generation, id) != nil
		}
		host = hybrid.node
	}
	if node, ok := host.(*Supervisor); ok {
		return node.publishedClient(generation) != nil
	}
	return host != nil && host.Running()
}

// Discovery and execution must see the process belonging to the leased
// generation, not the most recently prepared one or a closed transport.
func (h *HybridHost) translationProcess(generation int64, id string) *processPlugin {
	h.process.mu.Lock()
	defer h.process.mu.Unlock()
	for proc := range h.process.all {
		if proc.generation != generation {
			continue
		}
		for _, c := range mapSlice(proc.spec.Manifest, "contributes") {
			if stringField(c, "id") == id {
				proc.stateMu.Lock()
				defer proc.stateMu.Unlock()
				if !proc.closed {
					return proc
				}
				return nil
			}
		}
	}
	return nil
}

func (h *HybridHost) invokeTranslation(ctx context.Context, generation int64, id string, value map[string]any, timeout time.Duration, onCall appplugins.ReverseCall, isProcess bool) (json.RawMessage, error) {
	if isProcess {
		selected := h.translationProcess(generation, id)
		if selected == nil {
			return nil, pluginerr.New(CodeRuntimeUnavailable, "翻译插件代次未就绪")
		}
		return selected.InvokeReverse(ctx, generation, id, value, timeout, onCall)
	}
	if node, ok := h.node.(translationTransport); ok {
		return node.invokeTranslation(ctx, generation, id, value, timeout, onCall, false)
	}
	return nil, pluginerr.New(CodeRuntimeUnavailable, "Node 翻译插件宿主不可用")
}

func (s *Supervisor) invokeTranslation(ctx context.Context, generation int64, id string, value map[string]any, timeout time.Duration, onCall appplugins.ReverseCall, _ bool) (json.RawMessage, error) {
	cli := s.publishedClient(generation)
	if cli == nil {
		return nil, pluginerr.New(CodeRuntimeUnavailable, "翻译插件代次未就绪")
	}
	payload, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	metadata := map[string]any{"schemaVersion": value["schemaVersion"], "kind": value["kind"], "provider": value["provider"], "stream": value["stream"], "inputEncoding": "json-payload"}
	res, err := cli.CallWith(ctx, "invoke", map[string]any{"generation": generation, "contributionId": id, "value": metadata}, payload, adapterplugins.CallOptions{OnCall: onCall})
	if err != nil {
		return nil, err
	}
	var envelope struct {
		ResultEncoding string `json:"resultEncoding"`
	}
	if json.Unmarshal(res.Value, &envelope) == nil && envelope.ResultEncoding == "json-payload" {
		if !json.Valid(res.Payload) {
			return nil, pluginerr.New("translation_response_invalid", "翻译插件响应无效")
		}
		return json.RawMessage(res.Payload), nil
	}
	return res.Value, nil
}
