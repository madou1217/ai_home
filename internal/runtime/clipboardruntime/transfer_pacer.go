package clipboardruntime

import (
	"context"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

// allEndpointsLoopbackTunnel returns true when every HTTP fallback endpoint is
// a local SSH port-forward loopback (127.0.0.1 / localhost on a non-9527 port).
func allEndpointsLoopbackTunnel(endpoints []string) bool {
	if len(endpoints) == 0 {
		return false
	}
	for _, raw := range endpoints {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil {
			return false
		}
		host := strings.ToLower(u.Hostname())
		port := u.Port()
		if (host != "127.0.0.1" && host != "localhost" && host != "::1") || port == "" || port == "9527" {
			return false
		}
	}
	return true
}

// adaptiveTransferPacer implements lightweight delay-based AIMD pacing (Vegas/BBR-style)
// for SSH-backed HTTP bulk fallback so large file uploads never induce router
// bufferbloat or starve real-time Remote Desktop / Moonlight traffic.
type adaptiveTransferPacer struct {
	enabled      bool
	minChunkMs   atomic.Int64
	pauseMs      atomic.Int64
	consecSmooth atomic.Int32
}

func newAdaptiveTransferPacer(enabled bool) *adaptiveTransferPacer {
	return &adaptiveTransferPacer{enabled: enabled}
}

func (p *adaptiveTransferPacer) Wait(ctx context.Context) error {
	if p == nil || !p.enabled {
		return nil
	}
	ms := p.pauseMs.Load()
	if ms <= 0 {
		return nil
	}
	timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (p *adaptiveTransferPacer) Observe(dur time.Duration, ok bool) {
	if p == nil || !p.enabled {
		return
	}
	ms := dur.Milliseconds()
	if ms < 1 {
		ms = 1
	}
	if !ok {
		p.consecSmooth.Store(0)
		cur := p.pauseMs.Load()
		next := cur + 120
		if next > 400 {
			next = 400
		}
		p.pauseMs.Store(next)
		return
	}

	baseline := p.minChunkMs.Load()
	if baseline == 0 || ms < baseline {
		p.minChunkMs.Store(ms)
		baseline = ms
	}
	// Detect bufferbloat onset: chunk latency > 2.2x baseline AND > 260ms.
	threshold := baseline * 22 / 10
	if threshold < 260 {
		threshold = 260
	}
	if ms > threshold {
		p.consecSmooth.Store(0)
		cur := p.pauseMs.Load()
		next := cur + 45
		if ms > threshold*2 {
			next += 60
		}
		if next > 280 {
			next = 280
		}
		p.pauseMs.Store(next)
		return
	}

	// Link is clean: decay pacing smoothly back to zero after 2 consecutive healthy chunks.
	if p.consecSmooth.Add(1) >= 2 {
		cur := p.pauseMs.Load()
		if cur > 0 {
			next := cur / 2
			if next < 15 {
				next = 0
			}
			p.pauseMs.Store(next)
		}
	}
}
