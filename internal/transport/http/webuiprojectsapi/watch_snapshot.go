package webuiprojectsapi

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"time"

	"github.com/madou1217/ai_home/internal/transport/http/readview"
	"github.com/madou1217/ai_home/internal/webuiremoteworkspace"
)

// A request belongs to the next scan, never to one already reading provider
// data. A write racing the scan must be reflected by a subsequent frame.
type snapshotRequest struct {
	done        chan struct{}
	broadcasted bool
}

func (request *snapshotRequest) finish(broadcasted bool) {
	if request != nil {
		request.broadcasted = broadcasted
		close(request.done)
	}
}

func (hub *projectWatchHub) requestSnapshot(write bool) *snapshotRequest {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if write {
		// Don't replay a removed project to a reconnecting subscriber or
		// publish an older scan. Plain refreshes must not starve each other.
		hub.epoch++
		hub.snapshot = nil
	}
	if hub.closed || len(hub.subscribers) == 0 {
		return nil
	}
	if hub.requested == nil {
		// Don't wait for the ordinary two-second file event throttle. Give
		// simultaneous tabs one short window to share the same fresh scan.
		if hub.timer != nil {
			hub.timer.Stop()
			hub.timer = nil
		}
		hub.requested = &snapshotRequest{done: make(chan struct{})}
		hub.scheduleLocked(5 * time.Millisecond)
	}
	return hub.requested
}

func (hub *projectWatchHub) cancelScheduledLocked() {
	if hub.timer != nil {
		hub.timer.Stop()
		hub.timer = nil
	}
	hub.requested.finish(false)
	hub.requested = nil
}

// refreshMu serializes scans. Keep provider discovery, comparison and encoding
// out of hub.mu so subscriptions, writes and HTTP acknowledgements stay cheap.
func (hub *projectWatchHub) refreshSnapshot(epoch uint64, force bool) bool {
	hub.mu.Lock()
	if hub.closed || !hub.active || hub.epoch != epoch {
		hub.mu.Unlock()
		return false
	}
	previous, complete := hub.snapshot, hub.lastComplete
	retrying := hub.snapshotRetry && !force
	hub.snapshotRetry = false
	hub.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), hub.handler.scanTimeout)
	defer cancel()
	handler := hub.handler
	state, err := loadProjectState(ctx, handler.aiHomeDir)
	if err != nil {
		hub.retrySnapshot(epoch, retrying)
		return false
	}
	workspaces, err := webuiremoteworkspace.LoadWorkspaces(ctx, handler.aiHomeDir)
	if err != nil {
		hub.retrySnapshot(epoch, retrying)
		return false
	}
	providers, truncated := handler.scanProjects(ctx, state, aggregateOptions{})
	truncated = truncated || ctx.Err() != nil
	if truncated && complete != nil {
		// Keep complete session lists, not the old visibility/remote overlay.
		// In particular, a slow scan must never undo a project removal.
		providers = complete
	} else {
		for i := range providers {
			providers[i].Sessions = slices.Clone(providers[i].Sessions)
		}
	}
	projects := applyProjectOverlay(handler.aiHomeDir, providers, state, workspaces, aggregateOptions{})
	changed := previous == nil || previous.Truncated != truncated || !reflect.DeepEqual(previous.Projects, projects)

	hub.mu.Lock()
	if hub.closed || !hub.active || hub.epoch != epoch {
		hub.mu.Unlock()
		return false
	}
	hub.lastSnapshotTime = time.Now()
	if !truncated {
		hub.lastComplete = providers
	}
	if changed {
		hub.revision++
		hub.snapshot = &watchSnapshotEvent{
			Type: "snapshot", Revision: hub.revision, UpdatedAt: hub.lastSnapshotTime.UnixMilli(),
			Projects: projects, Truncated: truncated,
		}
	}
	event := hub.snapshot
	hub.mu.Unlock()
	if truncated {
		hub.retrySnapshot(epoch, retrying)
	}
	if !changed && !force {
		return false
	}
	payload, err := json.Marshal(event)
	return err == nil && hub.broadcast(payload, event)
}

// Allow one recovery even for the initial subscription. A failed recovery
// must not turn an idle watch into an unbounded polling loop.
func (hub *projectWatchHub) retrySnapshot(epoch uint64, retrying bool) {
	if retrying {
		return
	}
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if hub.epoch == epoch && hub.active && !hub.closed {
		hub.snapshotDirty = true
		hub.snapshotRetry = true
		hub.scheduleLocked(hub.coalesce())
	}
}

type snapshotDelivery struct {
	broadcasted bool
	pending     bool
}

// Bound the caller's wait, not the shared job. 202 acknowledges the request;
// only an SSE enqueue counts as a broadcast. Never poll or repeat a POST.
func requestSnapshots(ctx context.Context, write bool, hubs ...*projectWatchHub) (result snapshotDelivery) {
	ctx, cancel := context.WithTimeout(ctx, readview.Budget)
	defer cancel()
	requests := make([]*snapshotRequest, 0, len(hubs))
	for _, hub := range hubs {
		if request := hub.requestSnapshot(write); request != nil {
			requests = append(requests, request)
		}
	}
	for _, request := range requests {
		select {
		case <-request.done:
		case <-ctx.Done():
		}
		// A slow hub must not hide a delivery by a faster one when the
		// shared deadline fires. Only read the result after done closes.
		select {
		case <-request.done:
			result.broadcasted = result.broadcasted || request.broadcasted
		default:
			result.pending = true
		}
	}
	return result
}

func (handler *Handler) serveSnapshot(w http.ResponseWriter, r *http.Request) {
	requestedAt := time.Now().UnixMilli()
	result := requestSnapshots(r.Context(), false, handler.watch())
	if r.Context().Err() != nil {
		return
	}
	writeJSON(w, http.StatusAccepted, struct {
		OK          bool  `json:"ok"`
		Accepted    bool  `json:"accepted"`
		Broadcasted bool  `json:"broadcasted"`
		Pending     bool  `json:"pending,omitempty"`
		RequestedAt int64 `json:"requestedAt"`
	}{
		OK:          true,
		Accepted:    true,
		Broadcasted: result.broadcasted,
		Pending:     result.pending,
		RequestedAt: requestedAt,
	})
}
