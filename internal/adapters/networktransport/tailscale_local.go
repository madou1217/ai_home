package networktransport

import (
	"context"
	"encoding/json"
	"net/netip"

	"github.com/madou1217/ai_home/core/network"
)

var tailnetIPv4 = netip.MustParsePrefix("100.64.0.0/10")
var tailnetIPv6 = netip.MustParsePrefix("fd7a:115c:a1e0::/48")

// IsTailscaleIP is only a syntactic range check, not evidence of ownership.
func IsTailscaleIP(ip netip.Addr) bool {
	return ip.IsValid() && !ip.Is4In6() && ip.Zone() == "" && (tailnetIPv4.Contains(ip) || tailnetIPv6.Contains(ip))
}

// ValidateLocalTailscaleIP verifies the selected local daemon's live Self
// identity/address. Callers must still bind the exact address successfully.
// Userspace-only daemons do not confer a kernel listener; never silently
// bind a wildcard or change Serve, Funnel, interfaces or routes.
func ValidateLocalTailscaleIP(ctx context.Context, binary, socket string, ip netip.Addr) error {
	if !IsTailscaleIP(ip) || checkBinary(binary) != nil || !TailscaleSocketSupported(socket) {
		return network.ErrPath
	}
	raw, e := commandOutput(ctx, binary, "--socket", socket, "status", "--json")
	if e != nil {
		return e
	}
	var status struct {
		BackendState string
		Self         *tailscalePeer
	}
	if json.Unmarshal(raw, &status) != nil || status.BackendState != "Running" || status.Self == nil || !status.Self.Online || status.Self.ID == "" {
		return network.ErrEvidence
	}
	n := 0
	for _, v := range status.Self.TailscaleIPs {
		a, e := netip.ParseAddr(v)
		if e == nil && a == ip {
			n++
		}
	}
	if n != 1 {
		return network.ErrIdentity
	}
	return ctx.Err()
}
