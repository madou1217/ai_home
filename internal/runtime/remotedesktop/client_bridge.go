package remotedesktop

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
)

// ConnectRequest specifies the target paired server profile to bridge.
type ConnectRequest struct {
	ProfileID     string
	ProfileName   string
	Endpoint      string
	ManagementKey string
}

// BridgeStatus summarizes the live client-side remote-desktop tunnel state.
type BridgeStatus struct {
	State            string         `json:"state"` // disconnected | connecting | connected | error
	ProfileID        string         `json:"profileId,omitempty"`
	ProfileName      string         `json:"profileName,omitempty"`
	SessionID        string         `json:"sessionId,omitempty"`
	TransportPath    string         `json:"transportPath,omitempty"` // lan-direct | quic-p2p-stun | tailscale-quic
	RemotePeerAddr   string         `json:"remotePeerAddr,omitempty"`
	LocalEndpoint    string         `json:"localEndpoint"`
	TCPPorts         []uint16       `json:"tcpPorts"`
	UDPPorts         []uint16       `json:"udpPorts"`
	RTTMs            int64          `json:"rttMs"`
	TxBytes          int64          `json:"txBytes"`
	RxBytes          int64          `json:"rxBytes"`
	DatagramsSent    int64          `json:"datagramsSent"`
	DatagramsRecv    int64          `json:"datagramsRecv"`
	DatagramsDropped int64          `json:"datagramsDropped"`
	ActiveTCPStreams int64          `json:"activeTcpStreams"`
	ConnectedAtMs    int64          `json:"connectedAtMs,omitempty"`
	LastError        string         `json:"lastError,omitempty"`
	RemoteHostInfo   *LocalHostInfo `json:"remoteHostInfo,omitempty"`
}

// ClientBridge manages a local loopback Moonlight bridge (`127.0.0.1:47984..48010`)
// connected to a remote host over a pinned QUIC Stream + RFC 9221 Datagram channel.
type ClientBridge struct {
	mu      sync.Mutex
	session *clientSession
	lastErr string
}

// NewClientBridge initializes an idle client bridge.
func NewClientBridge() *ClientBridge {
	return &ClientBridge{}
}

// Status returns the current client bridge snapshot.
func (b *ClientBridge) Status() BridgeStatus {
	b.mu.Lock()
	sess := b.session
	lastErr := b.lastErr
	b.mu.Unlock()
	if sess == nil {
		state := "disconnected"
		if lastErr != "" {
			state = "error"
		}
		return BridgeStatus{
			State:         state,
			LocalEndpoint: "127.0.0.1",
			TCPPorts:      DefaultTCPPorts,
			UDPPorts:      DefaultUDPPorts,
			LastError:     lastErr,
		}
	}
	return sess.status()
}

// Disconnect closes any active remote-desktop bridge cleanly.
func (b *ClientBridge) Disconnect() {
	b.mu.Lock()
	sess := b.session
	b.session = nil
	b.lastErr = ""
	b.mu.Unlock()
	if sess != nil {
		sess.close()
	}
}

// Connect establishes a STUN-punched QUIC Stream + Datagram bridge to the target
// server and binds local 127.0.0.1 Moonlight ports.
func (b *ClientBridge) Connect(ctx context.Context, req ConnectRequest) (BridgeStatus, error) {
	if strings.TrimSpace(req.Endpoint) == "" || strings.TrimSpace(req.ManagementKey) == "" {
		return b.Status(), errors.New("target_server_profile_incomplete")
	}
	b.Disconnect()

	ps, err := openPunchSocket(ctx)
	if err != nil {
		b.setLastError(err.Error())
		return b.Status(), err
	}

	sessionID := randomHex(12)
	sessionToken := randomHex(24)

	prepResp, err := callHostPrepare(ctx, req.Endpoint, req.ManagementKey, PrepareRequest{
		SessionID:        sessionID,
		SessionToken:     sessionToken,
		ClientCandidates: ps.candidates,
	})
	if err != nil {
		ps.close()
		b.setLastError(err.Error())
		return b.Status(), err
	}
	if len(prepResp.HostCandidates) == 0 || prepResp.HostCertSHA256 == "" {
		ps.close()
		err := errors.New("host_returned_no_quic_candidates")
		b.setLastError(err.Error())
		return b.Status(), err
	}

	tr := &quic.Transport{Conn: ps.demux}
	dialCtx, cancelDial := context.WithTimeout(ctx, 18*time.Second)
	defer cancelDial()

	punchCtx, stopPunch := context.WithCancel(dialCtx)
	go firePunchBursts(punchCtx, ps.demux, prepResp.HostCandidates, sessionToken, 10*time.Second)

	// Give the host's concurrent punch burst a tiny head start so NAT pinholes exist.
	select {
	case <-time.After(140 * time.Millisecond):
	case <-dialCtx.Done():
		stopPunch()
		_ = tr.Close()
		ps.close()
		b.setLastError(dialCtx.Err().Error())
		return b.Status(), dialCtx.Err()
	}

	conn, chosenAddr, err := raceQUICDial(dialCtx, tr, prepResp.HostCandidates, prepResp.HostCertSHA256)
	stopPunch()
	if err != nil {
		_ = tr.Close()
		ps.close()
		b.setLastError(err.Error())
		return b.Status(), fmt.Errorf("quic_p2p_dial_failed: %w", err)
	}

	if err := authenticateClientConn(dialCtx, conn, sessionToken); err != nil {
		_ = conn.CloseWithError(1, "auth_failed")
		_ = tr.Close()
		ps.close()
		b.setLastError(err.Error())
		return b.Status(), fmt.Errorf("quic_session_auth_failed: %w", err)
	}

	lifeCtx, cancelLife := context.WithCancel(context.Background())
	hostInfoCopy := prepResp.HostInfo
	sess := &clientSession{
		profileID:     req.ProfileID,
		profileName:   req.ProfileName,
		sessionID:     sessionID,
		transportPath: classifyCandidatePath(chosenAddr),
		remoteAddr:    chosenAddr.String(),
		ps:            ps,
		tr:            tr,
		conn:          conn,
		ctx:           lifeCtx,
		cancel:        cancelLife,
		connectedAtMs: time.Now().UnixMilli(),
		remoteHost:    &hostInfoCopy,
		tcpListeners:  make(map[uint16]net.Listener, len(DefaultTCPPorts)),
		udpListeners:  make(map[uint16]*net.UDPConn, len(DefaultUDPPorts)),
		reassembler:   newDatagramReassembler(),
	}

	if err := sess.bindLoopbackListeners(); err != nil {
		sess.close()
		b.setLastError(err.Error())
		return b.Status(), err
	}

	b.mu.Lock()
	b.session = sess
	b.lastErr = ""
	b.mu.Unlock()

	sess.startLoops(func(reason string) {
		b.mu.Lock()
		if b.session == sess {
			b.session = nil
			if reason != "" {
				b.lastErr = reason
			}
		}
		b.mu.Unlock()
	})

	// Measure initial RTT immediately so UI shows real latency on first load.
	if rtt, err := sess.measureRTT(ctx); err == nil {
		sess.rttMs.Store(rtt)
	}
	return sess.status(), nil
}

func (b *ClientBridge) setLastError(msg string) {
	b.mu.Lock()
	b.lastErr = msg
	b.mu.Unlock()
}

type clientSession struct {
	profileID     string
	profileName   string
	sessionID     string
	transportPath string
	remoteAddr    string
	ps            *punchSocket
	tr            *quic.Transport
	conn          *quic.Conn
	ctx           context.Context
	cancel        context.CancelFunc
	connectedAtMs int64
	remoteHost    *LocalHostInfo

	tcpListeners map[uint16]net.Listener
	udpListeners map[uint16]*net.UDPConn
	reassembler  *datagramReassembler

	msgSeq           atomic.Uint32
	rttMs            atomic.Int64
	txBytes          atomic.Int64
	rxBytes          atomic.Int64
	datagramsSent    atomic.Int64
	datagramsRecv    atomic.Int64
	datagramsDropped atomic.Int64
	activeTCPStreams atomic.Int64
	closed           atomic.Bool
	closeOnce        sync.Once
}

func (s *clientSession) status() BridgeStatus {
	state := "connected"
	if s.closed.Load() || s.conn.Context().Err() != nil {
		state = "disconnected"
	}
	return BridgeStatus{
		State:            state,
		ProfileID:        s.profileID,
		ProfileName:      s.profileName,
		SessionID:        s.sessionID,
		TransportPath:    s.transportPath,
		RemotePeerAddr:   s.remoteAddr,
		LocalEndpoint:    "127.0.0.1",
		TCPPorts:         DefaultTCPPorts,
		UDPPorts:         DefaultUDPPorts,
		RTTMs:            s.rttMs.Load(),
		TxBytes:          s.txBytes.Load(),
		RxBytes:          s.rxBytes.Load(),
		DatagramsSent:    s.datagramsSent.Load(),
		DatagramsRecv:    s.datagramsRecv.Load(),
		DatagramsDropped: s.datagramsDropped.Load(),
		ActiveTCPStreams: s.activeTCPStreams.Load(),
		ConnectedAtMs:    s.connectedAtMs,
		RemoteHostInfo:   s.remoteHost,
	}
}

func (s *clientSession) bindLoopbackListeners() error {
	for _, port := range DefaultTCPPorts {
		ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			return fmt.Errorf("bind_local_tcp_%d_failed: %w", port, err)
		}
		s.tcpListeners[port] = ln
	}
	for _, port := range DefaultUDPPorts {
		uc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(port)})
		if err != nil {
			return fmt.Errorf("bind_local_udp_%d_failed: %w", port, err)
		}
		_ = uc.SetReadBuffer(4 << 20)
		_ = uc.SetWriteBuffer(4 << 20)
		s.udpListeners[port] = uc
	}
	return nil
}

func (s *clientSession) startLoops(onDone func(reason string)) {
	for port, ln := range s.tcpListeners {
		go s.acceptTCPLoop(port, ln)
	}
	for port, uc := range s.udpListeners {
		go s.readUDPLoop(port, uc)
	}
	go s.receiveDatagramLoop()
	go s.rttLoop()
	go func() {
		select {
		case <-s.conn.Context().Done():
			reason := ""
			if !s.closed.Load() {
				reason = "quic_connection_closed"
			}
			s.close()
			if onDone != nil {
				onDone(reason)
			}
		case <-s.ctx.Done():
		}
	}()
}

func (s *clientSession) acceptTCPLoop(port uint16, ln net.Listener) {
	for {
		localConn, err := ln.Accept()
		if err != nil {
			return
		}
		go s.forwardTCPConn(port, localConn)
	}
}

func (s *clientSession) forwardTCPConn(port uint16, localConn net.Conn) {
	defer localConn.Close()
	if tc, ok := localConn.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
	openCtx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	stream, err := s.conn.OpenStreamSync(openCtx)
	cancel()
	if err != nil {
		return
	}
	defer stream.Close()

	var hdr [3]byte
	hdr[0] = StreamKindTCP
	binary.BigEndian.PutUint16(hdr[1:3], port)
	if _, err := stream.Write(hdr[:]); err != nil {
		return
	}
	s.activeTCPStreams.Add(1)
	defer s.activeTCPStreams.Add(-1)
	spliceBidirectional(localConn, stream, &s.rxBytes, &s.txBytes)
}

func (s *clientSession) readUDPLoop(targetPort uint16, uc *net.UDPConn) {
	buf := make([]byte, 4096)
	for {
		nRead, srcAddr, err := uc.ReadFromUDPAddrPort(buf)
		if err != nil {
			return
		}
		if nRead <= 0 || srcAddr.Port() == 0 {
			continue
		}
		msgID := uint16(s.msgSeq.Add(1))
		sent, err := sendFramedUDP(s.conn, targetPort, srcAddr.Port(), msgID, buf[:nRead])
		if err != nil {
			s.datagramsDropped.Add(1)
			continue
		}
		s.datagramsSent.Add(int64(sent))
		s.txBytes.Add(int64(nRead))
	}
}

func (s *clientSession) receiveDatagramLoop() {
	for {
		frame, err := s.conn.ReceiveDatagram(s.ctx)
		if err != nil {
			return
		}
		targetPort, clientPort, payload, complete := s.reassembler.push(frame)
		if !complete || clientPort == 0 {
			continue
		}
		uc, ok := s.udpListeners[targetPort]
		if !ok {
			continue
		}
		dst := netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), clientPort)
		if _, err := uc.WriteToUDPAddrPort(payload, dst); err != nil {
			s.datagramsDropped.Add(1)
			continue
		}
		s.datagramsRecv.Add(1)
		s.rxBytes.Add(int64(len(payload)))
	}
}

func (s *clientSession) rttLoop() {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			if rtt, err := s.measureRTT(s.ctx); err == nil {
				s.rttMs.Store(rtt)
			}
		}
	}
}

func (s *clientSession) measureRTT(ctx context.Context) (int64, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	started := time.Now()
	stream, err := s.conn.OpenStreamSync(probeCtx)
	if err != nil {
		return 0, err
	}
	defer stream.Close()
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

func (s *clientSession) close() {
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		s.cancel()
		for _, ln := range s.tcpListeners {
			_ = ln.Close()
		}
		for _, uc := range s.udpListeners {
			_ = uc.Close()
		}
		if s.conn != nil {
			_ = s.conn.CloseWithError(0, "client_disconnect")
		}
		if s.tr != nil {
			_ = s.tr.Close()
		}
		if s.ps != nil {
			s.ps.close()
		}
	})
}

func raceQUICDial(ctx context.Context, tr *quic.Transport, rawCandidates []string, certSHA256 string) (*quic.Conn, netip.AddrPort, error) {
	targets := parseCandidates(rawCandidates)
	if len(targets) == 0 {
		return nil, netip.AddrPort{}, errors.New("no_valid_host_candidates")
	}
	type dialOutcome struct {
		conn *quic.Conn
		addr netip.AddrPort
		err  error
	}
	raceCtx, cancelRace := context.WithCancel(ctx)
	defer cancelRace()
	ch := make(chan dialOutcome, len(targets))

	for idx, ap := range targets {
		go func(i int, target netip.AddrPort) {
			// Give LAN candidate a tiny 120ms priority over STUN public candidate.
			if i > 0 {
				select {
				case <-time.After(120 * time.Millisecond):
				case <-raceCtx.Done():
					ch <- dialOutcome{err: raceCtx.Err()}
					return
				}
			}
			// Retry up to 3 times inside the punch window so simultaneous Cone NAT
			// openings succeed reliably even if the first Initial packet collided before pinhole open.
			var lastErr error
			for attempt := 0; attempt < 3; attempt++ {
				if raceCtx.Err() != nil {
					ch <- dialOutcome{err: raceCtx.Err()}
					return
				}
				attemptCtx, cancelAttempt := context.WithTimeout(raceCtx, 4500*time.Millisecond)
				conn, err := tr.Dial(attemptCtx, net.UDPAddrFromAddrPort(target), clientPinnedTLSConfig(certSHA256), bridgeQUICConfig())
				cancelAttempt()
				if err == nil {
					ch <- dialOutcome{conn: conn, addr: target}
					return
				}
				lastErr = err
				select {
				case <-time.After(250 * time.Millisecond):
				case <-raceCtx.Done():
					ch <- dialOutcome{err: raceCtx.Err()}
					return
				}
			}
			ch <- dialOutcome{err: lastErr}
		}(idx, ap)
	}

	var firstErr error
	for i := 0; i < len(targets); i++ {
		res := <-ch
		if res.err == nil && res.conn != nil {
			cancelRace()
			// Close any late winner asynchronously.
			go func(remaining int) {
				for j := 0; j < remaining; j++ {
					late := <-ch
					if late.conn != nil {
						_ = late.conn.CloseWithError(0, "superseded")
					}
				}
			}(len(targets) - 1 - i)
			return res.conn, res.addr, nil
		}
		if firstErr == nil && res.err != nil {
			firstErr = res.err
		}
	}
	if firstErr == nil {
		firstErr = errors.New("all_quic_candidates_failed")
	}
	return nil, netip.AddrPort{}, firstErr
}

func authenticateClientConn(ctx context.Context, conn *quic.Conn, sessionToken string) error {
	stream, err := conn.OpenStreamSync(ctx)
	if err != nil {
		return err
	}
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 0, len(HandshakeMagic)+len(sessionToken))
	buf = append(buf, HandshakeMagic...)
	buf = append(buf, sessionToken...)
	if _, err := stream.Write(buf); err != nil {
		return err
	}
	var ack [3]byte
	if _, err := io.ReadFull(stream, ack[:]); err != nil {
		return err
	}
	if !bytes.Equal(ack[:], []byte{0x00, 'O', 'K'}) {
		return errors.New("unexpected_session_ack")
	}
	return nil
}

func callHostPrepare(ctx context.Context, endpoint, managementKey string, payload PrepareRequest) (PrepareResponse, error) {
	var out PrepareResponse
	body, err := json.Marshal(payload)
	if err != nil {
		return out, err
	}
	url := strings.TrimRight(endpoint, "/") + "/v1/management/webui/remote-desktop/host/session/prepare"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return out, err
	}
	req.Header.Set("Authorization", "Bearer "+managementKey)
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return out, fmt.Errorf("prepare_remote_session_failed: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		return out, fmt.Errorf("prepare_remote_session_rejected (%d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, err
	}
	return out, nil
}

// SubmitRemotePin forwards a 4-digit Moonlight pairing PIN to a remote paired AIH server.
func SubmitRemotePin(ctx context.Context, endpoint, managementKey, pin, clientName string) error {
	body, _ := json.Marshal(map[string]string{
		"pin":  strings.TrimSpace(pin),
		"name": strings.TrimSpace(clientName),
	})
	url := strings.TrimRight(endpoint, "/") + "/v1/management/webui/remote-desktop/host/pin"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+managementKey)
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("remote_pin_request_failed: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("remote_pin_rejected (%d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return nil
}

// ApplyRemoteHostPreset pushes an office/display preset to the remote paired Apollo/Sunshine host.
func ApplyRemoteHostPreset(ctx context.Context, endpoint, managementKey string, updates map[string]any) error {
	body, err := json.Marshal(map[string]any{"config": updates})
	if err != nil {
		return err
	}
	url := strings.TrimRight(endpoint, "/") + "/v1/management/webui/remote-desktop/host/preset"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+managementKey)
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("remote_preset_request_failed: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("remote_preset_rejected (%d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return nil
}

// FetchRemoteHostCredentials reads the AI Home managed Apollo/Sunshine WebUI
// credentials from a paired remote server over the authenticated management link.
func FetchRemoteHostCredentials(ctx context.Context, endpoint, managementKey string) (HostCredentials, error) {
	var out HostCredentials
	url := strings.TrimRight(endpoint, "/") + "/v1/management/webui/remote-desktop/host/credentials"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return out, err
	}
	req.Header.Set("Authorization", "Bearer "+managementKey)
	client := &http.Client{Timeout: 12 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return out, fmt.Errorf("remote_credentials_request_failed: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	if resp.StatusCode != http.StatusOK {
		return out, fmt.Errorf("remote_credentials_rejected (%d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, err
	}
	return out, nil
}

// DeployRemoteHostTLSCert pushes a PEM certificate + private key over the
// authenticated management channel to a paired remote Apollo/Sunshine host.
func DeployRemoteHostTLSCert(ctx context.Context, endpoint, managementKey, certPem, keyPem string) (string, error) {
	body, err := json.Marshal(map[string]string{
		"certPem": certPem,
		"keyPem":  keyPem,
	})
	if err != nil {
		return "", err
	}
	url := strings.TrimRight(endpoint, "/") + "/v1/management/webui/remote-desktop/host/tls-cert"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+managementKey)
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("remote_tls_cert_deploy_failed: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("remote_tls_cert_deploy_rejected (%d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out struct {
		CertPath string `json:"certPath"`
	}
	_ = json.Unmarshal(raw, &out)
	return out.CertPath, nil
}
