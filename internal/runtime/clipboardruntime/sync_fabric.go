package clipboardruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"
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
	s.fabricMu.Unlock()
	if bridge != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			local := bridge.LocalPeerInfo(ctx)
			s.meter.SetFabricInfo(local.Fabric, "", false)
			// Initial local transport visibility even before first sync completes.
			paths := bridge.ProbeTransports(ctx, nil, "", 0, false)
			s.meter.UpdatePaths(paths, s.Clock())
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
func (s *Syncer) ProbeTransports(ctx context.Context) ([]clipboard.TransportStatus, *clipboard.TransferTelemetry) {
	if s == nil {
		return DetectTransports(), nil
	}
	settings, err := s.Service.GetSettings(ctx)
	if err != nil {
		return s.Transports(), s.Telemetry()
	}
	targetID := strings.TrimSpace(settings.SyncTargetProfileID)
	s.applyTransferSettings(settings)

	var (
		endpoint      string
		mgmtKey       string
		profileLabel  string
		primaryRTTMs  int64
		primaryHealth bool
	)
	if targetID != "" && s.ResolveProfile != nil {
		if ep, mk, resErr := s.ResolveProfile(ctx, targetID); resErr == nil {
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
	s.meter.SetPreferences(profileLabel, endpoint, settings.PreferredTransport, s.currentLanes())

	if endpoint != "" && mgmtKey != "" {
		remoteInfo, rttMs, peerErr := s.exchangePeerCapabilities(ctx, targetID, endpoint, mgmtKey)
		if peerErr == nil {
			primaryHealth = true
			primaryRTTMs = rttMs
			_ = remoteInfo
		}
	}

	s.fabricMu.RLock()
	bridge := s.fabric
	binding := s.peerBinding
	s.fabricMu.RUnlock()
	if binding != nil && binding.ProfileID != targetID {
		binding = nil
	}
	if bridge != nil {
		local := bridge.LocalPeerInfo(ctx)
		peerNodeID := ""
		paired := false
		if binding != nil {
			peerNodeID = binding.PeerNodeID
			paired = binding.Paired
		}
		s.meter.SetFabricInfo(local.Fabric, peerNodeID, paired)
		paths := bridge.ProbeTransports(ctx, binding, endpoint, primaryRTTMs, primaryHealth)
		paths = s.probeHTTPRoutes(ctx, settings, binding, endpoint, mgmtKey, paths)
		s.meter.UpdatePaths(paths, s.Clock())
		s.fabricMu.Lock()
		s.lastProbeAt = s.Clock()
		s.fabricMu.Unlock()
	}
	return s.Transports(), s.Telemetry()
}

// syncPeerAndProbe periodically exchanges Fabric capabilities with the target peer,
// auto-pairs mutual Fabric trust, and refreshes live transport path probes.
func (s *Syncer) syncPeerAndProbe(ctx context.Context, profileID, endpoint, mgmtKey string, primaryRTTMs int64) {
	if s == nil {
		return
	}
	s.fabricMu.RLock()
	bridge := s.fabric
	lastProbe := s.lastProbeAt
	existing := s.peerBinding
	s.fabricMu.RUnlock()
	if bridge == nil {
		return
	}
	needsRefresh := existing == nil || existing.ProfileID != profileID || !existing.Paired || s.Clock().Sub(lastProbe) >= peerProbeRefreshInterval
	if !needsRefresh {
		return
	}

	probeCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()

	_, rttMs, _ := s.exchangePeerCapabilities(probeCtx, profileID, endpoint, mgmtKey)
	if rttMs > 0 {
		primaryRTTMs = rttMs
	}

	s.fabricMu.RLock()
	binding := s.peerBinding
	s.fabricMu.RUnlock()
	if binding != nil && binding.ProfileID != profileID {
		binding = nil
	}
	local := bridge.LocalPeerInfo(probeCtx)
	peerNodeID := ""
	paired := false
	if binding != nil {
		peerNodeID = binding.PeerNodeID
		paired = binding.Paired
	}
	s.meter.SetFabricInfo(local.Fabric, peerNodeID, paired)
	paths := bridge.ProbeTransports(probeCtx, binding, endpoint, primaryRTTMs, true)
	if settings, err := s.Service.GetSettings(probeCtx); err == nil {
		paths = s.probeHTTPRoutes(probeCtx, settings, binding, endpoint, mgmtKey, paths)
	}
	s.meter.UpdatePaths(paths, s.Clock())
	s.fabricMu.Lock()
	s.lastProbeAt = s.Clock()
	s.fabricMu.Unlock()
}

func (s *Syncer) exchangePeerCapabilities(ctx context.Context, profileID, endpoint, mgmtKey string) (PeerTransportInfo, int64, error) {
	s.fabricMu.RLock()
	bridge := s.fabric
	s.fabricMu.RUnlock()
	if bridge == nil {
		return PeerTransportInfo{}, 0, nil
	}
	localInfo := bridge.LocalPeerInfo(ctx)

	// POST local peer info to /sync/peer-pair so the remote server auto-pairs us AND returns its own PeerTransportInfo.
	bodyBytes, err := json.Marshal(localInfo)
	if err != nil {
		return PeerTransportInfo{}, 0, err
	}
	pairURL := endpoint + syncPathPrefix + "/sync/peer-pair"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, pairURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return PeerTransportInfo{}, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+mgmtKey)
	req.Header.Set("Content-Type", "application/json")
	started := s.Clock()
	resp, err := s.HTTPClient.Do(req)
	rttMs := maxInt64Sync(1, s.Clock().Sub(started).Milliseconds())
	if err != nil {
		return PeerTransportInfo{}, 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		// Remote is an older aih-server without /sync/peer-pair; fall back to /sync/peer-info or empty.
		info, fbErr := s.fetchPeerInfoFallback(ctx, endpoint, mgmtKey)
		return info, rttMs, fbErr
	}
	if resp.StatusCode != http.StatusOK {
		return PeerTransportInfo{}, rttMs, syncResponseError("peer pair failed", resp)
	}
	var remote PeerTransportInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(&remote); err != nil {
		return PeerTransportInfo{}, rttMs, err
	}
	binding, pairErr := bridge.AutoPairPeer(ctx, profileID, remote)
	if pairErr != nil {
		log.Printf("[clipboard-fabric] auto-pair peer %s: %v", profileID, pairErr)
	}
	binding.ProfileID = profileID
	s.fabricMu.Lock()
	s.peerBinding = &binding
	s.fabricMu.Unlock()
	return remote, rttMs, nil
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
		return PeerTransportInfo{}, nil
	}
	var remote PeerTransportInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(&remote); err != nil {
		return PeerTransportInfo{}, err
	}
	return remote, nil
}

func (s *Syncer) currentLanes() int {
	s.transferMu.Lock()
	defer s.transferMu.Unlock()
	if s.transferLanes < 1 {
		return TransferDefaultLanes
	}
	return s.transferLanes
}

func (s *Syncer) currentPreferredTransport() string {
	s.transferMu.Lock()
	defer s.transferMu.Unlock()
	if s.preferredTransport == "" {
		return clipboard.DefaultPreferredTransport
	}
	return s.preferredTransport
}

func (s *Syncer) currentPeerBinding(profileID string) (FabricPeerBinding, bool) {
	s.fabricMu.RLock()
	defer s.fabricMu.RUnlock()
	if s.peerBinding == nil || (profileID != "" && s.peerBinding.ProfileID != profileID) {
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
