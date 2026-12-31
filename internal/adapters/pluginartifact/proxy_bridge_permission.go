package pluginartifact

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"strings"

	"github.com/madou1217/ai_home/internal/pluginerr"
)

// ProxyBridgePermission is the artifact's declared maximum scope, not a grant
// from configuration, a connector confirmation, or this parser's success.
// The host still needs accepted fingerprint/trust and a serving-generation owner.
// Fields and array order are canonical and shared with the SDK normalizer.
type ProxyBridgePermission struct {
	Listen   ProxyBridgeListenPermission   `json:"listen"`
	Upstream ProxyBridgeUpstreamPermission `json:"upstream"`
	Targets  ProxyBridgeTargetPermission   `json:"targets"`
}

type ProxyBridgeListenPermission struct {
	Hosts []string `json:"hosts"`
	Ports []int    `json:"ports"` // 0 explicitly permits an OS-assigned port.
}

type ProxyBridgeEndpoint struct {
	Scheme string `json:"scheme"` // socks5h preserves remote DNS; socks5 permits local DNS.
	Host   string `json:"host"`   // Canonical DNS name or unbracketed IP literal, never a URL.
	Port   int    `json:"port"`
}

type ProxyBridgeUpstreamPermission struct {
	Endpoints   []ProxyBridgeEndpoint `json:"endpoints"`
	ManagedRefs []string              `json:"managedRefs"`
}

type ProxyBridgeTargetAuthority struct {
	Host  string `json:"host"`
	Ports []int  `json:"ports"`
}

type ProxyBridgeTargetPermission struct {
	AllTCP      bool                         `json:"allTCP"`
	Authorities []ProxyBridgeTargetAuthority `json:"authorities"`
}

func proxyBridgePermissionError() error {
	return pluginerr.New("plugin_permission_proxy_bridge_invalid", "proxyBridge 必须声明明确的回环监听、SOCKS 上游和 TCP 目标范围")
}

// The manifest schema is checked first. Decode again with unknown-field and
// semantic checks so fingerprint normalization cannot silently omit scope.
func normalizeProxyBridgePermission(value any) (*ProxyBridgePermission, error) {
	data, err := json.Marshal(value)
	if err != nil || len(data) > 64<<10 {
		return nil, proxyBridgePermissionError()
	}
	// Artifact metadata uses json.Number. Match JS integer semantics for port
	// encodings such as 3128.0 or 3.128e3, without losing any valid port value.
	var document any
	if json.Unmarshal(data, &document) != nil {
		return nil, proxyBridgePermissionError()
	}
	data, err = json.Marshal(document)
	if err != nil {
		return nil, proxyBridgePermissionError()
	}
	var wire struct {
		Listen   ProxyBridgeListenPermission   `json:"listen"`
		Upstream ProxyBridgeUpstreamPermission `json:"upstream"`
		Targets  struct {
			AllTCP      *bool                        `json:"allTCP"`
			Authorities []ProxyBridgeTargetAuthority `json:"authorities"`
		} `json:"targets"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&wire) != nil || wire.Targets.AllTCP == nil {
		return nil, proxyBridgePermissionError()
	}
	p := &ProxyBridgePermission{Listen: wire.Listen, Upstream: wire.Upstream,
		Targets: ProxyBridgeTargetPermission{AllTCP: *wire.Targets.AllTCP, Authorities: wire.Targets.Authorities}}
	if !validProxyBridgePermission(p) {
		return nil, proxyBridgePermissionError()
	}
	return p, nil
}

func validProxyBridgePermission(p *ProxyBridgePermission) bool {
	if len(p.Listen.Hosts) < 1 || len(p.Listen.Hosts) > 2 || !uniqueBridgeStrings(p.Listen.Hosts) || !validBridgePorts(p.Listen.Ports, 0, 16) {
		return false
	}
	for _, host := range p.Listen.Hosts {
		if host != "127.0.0.1" && host != "::1" {
			return false
		}
	}
	u := p.Upstream
	if u.Endpoints == nil || u.ManagedRefs == nil || len(u.Endpoints) > 16 || len(u.ManagedRefs) > 1 || len(u.Endpoints)+len(u.ManagedRefs) == 0 {
		return false
	}
	seen := make(map[ProxyBridgeEndpoint]bool, len(u.Endpoints))
	for _, e := range u.Endpoints {
		if (e.Scheme != "socks5h" && e.Scheme != "socks5") || !canonicalBridgeHost(e.Host) || e.Port < 1 || e.Port > 65535 || seen[e] {
			return false
		}
		seen[e] = true
	}
	for _, ref := range u.ManagedRefs {
		// A reserved, host-selected source, NOT an arbitrary plugin file/profile.
		// This declaration does not claim the resolver is implemented or enabled.
		if ref != "proxy.serve.current" {
			return false
		}
	}
	t := p.Targets
	if t.Authorities == nil || len(t.Authorities) > 64 || (t.AllTCP && len(t.Authorities) != 0) || (!t.AllTCP && len(t.Authorities) == 0) {
		return false
	}
	hosts := make(map[string]bool, len(t.Authorities))
	for _, a := range t.Authorities {
		if !canonicalBridgeHost(a.Host) || hosts[a.Host] || !validBridgePorts(a.Ports, 1, 32) {
			return false
		}
		hosts[a.Host] = true
	}
	return true
}

func validBridgePorts(ports []int, minimum, maximumCount int) bool {
	if len(ports) < 1 || len(ports) > maximumCount {
		return false
	}
	seen := make(map[int]bool, len(ports))
	for _, port := range ports {
		if port < minimum || port > 65535 || seen[port] {
			return false
		}
		seen[port] = true
	}
	return true
}

func uniqueBridgeStrings(values []string) bool {
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		if seen[value] {
			return false
		}
		seen[value] = true
	}
	return true
}

func canonicalBridgeHost(host string) bool {
	if host == "" || len(host) > 253 || host != strings.ToLower(host) {
		return false
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Zone() == "" && !addr.Is4In6() && !addr.IsUnspecified() && !addr.IsMulticast() && addr.String() == host
	}
	// No Unicode/IDNA conversion, wildcards, URL syntax, zones, trailing dots,
	// alternative numeric IPv4 spellings or implicit port/default handling.
	numeric := true
	for _, label := range strings.Split(host, ".") {
		if len(label) < 1 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, ch := range label {
			if (ch < 'a' || ch > 'z') && (ch < '0' || ch > '9') && ch != '-' {
				return false
			}
			if ch < '0' || ch > '9' {
				numeric = false
			}
		}
	}
	return !numeric
}

// DeclaredProxyBridgePermission returns a detached declaration, never an
// accepted/private host grant. Configuration and plugin RPCs cannot mint one.
func DeclaredProxyBridgePermission(manifest map[string]any) (*ProxyBridgePermission, error) {
	permissions, present := manifest["permissions"]
	if !present || permissions == nil {
		return nil, nil
	}
	var value any
	switch p := permissions.(type) {
	case normalizedPermissions:
		if p.ProxyBridge == nil {
			return nil, nil
		}
		value = p.ProxyBridge
	case map[string]any:
		var exists bool
		value, exists = p["proxyBridge"]
		if !exists {
			return nil, nil
		}
	default:
		return nil, proxyBridgePermissionError()
	}
	if manifest["runtime"] != "process" {
		return nil, proxyBridgePermissionError()
	}
	return normalizeProxyBridgePermission(value)
}

// These matchers intersect a proposed configuration/target with the declared
// ceiling. They perform no DNS, file access, native IO, or host authorization.
func (p *ProxyBridgePermission) AllowsListen(host string, port int) bool {
	if p == nil || (host != "127.0.0.1" && host != "::1") || port < 0 || port > 65535 {
		return false
	}
	for _, h := range p.Listen.Hosts {
		if h == host {
			for _, v := range p.Listen.Ports {
				if v == port {
					return true
				}
			}
		}
	}
	return false
}

func (p *ProxyBridgePermission) AllowsUpstream(endpoint ProxyBridgeEndpoint) bool {
	if p == nil || !canonicalBridgeHost(endpoint.Host) || endpoint.Port < 1 || endpoint.Port > 65535 {
		return false
	}
	for _, allowed := range p.Upstream.Endpoints {
		if allowed == endpoint {
			return true
		}
	}
	return false
}

func (p *ProxyBridgePermission) AllowsManagedRef(ref string) bool {
	if p == nil || ref != "proxy.serve.current" {
		return false
	}
	for _, allowed := range p.Upstream.ManagedRefs {
		if allowed == ref {
			return true
		}
	}
	return false
}

func (p *ProxyBridgePermission) AllowsTarget(host string, port int) bool {
	if p == nil || !canonicalBridgeHost(host) || port < 1 || port > 65535 {
		return false
	}
	if p.Targets.AllTCP {
		return true
	}
	for _, allowed := range p.Targets.Authorities {
		if allowed.Host == host {
			for _, v := range allowed.Ports {
				if v == port {
					return true
				}
			}
		}
	}
	return false
}
