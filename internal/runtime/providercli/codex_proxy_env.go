package providercli

import "strings"

var (
	loopbackProxyBypass      = []string{"localhost", "127.0.0.1", "::1"}
	codexLoopbackProxyBypass = loopbackProxyBypass
)

// ensureCodexLoopbackProxyBypass keeps Codex's own HTTP MCP endpoint on loopback.
// Codex TUI starts codex_tui as a local Streamable HTTP server and connects back
// to it from app-server. Inherited HTTP(S)_PROXY/ALL_PROXY must not intercept
// that request; preserve the user's existing bypass entries and append loopback.
func ensureCodexLoopbackProxyBypass(environment []string) []string {
	return ensureLoopbackProxyBypass(environment)
}

// ensureLoopbackProxyBypass preserves user bypass entries and ensures localhost,
// 127.0.0.1, and ::1 bypass inherited HTTP(S)_PROXY/ALL_PROXY variables.
func ensureLoopbackProxyBypass(environment []string) []string {
	for _, name := range []string{"NO_PROXY", "no_proxy"} {
		current, _ := environmentValue(environment, name)
		entries := make([]string, 0, len(loopbackProxyBypass)+4)
		seen := make(map[string]struct{}, len(loopbackProxyBypass)+4)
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
			for _, entry := range loopbackProxyBypass {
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
