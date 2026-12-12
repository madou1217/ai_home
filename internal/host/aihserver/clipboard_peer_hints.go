package aihserver

import (
	"context"
	"time"

	cr "github.com/madou1217/ai_home/internal/runtime/clipboardruntime"
)

// The device identity and live listener set are mandatory. Tailscale, WG and
// external NAT mappings are optional hints: never invent them or wait several
// seconds for a STUN exchange on an authenticated peer-info/peer-pair request.
func (b *clipboardFabricBridge) peerAdvertisement(ctx context.Context) cr.PeerTransportInfo {
	hints, cancel := context.WithTimeout(ctx, 110*time.Millisecond)
	defer cancel()
	return b.peerInfo(ctx, hints)
}

// The three probes only update their own fields under b.mu. Stale readers
// get the last observation while a single refresh runs. Only cold readers
// need the completion signal, and canceling a reader never cancels its peers.
func (b *clipboardFabricBridge) refreshPeerHints() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.refreshHintLocked(&b.tsRefresh, b.tsCacheAt, time.Minute, 3*time.Second, func(ctx context.Context) { b.probeTailscaleNow(ctx) })
	b.refreshHintLocked(&b.wgRefresh, b.wgCacheAt, time.Minute, 2*time.Second, func(ctx context.Context) { b.probeWireGuardNow(ctx) })
	if b.fabric != nil && b.fabric.p2p != nil {
		ttl := time.Minute
		if b.stunPublicIPv4 == "" {
			ttl = 10 * time.Second
		}
		b.refreshHintLocked(&b.stunRefresh, b.stunCacheAt, ttl, 6*time.Second, func(ctx context.Context) { b.probeSTUNNow(ctx) })
	}
}

func (b *clipboardFabricBridge) refreshHintLocked(slot *chan struct{}, last time.Time, ttl, budget time.Duration, probe func(context.Context)) {
	if *slot != nil || time.Since(last) < ttl {
		return
	}
	parent := context.Background()
	if b.fabric != nil && b.fabric.ctx != nil {
		parent = b.fabric.ctx
	}
	if parent.Err() != nil {
		return
	}
	*slot = make(chan struct{})
	go func() {
		ctx, cancel := context.WithTimeout(parent, budget)
		defer cancel()
		probe(ctx)
		b.mu.Lock()
		close(*slot)
		*slot = nil
		b.mu.Unlock()
	}()
}

func waitHint(ctx context.Context, cold bool, done <-chan struct{}) {
	if cold && done != nil {
		select {
		case <-done:
		case <-ctx.Done():
		}
	}
}

func (b *clipboardFabricBridge) detectTailscale(ctx context.Context) (string, string, string) {
	b.refreshPeerHints()
	b.mu.RLock()
	cold, done := b.tsCacheAt.IsZero(), b.tsRefresh
	b.mu.RUnlock()
	waitHint(ctx, cold, done)
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.tsCacheAt.IsZero() {
		return "", "", "Tailscale 探测中"
	}
	return b.tsCacheState, b.tsCacheIP, b.tsCacheDetail
}

func (b *clipboardFabricBridge) detectWireGuard(ctx context.Context) (string, string, string) {
	b.refreshPeerHints()
	b.mu.RLock()
	cold, done := b.wgCacheAt.IsZero(), b.wgRefresh
	b.mu.RUnlock()
	waitHint(ctx, cold, done)
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.wgCacheBin, b.wgCacheIface, b.wgCacheIP
}

func (b *clipboardFabricBridge) detectSTUN(ctx context.Context) (string, bool) {
	b.refreshPeerHints()
	b.mu.RLock()
	cold, done := b.stunCacheAt.IsZero(), b.stunRefresh
	b.mu.RUnlock()
	waitHint(ctx, cold, done)
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.stunPublicIPv4, b.stunPortPreserve
}
