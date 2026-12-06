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
	ID             uint64            `json:"id"`
	Peer           network.NodeID    `json:"nodeId"`
	Service        network.ServiceID `json:"service"`
	Epoch          uint64            `json:"epoch"`
	Direction      string            `json:"direction"`
	PathID         network.PathID    `json:"pathId,omitempty"`
	Mode           network.Mode      `json:"mode,omitempty"`
	Transport      string            `json:"transport,omitempty"`
	EvidenceSource string            `json:"evidenceSource,omitempty"`
	ReadyAt        time.Time         `json:"readyAt"`
	ReadBytes      uint64            `json:"readBytes"`
	WrittenBytes   uint64            `json:"writtenBytes"`
	LastReadAt     *time.Time        `json:"lastReadAt,omitempty"`
	LastWriteAt    *time.Time        `json:"lastWriteAt,omitempty"`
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
	PathID             network.PathID       `json:"pathId,omitempty"`
	Mode               network.Mode         `json:"mode,omitempty"`
	Transport          string               `json:"transport,omitempty"`
	EvidenceSource     string               `json:"evidenceSource,omitempty"`
	RelayBytes         uint64               `json:"relayBytes"`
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
	out := SessionSnapshot{
		QUICReuseHealth:    m.quicReuseHealth(),
		ObservedAt:         time.Now().UTC(),
		PendingHandshakes:  len(m.pending),
		RegisteredChannels: len(m.sessions),
		ChannelLimit:       maxActiveChannels,
		HandshakeLimit:     maxPendingHandshakes,
		Closed:             m.closed,
		RelayBytes:         m.relayBytes.Load(),
		Sessions:           make([]SessionState, 0, len(m.sessions)),
	}
	for c := range m.sessions {
		if !c.ready.Load() {
			continue
		}
		direction := "outbound"
		if c.incoming {
			direction = "inbound"
		}
		pathID, mode, transport, evidenceSource := c.pathMetadata()
		out.Sessions = append(out.Sessions, SessionState{
			ID:             c.sequence,
			Peer:           c.peer,
			Service:        c.service,
			Epoch:          c.epoch,
			Direction:      direction,
			PathID:         pathID,
			Mode:           mode,
			Transport:      transport,
			EvidenceSource: evidenceSource,
			ReadyAt:        c.readyAt,
			ReadBytes:      c.readBytes.Load(),
			WrittenBytes:   c.writtenBytes.Load(),
			LastReadAt:     activityTime(c.lastRead.Load()),
			LastWriteAt:    activityTime(c.lastWrite.Load()),
		})
	}
	sort.Slice(out.Sessions, func(i, j int) bool { return out.Sessions[i].ID < out.Sessions[j].ID })
	out.ReadyChannels = len(out.Sessions)
	// Populate top-level summary path metadata from the latest ready session that carries route evidence.
	for i := len(out.Sessions) - 1; i >= 0; i-- {
		s := out.Sessions[i]
		if s.PathID != "" || s.Mode != "" || s.Transport != "" || s.EvidenceSource != "" {
			out.PathID = s.PathID
			out.Mode = s.Mode
			out.Transport = s.Transport
			out.EvidenceSource = s.EvidenceSource
			break
		}
	}
	return out
}
