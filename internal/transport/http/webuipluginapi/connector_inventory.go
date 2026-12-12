package webuipluginapi

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/pluginerr"
	"github.com/madou1217/ai_home/internal/runtime/pluginhost"
	"github.com/madou1217/ai_home/internal/transport/http/readview"
)

// The filter is a set of contributions, not just the active device. Never
// let discovery of an unrelated plugin delay the selected plugin's panel.
type connectorInventory struct {
	running int
	mu      sync.Mutex
	closed  bool
	views   map[uint64]*connectorView
	workers sync.WaitGroup
}

type connectorView struct {
	generation int64
	lastUse    time.Time
	finished   time.Time
	read       readview.View[[]pluginhost.NetworkConnectorView]
}

func (i *connectorInventory) invalidate() {
	i.mu.Lock()
	defer i.mu.Unlock()
	for _, v := range i.views {
		v.read.Clear()
	}
	clear(i.views)
}

func (i *connectorInventory) close() {
	i.mu.Lock()
	i.closed = true
	i.mu.Unlock()
	i.invalidate()
	i.workers.Wait()
}

var errConnectorsChanged = errors.New("connector inventory changed")

func (i *connectorInventory) load(ctx context.Context, host *pluginhost.Service, filter []string) ([]pluginhost.NetworkConnectorView, error) {
	generation, key, err := host.ConnectorInventoryKey(filter)
	if err != nil {
		return nil, err
	}
	i.mu.Lock()
	if i.closed {
		i.mu.Unlock()
		return nil, pluginerr.New("plugin_runtime_unavailable", "")
	}
	if key == 0 {
		i.mu.Unlock()
		return []pluginhost.NetworkConnectorView{}, nil
	}
	if i.views == nil {
		i.views = make(map[uint64]*connectorView)
	}
	for k, view := range i.views {
		if generation != view.generation || time.Since(view.lastUse) > 26*time.Second || (!view.finished.IsZero() && time.Since(view.finished) >= time.Second) {
			view.read.Clear()
			delete(i.views, k)
		}
	}
	v := i.views[key]
	if v == nil {
		if len(i.views) >= 16 {
			i.mu.Unlock()
			return nil, pluginerr.New("network_connector_busy", "")
		}
		v = &connectorView{generation: generation}
		i.views[key] = v
	}
	v.lastUse = time.Now()
	i.mu.Unlock()

	// A delayed GET must not cancel the shared plugin RPC. Keep the finished
	// result just long enough for the next poll, not as a long-lived status.
	rows, err := v.read.Get(ctx, 750*time.Millisecond, 25*time.Second, func(probe context.Context) ([]pluginhost.NetworkConnectorView, error) {
		i.mu.Lock()
		if i.closed || i.views[key] != v {
			i.mu.Unlock()
			return nil, errConnectorsChanged
		}
		// Invalidating a view is not proof that its RPC has already exited.
		if i.running >= 16 {
			i.mu.Unlock()
			return nil, pluginerr.New("network_connector_busy", "")
		}
		i.running++
		v.finished = time.Time{}
		i.workers.Add(1)
		i.mu.Unlock()
		defer func() {
			i.mu.Lock()
			i.running--
			v.finished = time.Now()
			i.mu.Unlock()
			i.workers.Done()
		}()
		return host.ListNetworkConnectorsFor(probe, filter)
	})
	i.mu.Lock()
	current := i.views[key] == v
	i.mu.Unlock()
	if next, _, checkErr := host.ConnectorInventoryKey(filter); checkErr != nil {
		return nil, checkErr
	} else if !current || next != generation {
		return nil, errConnectorsChanged
	}
	return rows, err
}

func (h *Handler) handleNetworkConnectors(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	if h.hostService == nil {
		writePluginErrorJSON(w, http.StatusServiceUnavailable, "plugin_runtime_unavailable", "Go 插件宿主未装配")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	var connectors []pluginhost.NetworkConnectorView
	var err error
	if h.connectorOperations != nil && q.Get("async") == "1" {
		ctx, cancel := readview.WaitBudget(r)
		defer cancel()
		connectors, err = h.connectorOperations.inventory.load(ctx, h.hostService, q["contributionId"])
		if ctx.Err() != nil || errors.Is(err, errConnectorsChanged) {
			readview.Pending(w)
			return
		}
	} else {
		connectors, err = h.hostService.ListNetworkConnectorsFor(r.Context(), q["contributionId"])
	}
	if err != nil {
		writeNetworkConnectorDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "connectors": connectors})
}
