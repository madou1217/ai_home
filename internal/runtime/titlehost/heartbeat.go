package titlehost

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// Heartbeat monitors a renderer loop's progress. Facts lookups in the title
// renderer can block on slow filesystem or database I/O; when the loop stops
// advancing for timeout, onStall runs once so the supervising host can restart
// the renderer with fresh facts instead of freezing the title forever.
type Heartbeat struct {
	timeout  time.Duration
	interval time.Duration
	onStall  func()
	last     atomic.Int64
	once     sync.Once
}

// NewHeartbeat creates a progress watchdog. Zero or negative durations use the
// production defaults (15s stall timeout, 1s check interval).
func NewHeartbeat(timeout, interval time.Duration, onStall func()) *Heartbeat {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	if interval <= 0 {
		interval = time.Second
	}
	heartbeat := &Heartbeat{timeout: timeout, interval: interval, onStall: onStall}
	heartbeat.last.Store(time.Now().UnixNano())
	return heartbeat
}

// Beat records forward progress from the renderer loop.
func (h *Heartbeat) Beat() {
	if h == nil {
		return
	}
	h.last.Store(time.Now().UnixNano())
}

// Start runs the watchdog until ctx is done or a stall is detected.
func (h *Heartbeat) Start(ctx context.Context) {
	if h == nil {
		return
	}
	h.Beat()
	go func() {
		ticker := time.NewTicker(h.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				last := time.Unix(0, h.last.Load())
				if time.Since(last) <= h.timeout {
					continue
				}
				fired := false
				h.once.Do(func() { fired = true })
				if fired && h.onStall != nil {
					h.onStall()
				}
				return
			}
		}
	}()
}
