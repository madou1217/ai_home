package networktransport

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"strings"

	"github.com/madou1217/ai_home/core/network"
)

type TailscaleConfig struct{ Binary, Socket, PeerID string }
type Tailscale struct {
	Resolve func(context.Context, network.Candidate) (TailscaleConfig, error)
}
type tailscalePeer struct {
	ID           string
	Online       bool
	TailscaleIPs []string
	DNSName      string
	CurAddr      string
	Relay        string
	Active       bool
}
type tailscaleStatus struct {
	BackendState string
	Peer         map[string]tailscalePeer
}

// ValidatePeer uses the chosen local daemon only. Neither online nor CurAddr
// alone proves a physical direct route. No daemon start or config mutation.
func (t Tailscale) validate(ctx context.Context, c network.Candidate) (TailscaleConfig, netip.AddrPort, tailscalePeer, error) {
	var empty TailscaleConfig
	var zero netip.AddrPort
	var matchedPeer tailscalePeer
	if c.Transport != "tailscale" || c.Mode != network.TailscaleStream {
		return empty, zero, matchedPeer, network.ErrPathMode
	}
	if t.Resolve == nil || !OverlaySupported("tailscale") {
		return empty, zero, matchedPeer, network.ErrPath
	}
	a, e := overlayEndpoint(c)
	if e != nil {
		return empty, zero, matchedPeer, e
	}
	cfg, e := t.Resolve(ctx, c)
	if e != nil {
		return empty, zero, matchedPeer, e
	}
	if checkBinary(cfg.Binary) != nil || !TailscaleSocketSupported(cfg.Socket) || strings.TrimSpace(cfg.PeerID) == "" {
		return empty, zero, matchedPeer, network.ErrPath
	}
	raw, e := commandOutput(ctx, cfg.Binary, "--socket", cfg.Socket, "status", "--json")
	if e != nil {
		return empty, zero, matchedPeer, e
	}
	var status tailscaleStatus
	if json.Unmarshal(raw, &status) != nil || status.BackendState != "Running" {
		return empty, zero, matchedPeer, network.ErrEvidence
	}
	matches := 0
	for key, peer := range status.Peer {
		if !peer.Online || (peer.ID != cfg.PeerID && key != cfg.PeerID) {
			continue
		}
		for _, ip := range peer.TailscaleIPs {
			p, e := netip.ParseAddr(ip)
			if e == nil && p.Unmap() == a.Addr().Unmap() {
				matches++
				matchedPeer = peer
			}
		}
	}
	if matches != 1 {
		return empty, zero, tailscalePeer{}, network.ErrIdentity
	}
	return cfg, a, matchedPeer, nil
}

// tailscaleEvidenceSource constructs an honest overlay evidence label from the
// local tailscaled status. It distinguishes daemon-reported active peer address
// vs DERP relay without ever fabricating independent physical P2P proof.
func tailscaleEvidenceSource(peer tailscalePeer) string {
	curAddr := strings.TrimSpace(peer.CurAddr)
	relay := sanitizeOverlayToken(peer.Relay)
	switch {
	case peer.Active && curAddr != "":
		if _, err := netip.ParseAddrPort(curAddr); err == nil {
			return "tailscaled nc stream (daemon-reported active peer addr; overlay route, not independent physical P2P proof)"
		}
		return "tailscaled nc stream (daemon-reported active peer; overlay route, not independent physical P2P proof)"
	case relay != "":
		return "tailscaled nc stream (daemon-reported DERP relay: " + relay + ")"
	default:
		return "tailscaled nc stream (overlay route inactive or unreported)"
	}
}

func sanitizeOverlayToken(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
			if b.Len() >= 32 {
				break
			}
		}
	}
	return b.String()
}

func (t Tailscale) Dial(ctx context.Context, c network.Candidate) (net.Conn, network.Observation, error) {
	var none network.Observation
	cfg, a, peer, e := t.validate(ctx, c)
	if e != nil {
		return nil, none, e
	}
	host, port := endpointParts(a)
	raw, e := startStream(ctx, cfg.Binary, a.String(), "--socket", cfg.Socket, "nc", host, port)
	if e != nil {
		return nil, none, e
	}
	// This observation is usable only after Fabric TLS completes over the
	// actual nc stream. Mode always stays TailscaleStream (never Direct).
	return raw, overlayObservation(c, tailscaleEvidenceSource(peer)), nil
}
