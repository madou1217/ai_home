package pluginhost

import (
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"time"
)

func (b *processBridgeController) invokeConnector(ctx context.Context, value any) (json.RawMessage, error) {
	raw, err := json.Marshal(value)
	if err != nil || len(raw) > 64<<10 {
		return nil, brokerError("plugin_host_broker_budget")
	}
	var request struct {
		SchemaVersion int            `json:"schemaVersion"`
		Kind          string         `json:"kind"`
		ConnectorID   string         `json:"connectorId"`
		Action        string         `json:"action"`
		Input         map[string]any `json:"input"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&request) != nil || request.SchemaVersion != 1 || ctx.Err() != nil {
		return nil, brokerError("plugin_host_permission_unsupported")
	}
	switch request.Kind {
	case "describe":
		return json.Marshal(map[string]any{"connector": b.descriptor(), "status": b.status()})
	case "status":
		return json.Marshal(map[string]any{"status": b.status()})
	case "operate":
		if request.ConnectorID != b.connectorID() {
			return nil, brokerError("plugin_host_permission_denied")
		}
	default:
		return nil, brokerError("plugin_host_permission_unsupported")
	}
	if err := b.beginOperation(); err != nil {
		return nil, err
	}
	defer b.endOperation()
	switch request.Action {
	case "start":
		if len(request.Input) != 0 {
			return nil, bridgePolicyError()
		}
		err = b.start(ctx)
	case "stop":
		if len(request.Input) != 0 {
			return nil, bridgePolicyError()
		}
		err = b.stop(ctx)
	case "restart":
		if len(request.Input) != 0 {
			return nil, bridgePolicyError()
		}
		if err = b.stop(ctx); err == nil {
			err = b.start(ctx)
		}
	case "probe":
		err = b.probeOnce(ctx, request.Input)
	case "configure", "autostart-enable", "autostart-disable":
		// Persistence goes through existing authenticated instance CAS, never
		// an in-memory substitute or a plugin-supplied permissions grant.
		return nil, brokerError("plugin_proxy_bridge_canonical_config_required")
	default:
		return nil, brokerError("plugin_host_permission_unsupported")
	}
	if err != nil {
		return nil, err
	}
	message := "原宿主资源操作已确认"
	if request.Action == "probe" {
		message = "实际 SOCKS CONNECT 已应答且原资源已收；不是应用数据、TLS 或整体业务验收"
	}
	return json.Marshal(NetworkConnectorOperationResult{OK: true, Changed: request.Action != "probe", Message: message, Status: b.status()})
}

func (b *processBridgeController) descriptor() NetworkConnector {
	return NetworkConnector{ID: b.connectorID(), Name: "SOCKS → HTTP 代理桥", Transport: "proxy",
		Description: "宿主持有的回环 HTTP/CONNECT 到已授权 SOCKS 上游；不允许插件原生网络或任意文件读取。",
		Operations: []NetworkConnectorOperation{
			{ID: "configure", Label: "配置", InputKind: "custom", Confirmation: "required"},
			{ID: "start", Label: "启动"}, {ID: "stop", Label: "停止"}, {ID: "restart", Label: "重启"},
			{ID: "probe", Label: "SOCKS CONNECT 探测", InputKind: "custom"},
			{ID: "autostart-enable", Label: "随插件恢复启动", Confirmation: "required"},
			{ID: "autostart-disable", Label: "取消随插件恢复启动", Confirmation: "required"},
		},
		Config: NetworkConnectorConfig{SecretFields: []string{"socksUrl"}, Schema: map[string]any{
			"type": "object", "additionalProperties": false,
			"properties": map[string]any{
				"socksUrl":    map[string]any{"type": "string", "title": "已声明 SOCKS 上游", "maxLength": 2048},
				"upstreamRef": map[string]any{"type": "string", "title": "受管上游", "enum": []string{"", "proxy.serve.current"}},
				"listenHost":  map[string]any{"type": "string", "enum": []string{"127.0.0.1", "::1"}},
				"listenPort":  map[string]any{"type": "integer", "minimum": 0, "maximum": 65535},
				"autoStart":   map[string]any{"type": "boolean"},
			},
		}},
		Connectivity: []string{"unknown", "unavailable"},
	}
}

func (b *processBridgeController) status() *NetworkConnectorStatus {
	b.proc.stateMu.Lock()
	config, s, probe := b.admission.config, b.service, b.probe
	b.proc.stateMu.Unlock()
	configured := config.static != nil || config.upstreamRef != ""
	status := &NetworkConnectorStatus{Installed: true, Enabled: b.current(0), Version: b.version, State: "stopped",
		// Connector Autostart denotes an installed OS daemon. The config below
		// is plugin recovery behavior; do not falsely advertise a system service.
		Autostart: false, Message: "宿主桥接服务已停止",
		Configuration: &NetworkConnectorConfiguration{Complete: configured, Values: map[string]string{
			"listenHost": config.listenHost, "listenPort": strconv.Itoa(config.listenPort),
			"autoStart": strconv.FormatBool(config.autoStart), "upstreamRef": config.upstreamRef,
		}},
		Connectivity: &NetworkConnectivity{Mode: "unavailable", Confidence: "unknown", ObservedAt: time.Now().UTC().Format(time.RFC3339)},
	}
	if config.static != nil {
		status.Configuration.ConfiguredFields = []string{"socksUrl"} // Never return any credential value.
	}
	if !configured {
		status.State, status.Message = "unconfigured", "尚未配置已授权的静态或受管上游"
	}
	if s != nil {
		s.mu.Lock()
		phase, address, cancelled, lastError := s.phase, s.address, s.ctx.Err() != nil, s.err
		s.mu.Unlock()
		switch {
		case phase == "stopped" && lastError != nil:
			status.State, status.Message = "error", "原宿主操作失败，资源收取状态与失败原因分开记录"
		case phase == "unknown":
			status.State, status.Message = "unknown", "原资源仍有未确认收尾义务"
		case phase == "listening" && !cancelled && status.Enabled:
			status.Running, status.State, status.Message = true, "listening", "原回环监听存在；上游/应用连通性尚未由此证明"
			status.Interface = &NetworkConnectorInterface{Name: "HTTP CONNECT", Address: address}
			status.Connectivity.Mode = "unknown"
		case phase == "starting" || phase == "stopping" || (cancelled && !s.collected()):
			status.State, status.Message = "unknown", "原监听/连接仍在启动或收取，未声明成功"
		}
	}
	if probe != nil && !probe.collected() {
		status.State, status.Message = "unknown", "原探测仍有未确认收尾义务"
	}
	return status
}

func (b *processBridgeController) probeOnce(ctx context.Context, input map[string]any) error {
	if len(input) > 2 {
		return bridgePolicyError()
	}
	b.proc.stateMu.Lock()
	previous, admission, epoch := b.probe, b.admission, b.proc.brokerEpoch
	b.proc.stateMu.Unlock()
	if previous != nil && !previous.collected() {
		return brokerError("plugin_host_broker_retirement_unknown")
	}
	target := processBridgeTarget{host: "example.com", port: 443}
	if !admission.ceiling.Targets.AllTCP {
		first := admission.ceiling.Targets.Authorities[0]
		target = processBridgeTarget{host: first.Host, port: first.Ports[0]}
	}
	for key, value := range input {
		switch key {
		case "host":
			host, ok := value.(string)
			if !ok {
				return bridgePolicyError()
			}
			target.host = host
		case "port":
			port, ok := processBridgePort(value)
			if !ok || port == 0 {
				return bridgePolicyError()
			}
			target.port = port
		default:
			return bridgePolicyError()
		}
	}
	if !admission.ceiling.AllowsTarget(target.host, target.port) {
		return brokerError("plugin_host_permission_denied")
	}
	a, err := reserveProcessBridgeClient(ctx, nil, &target, admission, func() bool { return b.current(epoch) }, func(*processBridgeClient) { b.proc.reconcileBrokers() })
	if err != nil {
		return err
	}
	b.proc.stateMu.Lock()
	b.probe = a
	b.proc.stateMu.Unlock()
	go a.run()
	select {
	case <-a.done:
		if !a.collected() {
			return brokerError("plugin_host_broker_retirement_unknown")
		}
		a.mu.Lock()
		err = a.err
		a.mu.Unlock()
		return err
	case <-ctx.Done():
		a.stop()
		return brokerError("plugin_host_broker_retirement_unknown")
	}
}

func (b *processBridgeController) connectorID() string {
	instance := b.admission.artifact.instance
	if instance == "default" || instance == b.admission.artifact.plugin {
		return "socks-http-bridge"
	}
	return "socks-http-bridge." + instance
}
