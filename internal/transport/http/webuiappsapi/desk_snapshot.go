package webuiappsapi

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/appproxyhealth"
	"github.com/madou1217/ai_home/internal/runtime/appproxyregion"
	"github.com/madou1217/ai_home/internal/runtime/appsessions"
	"github.com/madou1217/ai_home/internal/runtime/proxycontrol"
	"github.com/madou1217/ai_home/internal/transport/http/readview"
)

type deskLedger = readview.View[[]appsessions.Instance]

// Terminal attachment is meaningful only on the live desk, not in history.
type deskInstance struct {
	*appsessions.Instance
	Terminal *bool `json:"cliTerminal,omitempty"`
}

// Optional proxy diagnostics share one deadline from the start of the read.
// They must not consume the ledger budget or change which PIDs count as live.
const (
	deskProxyBudget  = 100 * time.Millisecond
	deskProxyTimeout = "本次探测超时，等待下次刷新"
)

// A guard-log request cannot follow a desk receipt. Bound its own
// wait as well, even when the OS is slow to read a file or inspect a PID.
func (handler *Handler) quickSnapshot(ctx context.Context) ([]appsessions.Instance, error) {
	wait, cancel := context.WithTimeout(ctx, readview.Budget)
	defer cancel()
	return handler.snapshot(wait)
}

func (handler *Handler) snapshot(ctx context.Context) ([]appsessions.Instance, error) {
	// Join only an in-flight observation. A fresh refresh never gets a
	// completed PID/TTY result from an earlier request.
	return handler.ledger.Get(ctx, 0, deskReadTimeout, handler.readLedger)
}

func (handler *Handler) readLedger(ctx context.Context) ([]appsessions.Instance, error) {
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
	probe, cancel := context.WithTimeout(ctx, deskProxyBudget)
	defer cancel()
	// Probe the resident proxy in parallel with the ledger. A late file read
	// must neither hold up the response nor write into it after timeout.
	ready := make(chan deskView, 1)
	go func() { ready <- probeDeskProxy(probe, handler.aiHomeDir) }()
	instances, err := handler.snapshot(ctx)
	if err != nil {
		return deskView{}, err
	}
	active, history := appsessions.SplitActive(instances)
	active = appproxyhealth.Enrich(probe, active)
	var view deskView
	select {
	case view = <-ready:
	case <-probe.Done():
		// A slow endpoint dial need not invalidate an already completed status.
		select {
		case view = <-ready:
		default:
			view.ProxyError = deskProxyTimeout
		}
	}
	view.ReadOnly = handler.readOnly
	view.HistoryCount = len(history)
	active = deskRegions(probe, active, handler.aiHomeDir, view.Proxy)
	active = enrichDeskCLIRoutes(active, handler.aiHomeDir)
	// Headless hosts and a newly opened desk must return an array even when idle.
	view.Instances = make([]deskInstance, len(active))
	for i := range active {
		view.Instances[i] = deskInstance{Instance: &active[i], Terminal: active[i].CLITerminal}
	}
	return view, nil
}

func probeDeskProxy(ctx context.Context, home string) deskView {
	client, err := proxycontrol.Load(home)
	if err != nil {
		return deskView{ProxyError: err.Error()}
	}
	status, err := client.Status(ctx)
	if errors.Is(err, context.DeadlineExceeded) {
		return deskView{ProxyError: deskProxyTimeout}
	}
	status.HTTPURL = stripURLUserinfo(status.HTTPURL)
	status.SOCKS5URL = stripURLUserinfo(status.SOCKS5URL)
	view := deskView{Proxy: status}
	if err != nil {
		view.ProxyError = err.Error()
	}
	return view
}

// Only missing regions require per-port metadata reads. EnrichWithStatus
// copies the rows, so a late result cannot mutate the returned ledger.
func deskRegions(ctx context.Context, rows []appsessions.Instance, home string, status proxycontrol.Status) []appsessions.Instance {
	for _, row := range rows {
		if !row.Proxied || row.ProxyRegion != "" || ctx.Err() != nil {
			continue
		}
		ready := make(chan []appsessions.Instance, 1)
		go func() { ready <- appproxyregion.EnrichWithStatus(rows, home, status) }()
		select {
		case enriched := <-ready:
			return enriched
		case <-ctx.Done():
			return rows
		}
	}
	return rows
}

// enrichDeskCLIRoutes refreshes live pool node labels for CLI sessions and
// marks legacy unreported CLI processes explicitly so the UI never labels them
// as direct.
func enrichDeskCLIRoutes(rows []appsessions.Instance, home string) []appsessions.Instance {
	if len(rows) == 0 {
		return rows
	}
	var poolState struct {
		Lanes map[string]string `json:"lanes"`
	}
	if home != "" {
		if raw, err := os.ReadFile(filepath.Join(home, "run", "egress-pool", "state.json")); err == nil {
			_ = json.Unmarshal(raw, &poolState)
		}
	}
	out := make([]appsessions.Instance, len(rows))
	copy(out, rows)
	for i := range out {
		row := &out[i]
		if row.Kind != "cli" {
			continue
		}
		if row.LaunchMode == "" && !row.Proxied && row.ProxyURL == "" && row.EgressLabel == "" {
			row.EgressMode = "legacy_unknown"
			row.EgressLabel = "未上报（旧进程）"
			continue
		}
		if row.EgressMode == "pool" && row.AccountRef != "" {
			if laneURL := poolState.Lanes[row.AccountRef]; laneURL != "" {
				row.ProxyURL = laneURL
				row.Proxied = true
			}
		}
		if row.EgressLabel == "" && row.LaunchMode == "relay" {
			row.EgressLabel = "中转 " + row.RelayURL
		}
	}
	return out
}
