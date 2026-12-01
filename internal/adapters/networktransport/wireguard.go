package networktransport

import (
	"context"
	"encoding/base64"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

type WireGuardConfig struct{ Binary, Interface, PeerKey string }
type WireGuard struct {
	Resolve func(context.Context, network.Candidate) (WireGuardConfig, error)
}

// Check longest allowed-IP prefix, not merely the existence of an interface.
func wgPeer(ctx context.Context, cfg WireGuardConfig, a netip.Addr) error {
	raw, e := commandOutput(ctx, cfg.Binary, "show", cfg.Interface, "allowed-ips")
	if e != nil {
		return e
	}
	best := -1
	owner := ""
	ambiguous := false
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(strings.ReplaceAll(line, ",", " "))
		if len(fields) < 2 {
			continue
		}
		for _, v := range fields[1:] {
			p, e := netip.ParsePrefix(v)
			if e != nil || !p.Contains(a) {
				continue
			}
			if p.Bits() > best {
				best = p.Bits()
				owner = fields[0]
				ambiguous = false
			} else if p.Bits() == best && owner != fields[0] {
				ambiguous = true
			}
		}
	}
	if best < 0 || ambiguous || owner != cfg.PeerKey {
		return network.ErrIdentity
	}
	return nil
}
func wgHandshake(ctx context.Context, cfg WireGuardConfig) error {
	raw, e := commandOutput(ctx, cfg.Binary, "show", cfg.Interface, "latest-handshakes")
	if e != nil {
		return e
	}
	now := time.Now().Unix()
	for _, line := range strings.Split(string(raw), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 || f[0] != cfg.PeerKey {
			continue
		}
		stamp, e := strconv.ParseInt(f[1], 10, 64)
		if e == nil && stamp > 0 && stamp <= now && now-stamp <= 180 {
			return nil
		}
	}
	return network.ErrEvidence
}
func (w WireGuard) Dial(ctx context.Context, c network.Candidate) (net.Conn, network.Observation, error) {
	var none network.Observation
	if c.Transport != "wireguard" || c.Mode != network.WireGuard {
		return nil, none, network.ErrPathMode
	}
	if w.Resolve == nil || !OverlaySupported("wireguard") {
		return nil, none, network.ErrPath
	}
	a, e := overlayEndpoint(c)
	if e != nil {
		return nil, none, e
	}
	cfg, e := w.Resolve(ctx, c)
	if e != nil {
		return nil, none, e
	}
	key, e := base64.StdEncoding.DecodeString(cfg.PeerKey)
	if e != nil || len(key) != 32 || checkBinary(cfg.Binary) != nil || cfg.Interface == "" || strings.HasPrefix(cfg.Interface, "-") {
		return nil, none, network.ErrPath
	}
	iface, e := net.InterfaceByName(cfg.Interface)
	if e != nil || iface.Flags&net.FlagUp == 0 {
		return nil, none, network.ErrEvidence
	}
	if e = wgPeer(ctx, cfg, a.Addr()); e != nil {
		return nil, none, e
	}
	// Bind the actual OS socket to the specific WG interface. Failure is terminal,
	// never a regular host TCP dial. No elevation or system route changes.
	dialer := net.Dialer{Timeout: 5 * time.Second, Control: bindInterface(iface)}
	raw, e := dialer.DialContext(ctx, "tcp", a.String())
	if e != nil {
		return nil, none, e
	}
	if !remoteMatches(raw, a) {
		raw.Close()
		return nil, none, network.ErrEvidence
	}
	if e = wgPeer(ctx, cfg, a.Addr()); e != nil {
		raw.Close()
		return nil, none, e
	}
	if e = wgHandshake(ctx, cfg); e != nil {
		raw.Close()
		return nil, none, e
	}
	return raw, overlayObservation(c, "interface-bound WireGuard socket, peer allowed IP and recent handshake"), nil
}
