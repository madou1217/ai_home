package network

import (
	"errors"
	"strings"
)

var ErrPath = errors.New("network_path_not_registered_or_conflicting")

// Candidate is an explicitly registered address, not observed route evidence.
type Candidate struct {
	ID             PathID
	Source, Target NodeID
	Service        ServiceID
	Transport      string
	Endpoint       string
	Mode           Mode
}

func (c Candidate) Validate() error {
	if !validNodeID(c.Source) || !validNodeID(c.Target) || c.Source == c.Target {
		return ErrIdentity
	}
	if !ValidServiceID(c.Service) {
		return ErrService
	}
	if !ValidServiceID(ServiceID(c.ID)) || !ValidServiceID(ServiceID(c.Transport)) || c.Endpoint == "" || len(c.Endpoint) > 512 || strings.TrimSpace(c.Endpoint) != c.Endpoint || strings.ContainsAny(c.Endpoint, "\r\n\x00") {
		return ErrPath
	}
	switch c.Mode {
	case TCP, QUICEndpoint, QUICRendezvous, SSHForward, TailscaleStream, LANInterface, LAN, Direct, PeerRelay, DERP, Outbound, WireGuard:
	default:
		return ErrPathMode
	}
	return nil
}
