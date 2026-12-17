package webuiterminalapi

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/terminalsession"
)

const (
	nativeProbeInterval = 100 * time.Millisecond
	nativeIdleInterval  = 750 * time.Millisecond
	nativeProbeTimeout  = 750 * time.Millisecond
)

// A viewer owns one borrowed PTY, not the tmux session. Only watch runs
// ClientName probes; input and output wait on the same generation without
// holding any handler, mux or PTY locks. A failed probe revokes this ID for good.
type nativeViewer struct {
	handler *Handler
	pane    *persistent.LivePane
	id, key string
	pid     int
	ctx     context.Context
	cancel  context.CancelFunc
	wake    chan struct{}

	mu      sync.Mutex
	checked time.Time // start, not completion, of the last successful probe
	updated chan struct{}
}

func newNativeViewer(handler *Handler, pane *persistent.LivePane, snapshot terminalsession.Snapshot, checked time.Time) *nativeViewer {
	ctx, cancel := context.WithCancel(context.Background())
	return &nativeViewer{
		handler: handler, pane: pane, id: snapshot.ID, key: snapshot.Key, pid: snapshot.ProcessID,
		ctx: ctx, cancel: cancel, wake: make(chan struct{}), checked: checked, updated: make(chan struct{}),
	}
}

func (viewer *nativeViewer) matches(snapshot terminalsession.Snapshot) bool {
	return viewer.id == snapshot.ID && viewer.key == snapshot.Key && viewer.pid == snapshot.ProcessID
}

func (handler *Handler) viewerFor(snapshot terminalsession.Snapshot) *nativeViewer {
	handler.mu.Lock()
	defer handler.mu.Unlock()
	meta := handler.meta[snapshot.ID]
	if meta == nil || meta.native == nil || !meta.native.matches(snapshot) {
		return nil
	}
	return meta.native
}

func (viewer *nativeViewer) watch() {
	for {
		// Only this goroutine advances checked. Bound the rate even with
		// continuous output and keep checking if the client goes quiet.
		select {
		case <-viewer.ctx.Done():
			return
		case <-time.After(time.Until(viewer.checked.Add(nativeIdleInterval))):
		case <-viewer.wake:
			if delay := time.Until(viewer.checked.Add(nativeProbeInterval)); delay > 0 {
				select {
				case <-viewer.ctx.Done():
					return
				case <-time.After(delay):
				}
			}
		}
		started := time.Now()
		ctx, cancel := context.WithTimeout(viewer.ctx, nativeProbeTimeout)
		ok := viewer.pane.ClientName(ctx, viewer.pid) != "" && ctx.Err() == nil
		cancel()
		if !ok {
			viewer.release()
			return
		}
		viewer.mu.Lock()
		viewer.checked = started
		close(viewer.updated)
		viewer.updated = make(chan struct{})
		viewer.mu.Unlock()
	}
}

// confirm joins an in-flight check or wakes the sole checker. Cancelling a
// request must not cancel the shared probe or another tab's subscription.
func (viewer *nativeViewer) confirm(ctx context.Context, since time.Time) bool {
	for {
		viewer.mu.Lock()
		checked, updated := viewer.checked, viewer.updated
		viewer.mu.Unlock()
		if ctx.Err() != nil || viewer.ctx.Err() != nil {
			return false
		}
		if !checked.Before(since) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-viewer.ctx.Done():
			return false
		case <-updated:
		case viewer.wake <- struct{}{}:
		}
	}
}

func (viewer *nativeViewer) release() {
	viewer.cancel()
	handler := viewer.handler
	handler.mu.Lock()
	if meta := handler.meta[viewer.id]; meta == nil || meta.native != viewer {
		handler.mu.Unlock()
		return
	}
	delete(handler.meta, viewer.id)
	handler.mu.Unlock()
	// Attach and Kill also accept aliases. Never release by a public key,
	// or kill a replacement after this particular PTY has already exited.
	if current, err := handler.sessions.Attach(viewer.id); err == nil && viewer.matches(current) {
		_ = handler.sessions.Kill(viewer.id)
	}
}

// Only ordinary terminals may be used without a viewer. Require a probe started
// after this action resolved its viewer. Never reuse a lease obtained before
// the input arrived. The PTY write itself is not atomic with tmux.
func (handler *Handler) actionViewer(ctx context.Context, ref string) (*nativeViewer, bool) {
	if ref == "" || strings.HasPrefix(ref, nativeSessionPrefix) {
		return nil, false
	}
	snapshot, err := handler.sessions.Attach(ref)
	if err != nil {
		return nil, false
	}
	if !strings.HasPrefix(snapshot.Key, nativeSessionPrefix) {
		return nil, true
	}
	viewer := handler.viewerFor(snapshot)
	return viewer, viewer != nil && snapshot.ID == ref && viewer.confirm(ctx, time.Now())
}

// A subscription has a single reader. Only the frame just read and the FIFO
// prefix already queued BEFORE the probe may pass on that result. Later bytes
// (including a replacement pane's first repaint) need a subsequent check.
type nativeOutput struct {
	viewer    *nativeViewer
	remaining int
}

func (output *nativeOutput) allow(ctx context.Context, frames <-chan terminalsession.Frame) bool {
	if output.viewer == nil {
		return true
	}
	if output.remaining > 0 {
		output.remaining--
		return output.viewer.ctx.Err() == nil
	}
	output.remaining = len(frames)
	return output.viewer.confirm(ctx, time.Now())
}
