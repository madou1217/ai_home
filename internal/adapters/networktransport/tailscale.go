package networktransport

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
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
}
type tailscaleStatus struct {
	BackendState string
	Peer         map[string]tailscalePeer
}

// ValidatePeer uses the chosen local daemon only. Neither online nor CurAddr
// alone proves a physical direct route. No daemon start or config mutation.
func (t Tailscale) validate(ctx context.Context, c network.Candidate) (TailscaleConfig, netip.AddrPort, error) {
	var empty TailscaleConfig
	var zero netip.AddrPort
	if c.Transport != "tailscale" || c.Mode != network.TailscaleStream {
		return empty, zero, network.ErrPathMode
	}
	if t.Resolve == nil || (runtime.GOOS != "darwin" && runtime.GOOS != "linux") {
		return empty, zero, network.ErrPath
	}
	a, e := overlayEndpoint(c)
	if e != nil {
		return empty, zero, e
	}
	cfg, e := t.Resolve(ctx, c)
	if e != nil {
		return empty, zero, e
	}
	if checkBinary(cfg.Binary) != nil || !filepath.IsAbs(cfg.Socket) || strings.TrimSpace(cfg.PeerID) == "" {
		return empty, zero, network.ErrPath
	}
	info, e := os.Lstat(cfg.Socket)
	if e != nil || info.Mode()&os.ModeSocket == 0 {
		return empty, zero, network.ErrPath
	}
	raw, e := commandOutput(ctx, cfg.Binary, "--socket", cfg.Socket, "status", "--json")
	if e != nil {
		return empty, zero, e
	}
	var status tailscaleStatus
	if json.Unmarshal(raw, &status) != nil || status.BackendState != "Running" {
		return empty, zero, network.ErrEvidence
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
			}
		}
	}
	if matches != 1 {
		return empty, zero, network.ErrIdentity
	}
	return cfg, a, nil
}
func (t Tailscale) Dial(ctx context.Context, c network.Candidate) (net.Conn, network.Observation, error) {
	var none network.Observation
	cfg, a, e := t.validate(ctx, c)
	if e != nil {
		return nil, none, e
	}
	host, port := endpointParts(a)
	raw, e := startStream(ctx, cfg.Binary, a.String(), "--socket", cfg.Socket, "nc", host, port)
	if e != nil {
		return nil, none, e
	}
	// This observation is usable only after Fabric TLS completes over the
	// actual nc stream. No OS TCP fallback and no Direct/DERP classification.
	return raw, overlayObservation(c, "selected tailscaled peer and nc stream"), nil
}
