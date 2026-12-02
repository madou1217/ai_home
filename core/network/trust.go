package network

import (
	"crypto/ed25519"
	"regexp"
)

// ClipboardSyncKeyService grants only the explicitly paired device key service.
const ClipboardSyncKeyService ServiceID = "clipboard-sync-key"

var servicePattern = regexp.MustCompile("^[a-z0-9][a-z0-9._-]{0,95}$")

func ValidServiceID(id ServiceID) bool { return servicePattern.MatchString(string(id)) }

// ValidateTrustRecord validates persisted data; it does not authorize a peer.
func ValidateTrustRecord(r TrustRecord) error {
	id, err := DeriveNodeID(r.Key)
	if err != nil || id != r.Node || r.Epoch == 0 || r.Epoch > 1<<62 {
		return ErrIdentity
	}
	switch r.State {
	case Trusted, Pending, Revoked:
	default:
		return ErrTrust
	}
	for service, allowed := range r.AllowedServices {
		if !ValidServiceID(service) || !allowed {
			return ErrService
		}
	}
	if r.State != Trusted && len(r.AllowedServices) != 0 {
		return ErrService
	}
	if r.State == Trusted && len(r.AllowedServices) == 0 {
		return ErrService
	}
	return nil
}

func CloneTrust(r TrustRecord) TrustRecord {
	r.Key = append(ed25519.PublicKey(nil), r.Key...)
	services := make(map[ServiceID]bool, len(r.AllowedServices))
	for k, v := range r.AllowedServices {
		services[k] = v
	}
	r.AllowedServices = services
	return r
}
