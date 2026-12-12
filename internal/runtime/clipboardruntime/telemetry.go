package clipboardruntime

import (
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
)

const (
	rateWindowDuration = 3 * time.Second
	rateBucketMax      = 64
)

type rateSample struct {
	at    time.Time
	bytes int64
}

// TransferMeter tracks real-time sliding-window throughput, active in-flight transfers,
// candidate path health/RTT, and active transport selection for Lumen telemetry.
type TransferMeter struct {
	mu sync.RWMutex

	samples []rateSample
	peakBps int64

	lastTransferBps        int64
	lastTransferBytes      int64
	lastTransferDurationMs int64
	lastTransferTransport  string
	lastTransferAtMs       int64

	inFlight           *clipboard.ActiveTransfer
	receivingID        string
	completedDownloads map[string]time.Time

	preferredTransport string
	targetProfileName  string
	targetEndpoint     string

	fabricNodeID     string
	fabricPeerNodeID string
	fabricPaired     bool
	fabricP2PEnabled bool
	fabricListeners  map[string]string
	lastProbeAtMs    int64

	paths       []clipboard.TransportStatus
	pathBps     map[string]int64
	activeKind  string
	activeLabel string
	activeEnd   string
	activeRTTMs int64
}

// NewTransferMeter initializes an empty TransferMeter.
func NewTransferMeter() *TransferMeter {
	return &TransferMeter{
		preferredTransport: clipboard.DefaultPreferredTransport,
		pathBps:            make(map[string]int64),
	}
}

// TransportLabel returns the human-readable Chinese display name for a transport kind.
func TransportLabel(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "lan-direct":
		return "LAN 直连"
	case "quic-p2p":
		return "QUIC P2P"
	case "tailscale":
		return "Tailscale"
	case "wireguard":
		return "WireGuard"
	case "rendezvous":
		return "Rendezvous 打洞"
	case "ssh-tunnel":
		return "SSH 隧道"
	case "fabric-relay":
		return "Fabric 中继"
	case "server-relay":
		return "Server Relay"
	default:
		if kind == "" {
			return "自动优选"
		}
		return kind
	}
}

// TransportBasePriority returns the default ranking priority (lower = preferred).
func TransportBasePriority(kind string) int {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "lan-direct":
		return 10
	case "quic-p2p":
		return 20
	case "tailscale":
		return 30
	case "wireguard":
		return 35
	case "rendezvous":
		return 40
	case "ssh-tunnel":
		return 50
	case "fabric-relay":
		return 60
	case "server-relay":
		return 70
	default:
		return 99
	}
}

// SetPreferences updates target metadata, preferred transport strategy, and lane count.
func (m *TransferMeter) SetPreferences(profileName, endpoint, preferred string, lanes int) {
	if m == nil {
		return
	}
	if normalized, ok := clipboard.NormalizePreferredTransport(preferred); ok {
		preferred = normalized
	} else {
		preferred = clipboard.DefaultPreferredTransport
	}
	if lanes < 1 {
		lanes = TransferDefaultLanes
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	endpoint = strings.TrimSpace(endpoint)
	if m.targetEndpoint != endpoint || m.preferredTransport != preferred {
		// Previous receipts remain in LastTransfer*, but are not the current route
		// after an operator selects another target or transport.
		m.activeKind, m.activeLabel, m.activeEnd, m.activeRTTMs = "", "", "", 0
	}
	m.targetProfileName = strings.TrimSpace(profileName)
	m.targetEndpoint = endpoint
	m.preferredTransport = preferred

	m.reselectLocked()
}

// SetFabricInfo updates local and peer Fabric P2P metadata.
func (m *TransferMeter) SetFabricInfo(local PeerFabricInfo, peerNodeID string, paired bool) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.fabricNodeID = local.NodeID
	m.fabricP2PEnabled = local.Enabled && local.P2PEnabled
	if len(local.Listeners) > 0 {
		copied := make(map[string]string, len(local.Listeners))
		for k, v := range local.Listeners {
			copied[k] = v
		}
		m.fabricListeners = copied
	} else {
		m.fabricListeners = nil
	}
	m.fabricPeerNodeID = peerNodeID
	m.fabricPaired = peerNodeID != "" && paired
}

// ClearPeerBinding resets peer pairing state when target profile changes or is cleared.
func (m *TransferMeter) ClearPeerBinding(preferred string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.fabricPeerNodeID = ""
	m.fabricPaired = false
	m.preferredTransport = preferred
	m.targetProfileName, m.targetEndpoint = "", ""
	m.activeKind, m.activeLabel, m.activeEnd, m.activeRTTMs = "", "", "", 0
	m.lastProbeAtMs = 0
	m.paths = nil
	clear(m.pathBps)
}

// UpdatePaths stores freshly probed transport candidates and recomputes the winning active path.
func (m *TransferMeter) UpdatePaths(paths []clipboard.TransportStatus, now time.Time) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	copied := make([]clipboard.TransportStatus, len(paths))
	for i, p := range paths {
		if p.Kind == "" {
			p.Kind = p.Name
		}
		if p.Label == "" {
			p.Label = TransportLabel(p.Kind)
		}
		if p.Priority == 0 {
			p.Priority = TransportBasePriority(p.Kind)
		}
		if bps := m.pathBps[p.Kind]; bps > 0 && p.ThroughputBps == 0 {
			p.ThroughputBps = bps
		}
		copied[i] = p
	}
	m.paths = copied
	m.lastProbeAtMs = now.UnixMilli()
	m.reselectLocked()
}

func (m *TransferMeter) reselectLocked() {
	for i := range m.paths {
		p := &m.paths[i]
		p.Active = p.Kind == m.activeKind && p.Available && (p.State == "ready" || p.State == "active")
		if p.State == "active" {
			p.State = "ready"
		}
		if p.Active {
			p.State = "active"
			m.activeLabel = p.Label
			m.activeEnd = p.Endpoint
			m.activeRTTMs = p.RTTMs
		}
	}
}

func (m *TransferMeter) observeTransportLocked(kind string) {
	if kind == "" || kind == "auto" {
		return
	}
	m.activeKind, m.activeLabel = kind, TransportLabel(kind)
	m.activeEnd, m.activeRTTMs = "", 0
	m.reselectLocked()
}

// ActiveTransport returns the currently selected winning transport kind and endpoint.
func (m *TransferMeter) ActiveTransport() (kind, label, endpoint string) {
	if m == nil {
		return "", "", ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.activeKind, m.activeLabel, m.activeEnd
}

// BeginTransfer registers an active upload or download for live UI progress display.
func (m *TransferMeter) BeginTransfer(itemSHA, preview, direction, transport string, lanes int, totalBytes int64, chunksTotal int, now time.Time) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if transport == "" {
		transport = m.activeKind
	}
	m.inFlight = &clipboard.ActiveTransfer{
		ItemSHA:     itemSHA,
		Preview:     preview,
		Direction:   direction,
		Transport:   transport,
		Lanes:       lanes,
		TotalBytes:  totalBytes,
		ChunksTotal: chunksTotal,
		StartedAtMs: now.UnixMilli(),
	}
}

// EnsureTransfer atomically initializes an active transfer if none is tracked
// for itemSHA, preserving StartedAtMs across concurrent multi-lane chunk arrivals.
func (m *TransferMeter) EnsureTransfer(itemSHA, preview, direction, transport string, lanes int, totalBytes int64, chunksTotal int, now time.Time) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.inFlight != nil && m.inFlight.ItemSHA == itemSHA {
		return
	}
	if transport == "" {
		transport = m.activeKind
	}
	m.inFlight = &clipboard.ActiveTransfer{
		ItemSHA:     itemSHA,
		Preview:     preview,
		Direction:   direction,
		Transport:   transport,
		Lanes:       lanes,
		TotalBytes:  totalBytes,
		ChunksTotal: chunksTotal,
		StartedAtMs: now.UnixMilli(),
	}
}

// FinishTransferForItem atomically completes the active transfer for itemSHA
// using its original StartedAtMs, ignoring duplicate completions from sibling lanes.
func (m *TransferMeter) FinishTransferForItem(itemSHA, transport string, totalBytes int64, ok bool, now time.Time) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.inFlight == nil {
		return
	}
	if itemSHA != "" && m.inFlight.ItemSHA != itemSHA {
		return
	}
	startedAt := time.UnixMilli(m.inFlight.StartedAtMs)
	dur := now.Sub(startedAt)
	if transport == "" {
		if m.inFlight.Transport != "" {
			transport = m.inFlight.Transport
		} else {
			transport = m.activeKind
		}
	}
	m.inFlight = nil
	if ok && totalBytes > 0 {
		m.recordCompletedTransferLocked(transport, totalBytes, dur, now)
	}
}

// RecordContentReceipt records a small content receipt without clearing a
// concurrently tracked bulk file transfer.
func (m *TransferMeter) RecordContentReceipt(kind string, bytes int64, duration time.Duration, now time.Time) {
	if m == nil || bytes <= 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.recordCompletedTransferLocked(kind, bytes, duration, now)
}

// RecordHTTPBytes accounts for control-plane traffic without overwriting an
// in-flight content route. A successful content receipt owns that observation.
func (m *TransferMeter) RecordHTTPBytes(kind string, bytes int64, now time.Time) {
	if m == nil || bytes <= 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.samples = append(m.samples, rateSample{at: now, bytes: bytes})
	m.pruneSamplesLocked(now)
}

// RecordBytes records transferred bytes (sync batch or bulk chunk) and updates sliding-window rate.
func (m *TransferMeter) RecordBytes(transport string, deltaBytes int64, totalDone int64, chunksDone int, now time.Time) {
	if m == nil || deltaBytes <= 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.observeTransportLocked(transport)
	m.recordBytesLocked(transport, deltaBytes, totalDone, chunksDone, now)
}

func (m *TransferMeter) recordBytesLocked(transport string, deltaBytes int64, totalDone int64, chunksDone int, now time.Time) {
	m.samples = append(m.samples, rateSample{at: now, bytes: deltaBytes})
	m.pruneSamplesLocked(now)
	bps := m.currentBpsLocked(now)
	if bps > m.peakBps {
		m.peakBps = bps
	}
	if transport != "" && bps > 0 {
		m.pathBps[transport] = bps
		for i := range m.paths {
			if m.paths[i].Kind == transport {
				m.paths[i].ThroughputBps = bps
			}
		}
	}
	if m.inFlight != nil && (totalDone > 0 || chunksDone > 0) {
		if totalDone > 0 {
			if totalDone > m.inFlight.BytesTransferred {
				m.inFlight.BytesTransferred = totalDone
			}
		} else {
			m.inFlight.BytesTransferred += deltaBytes
		}
		if m.inFlight.TotalBytes > 0 && m.inFlight.BytesTransferred > m.inFlight.TotalBytes {
			m.inFlight.BytesTransferred = m.inFlight.TotalBytes
		}
		if chunksDone > 0 {
			if chunksDone > m.inFlight.ChunksDone {
				m.inFlight.ChunksDone = chunksDone
			}
		}
		if transport != "" {
			m.inFlight.Transport = transport
		}
		m.inFlight.CurrentBps = bps
	}
}

// RecordReceivedProgress updates one authenticated download atomically. It
// tolerates duplicate chunks and out-of-order HTTP handler completion.
func (m *TransferMeter) RecordReceivedProgress(transferID, itemSHA, preview, transport string, totalBytes int64, chunksTotal int, progress TransferProgress, complete bool, now time.Time) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.completedDownloads == nil {
		m.completedDownloads = make(map[string]time.Time)
	}
	for id, at := range m.completedDownloads {
		if now.Sub(at) > 10*time.Minute {
			delete(m.completedDownloads, id)
		}
	}
	if _, done := m.completedDownloads[transferID]; done {
		return
	}
	if progress.AddedBytes <= 0 && (m.inFlight == nil || m.receivingID != transferID) {
		return
	}
	if m.inFlight == nil || m.receivingID != transferID || m.inFlight.ItemSHA != itemSHA {
		m.receivingID = transferID
		m.inFlight = &clipboard.ActiveTransfer{ItemSHA: itemSHA, Preview: preview, Direction: "download", Transport: transport, TotalBytes: totalBytes, ChunksTotal: chunksTotal, StartedAtMs: now.UnixMilli()}
	}
	if progress.AddedBytes > 0 {
		m.recordBytesLocked(transport, progress.AddedBytes, progress.BytesDone, progress.ChunksDone, now)
	}
	if complete {
		if len(m.completedDownloads) >= 256 {
			for id := range m.completedDownloads {
				delete(m.completedDownloads, id)
				break
			}
		}
		m.completedDownloads[transferID] = now
		started := time.UnixMilli(m.inFlight.StartedAtMs)
		m.inFlight = nil
		m.recordCompletedTransferLocked(transport, totalBytes, now.Sub(started), now)
	}
}

// FinishTransfer completes an upload/download and records its average rate.
func (m *TransferMeter) FinishTransfer(transport string, totalBytes int64, duration time.Duration, ok bool, now time.Time) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if transport == "" {
		if m.inFlight != nil && m.inFlight.Transport != "" {
			transport = m.inFlight.Transport
		} else {
			transport = m.activeKind
		}
	}
	if duration <= 0 && m.inFlight != nil && m.inFlight.StartedAtMs > 0 {
		duration = now.Sub(time.UnixMilli(m.inFlight.StartedAtMs))
	}
	m.inFlight = nil
	if ok && totalBytes > 0 {
		m.recordCompletedTransferLocked(transport, totalBytes, duration, now)
	}
}

func (m *TransferMeter) recordCompletedTransferLocked(transport string, totalBytes int64, duration time.Duration, now time.Time) {
	m.observeTransportLocked(transport)
	durMs := duration.Milliseconds()
	if durMs < 1 {
		durMs = 1
	}
	avgBps := (totalBytes * 1000) / durMs
	m.lastTransferBytes = totalBytes
	m.lastTransferDurationMs = durMs
	m.lastTransferBps = avgBps
	m.lastTransferTransport = transport
	m.lastTransferAtMs = now.UnixMilli()
	if avgBps > m.peakBps {
		m.peakBps = avgBps
	}
	if transport != "" {
		m.pathBps[transport] = avgBps
		for i := range m.paths {
			if m.paths[i].Kind == transport {
				m.paths[i].ThroughputBps = avgBps
			}
		}
	}
}

func (m *TransferMeter) pruneSamplesLocked(now time.Time) {
	cutoff := now.Add(-rateWindowDuration)
	keep := 0
	for keep < len(m.samples) && m.samples[keep].at.Before(cutoff) {
		keep++
	}
	if keep > 0 {
		m.samples = append(m.samples[:0], m.samples[keep:]...)
	}
	if len(m.samples) > rateBucketMax {
		m.samples = m.samples[len(m.samples)-rateBucketMax:]
	}
}

func (m *TransferMeter) currentBpsLocked(now time.Time) int64 {
	m.pruneSamplesLocked(now)
	if len(m.samples) == 0 {
		return 0
	}
	var sum int64
	for _, s := range m.samples {
		sum += s.bytes
	}
	span := now.Sub(m.samples[0].at)
	if span < 250*time.Millisecond {
		span = 250 * time.Millisecond
	}
	if span > rateWindowDuration {
		span = rateWindowDuration
	}
	return int64(float64(sum) / span.Seconds())
}

// Transports returns a snapshot of all ranked candidate transport paths.
func (m *TransferMeter) Transports() []clipboard.TransportStatus {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.paths) == 0 {
		return nil
	}
	out := make([]clipboard.TransportStatus, len(m.paths))
	copy(out, m.paths)
	return out
}

// Snapshot returns the consolidated real-time transfer telemetry.
func (m *TransferMeter) Snapshot(now time.Time) *clipboard.TransferTelemetry {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	currentBps := m.currentBpsLocked(now)
	var listeners map[string]string
	if len(m.fabricListeners) > 0 {
		listeners = make(map[string]string, len(m.fabricListeners))
		for k, v := range m.fabricListeners {
			listeners[k] = v
		}
	}
	var inFlight *clipboard.ActiveTransfer
	if m.inFlight != nil {
		copyVal := *m.inFlight
		if currentBps > 0 {
			copyVal.CurrentBps = currentBps
		}
		inFlight = &copyVal
	}
	activeLanes := 0
	if inFlight != nil {
		activeLanes = inFlight.Lanes
	}
	return &clipboard.TransferTelemetry{
		ActiveTransport:        m.activeKind,
		ActiveTransportLabel:   m.activeLabel,
		ActiveEndpoint:         m.activeEnd,
		ActiveRTTMs:            m.activeRTTMs,
		ActiveLanes:            activeLanes,
		PreferredTransport:     m.preferredTransport,
		CurrentBps:             currentBps,
		PeakBps:                m.peakBps,
		LastTransferBps:        m.lastTransferBps,
		LastTransferBytes:      m.lastTransferBytes,
		LastTransferDurationMs: m.lastTransferDurationMs,
		LastTransferTransport:  m.lastTransferTransport,
		LastTransferAtMs:       m.lastTransferAtMs,
		FabricNodeID:           m.fabricNodeID,
		FabricPeerNodeID:       m.fabricPeerNodeID,
		FabricPaired:           m.fabricPaired,
		FabricP2PEnabled:       m.fabricP2PEnabled,
		FabricListeners:        listeners,
		LastProbeAtMs:          m.lastProbeAtMs,
		InFlight:               inFlight,
	}
}

// TargetMeta returns cached target profile name & endpoint.
func (m *TransferMeter) TargetMeta() (profileName, endpoint string) {
	if m == nil {
		return "", ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.targetProfileName, m.targetEndpoint
}
