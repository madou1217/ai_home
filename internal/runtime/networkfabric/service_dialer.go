package networkfabric

import (
	"context"
	"net"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

// RoutePolicy governs which transport modes, candidate paths, and failover
// behaviors are permitted for a ServiceDialer invocation.
type RoutePolicy struct {
	AllowedModes     map[network.Mode]bool
	AllowRelay       bool
	PreferDirect     bool
	DisableHappyEye  bool
	RequiredEgress   string
	PreferredPathIDs []network.PathID
}

// DefaultRoutePolicy returns a direct-first policy with optional relay fallback.
func DefaultRoutePolicy(allowRelay bool) RoutePolicy {
	modes := map[network.Mode]bool{
		network.LANInterface:    true,
		network.LAN:             true,
		network.Direct:          true,
		network.QUICEndpoint:    true,
		network.QUICRendezvous:  true,
		network.TCP:             true,
		network.WireGuard:       true,
		network.TailscaleStream: true,
		network.SSHForward:      true,
	}
	if allowRelay {
		modes[network.PeerRelay] = true
		modes[network.DERP] = true
	}
	return RoutePolicy{
		AllowedModes: modes,
		AllowRelay:   allowRelay,
		PreferDirect: true,
	}
}

func (p RoutePolicy) effectiveModes() map[network.Mode]bool {
	if len(p.AllowedModes) > 0 {
		out := make(map[network.Mode]bool, len(p.AllowedModes)+1)
		for k, v := range p.AllowedModes {
			if v {
				out[k] = true
			}
		}
		if p.AllowRelay {
			out[network.PeerRelay] = true
		}
		return out
	}
	return DefaultRoutePolicy(p.AllowRelay).AllowedModes
}

// DialedStream pairs an authenticated Fabric *Channel with its verified path
// metadata and observation evidence.
type DialedStream struct {
	*Channel
	PathID         network.PathID      `json:"pathId"`
	Mode           network.Mode        `json:"mode"`
	Transport      string              `json:"transport"`
	EvidenceSource string              `json:"evidenceSource"`
	Observation    network.Observation `json:"observation"`
	DialDuration   time.Duration       `json:"dialDuration"`
}

// ServiceDialer is the unified C12 Network Fabric dial facade for all business
// services (workspace-connector, workspace-rpc, remote-exec, proxy-borrow,
// agent-rpc). It enforces deny-by-default trust/service authorization,
// sliding-window scoring, Happy-Eyeballs dual-stack dialing, and optional
// direct-first -> relay failover without ever masking security errors.
type ServiceDialer struct {
	manager  *Manager
	registry *Registry
	dialer   *Dialer
	scorer   *PathScorer
}

// NewServiceDialer creates a unified Fabric ServiceDialer.
func NewServiceDialer(m *Manager, r *Registry, d *Dialer, scorer *PathScorer) (*ServiceDialer, error) {
	if m == nil || r == nil || d == nil {
		return nil, network.ErrPath
	}
	if scorer == nil {
		scorer = NewPathScorer()
	}
	return &ServiceDialer{
		manager:  m,
		registry: r,
		dialer:   d,
		scorer:   scorer,
	}, nil
}

// Scorer exposes the sliding-window PathScorer used by this dialer.
func (s *ServiceDialer) Scorer() *PathScorer { return s.scorer }

// Manager returns the underlying Fabric identity Manager.
func (s *ServiceDialer) Manager() *Manager { return s.manager }

// DialService opens an authenticated Fabric stream to target for service under
// policy, honoring preferred path IDs, direct-first ordering, Happy-Eyeballs
// dual-stack dialing, and optional PeerRelay fallback.
func (s *ServiceDialer) DialService(
	ctx context.Context,
	target network.NodeID,
	service network.ServiceID,
	policy RoutePolicy,
) (*DialedStream, error) {
	if s == nil || s.dialer == nil || s.manager == nil || s.registry == nil {
		return nil, network.ErrPath
	}
	if !network.ValidNodeID(target) || target == s.manager.NodeID() {
		return nil, network.ErrIdentity
	}
	if !network.ValidServiceID(service) {
		return nil, network.ErrService
	}
	if policy.RequiredEgress != "" {
		return nil, network.ErrEgress
	}
	if _, err := s.manager.authorize(ctx, target, service); err != nil {
		return nil, err
	}

	allowed := policy.effectiveModes()
	var candidates []network.Candidate
	if len(policy.PreferredPathIDs) > 0 {
		versions, err := s.registry.Versions(ctx, policy.PreferredPathIDs...)
		if err != nil {
			return nil, err
		}
		for _, v := range versions {
			c := v.Candidate
			if c.Target != target || c.Service != service {
				return nil, network.ErrPath
			}
			if allowed[c.Mode] && s.dialer.adapters[c.Transport] != nil {
				candidates = append(candidates, c)
			}
		}
	} else {
		for _, c := range s.registry.List(target, service) {
			if allowed[c.Mode] && s.dialer.adapters[c.Transport] != nil {
				candidates = append(candidates, c)
			}
		}
	}
	if len(candidates) == 0 {
		return nil, network.ErrPathMissing
	}

	var directIDs, relayIDs []network.PathID
	transportByID := make(map[network.PathID]string, len(candidates))
	for _, c := range candidates {
		transportByID[c.ID] = c.Transport
		if isRelayMode(c.Mode) {
			if len(relayIDs) < 8 {
				relayIDs = append(relayIDs, c.ID)
			}
		} else {
			if len(directIDs) < 8 {
				directIDs = append(directIDs, c.ID)
			}
		}
	}

	dialTier := func(ids []network.PathID) (*DialedStream, error) {
		if len(ids) == 0 {
			return nil, network.ErrPathMissing
		}
		start := time.Now()
		if len(ids) == 1 || policy.DisableHappyEye {
			var lastErr error
			for _, id := range ids {
				req := network.Request{
					Source:         s.manager.NodeID(),
					Target:         target,
					Service:        service,
					Path:           id,
					RequiredEgress: policy.RequiredEgress,
					AllowedModes:   allowed,
				}
				ch, obs, err := s.dialer.dialPathObserved(ctx, req, nil, nil)
				if err == nil {
					elapsed := time.Since(start)
					s.scorer.RecordSuccess(id, obs.Mode, elapsed)
					return &DialedStream{
						Channel:        ch,
						PathID:         id,
						Mode:           obs.Mode,
						Transport:      transportByID[id],
						EvidenceSource: obs.EvidenceSource,
						Observation:    obs,
						DialDuration:   elapsed,
					}, nil
				}
				if isTerminalSecurityOrPolicyError(err) {
					return nil, err
				}
				s.scorer.RecordFailure(id, "")
				lastErr = err
			}
			return nil, lastErr
		}
		req := network.Request{
			Source:         s.manager.NodeID(),
			Target:         target,
			Service:        service,
			RequiredEgress: policy.RequiredEgress,
			AllowedModes:   allowed,
		}
		ch, pathID, obs, err := DialHappyEyeballs(ctx, s.dialer, s.scorer, req, ids)
		if err != nil {
			return nil, err
		}
		return &DialedStream{
			Channel:        ch,
			PathID:         pathID,
			Mode:           obs.Mode,
			Transport:      transportByID[pathID],
			EvidenceSource: obs.EvidenceSource,
			Observation:    obs,
			DialDuration:   time.Since(start),
		}, nil
	}

	if policy.PreferDirect || len(policy.AllowedModes) == 0 {
		if len(directIDs) > 0 {
			stream, err := dialTier(directIDs)
			if err == nil {
				return stream, nil
			}
			if isTerminalSecurityOrPolicyError(err) || !policy.AllowRelay || len(relayIDs) == 0 {
				return nil, err
			}
			return dialTier(relayIDs)
		}
		if len(relayIDs) > 0 {
			return dialTier(relayIDs)
		}
		return nil, network.ErrPathMissing
	}

	allIDs := make([]network.PathID, 0, min(8, len(directIDs)+len(relayIDs)))
	allIDs = append(allIDs, directIDs...)
	for _, id := range relayIDs {
		if len(allIDs) >= 8 {
			break
		}
		allIDs = append(allIDs, id)
	}
	return dialTier(allIDs)
}

// DialContextFunc adapts DialService into a standard net.DialContext function
// suitable for http.Transport or sshremote.Config.DialContext, invoking onDial
// whenever a new Fabric stream is established.
func (s *ServiceDialer) DialContextFunc(
	target network.NodeID,
	service network.ServiceID,
	policy RoutePolicy,
	onDial func(*DialedStream),
) func(ctx context.Context, networkName, addr string) (net.Conn, error) {
	return func(ctx context.Context, _, _ string) (net.Conn, error) {
		stream, err := s.DialService(ctx, target, service, policy)
		if err != nil {
			return nil, err
		}
		if onDial != nil {
			onDial(stream)
		}
		return stream.Channel, nil
	}
}

func isRelayMode(m network.Mode) bool {
	return m == network.PeerRelay || m == network.DERP
}
