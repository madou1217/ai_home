package clipboarde2eeruntime

import (
	"context"
	"net/netip"
	"path/filepath"
	"time"

	"github.com/madou1217/ai_home/core/network"
	nt "github.com/madou1217/ai_home/internal/adapters/networktransport"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

// KeyPathCandidate creates a service-specific, explicitly registered candidate.
// Registering it does not confer trust or prove connectivity.
func KeyPathCandidate(local, peer network.NodeID, id network.PathID, endpoint, transport string) (network.Candidate, error) {
	a, e := netip.ParseAddrPort(endpoint)
	if e != nil || a.Port() == 0 {
		return network.Candidate{}, network.ErrPath
	}
	var mode network.Mode
	switch transport {
	case "tcp":
		if !privateIP(a.Addr()) {
			return network.Candidate{}, network.ErrUnsafeEndpoint
		}
		mode = network.TCP
	case "tailscale":
		if !nt.IsTailscaleIP(a.Addr()) {
			return network.Candidate{}, network.ErrUnsafeEndpoint
		}
		mode = network.TailscaleStream
	default:
		return network.Candidate{}, network.ErrPathMode
	}
	c := network.Candidate{ID: id, Source: local, Target: peer, Service: network.ClipboardSyncKeyService, Transport: transport, Endpoint: a.String(), Mode: mode}
	if e = c.Validate(); e != nil {
		return network.Candidate{}, e
	}
	return c, nil
}

// NewKeyPathDial pins the selected registry snapshot and adapter configuration.
// The Fabric dialer enforces current trust, service, exact path, observation,
// mode and authenticated peer; no fallback or raw endpoint bypass is allowed.
// The local operator supplies the Tailscale daemon and independently verified
// overlay peer ID, not data from the remote candidate.
func NewKeyPathDial(m *nf.Manager, reg *nf.Registry, peer network.NodeID, id network.PathID, cfg *nt.TailscaleConfig) (func(context.Context) (*nf.Channel, error), error) {
	if m == nil || reg == nil {
		return nil, network.ErrIdentity
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	version, e := reg.Version(ctx, id)
	c := version.Candidate
	if e != nil {
		return nil, e
	}
	if c.Source != m.NodeID() || c.Target != peer {
		return nil, network.ErrIdentity
	}
	if c.Service != network.ClipboardSyncKeyService {
		return nil, network.ErrService
	}
	expected, e := KeyPathCandidate(m.NodeID(), peer, id, c.Endpoint, c.Transport)
	if e != nil {
		return nil, e
	}
	if expected != c {
		return nil, network.ErrPathMode
	}
	var adapter nf.Transport
	switch c.Transport {
	case "tcp":
		if cfg != nil {
			return nil, network.ErrPathMode
		}
		adapter = nt.TCP{}
	case "tailscale":
		if cfg == nil || !filepath.IsAbs(cfg.Binary) || !nt.TailscaleSocketSupported(cfg.Socket) || cfg.PeerID == "" {
			return nil, network.ErrPath
		}
		chosen := *cfg
		adapter = nt.Tailscale{Resolve: func(_ context.Context, actual network.Candidate) (nt.TailscaleConfig, error) {
			if actual != c {
				return nt.TailscaleConfig{}, network.ErrPath
			}
			return chosen, nil
		}}
	default:
		return nil, network.ErrPathMode
	}
	d, e := nf.NewDialer(m, reg, map[string]nf.Transport{c.Transport: adapter})
	if e != nil {
		return nil, e
	}
	req := network.Request{Source: c.Source, Target: c.Target, Service: c.Service, Path: c.ID, AllowedModes: map[network.Mode]bool{c.Mode: true}}
	return func(ctx context.Context) (*nf.Channel, error) { return d.DialPathVersion(ctx, req, version) }, nil
}
