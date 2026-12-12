package aihserver

import (
	"bytes"
	"context"
	"net/http"
	"time"

	n "github.com/madou1217/ai_home/core/network"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

// Periodic path probes arrive just after the 30s discovery TTL. Renew once
// before expiry, only after a real inbound receiver was admitted. A renewal
// never schedules another one, establishes local trust or extends a failed
// observation's lifetime. Both transport kinds can share the same slot.
func (b *clipboardFabricBridge) scheduleCoordinatorRenewal(kind string, d *coordinatorDiscovery) {
	b.coordinatorMu.Lock()
	defer b.coordinatorMu.Unlock()
	if d.cancelRenewal != nil {
		return
	}
	var slot string
	for k, current := range b.coordinators {
		if current == d {
			slot = k
			break
		}
	}
	if slot == "" {
		return
	}
	life, finish, ok := b.fabric.begin(b.fabric.ctx, coordinatorTTL)
	if !ok {
		return
	}
	life, stop := context.WithCancel(life)
	d.cancelRenewal = stop
	go func() {
		defer finish()
		defer stop()
		// Anchor this one-shot read to admission, not the previous refresh.
		// Otherwise each cycle moves the refresh seven seconds earlier.
		timer := time.NewTimer(coordinatorTTL - 7*time.Second)
		defer timer.Stop()
		select {
		case <-life.Done():
			return
		case <-timer.C:
		}
		ctx, cancel := context.WithTimeout(life, 5*time.Second)
		defer cancel()
		b.renewCoordinator(ctx, kind, slot, d)
	}()
}

func (b *clipboardFabricBridge) renewCoordinator(ctx context.Context, kind, slot string, old *coordinatorDiscovery) {
	b.coordinatorMu.Lock()
	current := b.coordinators[slot] == old
	b.coordinatorMu.Unlock()
	if !current || ctx.Err() != nil {
		return
	}
	fresh := &coordinatorDiscovery{target: old.target, epoch: old.epoch}
	verified := false
	defer func() {
		b.coordinatorMu.Lock()
		defer b.coordinatorMu.Unlock()
		if b.coordinators[slot] != old {
			return
		}
		// A failed renewal cannot be a cache hit, even within the old TTL.
		// If it already expired, foreground discovery can replace it at any
		// time; only a newly verified observation gets a new timestamp.
		if !verified || ctx.Err() != nil {
			b.forgetCoordinatorLocked(old)
			return
		}
		fresh.checkedAt = time.Now()
		b.coordinators[slot] = fresh
	}()
	target, key, err := b.coordinatorTarget(ctx, kind)
	if err != nil || target != old.target {
		return
	}
	service := nf.RelayService
	if kind == "rendezvous" {
		service = nf.RendezvousService
	}
	trusted := func() bool {
		t, err := b.fabric.store.Get(ctx, old.node)
		return err == nil && t.State == n.Trusted && t.Epoch == old.epoch && t.AllowedServices[service] && bytes.Equal(t.Key, old.publicKey)
	}
	if !trusted() {
		return
	}
	// A speculative refresh must not pair, grant scopes or change remote
	// trust. The normal POST is still required on the first actual use.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.endpoint+"/v1/management/webui/clipboard/sync/peer-info", nil)
	if err != nil || b.readCoordinator(req, kind, key, fresh) != nil {
		return
	}
	verified = fresh.node == old.node && bytes.Equal(fresh.publicKey, old.publicKey) && fresh.listener(kind) != "" && trusted()
}
