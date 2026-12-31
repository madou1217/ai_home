package pluginhost

import (
	"bytes"
	"encoding/json"
	"io"
	"time"

	"github.com/madou1217/ai_home/internal/pluginerr"
)

const processBridgeManagedEntryLimit = 16 << 10

func managedBridgeEntryError() error {
	return pluginerr.New("plugin_proxy_bridge_managed_entry_invalid", "受管代理入口不可用或格式不符合本机回环来源约束")
}

// Decode ONLY already bounded bytes read by a future host-owned resolver from
// the fixed host-selected entry. This is not that resolver: it does not open a
// path, start a service, attest PID liveness, or prove socket/wait collection.
// No arbitrary socksUrlFile input is accepted or mapped to this source.
func decodeProcessBridgeManagedEntry(raw []byte, admission *processBridgeAdmission) (processBridgeUpstream, error) {
	var zero processBridgeUpstream
	if admission == nil || !admission.ceiling.AllowsManagedRef("proxy.serve.current") || len(raw) == 0 || len(raw) > processBridgeManagedEntryLimit {
		return zero, managedBridgeEntryError()
	}
	var entry struct {
		Version   int    `json:"version"`
		PID       int    `json:"pid"`
		Name      string `json:"name"`
		HTTPURL   string `json:"httpUrl"`
		SOCKS5URL string `json:"socks5Url"`
		UpdatedAt string `json:"updatedAt"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&entry) != nil || entry.Version != 1 || entry.PID <= 1 || len(entry.Name) > 1024 {
		return zero, managedBridgeEntryError()
	}
	var trailing any
	if decoder.Decode(&trailing) != io.EOF {
		return zero, managedBridgeEntryError()
	}
	if _, err := time.Parse(time.RFC3339Nano, entry.UpdatedAt); err != nil {
		return zero, managedBridgeEntryError()
	}
	upstream, err := parseProcessBridgeUpstream(entry.SOCKS5URL)
	if err != nil || (upstream.endpoint.Host != "127.0.0.1" && upstream.endpoint.Host != "::1") {
		return zero, managedBridgeEntryError()
	}
	// The actual proxyingress producer emits socks5://. The logical bridge ref
	// deliberately uses SOCKS domain requests, preserving existing remote-DNS
	// business. It does NOT grant local target DNS just because of that URL.
	upstream.endpoint.Scheme = "socks5h"
	return upstream, nil
}
