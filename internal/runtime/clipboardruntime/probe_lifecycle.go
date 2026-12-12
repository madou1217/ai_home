package clipboardruntime

import (
	"context"
	"crypto/sha256"
	"maps"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
)

// ProbeTarget is a revision of route selection, not a copy of transfer settings
// or credentials. It also distinguishes A -> B -> A while a probe is in flight.
type ProbeTarget struct {
	revision             uint64
	manualRevision       uint64 // never part of probe equality
	identity             [sha256.Size]byte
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
func (s *Syncer) ObserveProbeTarget(ctx context.Context, settings clipboard.Settings) (target ProbeTarget, routeChanged, syncChanged bool) {
	// The same profile ID can be reassigned to a different server. Invalidate
	// both previously verified paths and command receipts on that transition.
	var identity [sha256.Size]byte
	if id := settings.SyncTargetProfileID; id != "" && s.ResolveProfile != nil {
		if endpoint, key, err := s.ResolveProfile(ctx, id); err == nil {
			identity = profileIdentity(endpoint, key)
		}
	}
	s.fabricMu.Lock()
	defer s.fabricMu.Unlock()
	if ctx.Err() != nil {
		return ProbeTarget{}, false, false
	}
	routeChanged = !s.probeTarget.matches(settings) || s.probeTarget.identity != identity
	syncChanged = s.manualTarget.observe(settings, routeChanged)
	if !routeChanged {
		s.probeTarget.manualRevision = s.manualTarget.revision
		return s.probeTarget, false, syncChanged
	}
	s.probeTarget = ProbeTarget{
		revision: s.probeTarget.revision + 1, manualRevision: s.manualTarget.revision, identity: identity,
		profileID: settings.SyncTargetProfileID, preferred: settings.PreferredTransport, profiles: maps.Clone(settings.TransportProfiles),
	}
	s.lastProbeAt = time.Time{}
	s.httpRoutes = nil
	s.peerBinding = nil
	s.meter.ClearPeerBinding(settings.PreferredTransport)
	return s.probeTarget, true, syncChanged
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
