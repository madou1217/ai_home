package sshproxy

import "time"

// LeaseSnapshot describes one registry entry without exposing credentials,
// endpoint URLs or a dial capability. Registry absence does not prove that a
// concurrent Release has already finished closing its listeners or sockets.
type LeaseSnapshot struct {
	RegistryPresent bool       `json:"registryPresent"`
	Active          bool       `json:"active"`
	ExpiresAt       *time.Time `json:"expiresAt,omitempty"`
	TrackedSockets  int        `json:"trackedSockets"`
}

// Inspect reads only the current lease registry. It does not dial, validate an
// outlet, renew, expire, release or otherwise change the lease. A closed manager
// is unavailable, rather than evidence that a particular lease was released.
func (m *LeaseManager) Inspect(id string) (LeaseSnapshot, error) {
	if m == nil {
		return LeaseSnapshot{}, errRevoked
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return LeaseSnapshot{}, errRevoked
	}
	entry := m.leases[id]
	if entry == nil {
		return LeaseSnapshot{}, nil
	}
	expires := entry.expires.UTC()
	return LeaseSnapshot{
		RegistryPresent: true,
		Active:          m.activeLocked(entry),
		ExpiresAt:       &expires,
		TrackedSockets:  len(entry.sockets),
	}, nil
}
