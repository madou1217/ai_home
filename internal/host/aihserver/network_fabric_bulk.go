package aihserver

import (
	"context"
	n "github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/adapters/networktransport"
	cr "github.com/madou1217/ai_home/internal/runtime/clipboardruntime"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
	"net/netip"
)

func (f *fabricRuntime) bulkCandidate(ctx context.Context, id n.PathID, node n.NodeID, transport, endpoint string) (n.Candidate, error) {
	var c n.Candidate
	if f.p2p == nil || f.clipboard == nil || f.clipboardListener == nil {
		return c, n.ErrService
	}
	a, e := netip.ParseAddrPort(endpoint)
	if e != nil || a.Port() == 0 || !a.Addr().Is4() || (!a.Addr().IsPrivate() && !a.Addr().IsLoopback()) || a.Addr().IsLinkLocalUnicast() {
		return c, n.ErrPath
	}
	if e = f.p2pTrust(ctx, node, cr.FabricBulkService); e != nil {
		return c, e
	}
	c = n.Candidate{ID: id, Source: f.manager.NodeID(), Target: node, Service: cr.FabricBulkService, Transport: transport, Endpoint: a.String()}
	switch transport {
	case "tcp":
		c.Mode = n.TCP
	case "quic", "quic-mux":
		c.Mode = n.QUICEndpoint
	default:
		return c, n.ErrPathMode
	}
	return c, c.Validate()
}
func (f *fabricRuntime) bulkDialer() (*nf.Dialer, *nf.QUICBulkPool, error) {
	pool := nf.NewQUICBulkPool(f.manager)
	d, e := nf.NewDialer(f.manager, f.registry, map[string]nf.Transport{"tcp": networktransport.TCP{}, "quic": nf.QUICTransport{Manager: f.manager}, "quic-mux": pool})
	if e != nil {
		pool.Close()
		return nil, nil, e
	}
	return d, pool, nil
}
