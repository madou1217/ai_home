package remotedesktop

import (
	"context"
	"errors"
	"io"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// multipathScheduler coordinates multiple concurrent transportLanes
// (Direct QUIC P2P x N, Direct TCP-MUX, and Aliyun BGP Cloud Relay x N)
// with live EWMA RTT health checks, weighted multi-path striping, and
// cross-family redundant delivery for latency-sensitive control/audio traffic.
type multipathScheduler struct {
	mu           sync.RWMutex
	lanes        []transportLane
	mode         MultipathMode
	autoLane     transportLane
	rrCounter    atomic.Uint64
	msgSeq       atomic.Uint32
	dedup        *udpDedupRing
	onLaneClosed func(lane transportLane)
}

func newMultipathScheduler(mode MultipathMode, onLaneClosed func(transportLane)) *multipathScheduler {
	return &multipathScheduler{
		mode:         NormalizeMultipathMode(string(mode)),
		dedup:        newUDPDedupRing(),
		onLaneClosed: onLaneClosed,
	}
}

func (m *multipathScheduler) Mode() MultipathMode {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.mode
}

func (m *multipathScheduler) SetMode(mode MultipathMode) MultipathMode {
	norm := NormalizeMultipathMode(string(mode))
	m.mu.Lock()
	m.mode = norm
	m.mu.Unlock()
	return norm
}

func (m *multipathScheduler) AddLane(lane transportLane) {
	if lane == nil {
		return
	}
	m.mu.Lock()
	// Replace any existing lane with the same ID cleanly.
	replaced := false
	for i, existing := range m.lanes {
		if existing.ID() == lane.ID() {
			m.lanes[i] = lane
			go existing.Close()
			replaced = true
			break
		}
	}
	if !replaced {
		m.lanes = append(m.lanes, lane)
	}
	m.mu.Unlock()

	go func(l transportLane) {
		<-l.Context().Done()
		m.RemoveLane(l)
		if m.onLaneClosed != nil {
			m.onLaneClosed(l)
		}
	}(lane)
}

func (m *multipathScheduler) RemoveLane(target transportLane) {
	m.mu.Lock()
	for i, existing := range m.lanes {
		if existing == target {
			m.lanes = append(m.lanes[:i], m.lanes[i+1:]...)
			break
		}
	}
	m.mu.Unlock()
}

func (m *multipathScheduler) HasLaneID(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, l := range m.lanes {
		if l.ID() == id && l.Context().Err() == nil {
			return true
		}
	}
	return false
}

func (m *multipathScheduler) HealthyCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n := 0
	for _, l := range m.lanes {
		if l.Context().Err() == nil && l.Metrics().stateStr() != "down" {
			n++
		}
	}
	return n
}

func (m *multipathScheduler) ActiveCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n := 0
	for _, l := range m.lanes {
		if l.Context().Err() == nil {
			n++
		}
	}
	return n
}

func (m *multipathScheduler) CloseAll() {
	m.mu.Lock()
	list := append([]transportLane(nil), m.lanes...)
	m.lanes = nil
	m.mu.Unlock()
	for _, l := range list {
		l.Close()
	}
}

// BroadcastMode propagates a live scheduling-mode change to the remote peer.
func (m *multipathScheduler) BroadcastMode(ctx context.Context, mode MultipathMode) {
	lanes := m.rankedLanes()
	for _, l := range lanes {
		if l.SendMode(ctx, mode) == nil {
			return
		}
	}
}

// rankedLanes orders live lanes by health, automatic UDP preference, then RTT.
func (m *multipathScheduler) rankedLanes() []transportLane {
	m.mu.RLock()
	mode := m.mode
	out := make([]transportLane, 0, len(m.lanes))
	for _, l := range m.lanes {
		if l.Context().Err() == nil {
			out = append(out, l)
		}
	}
	m.mu.RUnlock()

	sort.SliceStable(out, func(i, j int) bool {
		si := laneHealthRank(out[i].Metrics().stateStr())
		sj := laneHealthRank(out[j].Metrics().stateStr())
		if si != sj {
			return si < sj
		}
		// Automatic mode keeps healthy physical UDP ahead of stream transports.
		// A slightly faster TCP probe must not move video into a reliable queue.
		if mode == MultipathModeAuto && si == 0 {
			directI := out[i].Family() == "direct-udp"
			directJ := out[j].Family() == "direct-udp"
			if directI != directJ {
				return directI
			}
		}
		// Keep SSH-tunnel standby strictly behind true Zero-SSH lanes (QUIC P2P & BGP Relay)
		// whenever any Zero-SSH lane is healthy, avoiding TCP-over-TCP SSH congestion.
		fi := laneFamilyOrder(out[i].Family())
		fj := laneFamilyOrder(out[j].Family())
		if (fi == 3) != (fj == 3) {
			return fi < fj
		}
		ri := out[i].Metrics().ewmaRTTMs.Load()
		rj := out[j].Metrics().ewmaRTTMs.Load()
		if ri <= 0 {
			ri = 9999
		}
		if rj <= 0 {
			rj = 9999
		}
		if ri != rj {
			return ri < rj
		}
		return fi < fj
	})
	return out
}

// automaticLanes holds a healthy path across small probe fluctuations. Switch
// only for a failed path or a meaningful improvement within the same family.
func (m *multipathScheduler) automaticLanes(lanes []transportLane) []transportLane {
	if len(lanes) == 0 {
		return lanes
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	best := lanes[0]
	currentIndex := -1
	for i, lane := range lanes {
		if lane == m.autoLane {
			currentIndex = i
			break
		}
	}
	if currentIndex >= 0 {
		current := lanes[currentIndex]
		if current.Context().Err() == nil && current.Metrics().stateStr() == "healthy" {
			hold := current == best
			if !hold && current.Family() == best.Family() {
				currentRTT := current.Metrics().ewmaRTTMs.Load()
				bestRTT := best.Metrics().ewmaRTTMs.Load()
				hold = currentRTT <= bestRTT+20 || currentRTT*4 <= bestRTT*5
			}
			if hold {
				copy(lanes[1:currentIndex+1], lanes[:currentIndex])
				lanes[0] = current
				return lanes
			}
		}
	}
	m.autoLane = best
	return lanes
}

func laneHealthRank(state string) int {
	switch state {
	case "healthy":
		return 0
	case "degraded":
		return 1
	default:
		return 2
	}
}

func laneFamilyOrder(family string) int {
	switch family {
	case "direct-udp":
		return 0
	case "direct-tcp", "tailscale-stream":
		return 1
	case "cloud-relay":
		return 2
	case "ssh-standby":
		return 3
	default:
		return 4
	}
}

// OpenTCPStream opens a reliable TCP stream to port on the best available lane,
// transparently failing over across every remaining live lane if the top lane errors.
func (m *multipathScheduler) OpenTCPStream(ctx context.Context, port uint16) (io.ReadWriteCloser, transportLane, error) {
	lanes := m.rankedLanes()
	if len(lanes) == 0 {
		return nil, nil, errors.New("no_active_multipath_lanes")
	}
	var lastErr error
	for _, l := range lanes {
		st, err := l.OpenTCPStream(ctx, port)
		if err == nil {
			return st, l, nil
		}
		lastErr = err
		l.Metrics().recordMiss()
	}
	if lastErr == nil {
		lastErr = errors.New("all_lanes_failed_open_tcp")
	}
	return nil, nil, lastErr
}

// SendUDP dispatches one UDP datagram using the active multipath scheduling policy.
func (m *multipathScheduler) SendUDP(targetPort, clientPort uint16, payload []byte) (int, error) {
	lanes := m.rankedLanes()
	if len(lanes) == 0 {
		return 0, errors.New("no_active_multipath_lanes")
	}
	seq := m.msgSeq.Add(1)
	mode := m.Mode()
	if mode == MultipathModeAuto {
		lanes = m.automaticLanes(lanes)
		// Keep media on one healthy path. Mixing UDP video with TCP/relay
		// queues creates reordering and duplicates on the same uplink.
		// Standby paths remain connected and take over on send failure.
		var lastErr error
		for _, lane := range lanes {
			if sent, err := lane.SendUDP(targetPort, clientPort, seq, payload); err == nil {
				return sent, nil
			} else {
				lastErr = err
			}
		}
		return 0, lastErr
	}
	primary := lanes[0]
	bestRTT := primary.Metrics().ewmaRTTMs.Load()
	if bestRTT < 1 {
		bestRTT = 1
	}

	isHeartbeat := len(payload) <= 64

	// 1. Redundant delivery:
	//    - Always duplicate tiny <=64B Moonlight/Apollo heartbeat & ENet handshake packets
	//      across 2 lanes so Apollo never trips false "Ping Timeout" during video bursts.
	//    - In redundant mode, duplicate
	//      across top two independent transport families with receiver-side O(1) dedup.
	if len(lanes) >= 2 && (mode == MultipathModeRedundant || isHeartbeat) {
		secondary := pickDistinctFamilyLane(lanes, primary, bestRTT+200)
		if secondary != nil && (mode == MultipathModeRedundant || isHeartbeat || primary.Metrics().jitterMs.Load() >= 15 || secondary.Metrics().ewmaRTTMs.Load() <= bestRTT+35) {
			sentA, errA := primary.SendUDP(targetPort, clientPort, seq, payload)
			sentB, errB := secondary.SendUDP(targetPort, clientPort, seq, payload)
			if errA == nil {
				return sentA + sentB, nil
			}
			return sentB, errB
		}
	}

	// 2. Build weighted striping pool:
	//    - aggregate mode: ALL healthy Zero-SSH lanes (Direct QUIC P2P x N + Aliyun BGP Relay x N)
	//    - ssh-standby is NEVER mixed into active striping when Zero-SSH lanes are healthy.
	var pool []transportLane
	for _, l := range lanes {
		st := l.Metrics().stateStr()
		if st == "down" {
			continue
		}
		if l.Family() == "ssh-standby" && len(pool) > 0 {
			continue
		}
		rtt := l.Metrics().ewmaRTTMs.Load()
		if mode == MultipathModeAggregate {
			if st == "healthy" || len(pool) == 0 {
				pool = append(pool, l)
			}
		} else {
			maxAllowed := bestRTT*2 + 25
			if maxAllowed < bestRTT+40 {
				maxAllowed = bestRTT + 40
			}
			if len(pool) == 0 || (st == "healthy" && rtt <= maxAllowed) {
				pool = append(pool, l)
			}
		}
	}
	if len(pool) == 0 {
		pool = lanes[:1]
	}

	chosen := m.pickWeightedLane(pool)
	sent, err := chosen.SendUDP(targetPort, clientPort, seq, payload)
	if err == nil {
		return sent, nil
	}
	// Instant failover to next healthy lane on send error.
	for _, fallback := range lanes {
		if fallback == chosen {
			continue
		}
		if s2, e2 := fallback.SendUDP(targetPort, clientPort, seq, payload); e2 == nil {
			return s2, nil
		}
	}
	return sent, err
}

func (m *multipathScheduler) pickWeightedLane(pool []transportLane) transportLane {
	if len(pool) == 1 {
		return pool[0]
	}
	weights := make([]int, len(pool))
	total := 0
	for i, l := range pool {
		w := computeLaneWeight(l)
		weights[i] = w
		total += w
	}
	if total <= 0 {
		return pool[0]
	}
	slot := int(m.rrCounter.Add(1) % uint64(total))
	acc := 0
	for i, w := range weights {
		acc += w
		if slot < acc {
			return pool[i]
		}
	}
	return pool[0]
}

func computeLaneWeight(l transportLane) int {
	rtt := l.Metrics().ewmaRTTMs.Load()
	if rtt < 5 {
		rtt = 5
	}
	// Inverse-RTT weighting capped cleanly so fast 8ms direct lanes carry high weight
	// while 110ms BGP relay still contributes meaningful aggregate share in aggregate mode.
	w := int(300 / rtt)
	if l.Family() == "direct-udp" {
		w = w * 3 / 2
	}
	if w < 1 {
		w = 1
	}
	if w > 60 {
		w = 60
	}
	return w
}

func pickDistinctFamilyLane(lanes []transportLane, primary transportLane, maxRTT int64) transportLane {
	// Prefer a healthy Zero-SSH lane from a completely different transport family (e.g. direct-udp + cloud-relay).
	for _, l := range lanes {
		if l == primary || l.Metrics().stateStr() == "down" || l.Family() == "ssh-standby" {
			continue
		}
		if l.Family() != primary.Family() && l.Metrics().ewmaRTTMs.Load() <= maxRTT {
			return l
		}
	}
	// Otherwise pick the next best independent Zero-SSH socket (e.g. quic-p2p-2).
	for _, l := range lanes {
		if l == primary || l.Metrics().stateStr() == "down" || l.Family() == "ssh-standby" {
			continue
		}
		if l.Metrics().ewmaRTTMs.Load() <= maxRTT {
			return l
		}
	}
	return nil
}

// RunHealthLoop probes every active lane concurrently every 2.5 seconds,
// updating EWMA RTT and demoting spiked/stalled lanes without prematurely killing live links.
func (m *multipathScheduler) RunHealthLoop(ctx context.Context) {
	m.probeAllOnce(ctx)
	ticker := time.NewTicker(2500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.probeAllOnce(ctx)
		}
	}
}

func (m *multipathScheduler) probeAllOnce(ctx context.Context) {
	m.mu.RLock()
	lanes := append([]transportLane(nil), m.lanes...)
	m.mu.RUnlock()
	if len(lanes) == 0 {
		return
	}
	var wg sync.WaitGroup
	for _, l := range lanes {
		if l.Context().Err() != nil {
			continue
		}
		wg.Add(1)
		go func(lane transportLane) {
			defer wg.Done()
			ms, err := lane.Ping(ctx)
			if err != nil {
				lane.Metrics().recordMiss()
				// Do not prematurely kill live relay/QUIC sockets on ping timeout during
				// local link saturation; demoting to degraded/down already shifts traffic
				// off the lane immediately while preserving instant recovery when load eases.
				return
			}
			lane.Metrics().recordRTT(ms)
		}(l)
	}
	wg.Wait()

	// Spike guard: if one lane spikes > 4x best healthy RTT (and > 180ms), mark it degraded
	// immediately so traffic shifts off the congested path in <1ms.
	ranked := m.rankedLanes()
	if len(ranked) < 2 {
		return
	}
	bestRTT := ranked[0].Metrics().ewmaRTTMs.Load()
	if bestRTT > 0 && bestRTT <= 60 {
		for _, l := range ranked[1:] {
			if l.Family() == ranked[0].Family() && l.Metrics().lastRTTMs.Load() > max64(180, bestRTT*4) {
				l.Metrics().state.Store("degraded")
			}
		}
	}
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// Snapshots returns live telemetry for every lane plus aggregate summary values.
func (m *multipathScheduler) Snapshots() (lanes []LaneSnapshot, primaryPath, primaryAddr string, bestRTT, txBytes, rxBytes, dSent, dRecv, dDrop int64) {
	ranked := m.rankedLanes()
	mode := m.Mode()
	if mode == MultipathModeAuto {
		ranked = m.automaticLanes(ranked)
	}
	lanes = make([]LaneSnapshot, 0, len(ranked))
	if len(ranked) > 0 {
		bestRTT = ranked[0].Metrics().ewmaRTTMs.Load()
		primaryPath = ranked[0].Kind()
		primaryAddr = ranked[0].RemoteAddr()
	}
	for idx, l := range ranked {
		met := l.Metrics()
		st := met.stateStr()
		role := "standby"
		if st != "healthy" {
			role = "degraded"
		} else if l.Family() == "ssh-standby" && idx > 0 {
			role = "standby"
		} else if idx == 0 {
			role = "primary"
		} else if mode == MultipathModeAggregate || mode == MultipathModeRedundant {
			role = "bonding"
		}
		snap := LaneSnapshot{
			ID:            l.ID(),
			Kind:          l.Kind(),
			Family:        l.Family(),
			Label:         l.Label(),
			RemoteAddr:    l.RemoteAddr(),
			State:         st,
			Role:          role,
			RTTMs:         met.ewmaRTTMs.Load(),
			JitterMs:      met.jitterMs.Load(),
			TxBytes:       met.txBytes.Load(),
			RxBytes:       met.rxBytes.Load(),
			DatagramsSent: met.datagramsSent.Load(),
			DatagramsRecv: met.datagramsRecv.Load(),
			Drops:         met.drops.Load(),
			Weight:        computeLaneWeight(l),
		}
		if q, ok := l.(*quicLane); ok && q.ps != nil {
			snap.LocalAddr = q.ps.localAddr.String()
			snap.LocalInterface = q.ps.interfaceName
			snap.LocalInterfaceIndex = q.ps.interfaceIndex
			snap.InterfacePinned = q.ps.interfaceIndex > 0
			if q.ps.publicAddr.IsValid() {
				snap.ReflexiveAddr = q.ps.publicAddr.String()
			}
		}
		lanes = append(lanes, snap)
		txBytes += snap.TxBytes
		rxBytes += snap.RxBytes
		dSent += snap.DatagramsSent
		dRecv += snap.DatagramsRecv
		dDrop += snap.Drops
	}
	return
}
