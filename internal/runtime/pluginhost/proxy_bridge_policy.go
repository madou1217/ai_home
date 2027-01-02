package pluginhost

import (
	"encoding/json"
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/pluginartifact"
	"github.com/madou1217/ai_home/internal/pluginerr"
)

// Private verified-artifact/consent projection. It is deliberately not an RPC
// DTO, a config field, or a published-generation service admission. No resource
// may be started from this preparation-only object.
type processBridgeAdmission struct {
	artifact processBrokerAdmission
	ceiling  *pluginartifact.ProxyBridgePermission
	config   processBridgeConfiguration
}

type processBridgeConfiguration struct {
	listenHost  string
	listenPort  int
	autoStart   bool
	upstreamRef string
	static      *processBridgeUpstream
}

// All fields, including credentials, stay host-private. Never format or marshal
// this value into plugin RPCs, status, diagnostics or errors.
type processBridgeUpstream struct {
	endpoint           pluginartifact.ProxyBridgeEndpoint
	username, password string
}

func bridgePolicyError() error {
	return pluginerr.New("plugin_proxy_bridge_config_denied", "代理桥接配置不符合已声明的监听或上游范围")
}

func processBridgeDeclared(manifest map[string]any) bool {
	if permissions, ok := manifest["permissions"].(map[string]any); ok {
		_, present := permissions["proxyBridge"]
		return present
	}
	ceiling, err := pluginartifact.DeclaredProxyBridgePermission(manifest)
	return err != nil || ceiling != nil // Invalid/noncanonical input must not skip admission.
}

func prepareProcessBridgeAdmission(spec *PluginSpec, artifact processBrokerAdmission, acceptedFingerprint string) error {
	ceiling, err := pluginartifact.DeclaredProxyBridgePermission(spec.Manifest)
	if err != nil || ceiling == nil {
		return bridgePolicyError()
	}
	if spec.Runtime != "process" || artifact.home == "" || artifact.digest == "" || artifact.digest != spec.Digest ||
		artifact.instance != spec.InstanceID || artifact.plugin != spec.PluginID || artifact.version != spec.Version ||
		artifact.fingerprint == "" || artifact.fingerprint != acceptedFingerprint || artifact.fingerprint != pluginartifact.PermissionFingerprint(spec.Manifest) ||
		!artifact.publisher.Trusted(artifact.home) {
		return pluginerr.New("plugin_host_permission_denied", "proxyBridge 缺少原安装制品与真实确认绑定")
	}
	config, err := processBridgeConfigWithin(spec.Configuration, ceiling)
	if err != nil {
		return err
	}
	spec.bridgeAdmission = &processBridgeAdmission{artifact: artifact, ceiling: ceiling, config: config}
	return nil
}

func processBridgeConfigWithin(values map[string]any, ceiling *pluginartifact.ProxyBridgePermission) (processBridgeConfiguration, error) {
	config := processBridgeConfiguration{listenHost: "127.0.0.1", listenPort: 3128, autoStart: true}
	if len(values) > 6 {
		return config, bridgePolicyError()
	}
	for key, value := range values {
		switch key {
		case "listenHost":
			text, ok := value.(string)
			if !ok {
				return config, bridgePolicyError()
			}
			config.listenHost = text
		case "listenPort":
			n, ok := processBridgePort(value)
			if !ok {
				return config, bridgePolicyError()
			}
			config.listenPort = n
		case "autoStart":
			flag, ok := value.(bool)
			if !ok {
				return config, bridgePolicyError()
			}
			config.autoStart = flag
		case "socksUrl", "upstreamRef", "socksUrlFile":
			text, ok := value.(string)
			if !ok || len(text) > 2048 || text != strings.TrimSpace(text) {
				return config, bridgePolicyError()
			}
			switch key {
			case "upstreamRef":
				config.upstreamRef = text
			case "socksUrl":
				if text != "" {
					upstream, err := parseProcessBridgeUpstream(text)
					if err != nil {
						return config, err
					}
					config.static = &upstream
				}
			case "socksUrlFile":
				if text != "" {
					return config, pluginerr.New("plugin_proxy_bridge_external_file_unavailable", "尚未授权外部上游文件迁移；不能将路径自动转换为受管来源")
				}
			}
		default:
			return config, bridgePolicyError()
		}
	}
	if !ceiling.AllowsListen(config.listenHost, config.listenPort) ||
		(config.static != nil && !ceiling.AllowsUpstream(config.static.endpoint)) ||
		(config.upstreamRef != "" && !ceiling.AllowsManagedRef(config.upstreamRef)) ||
		(config.static != nil && config.upstreamRef != "") {
		return config, bridgePolicyError()
	}
	// Empty upstream is an unconfigured state, NOT a successful start/probe.
	// Keep it representable so the real authenticated configure flow can run.
	return config, nil
}

func parseProcessBridgeUpstream(text string) (processBridgeUpstream, error) {
	var upstream processBridgeUpstream
	if text == "" || len(text) > 2048 || text != strings.TrimSpace(text) || strings.ContainsAny(text, "\r\n\x00") {
		return upstream, bridgePolicyError()
	}
	parsed, err := url.Parse(text)
	if err != nil || parsed.Opaque != "" || parsed.Host == "" || (parsed.Scheme != "socks5h" && parsed.Scheme != "socks5") ||
		(parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || strings.Contains(text, "#") {
		return upstream, bridgePolicyError() // Never expose url.Parse's credential-bearing error.
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil || port < 1 || port > 65535 || strconv.Itoa(port) != parsed.Port() {
		return upstream, bridgePolicyError()
	}
	upstream.endpoint = pluginartifact.ProxyBridgeEndpoint{Scheme: parsed.Scheme, Host: parsed.Hostname(), Port: port}
	if parsed.User != nil {
		upstream.username = parsed.User.Username()
		upstream.password, _ = parsed.User.Password()
		if len(upstream.username) < 1 || len(upstream.username) > 255 || len(upstream.password) < 1 || len(upstream.password) > 255 ||
			strings.ContainsAny(upstream.username+upstream.password, "\r\n\x00") {
			return processBridgeUpstream{}, bridgePolicyError() // Never silently truncate authentication bytes.
		}
	}
	return upstream, nil
}

func processBridgePort(value any) (int, bool) {
	var n float64
	switch v := value.(type) {
	case float64:
		n = v
	case int:
		n = float64(v)
	case json.Number:
		var err error
		n, err = v.Float64()
		if err != nil {
			return 0, false
		}
	default:
		return 0, false
	}
	if math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n > 65535 || math.Trunc(n) != n {
		return 0, false
	}
	return int(n), true
}
