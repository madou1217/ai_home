package clipboardruntime

import (
	"context"
	"maps"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
)

// ProbeTarget is a revision of route selection, not a copy of transfer settings
// or credentials. It also distinguishes A -> B -> A while a probe is in flight.
type ProbeTarget struct {
	revision             uint64
	profileID, preferred string
	profiles             map[string]string
}

func (t ProbeTarget) matches(settings clipboard.Settings) bool {
	return t.profileID == settings.SyncTargetProfileID && t.preferred == settings.PreferredTransport && maps.Equal(t.profiles, settings.TransportProfiles)
}

func (t ProbeTarget) SameRevision(other ProbeTarget) bool {
	return t.revision == other.revision
}

// ObserveProbeTarget is called with serialized reads of persisted settings.
func (s *Syncer) ObserveProbeTarget(settings clipboard.Settings) (ProbeTarget, bool) {
	s.fabricMu.Lock()
	defer s.fabricMu.Unlock()
	if s.probeTarget.matches(settings) {
		return s.probeTarget, false
	}
	s.probeTarget = ProbeTarget{revision: s.probeTarget.revision + 1, profileID: settings.SyncTargetProfileID, preferred: settings.PreferredTransport, profiles: maps.Clone(settings.TransportProfiles)}
	s.lastProbeAt = time.Time{}
	s.httpRoutes = nil
	s.peerBinding = nil
	s.meter.ClearPeerBinding(settings.PreferredTransport)
	return s.probeTarget, true
}

// Background probes outlive a single sync pass, but never the store. Register
// all callers (including a synchronous POST) before they can touch the store.
type probeLifecycle struct {
	mu     sync.Mutex
	wg     sync.WaitGroup
	ctx    context.Context
	cancel context.CancelFunc
	closed bool
}

func (l *probeLifecycle) begin(parent context.Context, timeout time.Duration) (context.Context, func(), bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || parent.Err() != nil {
		return nil, nil, false
	}
	if l.ctx == nil {
		l.ctx, l.cancel = context.WithCancel(context.Background())
	}
	l.wg.Add(1)
	ctx, cancel := context.WithTimeout(parent, timeout)
	stop := context.AfterFunc(l.ctx, cancel)
	return ctx, func() {
		stop()
		cancel()
		l.wg.Done()
	}, true
}

func (s *Syncer) CloseProbes() {
	l := &s.probeLife
	l.mu.Lock()
	l.closed = true
	if l.cancel != nil {
		l.cancel()
	}
	l.mu.Unlock()
	l.wg.Wait()
}
