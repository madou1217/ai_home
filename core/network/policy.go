package network

import (
	"crypto/ed25519"
	"errors"
	"strings"
	"time"
)

type Mode string

const (
	QUICRendezvous  Mode = "quic-rendezvous"  // Observed UDP candidates and authenticated peer QUIC; no NAT type claim.
	QUICEndpoint    Mode = "quic-endpoint"    // Explicit authenticated UDP endpoint; not proof of physical direct route.
	LANInterface    Mode = "lan-interface"    // Interface-bound same-subnet socket, not proof of direct physical route.
	TailscaleStream Mode = "tailscale-stream" // Overlay stream; physical route unknown.
	SSHForward      Mode = "ssh-forward"
	TCP             Mode = "tcp-endpoint" // Socket endpoint only; not evidence of physical P2P.
	LAN             Mode = "lan-direct"
	Direct          Mode = "direct-p2p"
	PeerRelay       Mode = "peer-relay"
	DERP            Mode = "derp-relay"
	Outbound        Mode = "outbound-tunnel"
	WireGuard       Mode = "wireguard-tunnel"
	Unknown         Mode = "unknown"
	Unavailable     Mode = "unavailable"
)

var (
	ErrTrust      = errors.New("network_node_untrusted")
	ErrRevoked    = errors.New("network_node_revoked")
	ErrEpoch      = errors.New("network_trust_epoch_mismatch")
	ErrService    = errors.New("network_service_scope_denied")
	ErrEvidence   = errors.New("network_path_evidence_invalid_or_expired")
	ErrEncryption = errors.New("network_channel_encryption_required")
	ErrEgress     = errors.New("network_egress_policy_violation")
	ErrPathMode   = errors.New("network_path_mode_denied")
)

type Request struct {
	Source, Target NodeID
	Service        ServiceID
	Path           PathID
	RequiredEgress string
	AllowedModes   map[Mode]bool
}

// Observation is route evidence, not proof of cryptographic peer identity.
type Observation struct {
	Source, Target        NodeID
	Service               ServiceID
	Path                  PathID
	Mode                  Mode
	ObservedAt, ExpiresAt time.Time
	EvidenceSource        string
	Observed              bool
	Egress                string
}

// AuthenticatedChannel is output of a trusted channel handshake, never plugin
// JSON. Production handshake, persistence and revocation propagation are P1.
type AuthenticatedChannel struct {
	Source, Target          NodeID
	Service                 ServiceID
	Path                    PathID
	Epoch                   uint64
	PeerKey                 ed25519.PublicKey
	Encrypted, ChannelBound bool
}

// Authorize is a pure deny-by-default policy; it does not authenticate a socket.
// Callers must obtain current trust and bind evidence to the actual connection.
func Authorize(now time.Time, maxAge time.Duration, req Request, trust TrustRecord, obs Observation, ch AuthenticatedChannel) error {
	if !validNodeID(req.Source) || !validNodeID(req.Target) || req.Source == req.Target || req.Path == "" || req.Service == "" {
		return ErrIdentity
	}
	if trust.Node != req.Target || obs.Source != req.Source || obs.Target != req.Target || obs.Path != req.Path || ch.Source != req.Source || ch.Target != req.Target || ch.Path != req.Path {
		return ErrIdentity
	}
	id, err := DeriveNodeID(trust.Key)
	if err != nil || id != req.Target {
		return ErrIdentity
	}
	peer, err := DeriveNodeID(ch.PeerKey)
	if err != nil || peer != req.Target {
		return ErrIdentity
	}
	if trust.State == Revoked {
		return ErrRevoked
	}
	if trust.State != Trusted {
		return ErrTrust
	}
	if trust.Epoch == 0 || ch.Epoch != trust.Epoch {
		return ErrEpoch
	}
	if obs.Service != req.Service || ch.Service != req.Service || !trust.AllowedServices[req.Service] {
		return ErrService
	}
	if maxAge <= 0 || now.IsZero() || !obs.Observed || strings.TrimSpace(obs.EvidenceSource) == "" || obs.ObservedAt.IsZero() || obs.ObservedAt.After(now) || now.Sub(obs.ObservedAt) > maxAge || !obs.ExpiresAt.After(now) || !obs.ExpiresAt.After(obs.ObservedAt) {
		return ErrEvidence
	}
	switch obs.Mode {
	case TCP, QUICEndpoint, QUICRendezvous, SSHForward, TailscaleStream, LANInterface, LAN, Direct, PeerRelay, DERP, Outbound, WireGuard:
	default:
		return ErrPathMode
	}
	if !req.AllowedModes[obs.Mode] {
		return ErrPathMode
	}
	if !ch.Encrypted || !ch.ChannelBound {
		return ErrEncryption
	}
	if req.RequiredEgress != "" && req.RequiredEgress != obs.Egress {
		return ErrEgress
	}
	return nil
}
