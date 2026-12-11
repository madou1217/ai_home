package remotedesktop

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
)

// LaneSnapshot describes live telemetry for one transport lane in a multipath bridge.
type LaneSnapshot struct {
	ID                  string `json:"id"`
	NetworkGroup        string `json:"networkGroup,omitempty"`
	Kind                string `json:"kind"`   // quic-p2p-stun | lan-direct | tailscale-quic | tcp-mux-direct | relay-ws
	Family              string `json:"family"` // direct-udp | direct-tcp | cloud-relay
	Label               string `json:"label"`
	RemoteAddr          string `json:"remoteAddr,omitempty"`
	LocalAddr           string `json:"localAddr,omitempty"`
	LocalInterface      string `json:"localInterface,omitempty"`
	LocalInterfaceIndex int    `json:"localInterfaceIndex,omitempty"`
	InterfacePinned     bool   `json:"interfacePinned,omitempty"`
	ReflexiveAddr       string `json:"reflexiveAddr,omitempty"`
	State               string `json:"state"` // healthy | degraded | reconnecting | down
	Role                string `json:"role"`  // primary | bonding | standby | degraded
	RTTMs               int64  `json:"rttMs"`
	JitterMs            int64  `json:"jitterMs"`
	TxBytes             int64  `json:"txBytes"`
	RxBytes             int64  `json:"rxBytes"`
	DatagramsSent       int64  `json:"datagramsSent"`
	DatagramsRecv       int64  `json:"datagramsRecv"`
	Drops               int64  `json:"drops"`
	Weight              int    `json:"weight"`
}

// udpDeliverFn handles an incoming reassembled UDP datagram from any transport lane.
type udpDeliverFn func(laneID string, targetPort, clientPort uint16, msgSeq uint32, payload []byte)

// tcpAcceptFn handles an incoming bridged TCP stream on the host side.
type tcpAcceptFn func(laneID string, port uint16, stream io.ReadWriteCloser)

// modeUpdateFn handles a remote live multipath-mode change command.
type modeUpdateFn func(mode MultipathMode)

// transportLane is the uniform contract implemented by QUIC P2P lanes,
// direct management TCP-MUX lanes, and BGP cloud relay WebSocket lanes.
type transportLane interface {
	ID() string
	Kind() string
	Family() string
	Label() string
	RemoteAddr() string
	OpenTCPStream(ctx context.Context, port uint16) (io.ReadWriteCloser, error)
	SendUDP(targetPort, clientPort uint16, msgSeq uint32, payload []byte) (int, error)
	SendMode(ctx context.Context, mode MultipathMode) error
	Ping(ctx context.Context) (int64, error)
	Metrics() *laneMetrics
	Context() context.Context
	Close()
}

type laneMetrics struct {
	ewmaRTTMs       atomic.Int64
	lastRTTMs       atomic.Int64
	jitterMs        atomic.Int64
	consecutiveMiss atomic.Int32
	state           atomic.Value // string: healthy | degraded | down
	txBytes         atomic.Int64
	rxBytes         atomic.Int64
	datagramsSent   atomic.Int64
	datagramsRecv   atomic.Int64
	drops           atomic.Int64
	lastSuccessUnix atomic.Int64
}

func newLaneMetrics(initialRTT int64) *laneMetrics {
	m := &laneMetrics{}
	// Allow initialRTT == 0 so the very first real Ping() seeds exact EWMA RTT
	// without carrying handshake/pairing-wait latency bias.
	if initialRTT > 0 {
		m.ewmaRTTMs.Store(initialRTT)
		m.lastRTTMs.Store(initialRTT)
	}
	m.state.Store("healthy")
	m.lastSuccessUnix.Store(time.Now().UnixMilli())
	return m
}

func (m *laneMetrics) recordRTT(ms int64) {
	if ms < 1 {
		ms = 1
	}
	prev := m.ewmaRTTMs.Load()
	if prev <= 0 {
		m.ewmaRTTMs.Store(ms)
	} else {
		// EWMA alpha = 0.35 for fast spike response without wild oscillation.
		next := (prev*65 + ms*35) / 100
		if next < 1 {
			next = 1
		}
		m.ewmaRTTMs.Store(next)
		diff := ms - prev
		if diff < 0 {
			diff = -diff
		}
		prevJ := m.jitterMs.Load()
		m.jitterMs.Store((prevJ*75 + diff*25) / 100)
	}
	m.lastRTTMs.Store(ms)
	m.consecutiveMiss.Store(0)
	m.lastSuccessUnix.Store(time.Now().UnixMilli())
	m.state.Store("healthy")
}

func (m *laneMetrics) recordMiss() int32 {
	n := m.consecutiveMiss.Add(1)
	if n >= 2 {
		m.state.Store("down")
	} else {
		m.state.Store("degraded")
	}
	return n
}

func (m *laneMetrics) stateStr() string {
	if v, ok := m.state.Load().(string); ok && v != "" {
		return v
	}
	return "healthy"
}

// udpDedupRing suppresses duplicate UDP packets sent concurrently over multiple
// paths in redundant/auto mode while staying O(1) and allocation-free.
type udpDedupRing struct {
	mu    sync.Mutex
	slots [1024]dedupEntry
}

type dedupEntry struct {
	key  uint64
	seen int64
}

func newUDPDedupRing() *udpDedupRing {
	return &udpDedupRing{}
}

// seenBefore returns true iff (targetPort, clientPort, msgSeq) was already delivered
// within the last 2 seconds.
func (r *udpDedupRing) seenBefore(targetPort, clientPort uint16, msgSeq uint32) bool {
	if msgSeq == 0 {
		return false
	}
	key := (uint64(targetPort) << 48) | (uint64(clientPort) << 32) | uint64(msgSeq)
	idx := (key ^ (key >> 17) ^ (key >> 33)) & 1023
	now := time.Now().UnixMilli()

	r.mu.Lock()
	ent := &r.slots[idx]
	if ent.key == key && now-ent.seen < 2000 {
		r.mu.Unlock()
		return true
	}
	ent.key = key
	ent.seen = now
	r.mu.Unlock()
	return false
}

// quicLane wraps a single physical UDP socket + QUIC connection (Stream + RFC 9221 Datagram).
type quicLane struct {
	id              string
	kind            string
	label           string
	remoteAddr      string
	ps              *punchSocket
	tr              *quic.Transport
	listener        *quic.Listener
	conn            *quic.Conn
	ctx             context.Context
	cancel          context.CancelFunc
	metrics         *laneMetrics
	reassembler     *datagramReassembler
	onUDP           udpDeliverFn
	onTCP           tcpAcceptFn
	onMode          modeUpdateFn
	closeOnce       sync.Once
	udpSendCh       chan quicUDPSend
	udpSendingSince atomic.Int64
}

func newQUICLane(
	id, kind, label, remoteAddr string,
	ps *punchSocket,
	tr *quic.Transport,
	listener *quic.Listener,
	conn *quic.Conn,
	onUDP udpDeliverFn,
	onTCP tcpAcceptFn,
	onMode modeUpdateFn,
) *quicLane {
	ctx, cancel := context.WithCancel(context.Background())
	l := &quicLane{
		id:          id,
		kind:        kind,
		label:       label,
		remoteAddr:  remoteAddr,
		ps:          ps,
		tr:          tr,
		listener:    listener,
		conn:        conn,
		ctx:         ctx,
		cancel:      cancel,
		metrics:     newLaneMetrics(0),
		reassembler: newDatagramReassembler(),
		onUDP:       onUDP,
		onTCP:       onTCP,
		onMode:      onMode,
		udpSendCh:   make(chan quicUDPSend, quicMediaQueueSize),
	}
	go l.watchConn()
	go l.sendUDPLoop()
	go l.recvDatagramLoop()
	// Always accept incoming QUIC streams on both Client and Host so
	// bidirectional StreamKindPing heartbeats never time out on either side.
	go l.acceptStreamLoop()
	return l
}

func (l *quicLane) ID() string               { return l.id }
func (l *quicLane) Kind() string             { return l.kind }
func (l *quicLane) Family() string           { return "direct-udp" }
func (l *quicLane) Label() string            { return l.label }
func (l *quicLane) RemoteAddr() string       { return l.remoteAddr }
func (l *quicLane) Metrics() *laneMetrics    { return l.metrics }
func (l *quicLane) Context() context.Context { return l.ctx }

func (l *quicLane) watchConn() {
	select {
	case <-l.conn.Context().Done():
		slog.Info("remote desktop QUIC lane closed", "lane", l.id, "kind", l.kind, "cause", context.Cause(l.conn.Context()))
		l.metrics.state.Store("down")
		l.cancel()
	case <-l.ctx.Done():
	}
}

func (l *quicLane) OpenTCPStream(ctx context.Context, port uint16) (io.ReadWriteCloser, error) {
	openCtx, cancel := context.WithTimeout(ctx, 3500*time.Millisecond)
	stream, err := l.conn.OpenStreamSync(openCtx)
	cancel()
	if err != nil {
		l.metrics.drops.Add(1)
		return nil, err
	}
	var hdr [3]byte
	hdr[0] = StreamKindTCP
	binary.BigEndian.PutUint16(hdr[1:3], port)
	if _, err := stream.Write(hdr[:]); err != nil {
		_ = stream.Close()
		l.metrics.drops.Add(1)
		return nil, err
	}
	return stream, nil
}

func (l *quicLane) SendUDP(targetPort, clientPort uint16, msgSeq uint32, payload []byte) (int, error) {
	sent, err := l.enqueueUDP(targetPort, clientPort, msgSeq, payload)
	if err != nil {
		l.metrics.drops.Add(1)
		return sent, err
	}
	return sent, nil
}

func (l *quicLane) SendMode(ctx context.Context, mode MultipathMode) error {
	openCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	stream, err := l.conn.OpenStreamSync(openCtx)
	if err != nil {
		return err
	}
	defer stream.Close()
	defer stream.CancelRead(0)
	_ = stream.SetDeadline(time.Now().Add(2 * time.Second))
	raw := []byte(string(mode))
	if len(raw) > 32 {
		raw = raw[:32]
	}
	buf := make([]byte, 2+len(raw))
	buf[0] = StreamKindMode
	buf[1] = byte(len(raw))
	copy(buf[2:], raw)
	_, err = stream.Write(buf)
	return err
}

func (l *quicLane) Ping(ctx context.Context) (int64, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	started := time.Now()
	stream, err := l.conn.OpenStreamSync(probeCtx)
	if err != nil {
		return 0, err
	}
	defer stream.Close()
	defer stream.CancelRead(0)
	_ = stream.SetDeadline(time.Now().Add(2500 * time.Millisecond))
	var req [9]byte
	req[0] = StreamKindPing
	binary.BigEndian.PutUint64(req[1:9], uint64(started.UnixNano()))
	if _, err := stream.Write(req[:]); err != nil {
		return 0, err
	}
	var resp [8]byte
	if _, err := io.ReadFull(stream, resp[:]); err != nil {
		return 0, err
	}
	ms := time.Since(started).Milliseconds()
	if ms < 1 {
		ms = 1
	}
	return ms, nil
}

func (l *quicLane) recvDatagramLoop() {
	for {
		frame, err := l.conn.ReceiveDatagram(l.ctx)
		if err != nil {
			return
		}
		targetPort, clientPort, msgSeq, payload, complete := l.reassembler.push(frame)
		if !complete || clientPort == 0 {
			continue
		}
		l.metrics.datagramsRecv.Add(1)
		l.metrics.rxBytes.Add(int64(len(payload)))
		if l.onUDP != nil {
			l.onUDP(l.id, targetPort, clientPort, msgSeq, payload)
		}
	}
}

func (l *quicLane) acceptStreamLoop() {
	for {
		stream, err := l.conn.AcceptStream(l.ctx)
		if err != nil {
			return
		}
		go l.handleIncomingStream(stream)
	}
}

func (l *quicLane) handleIncomingStream(stream *quic.Stream) {
	defer stream.CancelRead(0)
	_ = stream.SetReadDeadline(time.Now().Add(5 * time.Second))
	var hdr [1]byte
	if _, err := io.ReadFull(stream, hdr[:]); err != nil {
		_ = stream.Close()
		return
	}
	switch hdr[0] {
	case StreamKindPing:
		var ts [8]byte
		if _, err := io.ReadFull(stream, ts[:]); err == nil {
			_, _ = stream.Write(ts[:])
		}
		_ = stream.Close()
	case StreamKindMode:
		var lenBuf [1]byte
		if _, err := io.ReadFull(stream, lenBuf[:]); err == nil && lenBuf[0] > 0 && lenBuf[0] <= 32 {
			mb := make([]byte, lenBuf[0])
			if _, err := io.ReadFull(stream, mb); err == nil && l.onMode != nil {
				l.onMode(NormalizeMultipathMode(string(mb)))
			}
		}
		_ = stream.Close()
	case StreamKindTCP:
		var portBuf [2]byte
		if _, err := io.ReadFull(stream, portBuf[:]); err != nil {
			_ = stream.Close()
			return
		}
		port := binary.BigEndian.Uint16(portBuf[:])
		if !IsAllowedTCPPort(port) || l.onTCP == nil {
			_ = stream.Close()
			return
		}
		_ = stream.SetReadDeadline(time.Time{})
		l.onTCP(l.id, port, stream)
	default:
		_ = stream.Close()
	}
}

func (l *quicLane) Close() {
	l.closeOnce.Do(func() {
		l.metrics.state.Store("down")
		l.cancel()
		if l.conn != nil {
			_ = l.conn.CloseWithError(0, "lane_closed")
		}
		if l.listener != nil {
			_ = l.listener.Close()
		}
		if l.tr != nil {
			_ = l.tr.Close()
		}
		if l.ps != nil {
			l.ps.close()
		}
	})
}

var errLaneClosed = errors.New("multipath_lane_closed")
