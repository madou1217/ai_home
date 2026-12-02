package network

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
)

type NodeID string
type ServiceID string
type PathID string

var ErrIdentity = errors.New("network_identity_mismatch")

// DeriveNodeID is stable for one device key, independent of hostname and route.
func DeriveNodeID(key ed25519.PublicKey) (NodeID, error) {
	if len(key) != ed25519.PublicKeySize {
		return "", ErrIdentity
	}
	sum := sha256.Sum256(key)
	return NodeID("aih:n1:" + hex.EncodeToString(sum[:])), nil
}

// ValidNodeID checks the canonical device identifier syntax, not its trust.
func ValidNodeID(id NodeID) bool { return validNodeID(id) }

func validNodeID(id NodeID) bool {
	s := string(id)
	if !strings.HasPrefix(s, "aih:n1:") || len(s) != 71 || s != strings.ToLower(s) {
		return false
	}
	_, err := hex.DecodeString(s[7:])
	return err == nil
}

type TrustState string

const (
	Unpaired TrustState = "unpaired"
	Pending  TrustState = "pending"
	Trusted  TrustState = "trusted"
	Revoked  TrustState = "revoked"
)

type TrustRecord struct {
	Node            NodeID
	Key             ed25519.PublicKey
	State           TrustState
	Epoch           uint64
	AllowedServices map[ServiceID]bool
}
