package aihserver

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
	"github.com/madou1217/ai_home/core/filehash"
	"github.com/madou1217/ai_home/internal/adapters/clipboardstore"
	"github.com/madou1217/ai_home/internal/adapters/networktransport"
	"github.com/madou1217/ai_home/internal/runtime/clipboardio"
	"github.com/madou1217/ai_home/internal/runtime/clipboardruntime"
	"github.com/madou1217/ai_home/internal/runtime/clipboardsource"
	"github.com/madou1217/ai_home/internal/runtime/sshtunnel"
	"github.com/madou1217/ai_home/internal/transport/http/webuiclipboardapi"
)

// clipboardRuntime owns the clipboard store, service, capture loop, and syncer.
type clipboardRuntime struct {
	store   *clipboardstore.Store
	service *clipboard.Service
	capture *clipboardruntime.Capture
	syncer  *clipboardruntime.Syncer
	handler *webuiclipboardapi.Handler
	tunnels *sshtunnel.Supervisor
	cancel  context.CancelFunc
	wg      sync.WaitGroup

	probeTargetMu      sync.Mutex
	probesClosed       bool
	desktopEnabled     atomic.Bool
	quickOrbitPosition atomic.Value
	hooksMu            sync.Mutex
	settingsHooks      []func()
}

// DesktopEnabled reports capture||sync for the native desktop shortcut.
func (r *clipboardRuntime) DesktopEnabled() bool {
	if r == nil {
		return false
	}
	return r.desktopEnabled.Load()
}

// EnableCapture enables local clipboard capture in response to an explicit user prompt.
func (r *clipboardRuntime) EnableCapture(ctx context.Context) error {
	if r == nil || r.service == nil {
		return nil
	}
	enabled := true
	settings, err := r.service.UpdateSettings(ctx, clipboard.SettingsPatch{CaptureEnabled: &enabled})
	if err != nil {
		return err
	}
	if r.capture != nil {
		r.capture.SetEnabled(settings.CaptureEnabled)
	}
	r.notifySettings(settings)
	return nil
}

// QuickOrbitPosition returns the configured Quick Orbit anchor (bottom|left|right).
func (r *clipboardRuntime) QuickOrbitPosition() string {
	if r == nil {
		return clipboard.DefaultQuickOrbitPosition
	}
	if pos, ok := r.quickOrbitPosition.Load().(string); ok && pos != "" {
		return pos
	}
	return clipboard.DefaultQuickOrbitPosition
}

// AddSettingsHook registers a callback for clipboard settings changes, whether
// they arrive through the management API or are written by the CLI.
func (r *clipboardRuntime) AddSettingsHook(hook func()) {
	if r == nil || hook == nil {
		return
	}
	r.hooksMu.Lock()
	r.settingsHooks = append(r.settingsHooks, hook)
	r.hooksMu.Unlock()
}

func (r *clipboardRuntime) notifySettings(settings clipboard.Settings) {
	if r == nil {
		return
	}
	// HTTP PATCH and the 2s watcher both observe the same write; only notify
	// lifecycle hooks when desktop-relevant settings actually change.
	enabled := settings.CaptureEnabled || settings.SyncEnabled
	pos, valid := clipboard.NormalizeQuickOrbitPosition(settings.QuickOrbitPosition)
	if !valid {
		pos = clipboard.DefaultQuickOrbitPosition
	}
	enabledChanged := r.desktopEnabled.Swap(enabled) != enabled
	prevPos, _ := r.quickOrbitPosition.Swap(pos).(string)
	if !enabledChanged && prevPos == pos {
		return
	}
	r.hooksMu.Lock()
	hooks := append([]func(){}, r.settingsHooks...)
	r.hooksMu.Unlock()
	for _, hook := range hooks {
		hook()
	}
}

// Serialize the read as well as the comparison: a watcher that read an old
// snapshot before a PATCH must not cancel work started after the PATCH.
func (r *clipboardRuntime) observeProbeTarget(ctx context.Context) (clipboard.Settings, clipboardruntime.ProbeTarget, error) {
	r.probeTargetMu.Lock()
	defer r.probeTargetMu.Unlock()
	if r.probesClosed {
		return clipboard.Settings{}, clipboardruntime.ProbeTarget{}, clipboardruntime.ErrProbeChanged
	}
	settings, err := r.service.GetSettings(ctx)
	if err != nil {
		return clipboard.Settings{}, clipboardruntime.ProbeTarget{}, err
	}
	target, changed, syncChanged := r.syncer.ObserveProbeTarget(ctx, settings)
	if syncChanged && r.handler != nil {
		r.handler.InvalidateSyncRuns()
	}
	if changed && r.handler != nil {
		r.handler.InvalidateProbes()
	}
	return settings, target, ctx.Err()
}

// Close stops background loops before closing the SQLite database pool.
func (r *clipboardRuntime) Close() error {
	if r == nil {
		return nil
	}
	if r.cancel != nil {
		r.cancel()
	}
	r.probeTargetMu.Lock()
	r.probesClosed = true
	r.probeTargetMu.Unlock()
	if r.handler != nil {
		r.handler.CloseSyncRuns()
	}
	if r.syncer != nil {
		r.syncer.CloseProbes()
	}
	if r.handler != nil {
		r.handler.CloseProbes()
	}
	r.wg.Wait()
	if r.store == nil {
		return nil
	}
	return r.store.Close()
}

// newClipboardRuntime wires clipboard storage, service, capture, syncer, and HTTP routes.
func newClipboardRuntime(ctx context.Context, dependencies webuiRouteDependencies) (*clipboardRuntime, []webuiRoute, error) {
	store, err := clipboardstore.Open(ctx, dependencies.AIHomeDir)
	if err != nil {
		return nil, nil, err
	}
	service, err := clipboard.NewService(store, store.Blobs(), time.Now)
	if err != nil {
		_ = store.Close()
		return nil, nil, err
	}
	service.SetFileHashCache(filehash.NewCache(filepath.Join(dependencies.AIHomeDir, "cache", "clipboard-file-hashes.json")))
	if _, err := service.EnsureDevice(ctx); err != nil {
		_ = store.Close()
		return nil, nil, err
	}

	serverProfiles := clipboardServerProfiles{home: dependencies.AIHomeDir}
	capture := clipboardruntime.NewCapture(service, clipboardio.NewSystem())
	capture.SetSourceResolver(clipboardsource.New())
	syncer := clipboardruntime.NewSyncer(
		service,
		serverProfiles.Resolve,
		networktransport.NewTailscaleHTTPClient(dependencies.AIHomeDir, 30*time.Second),
		time.Now,
	)
	syncer.SetProfileLabelResolver(serverProfiles.ResolveLabel)
	capture.SetOnIngest(syncer.Trigger)
	service.SetRuntimeProbe(clipboardruntime.NewProbe(capture, syncer))

	runCtx, runCancel := context.WithCancel(ctx)
	runtime := &clipboardRuntime{
		store:   store,
		service: service,
		capture: capture,
		syncer:  syncer,
		tunnels: dependencies.ReverseTunnels,
		cancel:  runCancel,
	}
	runtime.quickOrbitPosition.Store(clipboard.DefaultQuickOrbitPosition)
	if settings, _, err := runtime.observeProbeTarget(ctx); err == nil {
		capture.SetEnabled(settings.CaptureEnabled)
		runtime.desktopEnabled.Store(settings.CaptureEnabled || settings.SyncEnabled)
		if pos, valid := clipboard.NormalizeQuickOrbitPosition(settings.QuickOrbitPosition); valid {
			runtime.quickOrbitPosition.Store(pos)
		}
	}
	// Enforce retention on startup: short-lived/CLI-only hosts never hit the hourly tick.
	{
		pruneCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		_, _ = service.Prune(pruneCtx)
		cancel()
	}

	applySettings := func(settings clipboard.Settings) {
		if current, _, err := runtime.observeProbeTarget(runCtx); err == nil {
			settings = current
		}
		capture.SetEnabled(settings.CaptureEnabled)
		if settings.SyncEnabled && settings.SyncTargetProfileID != "" {
			syncer.Trigger()
		}
		runtime.notifySettings(settings)
	}

	handler, err := webuiclipboardapi.NewHandler(dependencies.Authorizer, service)
	if err != nil {
		runCancel()
		_ = store.Close()
		return nil, nil, err
	}
	handler.Servers = serverProfiles.List
	handler.ClipboardWriter = clipboardio.NewSystem()
	handler.PrepareSync = func(ctx context.Context) (clipboardruntime.ManualSyncTarget, error) {
		settings, route, err := runtime.observeProbeTarget(ctx)
		if err != nil {
			return clipboardruntime.ManualSyncTarget{}, err
		}
		return route.ManualSync(settings)
	}
	handler.RunManualSync = syncer.RunManualSync
	handler.ProbeTarget = func(probeCtx context.Context) (clipboardruntime.ProbeTarget, error) {
		_, target, err := runtime.observeProbeTarget(probeCtx)
		return target, err
	}
	handler.ProbeTransports = syncer.ProbeTransports
	handler.Meter = syncer.Meter()
	handler.OnSettingsChanged = applySettings
	runtime.handler = handler

	runtime.wg.Add(4)
	// Startup recovery can skip while another process owns a shared lease.
	// Retry on a bounded cadence, tied to the runtime's shutdown lifecycle.
	go func() {
		defer runtime.wg.Done()
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				sweep, cancel := context.WithTimeout(runCtx, 5*time.Second)
				err := store.RecoverStreamPublication(sweep)
				cancel()
				if err != nil && runCtx.Err() == nil {
					slog.Warn("clipboard_stream_periodic_recovery_failed", "error", err)
				}
			}
		}
	}()
	go func() {
		defer runtime.wg.Done()
		capture.Run(runCtx)
	}()
	go func() {
		defer runtime.wg.Done()
		syncer.Run(runCtx)
	}()
	// `aih clip enable|disable` and other writers bypass the HTTP handler; watch the
	// persisted flags so the desktop shortcut follows them without a restart.
	go func() {
		defer runtime.wg.Done()
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		var last clipboard.Settings
		if settings, _, err := runtime.observeProbeTarget(runCtx); err == nil {
			last = settings
		}
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				settings, _, err := runtime.observeProbeTarget(runCtx)
				if err != nil {
					continue
				}
				if settings.CaptureEnabled == last.CaptureEnabled &&
					settings.SyncEnabled == last.SyncEnabled &&
					settings.SyncTargetProfileID == last.SyncTargetProfileID &&
					settings.QuickOrbitPosition == last.QuickOrbitPosition {
					last = settings
					continue
				}
				last = settings
				runtime.notifySettings(settings)
			}
		}
	}()

	// Management routes under /v1/management/webui/clipboard automatically get /v0/webui/clipboard
	// aliases via router.mountPublicManagementAliases. Sync routes remain management-only.
	routes := []webuiRoute{
		{Pattern: webuiclipboardapi.Path + "/items", Handler: handler},
		{Pattern: webuiclipboardapi.Path + "/items/", Handler: handler},
		{Pattern: webuiclipboardapi.Path + "/settings", Handler: handler},
		{Pattern: webuiclipboardapi.Path + "/status", Handler: handler},
		{Pattern: webuiclipboardapi.Path + "/events", Handler: handler, SkipPublicAlias: true},
		{Pattern: webuiclipboardapi.Path + "/servers", Handler: handler},
		{Pattern: webuiclipboardapi.Path + "/transports/probe", Handler: handler},
		{Pattern: webuiclipboardapi.Path + "/sync-run", Handler: handler},
		{Pattern: webuiclipboardapi.Path + "/sync/", Handler: handler, SkipPublicAlias: true},
	}
	// Give each fixed peer operation its own latency budget and failure count.
	// Keep the authenticated catch-all for unknown/legacy paths, never a /v0 alias.
	for _, operation := range []string{"peer-info", "transport-prepare", "peer-pair", "key", "transfers", "items", "requests", "run"} {
		routes = append(routes, webuiRoute{Pattern: webuiclipboardapi.Path + "/sync/" + operation, Handler: handler, SkipPublicAlias: true})
	}
	return runtime, routes, nil
}

// AttachFabric binds the Network Fabric runtime (if enabled) and overlay/tunnel
// transport prober onto the clipboard syncer and management handler.
func (r *clipboardRuntime) AttachFabric(aiHomeDir string, fabric *fabricRuntime) {
	if r == nil || r.syncer == nil {
		return
	}
	bridge := newClipboardFabricBridge(aiHomeDir, fabric, r.service, r.tunnels)
	r.syncer.SetFabricBridge(bridge)
	if r.handler != nil {
		r.handler.TransportPrepare = bridge.prepareCoordinatedTransport
		r.handler.PeerInfo = bridge.peerAdvertisement
		r.handler.PeerPair = func(ctx context.Context, remote clipboardruntime.PeerTransportInfo) (clipboardruntime.PeerTransportInfo, error) {
			if _, err := bridge.AutoPairPeer(ctx, "incoming-"+remote.DeviceID, remote); err != nil {
				return clipboardruntime.PeerTransportInfo{}, err
			}
			if remote.CoordinatorOnly {
				return bridge.coordinatorAdvertisement(ctx, true), nil
			}
			return bridge.peerAdvertisement(ctx), nil
		}
	}
}

var _ io.Closer = (*clipboardRuntime)(nil)
