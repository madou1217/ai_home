package networkfabric

import (
	"context"
	"errors"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

// ProbePreferred is intentionally distinct from health-ranked DialAny. Try
// exactly one explicit QUIC path first, then one explicit relay path only
// for a typed pre-authentication connectivity timeout. Never replay a probe
// on a different path after an authenticated application channel is selected.
func (d *Dialer) ProbePreferred(ctx context.Context, target network.NodeID, directID, relayID network.PathID) (network.PathID, network.Mode, time.Duration, error) {
	if directID == relayID {
		return "", "", 0, network.ErrPath
	}
	direct, e := d.registry.Get(directID)
	if e != nil {
		return "", "", 0, e
	}
	relay, e := d.registry.Get(relayID)
	if e != nil {
		return "", "", 0, e
	}
	if direct.Source != d.manager.NodeID() || relay.Source != direct.Source || direct.Target != target || relay.Target != target {
		return "", "", 0, network.ErrIdentity
	}
	if direct.Service != ProbeService || relay.Service != ProbeService {
		return "", "", 0, network.ErrService
	}
	if !((direct.Mode == network.QUICEndpoint && direct.Transport == "quic") || (direct.Mode == network.QUICRendezvous && direct.Transport == "rendezvous")) || relay.Mode != network.PeerRelay || relay.Transport != "relay" {
		return "", "", 0, network.ErrPathMode
	}
	if d.adapters[direct.Transport] == nil || d.adapters[relay.Transport] == nil {
		return "", "", 0, network.ErrPath
	}
	trust, e := d.manager.authorize(ctx, target, ProbeService)
	if e != nil {
		return "", "", 0, e
	}
	start := time.Now()
	for i, c := range []network.Candidate{direct, relay} {
		if e = ctx.Err(); e != nil {
			return "", "", 0, e
		}
		// Revalidate both immutable candidates and the original trust epoch.
		for _, v := range []network.Candidate{direct, relay} {
			current, err := d.registry.Get(v.ID)
			if err != nil || current != v {
				return "", "", 0, network.ErrPath
			}
		}
		current, e := d.manager.authorize(ctx, target, ProbeService)
		if e != nil {
			return "", "", 0, e
		}
		if current.Epoch != trust.Epoch {
			return "", "", 0, network.ErrEpoch
		}
		req := network.Request{Source: c.Source, Target: c.Target, Service: c.Service, Path: c.ID, AllowedModes: map[network.Mode]bool{c.Mode: true}}
		ch, e := d.DialPath(ctx, req)
		if e == nil {
			elapsed, err := finishProbe(ctx, ch, start)
			if err != nil {
				return "", "", 0, err
			}
			return c.ID, c.Mode, elapsed, nil
		}
		var unavailable *pathUnavailable
		if i != 0 || !errors.As(e, &unavailable) || ctx.Err() != nil {
			return "", "", 0, e
		}
	}
	return "", "", 0, network.ErrPath
}
