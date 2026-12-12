package clipboardruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
)

const peerProbeRefreshInterval = 30 * time.Second

// SetFabricBridge attaches the Network Fabric multi-transport bridge to the Syncer.
func (s *Syncer) SetFabricBridge(bridge FabricBridge) {
	if s == nil {
		return
	}
	s.fabricMu.Lock()
	s.fabric = bridge
	target := s.probeTarget
	s.fabricMu.Unlock()
	if bridge != nil {
		ctx, done, ok := s.probeLife.begin(context.Background(), 5*time.Second)
		if !ok {
			return
		}
		go func() {
			defer done()
			local := bridge.LocalPeerInfo(ctx)
			// Initial local transport visibility even before first sync completes.
			paths := bridge.ProbeTransports(ctx, nil, "", 0, false)
			s.fabricMu.Lock()
			defer s.fabricMu.Unlock()
			if s.probeTarget.SameRevision(target) && s.lastProbeAt.IsZero() && ctx.Err() == nil {
				s.meter.SetFabricInfo(local.Fabric, "", false)
				s.meter.UpdatePaths(paths, s.Clock())
			}
		}()
	}
}

// SetProfileLabelResolver attaches a lookup for human-readable target profile names.
func (s *Syncer) SetProfileLabelResolver(fn func(context.Context, string) string) {
	if s == nil {
		return
	}
	s.fabricMu.Lock()
	s.resolveLabel = fn
	s.fabricMu.Unlock()
}

// Meter returns the Syncer's live transfer & transport telemetry meter.
func (s *Syncer) Meter() *TransferMeter {
	if s == nil {
		return nil
	}
	return s.meter
}

// Transports returns the latest ranked candidate transport list.
func (s *Syncer) Transports() []clipboard.TransportStatus {
	if s == nil || s.meter == nil {
		return DetectTransports()
	}
	if paths := s.meter.Transports(); len(paths) > 0 {
		return paths
	}
	return DetectTransports()
}

// Telemetry returns a snapshot of real-time transport selection, rate, and Fabric P2P status.
func (s *Syncer) Telemetry() *clipboard.TransferTelemetry {
	if s == nil || s.meter == nil {
		return nil
	}
	return s.meter.Snapshot(s.Clock())
}

// ProbeTransports executes an immediate live probe across all available transports
// (LAN direct, QUIC P2P, Tailscale, WireGuard, Rendezvous, SSH tunnel, Fabric relay, Server relay).
func (s *Syncer) ProbeTransports(parent context.Context, target ProbeTarget) ([]clipboard.TransportStatus, error) {
	if s == nil {
		return nil, ErrProbeChanged
	}
	ctx, done, ok := s.probeLife.begin(parent, 24*time.Second)
	if !ok {
		return nil, ErrProbeChanged
	}
	defer done()
	// A manual request may arrive during a background probe. Respect the
	// caller's deadline while waiting, and share the completed observation
	// instead of serializing another full network sweep behind it.
	if !s.probeMu.TryLock() {
		waiting := s.Clock()
		ticker := time.NewTicker(25 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-ticker.C:
				if !s.probeMu.TryLock() {
					continue
				}
			}
			break
		}
		s.fabricMu.RLock()
		completed, changed := s.lastProbeAt, !s.probeTarget.SameRevision(target)
		s.fabricMu.RUnlock()
		if changed || !completed.Before(waiting) {
			defer s.probeMu.Unlock()
			if changed {
				return nil, ErrProbeChanged
			}
			return s.meter.Transports(), nil
		}
	}
	defer s.probeMu.Unlock()
	settings, err := s.Service.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	s.fabricMu.RLock()
	bridge, current := s.fabric, s.probeTarget
	s.fabricMu.RUnlock()
	if bridge == nil || !target.SameRevision(current) || !target.matches(settings) {
		return nil, ErrProbeChanged
	}
	targetID := target.profileID

	var (
		endpoint     string
		mgmtKey      string
		profileLabel string
	)
	if targetID != "" && s.ResolveProfile != nil {
		if ep, mk, resErr := s.ResolveProfile(ctx, targetID); resErr == nil {
			if target.identity != profileIdentity(ep, mk) {
				return nil, ErrProbeChanged
			}
			endpoint = strings.TrimRight(strings.TrimSpace(ep), "/")
			mgmtKey = strings.TrimSpace(mk)
		}
		s.fabricMu.RLock()
		labelFn := s.resolveLabel
		s.fabricMu.RUnlock()
		if labelFn != nil {
			profileLabel = labelFn(ctx, targetID)
		}
	}
	return s.runPathProbe(ctx, target, bridge, settings, profileLabel, endpoint, mgmtKey, 0)
}

var ErrProbeChanged = errors.New("clipboard probe superseded")

// Only a complete observation of the still-selected routes may update
// telemetry, routing credentials and the completion marker together.
func (s *Syncer) runPathProbe(ctx context.Context, target ProbeTarget, bridge FabricBridge, settings clipboard.Settings, label, endpoint, key string, rtt int64) ([]clipboard.TransportStatus, error) {
	var binding *FabricPeerBinding
	healthy := rtt > 0
	if endpoint != "" && key != "" {
		peerCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		peer, elapsed, err := s.exchangePeerCapabilities(peerCtx, bridge, target.profileID, endpoint, key)
		cancel()
		if err == nil {
			binding, rtt, healthy = peer, elapsed, true
		}
	}
	local := bridge.LocalPeerInfo(ctx)
	paths, routes := s.probeTransportFamilies(ctx, bridge, settings, binding, endpoint, key, rtt, healthy)
	current, err := s.Service.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	s.fabricMu.Lock()
	defer s.fabricMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !s.probeTarget.SameRevision(target) || !target.matches(current) || len(paths) == 0 {
		return nil, ErrProbeChanged
	}
	peerNodeID, paired := "", false
	if binding != nil {
		peerNodeID, paired = binding.PeerNodeID, binding.Paired
	}
	s.meter.SetPreferences(label, endpoint, target.preferred, current.TransferLanes)
	s.meter.SetFabricInfo(local.Fabric, peerNodeID, paired)
	s.peerBinding = binding
	s.httpRoutes = routes
	s.lastProbeAt = s.Clock()
	s.meter.UpdatePaths(paths, s.lastProbeAt)
	return s.meter.Transports(), nil
}

// syncPeerAndProbe periodically exchanges Fabric capabilities with the target peer,
// auto-pairs mutual Fabric trust, and refreshes live transport path probes.
func (s *Syncer) syncPeerAndProbe(target ProbeTarget, profileName, endpoint, mgmtKey string, primaryRTTMs int64) {
	if s == nil {
		return
	}
	s.fabricMu.RLock()
	bridge, lastProbe, existing, current := s.fabric, s.lastProbeAt, s.peerBinding, s.probeTarget
	s.fabricMu.RUnlock()
	if bridge == nil || !current.SameRevision(target) {
		return
	}
	needsRefresh := existing == nil || existing.ProfileID != target.profileID || !existing.Paired || s.Clock().Sub(lastProbe) >= peerProbeRefreshInterval
	if !needsRefresh || !s.probeMu.TryLock() {
		return
	}
	// A slow coordinator is diagnostic work. It must not hold up metadata or
	// content-request acknowledgements, and cannot consume the HTTP routes' budget.
	probeCtx, done, ok := s.probeLife.begin(context.Background(), 20*time.Second)
	if !ok {
		s.probeMu.Unlock()
		return
	}
	go func() {
		defer done()
		defer s.probeMu.Unlock()
		settings, err := s.Service.GetSettings(probeCtx)
		if err != nil || !target.matches(settings) {
			return
		}
		_, _ = s.runPathProbe(probeCtx, target, bridge, settings, profileName, endpoint, mgmtKey, primaryRTTMs)
	}()
}

// Probe protocol families concurrently, so unavailable coordination cannot
// cancel an otherwise healthy HTTP route before its identity check even starts.
func (s *Syncer) probeTransportFamilies(ctx context.Context, bridge FabricBridge, settings clipboard.Settings, binding *FabricPeerBinding, endpoint, key string, rtt int64, healthy bool) ([]clipboard.TransportStatus, map[string]syncHTTPRoute) {
	var routes map[string]syncHTTPRoute
	var fabricPaths, httpPaths []clipboard.TransportStatus
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); fabricPaths = bridge.ProbeTransports(ctx, binding, endpoint, rtt, healthy) }()
	go func() {
		defer wg.Done()
		paths := []clipboard.TransportStatus{{Kind: "tailscale"}, {Kind: "ssh-tunnel"}, {Kind: "server-relay"}}
		httpPaths, routes = s.probeHTTPRoutes(ctx, settings, binding, endpoint, key, paths)
	}()
	wg.Wait()
	overrides := make(map[string]clipboard.TransportStatus, len(httpPaths))
	for _, path := range httpPaths {
		overrides[path.Kind] = path
	}
	for index, path := range fabricPaths {
		if replacement, ok := overrides[path.Kind]; ok {
			fabricPaths[index] = replacement
		}
	}
	return fabricPaths, routes
}

func (s *Syncer) exchangePeerCapabilities(ctx context.Context, bridge FabricBridge, profileID, endpoint, mgmtKey string) (*FabricPeerBinding, int64, error) {
	localInfo := bridge.LocalPeerInfo(ctx)

	// POST local peer info to /sync/peer-pair so the remote server auto-pairs us AND returns its own PeerTransportInfo.
	bodyBytes, err := json.Marshal(localInfo)
	if err != nil {
		return nil, 0, err
	}
	pairURL := endpoint + syncPathPrefix + "/sync/peer-pair"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, pairURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+mgmtKey)
	req.Header.Set("Content-Type", "application/json")
	started := s.Clock()
	resp, err := s.HTTPClient.Do(req)
	rttMs := maxInt64Sync(1, s.Clock().Sub(started).Milliseconds())
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		// Remote is an older aih-server without /sync/peer-pair; fall back to /sync/peer-info or empty.
		_, fbErr := s.fetchPeerInfoFallback(ctx, endpoint, mgmtKey)
		return nil, rttMs, fbErr
	}
	if resp.StatusCode != http.StatusOK {
		return nil, rttMs, syncResponseError("peer pair failed", resp)
	}
	var remote PeerTransportInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(&remote); err != nil {
		return nil, rttMs, err
	}
	binding, pairErr := bridge.AutoPairPeer(ctx, profileID, remote)
	if pairErr != nil {
		log.Printf("[clipboard-fabric] auto-pair peer %s: %v", profileID, pairErr)
		return nil, rttMs, pairErr
	}
	binding.ProfileID = profileID
	return &binding, rttMs, nil
}

func (s *Syncer) fetchPeerInfoFallback(ctx context.Context, endpoint, mgmtKey string) (PeerTransportInfo, error) {
	infoURL := endpoint + syncPathPrefix + "/sync/peer-info"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, infoURL, nil)
	if err != nil {
		return PeerTransportInfo{}, err
	}
	req.Header.Set("Authorization", "Bearer "+mgmtKey)
	resp, err := s.HTTPClient.Do(req)
	if err != nil {
		return PeerTransportInfo{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return PeerTransportInfo{}, syncResponseError("peer info failed", resp)
	}
	var remote PeerTransportInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(&remote); err != nil {
		return PeerTransportInfo{}, err
	}
	return remote, nil
}

func (s *Syncer) currentPeerBinding(target ProbeTarget) (FabricPeerBinding, bool) {
	s.fabricMu.RLock()
	defer s.fabricMu.RUnlock()
	if !target.SameRevision(s.probeTarget) || s.peerBinding == nil || s.peerBinding.ProfileID != target.profileID {
		return FabricPeerBinding{}, false
	}
	return *s.peerBinding, true
}

func maxInt64Sync(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
