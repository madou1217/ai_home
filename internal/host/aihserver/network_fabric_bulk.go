package aihserver

import (
	"context"
	n "github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/adapters/networktransport"
	cr "github.com/madou1217/ai_home/internal/runtime/clipboardruntime"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
	"net"
	"net/netip"
)

func (f *fabricRuntime) bulkCandidate(ctx context.Context, id n.PathID, node n.NodeID, transport, endpoint string, coordinator n.NodeID) (n.Candidate, error) {
	var c n.Candidate
	if f.p2p == nil || f.clipboard == nil || f.clipboardListener == nil {
		return c, n.ErrService
	}
	a, e := netip.ParseAddrPort(endpoint)
	if e != nil {
		return c, n.ErrPath
	}
	ip := a.Addr()
	if a.Port() == 0 || ip.Is4In6() || ip.Zone() != "" || ip.IsLinkLocalUnicast() {
		return c, n.ErrPath
	}
	if n.IsFakeIP(ip) {
		return c, n.ErrFakeIP
	}
	cgnatPrefix := netip.MustParsePrefix("100.64.0.0/10")
	bulkAllowed := (ip.Is4() && (ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || cgnatPrefix.Contains(ip))) || (ip.Is6() && (ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback()))
	if !bulkAllowed {
		return c, n.ErrPath
	}
	if e = f.p2pTrust(ctx, node, cr.FabricBulkService); e != nil {
		return c, e
	}
	c = n.Candidate{ID: id, Source: f.manager.NodeID(), Target: node, Service: cr.FabricBulkService, Transport: transport, Endpoint: a.String()}
	if transport != "relay" && transport != "relay-session" && transport != "relay-session-heartbeat" && transport != "relay-session-idle" && coordinator != "" {
		return c, n.ErrPath
	}
	switch transport {
	case "relay", "relay-session", "relay-session-heartbeat", "relay-session-idle":
		if !f.p2p.bulkRelayEnabled || coordinator == node || coordinator == f.manager.NodeID() {
			return c, n.ErrPath
		}
		if e = f.p2pTrust(ctx, coordinator, nf.RelayService); e != nil {
			return c, e
		}
		c.Mode = n.PeerRelay
	case "tcp", "tcp-session", "tcp-session-heartbeat", "tcp-session-idle":
		c.Mode = n.TCP
	case "quic", "quic-mux", "quic-mux-shared", "quic-mux-idle":
		c.Mode = n.QUICEndpoint
	default:
		return c, n.ErrPathMode
	}
	return c, c.Validate()
}
func (f *fabricRuntime) bulkDialer(ctx context.Context, paths []n.Candidate, coordinator n.NodeID) (*nf.Dialer, *nf.QUICBulkPool, error) {
	pool := nf.NewSharedQUICBulkPool(f.manager, f.p2p.bulkCache)
	adapters := map[string]nf.Transport{"tcp-wireguard": clipboardOverlayTCP{fabric: f}, "tcp": networktransport.TCP{}, "tcp-session": networktransport.TCP{}, "tcp-session-heartbeat": networktransport.TCP{}, "tcp-session-idle": networktransport.TCP{}, "quic": nf.QUICTransport{Manager: f.manager}, "quic-mux": pool, "quic-mux-shared": pool, "quic-mux-idle": pool}
	for _, c := range paths {
		if c.Mode != n.PeerRelay {
			continue
		}
		if e := f.p2pTrust(ctx, coordinator, nf.RelayService); e != nil {
			pool.Close()
			return nil, nil, e
		}
		peer, e := f.store.Get(ctx, coordinator)
		if e != nil {
			pool.Close()
			return nil, nil, e
		}
		adapters[c.Transport] = &bulkRelayAdapter{f: f, coordinator: coordinator, epoch: peer.Epoch}
	}
	d, e := nf.NewDialer(f.manager, f.registry, adapters)
	if e != nil {
		pool.Close()
		return nil, nil, e
	}
	return d, pool, nil
}

// The operator explicitly supplies the relay coordinator for each transfer.
// Pin its local trust epoch for the lifetime of the task, independently of
// the destination epoch checked by the Fabric dialer.
type bulkRelayAdapter struct {
	f           *fabricRuntime
	coordinator n.NodeID
	epoch       uint64
}

func (a *bulkRelayAdapter) Dial(ctx context.Context, c n.Candidate) (net.Conn, n.Observation, error) {
	var none n.Observation
	peer, e := a.f.store.Get(ctx, a.coordinator)
	if e != nil || peer.State != n.Trusted || !peer.AllowedServices[nf.RelayService] {
		return nil, none, n.ErrTrust
	}
	if peer.Epoch != a.epoch {
		return nil, none, n.ErrEpoch
	}
	raw, obs, e := (nf.RelayTransport{Manager: a.f.manager, Coordinator: a.coordinator}).Dial(ctx, c)
	if e != nil {
		return nil, none, e
	}
	ch, ok := raw.(*nf.Channel)
	if !ok || ch.Peer() != a.coordinator || ch.Epoch() != a.epoch {
		raw.Close()
		return nil, none, n.ErrEpoch
	}
	return raw, obs, nil
}
