package networkfabric

import (
	"context"
	"crypto/tls"
	"net"

	"github.com/madou1217/ai_home/core/network"
)

// ClipboardSyncKeyService is a separate, explicitly granted device-to-device
// service. It is not a legacy server sync scope or a management credential.
// No production listener or automatic scope grant is introduced here.
const ClipboardSyncKeyService network.ServiceID = "clipboard-sync-key"

// ClipboardSyncSessionKeys contains direction-specific, connection-local keys.
// Send on one endpoint equals Receive on its authenticated peer. These keys
// are not durable pairing keys or bearer tokens. The caller must not persist,
// log or reuse them on a different channel, and must stop using them on Done.
// Revocation cannot erase bytes already handed to a caller.
type ClipboardSyncSessionKeys struct {
	Send    [32]byte
	Receive [32]byte
}

// DeriveClipboardSyncSessionKeys uses the inner, mutually authenticated TLS
// 1.3 exporter, not the outer transport, a server-managed key or a device's
// long-term private key. Only the dedicated service can derive this material.
// Trust revisions are local and can differ between devices: they are checked
// locally, not included in the shared exporter context.
func (c *Channel) DeriveClipboardSyncSessionKeys(ctx context.Context) (ClipboardSyncSessionKeys, error) {
	var zero ClipboardSyncSessionKeys
	if c == nil || c.manager == nil || c.tls == nil {
		return zero, net.ErrClosed
	}
	if c.service != ClipboardSyncKeyService {
		return zero, network.ErrService
	}
	m := c.manager
	m.mu.Lock()
	err := c.syncKeyAdmissionLocked(ctx)
	revision := m.trustRevision
	m.mu.Unlock()
	if err != nil {
		return zero, err
	}

	// Storage and TLS calls are outside the manager lock. Recheck the
	// registration and mutation revision before publishing the result.
	r, err := m.authorize(ctx, c.peer, c.service)
	if err != nil {
		return zero, err
	}
	if r.Epoch != c.epoch {
		return zero, network.ErrEpoch
	}
	state := c.tls.ConnectionState()
	if !state.HandshakeComplete || state.Version != tls.VersionTLS13 ||
		state.NegotiatedProtocol != "aih-fabric/1/"+string(ClipboardSyncKeyService) {
		return zero, network.ErrEncryption
	}

	initiator, responder := m.id, c.peer
	if c.incoming {
		initiator, responder = responder, initiator
	}
	// Node IDs are fixed-length validated identifiers. Their ordering binds
	// the direction to the actual TLS client and server, even via a relay.
	binding := []byte(string(initiator) + "\x00" + string(responder))
	material, err := state.ExportKeyingMaterial("EXPORTER-AIH-clipboard-sync-session-v1", binding, 64)
	if err != nil {
		return zero, err
	}
	defer clear(material)

	m.mu.Lock()
	defer m.mu.Unlock()
	if err := c.syncKeyAdmissionLocked(ctx); err != nil {
		return zero, err
	}
	if m.trustRevision != revision {
		return zero, network.ErrEpoch
	}
	var keys ClipboardSyncSessionKeys
	if c.incoming {
		copy(keys.Receive[:], material[:32])
		copy(keys.Send[:], material[32:])
	} else {
		copy(keys.Send[:], material[:32])
		copy(keys.Receive[:], material[32:])
	}
	return keys, nil
}

// Called with c.manager.mu held. Reject an in-flight trust mutation
// conservatively, including mutations of a possible outer coordinator.
// No database or socket calls may be added under this lock.
func (c *Channel) syncKeyAdmissionLocked(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m := c.manager
	if m.closed || c.closed.Load() || !c.ready.Load() {
		return net.ErrClosed
	}
	if _, registered := m.sessions[c]; !registered {
		return net.ErrClosed
	}
	if m.trustUpdating != "" {
		return network.ErrEpoch
	}
	return nil
}
