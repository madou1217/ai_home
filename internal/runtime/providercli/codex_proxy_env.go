package providercli

import "strings"

var codexLoopbackProxyBypass = []string{"localhost", "127.0.0.1", "::1"}

// ensureCodexLoopbackProxyBypass keeps Codex's own HTTP MCP endpoint on loopback.
// Codex TUI starts codex_tui as a local Streamable HTTP server and connects back
// to it from app-server. Inherited HTTP(S)_PROXY/ALL_PROXY must not intercept
// that request; preserve the user's existing bypass entries and append loopback.
func ensureCodexLoopbackProxyBypass(environment []string) []string {
	for _, name := range []string{"NO_PROXY", "no_proxy"} {
		current, _ := environmentValue(environment, name)
		entries := make([]string, 0, len(codexLoopbackProxyBypass)+4)
		seen := make(map[string]struct{}, len(codexLoopbackProxyBypass)+4)
		wildcard := false
		for _, entry := range strings.Split(current, ",") {
			entry = strings.TrimSpace(entry)
			if entry == "" {
				continue
			}
			key := strings.ToLower(entry)
			if key == "*" {
				wildcard = true
			}
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			entries = append(entries, entry)
		}
		if !wildcard {
			for _, entry := range codexLoopbackProxyBypass {
				key := strings.ToLower(entry)
				if _, ok := seen[key]; ok {
					continue
				}
				seen[key] = struct{}{}
				entries = append(entries, entry)
			}
		}
		environment = setEnvironmentValue(environment, name, strings.Join(entries, ","))
	}
	return environment
}
