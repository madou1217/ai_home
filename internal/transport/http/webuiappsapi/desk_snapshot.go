package webuiappsapi

import (
	"context"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/appproxyhealth"
	"github.com/madou1217/ai_home/internal/runtime/appproxyregion"
	"github.com/madou1217/ai_home/internal/runtime/appsessions"
	"github.com/madou1217/ai_home/internal/runtime/proxycontrol"
)

// Reserve the rest of the 300 ms response budget for auth, encoding and delivery.
const deskReadBudget = 200 * time.Millisecond

func (handler *Handler) snapshot(ctx context.Context) ([]appsessions.Instance, error) {
	ctx, cancel := context.WithTimeout(ctx, deskReadBudget)
	defer cancel()
	store := appsessions.New(handler.aiHomeDir)
	rows, err := store.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	// A slow child shutdown must not hold a GET open. List takes the writer
	// lock and re-checks ownership and the exit grace period before cleanup.
	for i := range rows {
		row := &rows[i]
		row.PIDStarts, row.ProxyStart, row.GuardStart = nil, 0, 0
		row.ProxyURL = sanitizedProxyURL(row.ProxyURL)
		if handler.readOnly {
			// Reconcile tracked PIDs, but never reap guards or proxy processes.
			continue
		}
		discover := !row.Manual && (row.Status == appsessions.StatusUnknown || row.Status == appsessions.StatusStarting)
		reap := !row.ActiveNow() && (row.ProxyPID > 0 || row.GuardPID > 0) && time.Since(time.UnixMilli(row.ExitedAtMs)) >= 3*time.Second
		if discover || reap {
			if handler.maintenance.CompareAndSwap(false, true) {
				go func() {
					defer handler.maintenance.Store(false)
					_, _ = store.List(context.Background())
				}()
			}
		}
	}
	return rows, nil
}

func (handler *Handler) deskView(ctx context.Context) (deskView, error) {
	ctx, cancel := context.WithTimeout(ctx, deskReadBudget)
	defer cancel()
	// Probe the resident proxy in parallel with the ledger, not once per row.
	view := deskView{ReadOnly: handler.readOnly}
	ready := make(chan struct{})
	go func() {
		defer close(ready)
		client, err := proxycontrol.Load(handler.aiHomeDir)
		if err == nil {
			view.Proxy, err = client.Status(ctx)
			view.Proxy.HTTPURL = stripURLUserinfo(view.Proxy.HTTPURL)
			view.Proxy.SOCKS5URL = stripURLUserinfo(view.Proxy.SOCKS5URL)
		}
		if err != nil {
			view.ProxyError = err.Error()
		}
	}()
	instances, err := handler.snapshot(ctx)
	if err != nil {
		return deskView{}, err
	}
	active, history := appsessions.SplitActive(instances)
	active = appproxyhealth.Enrich(ctx, active)
	<-ready
	view.HistoryCount = len(history)
	view.Instances = appproxyregion.EnrichWithStatus(active, handler.aiHomeDir, view.Proxy)
	return view, nil
}
