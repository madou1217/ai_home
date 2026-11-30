package networkfabric

import (
	"sort"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

// SessionState is local, passive diagnostics for a registered, ready inner
// TLS channel. It is not an end-to-end health check or a physical connection
// count. Nested relay layers and QUIC streams may be separate rows.
type SessionState struct {
	ID           uint64            `json:"id"`
	Peer         network.NodeID    `json:"nodeId"`
	Service      network.ServiceID `json:"service"`
	Epoch        uint64            `json:"epoch"`
	Direction    string            `json:"direction"`
	ReadyAt      time.Time         `json:"readyAt"`
	ReadBytes    uint64            `json:"readBytes"`
	WrittenBytes uint64            `json:"writtenBytes"`
	LastReadAt   *time.Time        `json:"lastReadAt,omitempty"`
	LastWriteAt  *time.Time        `json:"lastWriteAt,omitempty"`
}
type SessionSnapshot struct {
	QUICReuseHealth    QUICReuseHealthState `json:"quicReuseHealth"`
	ObservedAt         time.Time            `json:"observedAt"`
	PendingHandshakes  int                  `json:"pendingHandshakes"`
	RegisteredChannels int                  `json:"registeredChannels"`
	ReadyChannels      int                  `json:"readyChannels"`
	ChannelLimit       int                  `json:"channelLimit"`
	HandshakeLimit     int                  `json:"handshakeLimit"`
	Closed             bool                 `json:"closed"`
	Sessions           []SessionState       `json:"sessions"`
}

func activityTime(ns int64) *time.Time {
	if ns <= 0 {
		return nil
	}
	t := time.Unix(0, ns).UTC()
	return &t
}

// Sessions exposes no payload, credentials, socket addresses or private keys.
// A ready row disappears when detached; it does not prove remote liveness.
func (m *Manager) Sessions() SessionSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := SessionSnapshot{QUICReuseHealth: m.quicReuseHealth(), ObservedAt: time.Now().UTC(), PendingHandshakes: len(m.pending), RegisteredChannels: len(m.sessions), ChannelLimit: maxActiveChannels, HandshakeLimit: maxPendingHandshakes, Closed: m.closed, Sessions: make([]SessionState, 0, len(m.sessions))}
	for c := range m.sessions {
		if !c.ready.Load() {
			continue
		}
		direction := "outbound"
		if c.incoming {
			direction = "inbound"
		}
		out.Sessions = append(out.Sessions, SessionState{ID: c.sequence, Peer: c.peer, Service: c.service, Epoch: c.epoch, Direction: direction, ReadyAt: c.readyAt, ReadBytes: c.readBytes.Load(), WrittenBytes: c.writtenBytes.Load(), LastReadAt: activityTime(c.lastRead.Load()), LastWriteAt: activityTime(c.lastWrite.Load())})
	}
	sort.Slice(out.Sessions, func(i, j int) bool { return out.Sessions[i].ID < out.Sessions[j].ID })
	out.ReadyChannels = len(out.Sessions)
	return out
}
