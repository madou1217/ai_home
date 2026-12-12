package remotedesktop

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/madou1217/ai_home/internal/adapters/networktransport"
)

const (
	muxFramePing       byte = 0x01
	muxFramePong       byte = 0x02
	muxFrameUDP        byte = 0x03
	muxFrameMode       byte = 0x04
	muxFrameStreamOpen byte = 0x10
	muxFrameStreamData byte = 0x11
	muxFrameStreamFin  byte = 0x12
	muxFrameStreamRst  byte = 0x13

	muxMaxChunkSize = 32 << 10
)

// wsMuxLane multiplexes reliable TCP streams (Apollo 47984/47989/47990/48010),
// low-latency UDP datagrams (Moonlight video/audio/input), and RTT heartbeats
// over a single WebSocket connection (either direct metro TCP-MUX or Aliyun BGP TLS-443 relay).
type wsMuxLane struct {
	id         string
	kind       string
	family     string
	label      string
	remoteAddr string
	ws         *websocket.Conn
	ctx        context.Context
	cancel     context.CancelFunc
	metrics    *laneMetrics

	onUDP  udpDeliverFn
	onTCP  tcpAcceptFn
	onMode modeUpdateFn

	highCh chan muxQueuedFrame // Priority lane: ping/pong, control/audio UDP, stream open/fin/rst
	dataCh chan muxQueuedFrame // Bulk lane: TCP stream data + video UDP

	nextStreamID atomic.Uint32
	streamsMu    sync.Mutex
	streams      map[uint32]*muxStream

	pingMu      sync.Mutex
	pendingPing map[uint64]chan struct{}

	closeOnce sync.Once
}

func newWSMuxLane(
	id, kind, family, label, remoteAddr string,
	ws *websocket.Conn,
	initialRTT int64,
	onUDP udpDeliverFn,
	onTCP tcpAcceptFn,
	onMode modeUpdateFn,
) *wsMuxLane {
	ctx, cancel := context.WithCancel(context.Background())
	ws.SetReadLimit(1 << 20)
	l := &wsMuxLane{
		id:          id,
		kind:        kind,
		family:      family,
		label:       label,
		remoteAddr:  remoteAddr,
		ws:          ws,
		ctx:         ctx,
		cancel:      cancel,
		metrics:     newLaneMetrics(initialRTT),
		onUDP:       onUDP,
		onTCP:       onTCP,
		onMode:      onMode,
		highCh:      make(chan muxQueuedFrame, 256),
		dataCh:      make(chan muxQueuedFrame, 512),
		streams:     make(map[uint32]*muxStream, 16),
		pendingPing: make(map[uint64]chan struct{}, 8),
	}
	go l.writeLoop()
	go l.readLoop()
	return l
}

// dialRelayWS connects to an aih-relay WebSocket room, waits for the peer "AIHR"
// ready signal, and returns a live wsMuxLane.
func dialRelayWS(
	ctx context.Context,
	id, label, remoteAddr, wsURL, fallbackWSURL string,
	insecureSkipVerify bool,
	onUDP udpDeliverFn,
	onTCP tcpAcceptFn,
	onMode modeUpdateFn,
) (*wsMuxLane, error) {
	candidates := []string{wsURL}
	if fallbackWSURL != "" {
		candidates = append(candidates, fallbackWSURL)
	}
	httpClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: insecureSkipVerify}, //nolint:gosec
		},
	}
	var lastErr error
	for _, target := range candidates {
		dialCtx, cancel := context.WithTimeout(ctx, 14*time.Second)
		ws, _, err := websocket.Dial(dialCtx, target, &websocket.DialOptions{
			HTTPClient:      httpClient,
			CompressionMode: websocket.CompressionDisabled,
		})
		if err != nil {
			cancel()
			lastErr = err
			continue
		}
		// Wait for "AIHR" pair-ready marker from aih-relay.
		_, readyMsg, err := ws.Read(dialCtx)
		cancel()
		if err != nil || !bytes.Equal(readyMsg, []byte("AIHR")) {
			_ = ws.Close(websocket.StatusNormalClosure, "ready_failed")
			if err != nil {
				lastErr = err
			} else {
				lastErr = errors.New("unexpected_relay_ready_frame")
			}
			continue
		}
		return newWSMuxLane(id, "relay-ws", "cloud-relay", label, remoteAddr, ws, 0, onUDP, onTCP, onMode), nil
	}
	if lastErr == nil {
		lastErr = errors.New("relay_dial_failed")
	}
	return nil, lastErr
}

// dialDirectTCPMuxWS opens a direct WebSocket mux lane to the paired remote aih-server.
func dialDirectTCPMuxWS(
	ctx context.Context,
	homeDir, id, family, label, remoteAddr, wsURL string, route ManagementRoute,
	onUDP udpDeliverFn,
	onTCP tcpAcceptFn,
	onMode modeUpdateFn,
) (*wsMuxLane, error) {
	dialCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	hdr := http.Header{}
	client := networktransport.NewTailscaleHTTPClient(homeDir, 0)
	if err := route.authorize(dialCtx, client, hdr); err != nil {
		return nil, err
	}
	ws, _, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
		HTTPClient:      client,
		HTTPHeader:      hdr,
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		return nil, err
	}
	if family == "" {
		family = "direct-tcp"
	}
	return newWSMuxLane(id, "tcp-mux-direct", family, label, remoteAddr, ws, 0, onUDP, onTCP, onMode), nil
}

func (l *wsMuxLane) ID() string               { return l.id }
func (l *wsMuxLane) Kind() string             { return l.kind }
func (l *wsMuxLane) Family() string           { return l.family }
func (l *wsMuxLane) Label() string            { return l.label }
func (l *wsMuxLane) RemoteAddr() string       { return l.remoteAddr }
func (l *wsMuxLane) Metrics() *laneMetrics    { return l.metrics }
func (l *wsMuxLane) Context() context.Context { return l.ctx }

func (l *wsMuxLane) enqueueHigh(frame []byte) error {
	select {
	case <-l.ctx.Done():
		return errLaneClosed
	case l.highCh <- muxQueuedFrame{data: frame}:
		return nil
	default:
		// Block briefly for control frames so TCP FIN/OPEN never get dropped.
		select {
		case <-l.ctx.Done():
			return errLaneClosed
		case l.highCh <- muxQueuedFrame{data: frame}:
			return nil
		case <-time.After(150 * time.Millisecond):
			l.metrics.drops.Add(1)
			return errors.New("mux_high_queue_full")
		}
	}
}

func (l *wsMuxLane) enqueueDataReliable(ctx context.Context, frame []byte) error {
	select {
	case <-l.ctx.Done():
		return errLaneClosed
	case <-ctx.Done():
		return ctx.Err()
	case l.dataCh <- muxQueuedFrame{data: frame}:
		return nil
	}
}

// Media frames have a short lifetime; reliable stream frames do not expire.
type muxQueuedFrame struct {
	data    []byte
	expires time.Time
}

func (l *wsMuxLane) enqueueUDP(frame []byte, high bool) error {
	ch := l.dataCh
	if high {
		ch = l.highCh
	}
	select {
	case <-l.ctx.Done():
		return errLaneClosed
	case ch <- muxQueuedFrame{data: frame, expires: time.Now().Add(mediaSendBudget)}:
		return nil
	default:
		l.metrics.drops.Add(1)
		return errMediaCongested
	}
}

func (l *wsMuxLane) writeFrame(frame muxQueuedFrame) error {
	if !frame.expires.IsZero() && time.Now().After(frame.expires) {
		l.metrics.drops.Add(1)
		return nil
	}
	// Bound writes for reliable frames too: a blocked WebSocket otherwise holds
	// every later ping and input packet, even after the media queue expires.
	deadline := time.Now().Add(250 * time.Millisecond)
	if !frame.expires.IsZero() {
		deadline = frame.expires
	}
	ctx, cancel := context.WithDeadline(l.ctx, deadline)
	defer cancel()
	return l.ws.Write(ctx, websocket.MessageBinary, frame.data)
}

func (l *wsMuxLane) writeLoop() {
	defer l.Close()
	for {
		// Always prioritize highCh (pings, stream control, input/audio UDP) over bulk data.
		select {
		case <-l.ctx.Done():
			return
		case frame := <-l.highCh:
			if err := l.writeFrame(frame); err != nil {
				return
			}
			continue
		default:
		}
		select {
		case <-l.ctx.Done():
			return
		case frame := <-l.highCh:
			if err := l.writeFrame(frame); err != nil {
				return
			}
		case frame := <-l.dataCh:
			if err := l.writeFrame(frame); err != nil {
				return
			}
		}
	}
}

func (l *wsMuxLane) readLoop() {
	defer l.Close()
	for {
		_, data, err := l.ws.Read(l.ctx)
		if err != nil {
			return
		}
		if len(data) == 0 {
			continue
		}
		switch data[0] {
		case muxFramePing:
			if len(data) >= 9 {
				resp := make([]byte, 9)
				resp[0] = muxFramePong
				copy(resp[1:9], data[1:9])
				_ = l.enqueueHigh(resp)
			}
		case muxFramePong:
			if len(data) >= 9 {
				ts := binary.BigEndian.Uint64(data[1:9])
				l.pingMu.Lock()
				ch, ok := l.pendingPing[ts]
				if ok {
					delete(l.pendingPing, ts)
				}
				l.pingMu.Unlock()
				if ok {
					close(ch)
				}
			}
		case muxFrameMode:
			if len(data) >= 2 && l.onMode != nil {
				l.onMode(NormalizeMultipathMode(string(data[1:])))
			}
		case muxFrameUDP:
			// [0x03][targetPort:2][clientPort:2][msgSeq:4][payload...]
			if len(data) > 9 {
				targetPort := binary.BigEndian.Uint16(data[1:3])
				clientPort := binary.BigEndian.Uint16(data[3:5])
				msgSeq := binary.BigEndian.Uint32(data[5:9])
				payload := data[9:]
				l.metrics.datagramsRecv.Add(1)
				l.metrics.rxBytes.Add(int64(len(payload)))
				if l.onUDP != nil {
					l.onUDP(l.id, targetPort, clientPort, msgSeq, payload)
				}
			}
		case muxFrameStreamOpen:
			if len(data) >= 7 {
				sid := binary.BigEndian.Uint32(data[1:5])
				port := binary.BigEndian.Uint16(data[5:7])
				if !IsAllowedTCPPort(port) || l.onTCP == nil {
					l.sendStreamRst(sid)
					continue
				}
				st := newMuxStream(l, sid)
				l.streamsMu.Lock()
				l.streams[sid] = st
				l.streamsMu.Unlock()
				go l.onTCP(l.id, port, st)
			}
		case muxFrameStreamData:
			if len(data) > 5 {
				sid := binary.BigEndian.Uint32(data[1:5])
				chunk := make([]byte, len(data)-5)
				copy(chunk, data[5:])
				l.metrics.rxBytes.Add(int64(len(chunk)))
				l.streamsMu.Lock()
				st := l.streams[sid]
				l.streamsMu.Unlock()
				if st != nil {
					st.pushData(chunk)
				}
			}
		case muxFrameStreamFin:
			if len(data) >= 5 {
				sid := binary.BigEndian.Uint32(data[1:5])
				l.streamsMu.Lock()
				st := l.streams[sid]
				l.streamsMu.Unlock()
				if st != nil {
					st.markRemoteFin()
				}
			}
		case muxFrameStreamRst:
			if len(data) >= 5 {
				sid := binary.BigEndian.Uint32(data[1:5])
				l.streamsMu.Lock()
				st := l.streams[sid]
				delete(l.streams, sid)
				l.streamsMu.Unlock()
				if st != nil {
					st.forceClose()
				}
			}
		}
	}
}

func (l *wsMuxLane) OpenTCPStream(ctx context.Context, port uint16) (io.ReadWriteCloser, error) {
	if l.ctx.Err() != nil {
		return nil, errLaneClosed
	}
	sid := l.nextStreamID.Add(1)
	st := newMuxStream(l, sid)
	l.streamsMu.Lock()
	l.streams[sid] = st
	l.streamsMu.Unlock()

	var frame [7]byte
	frame[0] = muxFrameStreamOpen
	binary.BigEndian.PutUint32(frame[1:5], sid)
	binary.BigEndian.PutUint16(frame[5:7], port)
	if err := l.enqueueHigh(frame[:]); err != nil {
		l.removeStream(sid)
		st.forceClose()
		return nil, err
	}
	return st, nil
}

func (l *wsMuxLane) SendUDP(targetPort, clientPort uint16, msgSeq uint32, payload []byte) (int, error) {
	if len(payload) == 0 {
		return 0, nil
	}
	frame := make([]byte, 9+len(payload))
	frame[0] = muxFrameUDP
	binary.BigEndian.PutUint16(frame[1:3], targetPort)
	binary.BigEndian.PutUint16(frame[3:5], clientPort)
	binary.BigEndian.PutUint32(frame[5:9], msgSeq)
	copy(frame[9:], payload)

	var err error
	// Control / input / audio / RTSP ping ports ride the priority queue so video bursts never delay input.
	if targetPort != 47998 || len(payload) <= 256 {
		err = l.enqueueUDP(frame, true)
	} else {
		err = l.enqueueUDP(frame, false)
	}
	if err != nil {
		return 0, err
	}
	l.metrics.datagramsSent.Add(1)
	l.metrics.txBytes.Add(int64(len(payload)))
	return 1, nil
}

func (l *wsMuxLane) SendMode(_ context.Context, mode MultipathMode) error {
	raw := []byte(string(mode))
	frame := make([]byte, 1+len(raw))
	frame[0] = muxFrameMode
	copy(frame[1:], raw)
	return l.enqueueHigh(frame)
}

func (l *wsMuxLane) Ping(ctx context.Context) (int64, error) {
	if l.ctx.Err() != nil {
		return 0, errLaneClosed
	}
	ts := uint64(time.Now().UnixNano())
	ch := make(chan struct{})
	l.pingMu.Lock()
	l.pendingPing[ts] = ch
	l.pingMu.Unlock()
	defer func() {
		l.pingMu.Lock()
		delete(l.pendingPing, ts)
		l.pingMu.Unlock()
	}()

	var frame [9]byte
	frame[0] = muxFramePing
	binary.BigEndian.PutUint64(frame[1:9], ts)
	started := time.Now()
	if err := l.enqueueHigh(frame[:]); err != nil {
		return 0, err
	}
	timer := time.NewTimer(4500 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ch:
		ms := time.Since(started).Milliseconds()
		if ms < 1 {
			ms = 1
		}
		return ms, nil
	case <-timer.C:
		return 0, errors.New("mux_ping_timeout")
	case <-ctx.Done():
		return 0, ctx.Err()
	case <-l.ctx.Done():
		return 0, errLaneClosed
	}
}

func (l *wsMuxLane) sendStreamFin(sid uint32) {
	var frame [5]byte
	frame[0] = muxFrameStreamFin
	binary.BigEndian.PutUint32(frame[1:5], sid)
	_ = l.enqueueHigh(frame[:])
}

func (l *wsMuxLane) sendStreamRst(sid uint32) {
	var frame [5]byte
	frame[0] = muxFrameStreamRst
	binary.BigEndian.PutUint32(frame[1:5], sid)
	_ = l.enqueueHigh(frame[:])
}

func (l *wsMuxLane) removeStream(sid uint32) {
	l.streamsMu.Lock()
	delete(l.streams, sid)
	l.streamsMu.Unlock()
}

func (l *wsMuxLane) Close() {
	l.closeOnce.Do(func() {
		l.metrics.state.Store("down")
		l.cancel()
		l.streamsMu.Lock()
		for id, st := range l.streams {
			st.forceClose()
			delete(l.streams, id)
		}
		l.streamsMu.Unlock()
		if l.ws != nil {
			_ = l.ws.Close(websocket.StatusNormalClosure, "lane_closed")
		}
	})
}

// muxStream implements io.ReadWriteCloser (plus CloseWrite) for one TCP stream
// multiplexed over wsMuxLane.
type muxStream struct {
	lane      *wsMuxLane
	id        uint32
	recvCh    chan []byte
	remoteFin chan struct{}
	pending   []byte
	done      chan struct{}
	finOnce   sync.Once
	closeOnce sync.Once
	writeFin  atomic.Bool
}

func newMuxStream(lane *wsMuxLane, id uint32) *muxStream {
	return &muxStream{
		lane:      lane,
		id:        id,
		recvCh:    make(chan []byte, 128),
		remoteFin: make(chan struct{}),
		done:      make(chan struct{}),
	}
}

func (s *muxStream) pushData(b []byte) {
	select {
	case <-s.done:
	case s.recvCh <- b:
	}
}

func (s *muxStream) markRemoteFin() {
	s.finOnce.Do(func() {
		close(s.remoteFin)
	})
}

func (s *muxStream) forceClose() {
	s.closeOnce.Do(func() {
		close(s.done)
		s.markRemoteFin()
	})
}

func (s *muxStream) Read(p []byte) (int, error) {
	if len(s.pending) > 0 {
		n := copy(p, s.pending)
		s.pending = s.pending[n:]
		return n, nil
	}
	select {
	case chunk, ok := <-s.recvCh:
		if !ok {
			return 0, io.EOF
		}
		n := copy(p, chunk)
		if n < len(chunk) {
			s.pending = chunk[n:]
		}
		return n, nil
	case <-s.remoteFin:
		// Stream frames are ordered. Drain queued bytes before reporting EOF.
		select {
		case chunk := <-s.recvCh:
			n := copy(p, chunk)
			if n < len(chunk) {
				s.pending = chunk[n:]
			}
			return n, nil
		default:
			return 0, io.EOF
		}
	case <-s.done:
		return 0, io.EOF
	}
}

func (s *muxStream) Write(p []byte) (int, error) {
	if s.writeFin.Load() {
		return 0, io.ErrClosedPipe
	}
	total := 0
	for len(p) > 0 {
		n := len(p)
		if n > muxMaxChunkSize {
			n = muxMaxChunkSize
		}
		frame := make([]byte, 5+n)
		frame[0] = muxFrameStreamData
		binary.BigEndian.PutUint32(frame[1:5], s.id)
		copy(frame[5:], p[:n])
		if err := s.lane.enqueueDataReliable(s.lane.ctx, frame); err != nil {
			return total, err
		}
		s.lane.metrics.txBytes.Add(int64(n))
		total += n
		p = p[n:]
	}
	return total, nil
}

func (s *muxStream) CloseWrite() error {
	if s.writeFin.CompareAndSwap(false, true) {
		s.lane.sendStreamFin(s.id)
	}
	return nil
}

func (s *muxStream) Close() error {
	_ = s.CloseWrite()
	s.lane.removeStream(s.id)
	s.forceClose()
	return nil
}
