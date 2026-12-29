// Package readview coalesces expensive host discovery. A cold GET can report
// pending without fabricating an empty result or aborting the shared probe.
package readview

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"
)

const Budget = 165 * time.Millisecond

// WaitBudget preserves the synchronous contract for older clients. Only
// discovery-aware readers can safely distinguish a 202 from a finished list.
func WaitBudget(r *http.Request) (context.Context, context.CancelFunc) {
	return WaitUpTo(r, Budget)
}

// WaitUpTo lets a discovery route reserve a different part of its response
// budget for producing the complete result. Synchronous callers never poll.
func WaitUpTo(r *http.Request, budget time.Duration) (context.Context, context.CancelFunc) {
	if r.URL.Query().Get("async") == "1" {
		return context.WithTimeout(r.Context(), budget)
	}
	return context.WithCancel(r.Context())
}

// View is local to a handler and a particular resource. Values must be
// immutable after publication. Clear disconnects an obsolete in-flight read.
type View[T any] struct {
	mu       sync.Mutex
	current  *flight[T]
	previous *flight[T]
}

type flight[T any] struct {
	cancel context.CancelFunc
	ready  chan struct{}
	value  T
	err    error
	at     time.Time
}

func (v *View[T]) Clear() {
	v.mu.Lock()
	if v.current != nil {
		v.current.cancel()
	}
	v.current = nil
	v.previous = nil
	v.mu.Unlock()
}

// Get starts at most one probe per view. Waiting callers may leave without
// canceling other readers; the probe has a separate upper bound.
func (v *View[T]) Get(ctx context.Context, ttl, timeout time.Duration, load func(context.Context) (T, error)) (T, error) {
	return v.Read(ctx, ttl, 0, timeout, load)
}

// Read may return a previously verified snapshot during revalidation, but
// never beyond maxAge. Empty and failed reads do not constitute a snapshot.
func (v *View[T]) Read(ctx context.Context, ttl, maxAge, timeout time.Duration, load func(context.Context) (T, error)) (T, error) {
	v.mu.Lock()
	f := v.current
	if f == nil || (!f.at.IsZero() && time.Since(f.at) >= ttl) {
		probe, cancel := context.WithTimeout(context.Background(), timeout)
		f = &flight[T]{ready: make(chan struct{}), cancel: cancel}
		v.current = f
		go func() {
			defer cancel()
			defer func() {
				if recover() != nil {
					f.err = errors.New("host discovery failed")
				}
				v.mu.Lock()
				if f.err != nil {
					// Failed reads are not snapshots: detach this flight so the next
					// caller starts a fresh probe instead of replaying the error for ttl.
					if v.current == f {
						v.current = nil
					}
				} else {
					f.at = time.Now()
					if v.current == f && maxAge > 0 {
						v.previous = f
					}
				}
				close(f.ready)
				v.mu.Unlock()
			}()
			// Respect load's own result: data it produced is usable even if a slow
			// probe crossed its upper bound on the way back.
			f.value, f.err = load(probe)
		}()
	}
	if prev := v.previous; maxAge > 0 && prev != nil && time.Since(prev.at) < maxAge && f.at.IsZero() {
		v.mu.Unlock()
		return prev.value, nil
	}
	v.mu.Unlock()
	select {
	case <-f.ready:
		return f.value, f.err
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}

// Pending is intentionally distinct from both failure and a completed list.
// Only idempotent reads may poll; the caller must preserve its device scope.
func Pending(w http.ResponseWriter) {
	PendingAfter(w, 35*time.Millisecond)
}

// PendingAfter permits an immediate follow-up only for a route that joins the
// existing in-flight discovery and waits again rather than starting a new one.
func PendingAfter(w http.ResponseWriter, delay time.Duration) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"pending": true, "kind": "host_discovery", "retryAfterMs": delay.Milliseconds(), "message": "正在探测运行状态",
	})
}
