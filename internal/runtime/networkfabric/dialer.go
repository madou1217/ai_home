package networkfabric

import (
	"context"
	"net"
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

// Transport is an in-process trusted adapter, not an arbitrary plugin claim.
// It returns observations tied to the actual raw connection it opened.
type Transport interface {
	Dial(context.Context, network.Candidate) (net.Conn, network.Observation, error)
}
type Dialer struct {
	manager  *Manager
	registry *Registry
	adapters map[string]Transport
	healthMu sync.Mutex
	health   map[network.PathVersion]PathHealth
}

func NewDialer(m *Manager, r *Registry, adapters map[string]Transport) (*Dialer, error) {
	if m == nil || r == nil || r.source != m.NodeID() {
		return nil, network.ErrIdentity
	}
	copied := make(map[string]Transport, len(adapters))
	for k, v := range adapters {
		if !network.ValidServiceID(network.ServiceID(k)) || v == nil {
			return nil, network.ErrPath
		}
		copied[k] = v
	}
	return &Dialer{manager: m, registry: r, adapters: copied, health: make(map[network.PathVersion]PathHealth)}, nil
}

// DialPath is the policy-enforcing entry point. It never tries an unapproved
// fallback. Fixed egress is denied BEFORE dialing until an enforcing adapter
// can prove its egress policy; no adapter currently claims that capability.
func (d *Dialer) DialPath(ctx context.Context, req network.Request) (*Channel, error) {
	return d.dialPath(ctx, req, nil, nil)
}

// DialPathPinned is the legacy value-only entry point: it captures the current
// incarnation at invocation. Long-lived approvals must use DialPathVersion.
func (d *Dialer) DialPathPinned(ctx context.Context, req network.Request, expected network.Candidate) (*Channel, error) {
	return d.dialPath(ctx, req, &expected, nil)
}

// DialPathVersion pins the originally selected registration incarnation.
func (d *Dialer) DialPathVersion(ctx context.Context, req network.Request, expected network.PathVersion) (*Channel, error) {
	return d.dialPath(ctx, req, nil, &expected)
}
func (d *Dialer) dialPath(ctx context.Context, req network.Request, expected *network.Candidate, version *network.PathVersion) (*Channel, error) {
	ch, _, err := d.dialPathObserved(ctx, req, expected, version)
	return ch, err
}

func (d *Dialer) dialPathObserved(ctx context.Context, req network.Request, expected *network.Candidate, version *network.PathVersion) (channel *Channel, observation network.Observation, resultErr error) {
	var none network.Observation
	v, err := d.registry.Version(ctx, req.Path)
	if err != nil {
		return nil, none, err
	}
	c := v.Candidate
	if (expected != nil && c != *expected) || (version != nil && v != *version) {
		return nil, none, network.ErrPath
	}
	if req.Source != d.manager.NodeID() || c.Source != req.Source || c.Target != req.Target {
		return nil, none, network.ErrIdentity
	}
	if c.Service != req.Service {
		return nil, none, network.ErrService
	}
	if !req.AllowedModes[c.Mode] {
		return nil, none, network.ErrPathMode
	}
	if req.RequiredEgress != "" {
		return nil, none, network.ErrEgress
	}
	if _, err = d.manager.authorize(ctx, req.Target, req.Service); err != nil {
		return nil, none, err
	}
	adapter, ok := d.adapters[c.Transport]
	if !ok {
		return nil, none, network.ErrPath
	}
	if e := d.registry.CheckVersions(ctx, v); e != nil {
		return nil, none, e
	}
	start := time.Now()
	defer func() { d.recordHealth(v, time.Since(start), resultErr) }()
	var raw net.Conn
	var obs network.Observation
	if pool, ok := adapter.(*QUICBulkPool); ok {
		raw, obs, err = pool.dialVersion(ctx, v)
	} else {
		raw, obs, err = adapter.Dial(ctx, c)
	}
	if err != nil {
		if raw != nil {
			raw.Close()
		}
		if e := d.registry.CheckVersions(ctx, v); e != nil {
			return nil, none, e
		}
		// Only TCP dial-stage connectivity failures may trigger fallback.
		// TLS, identity, trust, evidence, SSH auth and policy errors never do.
		if c.Transport == "tcp" || c.Transport == "tcp-session" || c.Transport == "tcp-session-heartbeat" || c.Transport == "tcp-session-idle" {
			return nil, none, classifyTCPDial(ctx, err)
		}
		return nil, none, err
	}
	if raw == nil {
		return nil, none, network.ErrPath
	}
	if obs.Mode != c.Mode || obs.Source != c.Source || obs.Target != c.Target || obs.Path != c.ID || obs.Service != c.Service {
		raw.Close()
		return nil, none, network.ErrEvidence
	}
	if e := d.registry.CheckVersions(ctx, v); e != nil {
		raw.Close()
		return nil, none, e
	}
	ch, err := d.manager.Dial(ctx, raw, c.Target, c.Service)
	if err != nil {
		return nil, none, err
	}
	// TLS authenticator has checked actual peer key; never infer route from TLS.
	r, err := d.manager.authorize(ctx, c.Target, c.Service)
	if err == nil {
		err = network.Authorize(time.Now(), 30*time.Second, req, r, obs, network.AuthenticatedChannel{Source: c.Source, Target: ch.Peer(), Service: ch.Service(), Path: c.ID, Epoch: ch.Epoch(), PeerKey: r.Key, Encrypted: true, ChannelBound: true})
	}
	if err != nil {
		ch.Close()
		return nil, none, err
	}
	// Reject a candidate removed or replaced while the network handshake ran.
	if e := d.registry.CheckVersions(ctx, v); e != nil {
		ch.Close()
		return nil, none, network.ErrPath
	}
	ch.setPathMetadata(c.ID, obs.Mode, c.Transport, obs.EvidenceSource)
	return ch, obs, nil
}
