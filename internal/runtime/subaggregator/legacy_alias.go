package subaggregator

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

// LegacyEndpointID is the historical endpoint-derived node ID. Keep only
// opaque IDs for old allowlists, never old addresses or credentials.
func LegacyEndpointID(protocol, server string, port int) string {
	protocol = strings.ToLower(strings.TrimSpace(protocol))
	server = strings.ToLower(strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(server), "["), "]"), "."))
	if protocol == "" || server == "" || port < 1 || port > 65535 {
		return ""
	}
	raw, _ := json.Marshal(struct {
		Protocol string `json:"protocol"`
		Server   string `json:"server"`
		Port     int    `json:"port"`
	}{protocol, server, port})
	sum := sha256.Sum256(raw)
	return "node_" + hex.EncodeToString(sum[:12])
}

func endpointID(n ProxyNode) string {
	port, _ := n.Int("port")
	return LegacyEndpointID(n.Str("protocol"), n.Str("server"), port)
}

// Never trust aliases supplied by the newly downloaded source.
func preserveLegacyNodeAliases(node, old ProxyNode) {
	delete(node, "legacyNodeIds")
	if old == nil || node.Str("id") == "" || node.Str("id") != old.Str("id") {
		return
	}
	current := endpointID(node)
	seen := map[string]bool{current: true}
	var aliases []string
	add := func(id string) {
		if len(aliases) >= 16 || seen[id] || len(id) != 29 || !strings.HasPrefix(id, "node_") {
			return
		}
		if _, err := hex.DecodeString(id[5:]); err != nil {
			return
		}
		aliases = append(aliases, id)
		seen[id] = true
	}
	add(endpointID(old))
	switch values := old["legacyNodeIds"].(type) {
	case []any:
		for _, v := range values {
			if id, ok := v.(string); ok {
				add(id)
			}
		}
	case []string:
		for _, v := range values {
			add(v)
		}
	}
	if len(aliases) > 0 {
		node["legacyNodeIds"] = aliases
	}
}
