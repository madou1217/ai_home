package pluginhost

import (
	"context"
	"encoding/json"
	"time"
	"unicode/utf8"

	adapterplugins "github.com/madou1217/ai_home/internal/adapters/pluginruntime"
	"github.com/madou1217/ai_home/internal/pluginerr"
)

// invokeView uses the pinned generation's backend. Process plugins keep their
// JSON-lines protocol; only the Node RPC needs a separate JSON payload.
func invokeView(ctx context.Context, host HostClient, generation int64, id string, value any, timeout time.Duration) (json.RawMessage, error) {
	if generation <= 0 {
		return nil, pluginerr.New(CodeGenerationInvalid, "插件代次无效")
	}
	if hybrid, ok := host.(*HybridHost); ok {
		backend, err := hybrid.backend(generation, id)
		if err != nil {
			return nil, err
		}
		host = backend
	}
	if host == nil {
		return nil, pluginerr.New(CodeRuntimeUnavailable, "插件宿主未连接")
	}
	node, ok := host.(*Supervisor)
	if !ok {
		return host.Invoke(ctx, generation, id, value, timeout)
	}

	payload, err := json.Marshal(value)
	var header struct {
		SchemaVersion int    `json:"schemaVersion"`
		Kind          string `json:"kind"`
	}
	if err != nil || len(payload) > maxViewCall || json.Unmarshal(payload, &header) != nil ||
		header.SchemaVersion != 1 || (header.Kind != "describe" && header.Kind != "call") {
		return nil, invalidViewCall()
	}

	// Discovery runs after Prepare but before Activate. An action, in contrast,
	// must never be sent to a replacement connection for an old lease.
	var cli *adapterplugins.Client
	if header.Kind == "describe" {
		cli, err = node.requireClient()
		if err != nil {
			return nil, err
		}
	} else {
		cli = node.publishedClient(generation)
		if cli == nil {
			return nil, pluginerr.New(CodeRuntimeUnavailable, "插件界面代次未就绪")
		}
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	metadata := map[string]any{"schemaVersion": header.SchemaVersion, "kind": header.Kind, "inputEncoding": "json-payload"}
	res, err := cli.Call(ctx, "invoke", map[string]any{
		"generation": generation, "contributionId": id, "value": metadata,
	}, payload)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		ResultEncoding string `json:"resultEncoding"`
	}
	if json.Unmarshal(res.Value, &envelope) != nil || envelope.ResultEncoding != "json-payload" ||
		len(res.Payload) > maxViewCall || !utf8.Valid(res.Payload) || !json.Valid(res.Payload) {
		return nil, pluginerr.New("plugin_ui_response_invalid", "插件返回的数据无效或过大")
	}
	return json.RawMessage(res.Payload), nil
}
