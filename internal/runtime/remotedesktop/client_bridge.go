package remotedesktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/networktransport"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
	"github.com/quic-go/quic-go"
)

// ErrConnectCanceled distinguishes an explicit Disconnect from a failed route.
var ErrConnectCanceled = errors.New("remote_desktop_connect_canceled")

// Host-based requests resolve fresh routes on every connect, including automatic reconnects.
type ConnectRequest struct {
	HostID        string
	ResolveRoutes func(context.Context) ([]ManagementRoute, error)
	Mode          MultipathMode
}

// BridgeStatus summarizes the live client-side multi-path remote-desktop tunnel state.
type BridgeStatus struct {
	ConnectRevision    string         `json:"connectRevision,omitempty"`
	State              string         `json:"state"` // disconnected | connecting | connected | error
	HostID             string         `json:"hostId,omitempty"`
	ProfileID          string         `json:"profileId,omitempty"`
	ProfileName        string         `json:"profileName,omitempty"`
	SessionID          string         `json:"sessionId,omitempty"`
	TransportPath      string         `json:"transportPath,omitempty"` // quic-p2p-stun | lan-direct | tcp-mux-direct | relay-ws
	MultipathMode      MultipathMode  `json:"multipathMode"`
	ActiveLanes        int            `json:"activeLanes"`
	PhysicalInterfaces int            `json:"physicalInterfaces"`
	AggregationActive  bool           `json:"aggregationActive"`
	Lanes              []LaneSnapshot `json:"lanes,omitempty"`
	RemotePeerAddr     string         `json:"remotePeerAddr,omitempty"`
	LocalEndpoint      string         `json:"localEndpoint"`
	TCPPorts           []uint16       `json:"tcpPorts"`
	UDPPorts           []uint16       `json:"udpPorts"`
	RTTMs              int64          `json:"rttMs"`
	TxBytes            int64          `json:"txBytes"`
	RxBytes            int64          `json:"rxBytes"`
	DatagramsSent      int64          `json:"datagramsSent"`
	DatagramsRecv      int64          `json:"datagramsRecv"`
	DatagramsDropped   int64          `json:"datagramsDropped"`
	ActiveTCPStreams   int64          `json:"activeTcpStreams"`
	ConnectedAtMs      int64          `json:"connectedAtMs,omitempty"`
	LastError          string         `json:"lastError,omitempty"`
	RemoteHostInfo     *LocalHostInfo `json:"remoteHostInfo,omitempty"`
	// AutoReconnect reports that the user's connect intent is still armed, so a
	// dropped session (host restart, network change) is retried in the background.
	AutoReconnect bool `json:"autoReconnect,omitempty"`
	// ReconnectAttempt counts retries of the current outage (0 when idle).
	ReconnectAttempt int `json:"reconnectAttempt,omitempty"`
	// NextReconnectInMs is the remaining wait before the next retry attempt.
	NextReconnectInMs int64 `json:"nextReconnectInMs,omitempty"`
}

// ClientBridge manages local loopback Moonlight & Apollo listeners (`127.0.0.1` + `[::1]`)
// bonded over multiple parallel QUIC P2P, Direct TCP-MUX, and BGP Cloud Relay lanes.
type ClientBridge struct {
	homeDir         string
	mu              sync.Mutex
	connectMu       sync.Mutex
	connectRevision string
	connectCancel   context.CancelCauseFunc
	connecting      bool
	session         *clientSession
	lastReq         ConnectRequest
	autoReconnect   bool
	lastErr         string
	reconnectWake   chan struct{}
	reconnectActive bool
	reconnectTries  int
	reconnectNextAt time.Time
	dormant         bool
	// intentKey caches the last persisted intent so retry attempts do not
	// rewrite the same state file every cycle.
	intentKey string
}

// NewClientBridge initializes an idle multi-path client bridge.
func NewClientBridge(homeDir string) *ClientBridge {
	return &ClientBridge{
		homeDir:         homeDir,
		connectRevision: randomHex(16),
		reconnectWake:   make(chan struct{}, 1),
	}
}

// Status returns the current client bridge snapshot including live per-lane metrics.
func (b *ClientBridge) Status() BridgeStatus {
	status := b.LiveStatus()
	if status.MultipathMode == "" {
		status.MultipathMode = LoadMultipathConfig(b.homeDir).Mode
	}
	return status
}

// LiveStatus reads only live state. An idle bridge has no active mode; the
// caller can use the persisted preference from its own configuration snapshot.
func (b *ClientBridge) LiveStatus() BridgeStatus {
	b.mu.Lock()
	sess := b.session
	lastErr := b.lastErr
	connecting := b.connecting
	revision := b.connectRevision
	armed := b.autoReconnect
	tries := b.reconnectTries
	nextAt := b.reconnectNextAt
	b.mu.Unlock()
	if sess == nil {
		state := "disconnected"
		if lastErr != "" {
			state = "error"
		}
		if connecting {
			state = "connecting"
		}
		status := BridgeStatus{
			ConnectRevision: revision,
			State:           state,
			LocalEndpoint:   "127.0.0.1",
			TCPPorts:        DefaultTCPPorts,
			UDPPorts:        DefaultUDPPorts,
			LastError:       lastErr,
			AutoReconnect:   armed,
		}
		if armed {
			status.ReconnectAttempt = tries
			if !nextAt.IsZero() {
				wait := time.Until(nextAt).Milliseconds()
				if wait < 0 {
					wait = 0
				}
				status.NextReconnectInMs = wait
			}
		}
		return status
	}
	status := sess.status()
	status.ConnectRevision = revision
	status.AutoReconnect = armed
	return status
}

// SetMultipathMode switches the active bonding policy live (and persists it).
func (b *ClientBridge) SetMultipathMode(ctx context.Context, mode MultipathMode) MultipathMode {
	norm := NormalizeMultipathMode(string(mode))
	cfg := LoadMultipathConfig(b.homeDir)
	cfg.Mode = norm
	_ = SaveMultipathConfig(b.homeDir, cfg)

	b.mu.Lock()
	sess := b.session
	b.mu.Unlock()
	if sess != nil {
		sess.sched.SetMode(norm)
		go sess.sched.BroadcastMode(ctx, norm)
	}
	return norm
}

// Disconnect closes any active remote-desktop bridge cleanly and forgets the
// connect intent, so neither this process nor a later restart reconnects.
func (b *ClientBridge) Disconnect() {
	b.mu.Lock()
	sess := b.session
	b.session = nil
	b.connectRevision = randomHex(16)
	b.autoReconnect = false
	b.clearReconnectProgressLocked()
	if b.connectCancel != nil {
		b.connectCancel(ErrConnectCanceled)
	}
	b.connecting = false
	b.lastErr = ""
	b.intentKey = ""
	ch := b.reconnectWake
	b.mu.Unlock()
	select {
	case ch <- struct{}{}:
	default:
	}
	clearReconnectIntent(b.homeDir)
	if sess != nil {
		sess.close()
	}
}

// Shutdown tears the live session down for process exit but keeps the armed
// intent on disk, so the next server start resumes the channel by itself.
func (b *ClientBridge) Shutdown() {
	b.mu.Lock()
	b.dormant = true
	sess := b.session
	b.session = nil
	b.clearReconnectProgressLocked()
	if b.connectCancel != nil {
		b.connectCancel(ErrConnectCanceled)
	}
	b.connecting = false
	ch := b.reconnectWake
	b.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	if sess != nil {
		sess.close()
	}
}

// setConnectIntent remembers the request as the durable connection target and
// persists it when it differs from the last saved intent.
func (b *ClientBridge) setConnectIntent(req ConnectRequest) {
	key := req.HostID + "|" + string(req.Mode)
	b.mu.Lock()
	b.autoReconnect = true
	b.dormant = false
	b.lastReq = req
	changed := b.intentKey != key
	b.intentKey = key
	b.mu.Unlock()
	if changed {
		saveReconnectIntent(b.homeDir, ReconnectIntent{Armed: true, HostID: req.HostID, Mode: string(req.Mode)})
	}
}

// disarmAutoReconnect drops the intent after a terminal failure: retrying can
// never fix a wrong profile, and persisting it would replay the mistake on
// every restart.
func (b *ClientBridge) disarmAutoReconnect() {
	b.mu.Lock()
	b.autoReconnect = false
	b.clearReconnectProgressLocked()
	b.intentKey = ""
	ch := b.reconnectWake
	b.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	clearReconnectIntent(b.homeDir)
}

// ResumeAutoConnect re-arms a persisted intent at process start. The request
// must carry a route resolver; the retry loop resolves fresh routes each try.
func (b *ClientBridge) ResumeAutoConnect(req ConnectRequest) {
	if req.ResolveRoutes == nil || strings.TrimSpace(req.HostID) == "" {
		return
	}
	b.setConnectIntent(req)
	b.mu.Lock()
	b.dormant = false
	b.ensureReconnectSupervisorLocked()
	ch := b.reconnectWake
	b.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// clearReconnectProgressLocked resets the retry counters without touching the
// supervisor itself: the supervisor is condition-driven and exits on its own
// when the intent is disarmed or the bridge shuts down. Caller holds b.mu.
func (b *ClientBridge) clearReconnectProgressLocked() {
	b.reconnectTries = 0
	b.reconnectNextAt = time.Time{}
}

func (b *ClientBridge) closeExistingForReconnect() {
	b.mu.Lock()
	sess := b.session
	b.session = nil
	b.mu.Unlock()
	if sess != nil {
		sess.close()
	}
}

func (b *ClientBridge) triggerAutoReconnect(failedSess *clientSession) {
	b.mu.Lock()
	armed := b.autoReconnect && (b.session == nil || b.session == failedSess) && b.lastReq.ResolveRoutes != nil
	stale := (*clientSession)(nil)
	if armed && b.session == failedSess {
		// Detach the dead session before the retry loop starts; connect() would
		// otherwise see a live pointer and stand down.
		stale = b.session
		b.session = nil
	}
	if armed && b.lastErr == "" {
		b.lastErr = "all_multipath_lanes_disconnected"
	}
	b.mu.Unlock()
	if stale != nil {
		stale.close()
	}
	if armed {
		b.signalReconnect(nil, true)
	}
}

// Reconnect backoff: fast enough to recover from a host restart within seconds,
// capped so a long outage never floods the network with connect storms.
const (
	reconnectBackoffBase = 2 * time.Second
	reconnectBackoffMax  = 10 * time.Second
)

func reconnectDelay(attempt int) time.Duration {
	if attempt <= 1 {
		// First retry is immediate: a host restart is often back within seconds,
		// and a controller starting up should try right away.
		return 0
	}
	delay := reconnectBackoffBase
	for i := 1; i < attempt && delay < reconnectBackoffMax; i++ {
		delay *= 2
	}
	if delay > reconnectBackoffMax {
		delay = reconnectBackoffMax
	}
	return delay
}

// retryableConnectError distinguishes transient transport/host outages (host
// restarting, network changed, lanes torn down) from configuration mistakes the
// retry loop can never fix.
func retryableConnectError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrConnectCanceled) {
		return false
	}
	msg := err.Error()
	for _, terminal := range []string{
		"target_server_profile_incomplete",
		"远端主机身份不匹配",
		"invalid_profile",
	} {
		if strings.Contains(msg, terminal) {
			return false
		}
	}
	return true
}

// ensureReconnectSupervisorLocked spawns the single retry supervisor. Caller holds b.mu.
func (b *ClientBridge) ensureReconnectSupervisorLocked() {
	if b.reconnectActive || !b.autoReconnect || b.dormant || b.lastReq.ResolveRoutes == nil {
		return
	}
	b.reconnectActive = true
	go b.reconnectSupervisor()
}

// signalReconnect reports a drop/failure and makes sure a supervisor is running.
//
// A dropped session must always wake the supervisor: it parks on the wake
// channel while a session is healthy, so a started-but-not-woken supervisor
// would sit idle until its safety tick. A failed attempt from the supervisor
// itself passes wake=false so it keeps its own backoff.
func (b *ClientBridge) signalReconnect(cause error, wake bool) {
	b.mu.Lock()
	if cause != nil {
		b.lastErr = cause.Error()
	}
	b.ensureReconnectSupervisorLocked()
	ch := b.reconnectWake
	b.mu.Unlock()
	if wake && ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// wakeReconnect nudges the supervisor to re-evaluate its conditions now.
func (b *ClientBridge) wakeReconnect() {
	b.mu.Lock()
	ch := b.reconnectWake
	b.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// reconnectSupervisor is the only place that retries the last connect request.
// It is condition-driven (armed + no live session) so a session that dies while
// a retry is finishing can never lose the handoff the way start/stop events did.
func (b *ClientBridge) reconnectSupervisor() {
	defer func() {
		b.mu.Lock()
		b.reconnectActive = false
		b.clearReconnectProgressLocked()
		b.mu.Unlock()
	}()
	attempt := 0
	for {
		b.mu.Lock()
		armed := b.autoReconnect && !b.dormant
		ready := b.lastReq.ResolveRoutes != nil
		hasSession := b.session != nil
		delay := time.Duration(0)
		if armed && ready && !hasSession {
			attempt++
			delay = reconnectDelay(attempt)
			b.reconnectTries = attempt
			b.reconnectNextAt = time.Now().Add(delay)
		}
		wake := b.reconnectWake
		b.mu.Unlock()
		if !armed || !ready {
			return
		}
		if hasSession {
			attempt = 0
			// A healthy session parks the supervisor. The tick is a safety net
			// for a session that dies without raising the reconnect callback.
			select {
			case <-wake:
			case <-time.After(10 * time.Second):
			}
			continue
		}
		if delay > 0 {
			select {
			case <-wake:
				continue
			case <-time.After(delay):
			}
		}
		b.mu.Lock()
		if !b.autoReconnect || b.dormant || b.session != nil || b.lastReq.ResolveRoutes == nil {
			b.reconnectNextAt = time.Time{}
			stillArmed := b.autoReconnect && !b.dormant
			b.mu.Unlock()
			if !stillArmed {
				return
			}
			continue
		}
		req, revision := b.lastReq, b.connectRevision
		b.reconnectNextAt = time.Time{}
		b.mu.Unlock()
		if _, err := b.connect(context.Background(), req, revision); err == nil {
			attempt = 0
			continue
		}
		b.mu.Lock()
		stillArmed := b.autoReconnect && !b.dormant
		b.mu.Unlock()
		if !stillArmed {
			return
		}
	}
}

// PrepareConnect captures the generation before the caller reads the request
// body or resolves a profile. Disconnect invalidates even a not-yet-started
// worker. The context belongs to the worker, not any individual HTTP poll.
// The opaque revision from a previous status also detects a disconnect that
// reached this server before the connect POST, even across a server restart.
func (b *ClientBridge) PrepareConnect() (string, func(context.Context, ConnectRequest) (BridgeStatus, error)) {
	b.mu.Lock()
	revision := b.connectRevision
	// A connect request is a durable intent: the user wants this desktop channel
	// up, so a failure right now (host restarting, Wi-Fi change) is retried by
	// the guard instead of leaving the panel stuck in "error".
	b.autoReconnect = true
	b.dormant = false
	b.mu.Unlock()
	return revision, func(ctx context.Context, req ConnectRequest) (BridgeStatus, error) {
		return b.connect(ctx, req, revision)
	}
}

// connect establishes a multi-path bonded bridge to the target server:
//   - One STUN-punched QUIC socket per physical interface and address family
//   - Direct Management TCP-MUX WebSocket lane (immune to UDP throttling / NAT expiry)
//   - One standby connection per enabled cloud relay
func (b *ClientBridge) connect(ctx context.Context, req ConnectRequest, revision string) (status BridgeStatus, err error) {
	if req.ResolveRoutes == nil {
		return b.Status(), errors.New("target_server_profile_incomplete")
	}
	if !b.connectMu.TryLock() {
		return b.Status(), errors.New("remote_desktop_connect_in_progress")
	}
	defer b.connectMu.Unlock()
	b.mu.Lock()
	if b.connectRevision != revision || ctx.Err() != nil {
		b.mu.Unlock()
		return b.LiveStatus(), ErrConnectCanceled
	}
	b.connectRevision = randomHex(16)
	deadlineCtx, cancelDeadline := context.WithTimeout(ctx, 50*time.Second)
	ctx, cancelConnect := context.WithCancelCause(deadlineCtx)
	b.connectCancel, b.connecting, b.lastErr = cancelConnect, true, ""
	b.mu.Unlock()
	// Arm the durable intent before the first attempt: a host that is restarting
	// right now must still be retried, and the target must survive a controller
	// restart (persisted in run/remote-desktop/reconnect-intent.json).
	b.setConnectIntent(req)
	// Runs after the status-normalising defer below, so `err` already reflects
	// cancellation: only genuine failures arm the background retry loop, and
	// terminal configuration errors drop the intent instead of looping forever.
	defer func() {
		if err == nil {
			return
		}
		if retryableConnectError(err) {
			b.signalReconnect(err, false)
			return
		}
		if !errors.Is(err, ErrConnectCanceled) {
			b.disarmAutoReconnect()
		}
	}()
	defer func() {
		b.mu.Lock()
		canceled := errors.Is(context.Cause(ctx), ErrConnectCanceled)
		cancelConnect(nil)
		cancelDeadline()
		b.connectCancel, b.connecting = nil, false
		if canceled {
			b.lastErr = ""
			err = ErrConnectCanceled
		}
		b.mu.Unlock()
		// Snapshot after clearing the in-flight flag; neither cancellation nor
		// a real route error may leave the response stuck at connecting.
		if err != nil {
			status = b.Status()
		}
	}()
	routes, err := req.ResolveRoutes(ctx)
	if err != nil {
		b.setLastError(err.Error())
		return b.Status(), err
	}
	if err := ctx.Err(); err != nil {
		return b.Status(), err
	}
	if len(routes) == 0 || routes[0].HostID == "" || (req.HostID != "" && req.HostID != routes[0].HostID) {
		return b.Status(), errors.New("远端主机身份不匹配")
	}
	// Pin the remote identity even for an older client's profile-based request.
	req.HostID = routes[0].HostID
	b.closeExistingForReconnect()

	mpCfg := LoadMultipathConfig(b.homeDir)
	mode := mpCfg.Mode
	if req.Mode != "" {
		mode = NormalizeMultipathMode(string(req.Mode))
	}
	quicCount := mpCfg.QUICP2PLanes
	if quicCount < 1 {
		quicCount = 4
	}

	// One socket per physical interface and address family; ports are alternatives.
	endpoints := physicalPunchEndpoints(quicCount)

	punchSockets := make([]*punchSocket, len(endpoints))
	var psWG sync.WaitGroup
	for i, ep := range endpoints {
		psWG.Add(1)
		go func(idx int, ep nf.PhysicalEndpoint) {
			defer psWG.Done()
			if ps, err := openPunchSocketAt(ctx, ep); err == nil {
				punchSockets[idx] = ps
			}
		}(i, ep)
	}
	psWG.Wait()

	var activePS []*punchSocket
	var clientCandidateSets [][]string
	for _, ps := range punchSockets {
		if ps != nil {
			activePS = append(activePS, ps)
			clientCandidateSets = append(clientCandidateSets, ps.candidates)
		}
	}

	sessionID := randomHex(12)
	sessionToken := randomHex(24)

	// Build paired signed host+client relay join specs for every enabled BGP relay server.
	type relayPairPlan struct {
		laneID             string
		relayID            string
		relayName          string
		clientWSURL        string
		clientFallbackURL  string
		insecureSkipVerify bool
	}
	var hostRelays []RelayJoinSpec
	var clientRelays []relayPairPlan
	for _, r := range mpCfg.Relays {
		if !r.Enabled || strings.TrimSpace(r.URL) == "" {
			continue
		}
		// Parallel sockets to the same relay share the same access link.
		nLanes := 1
		for li := 1; li <= nLanes; li++ {
			laneID := fmt.Sprintf("relay-%s-%d", r.ID, li)
			hostWS, errH := SignRelayWSURL(r.URL, r.Secret, sessionID, laneID, "host")
			clientWS, errC := SignRelayWSURL(r.URL, r.Secret, sessionID, laneID, "client")
			if errH != nil || errC != nil {
				continue
			}
			var hostFB, clientFB string
			if strings.TrimSpace(r.FallbackURL) != "" {
				hostFB, _ = SignRelayWSURL(r.FallbackURL, r.Secret, sessionID, laneID, "host")
				clientFB, _ = SignRelayWSURL(r.FallbackURL, r.Secret, sessionID, laneID, "client")
			}
			hostRelays = append(hostRelays, RelayJoinSpec{
				RelayID:            r.ID,
				RelayName:          r.Name,
				LaneID:             laneID,
				WSURL:              hostWS,
				FallbackWSURL:      hostFB,
				InsecureSkipVerify: r.InsecureSkipVerify,
			})
			clientRelays = append(clientRelays, relayPairPlan{
				laneID:             laneID,
				relayID:            r.ID,
				relayName:          r.Name,
				clientWSURL:        clientWS,
				clientFallbackURL:  clientFB,
				insecureSkipVerify: r.InsecureSkipVerify,
			})
		}
	}

	var primaryClientCands []string
	if len(clientCandidateSets) > 0 {
		primaryClientCands = clientCandidateSets[0]
	}

	prepResp, route, err := prepareViaRoutes(ctx, b.homeDir, routes, PrepareRequest{
		SessionID:           sessionID,
		SessionToken:        sessionToken,
		Mode:                mode,
		ClientCandidates:    primaryClientCands,
		ClientCandidateSets: clientCandidateSets,
		Relays:              hostRelays,
	})
	if err != nil {
		for _, ps := range activePS {
			ps.close()
		}
		b.setLastError(err.Error())
		return b.Status(), err
	}

	lifeCtx, cancelLife := context.WithCancel(context.Background())
	hostInfoCopy := prepResp.HostInfo
	sess := &clientSession{
		homeDir:       b.homeDir,
		hostID:        req.HostID,
		profileID:     route.ProfileID,
		profileName:   route.ProfileName,
		route:         route,
		muxRoutes:     routes,
		sessionID:     sessionID,
		sessionToken:  sessionToken,
		ctx:           lifeCtx,
		cancel:        cancelLife,
		connectedAtMs: time.Now().UnixMilli(),
		remoteHost:    &hostInfoCopy,
		tcpListeners:  make(map[uint16][]net.Listener, len(DefaultTCPPorts)),
		udpListeners:  make(map[uint16]*net.UDPConn, len(DefaultUDPPorts)),
		firstLaneCh:   make(chan struct{}, 1),
		quicEndpoints: make(map[string]nf.PhysicalEndpoint, len(activePS)),
	}
	sess.sched = newMultipathScheduler(mode, func(dead transportLane) {
		sess.handleLaneDown(dead, func(reason string) {
			b.mu.Lock()
			if b.session == sess {
				b.session = nil
				if reason != "" {
					b.lastErr = reason
				}
			}
			b.mu.Unlock()
		})
	})

	if err := sess.bindLoopbackListeners(); err != nil {
		for _, ps := range activePS {
			ps.close()
		}
		sess.close()
		b.setLastError(err.Error())
		return b.Status(), err
	}

	// Build host candidate sets matching our active punch sockets.
	hostSets := prepResp.HostCandidateSets
	if len(hostSets) == 0 && len(prepResp.HostCandidates) > 0 {
		hostSets = [][]string{prepResp.HostCandidates}
	}

	// 1. Dial all QUIC P2P lanes concurrently (STUN punch + pinned TLS 1.3).
	for idx, ps := range activePS {
		if idx >= len(hostSets) || len(hostSets[idx]) == 0 || prepResp.HostCertSHA256 == "" {
			ps.close()
			continue
		}
		laneID := fmt.Sprintf("quic-p2p-%d", idx+1)
		sess.quicEndpoints[laneID] = nf.PhysicalEndpoint{IP: ps.localAddr.Addr(), Interface: ps.interfaceName, IfIndex: ps.interfaceIndex}
	}
	for idx, ps := range activePS {
		laneID := fmt.Sprintf("quic-p2p-%d", idx+1)
		if _, planned := sess.quicEndpoints[laneID]; planned {
			go sess.dialQUICLane(laneID, fmt.Sprintf("直连 QUIC #%d", idx+1), ps, hostSets[idx], prepResp.HostCertSHA256)
		}
	}

	// 2. Dial direct management TCP-MUX lane concurrently (9-10ms metro TCP fallback/bonding).
	if mpCfg.EnableDirectTCPMux && prepResp.SupportsTCPMux {
		go sess.dialDirectTCPMuxLane("tcp-mux-direct", "直连 TCP-MUX")
	}

	// 3. Dial all BGP cloud relay lanes concurrently (Aliyun 39.104.59.31 TLS-443 x N).
	for _, rp := range clientRelays {
		go func(plan relayPairPlan) {
			lane, err := dialRelayWS(
				sess.ctx,
				plan.laneID,
				plan.relayName,
				plan.relayID,
				plan.clientWSURL,
				plan.clientFallbackURL,
				plan.insecureSkipVerify,
				sess.handleIncomingUDP,
				nil,
				nil,
			)
			if err != nil {
				return
			}
			sess.attachLane(lane)
		}(rp)
	}

	// Wait for the first healthy lane (plus a short 700ms grace so sibling direct lanes join
	// before Connect returns, giving instant multi-path visibility).
	waitCtx, cancelWait := context.WithTimeout(ctx, 14*time.Second)
	defer cancelWait()
	select {
	case <-sess.firstLaneCh:
		select {
		case <-time.After(700 * time.Millisecond):
		case <-waitCtx.Done():
		}
	case <-waitCtx.Done():
		sess.close()
		err := errors.New("all_multipath_lanes_failed_to_connect")
		b.setLastError(err.Error())
		return b.Status(), err
	}

	b.mu.Lock()
	if err := ctx.Err(); err != nil {
		b.mu.Unlock()
		sess.close()
		return b.Status(), err
	}
	b.session = sess
	b.lastReq = req
	b.autoReconnect = true
	b.lastErr = ""
	// A live session supersedes any background retry still sleeping in backoff.
	b.clearReconnectProgressLocked()
	ch := b.reconnectWake
	b.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}

	sess.onNeedReconnect = func() {
		b.triggerAutoReconnect(sess)
	}
	sess.startLoops()
	// Run an immediate RTT probe across all currently attached lanes.
	sess.sched.probeAllOnce(ctx)
	return sess.status(), nil
}

func (b *ClientBridge) setLastError(msg string) {
	b.mu.Lock()
	b.lastErr = msg
	b.mu.Unlock()
}

type clientSession struct {
	homeDir       string
	hostID        string
	profileID     string
	profileName   string
	route         ManagementRoute
	muxRoutes     []ManagementRoute
	sessionID     string
	sessionToken  string
	ctx           context.Context
	cancel        context.CancelFunc
	connectedAtMs int64
	remoteHost    *LocalHostInfo

	sched *multipathScheduler

	tcpListeners  map[uint16][]net.Listener
	udpListeners  map[uint16]*net.UDPConn
	firstLaneCh   chan struct{}
	quicEndpoints map[string]nf.PhysicalEndpoint // immutable lane plan; retries never invent sockets

	activeTCPStreams atomic.Int64
	closed           atomic.Bool
	closeOnce        sync.Once
	healMu           sync.Mutex
	healing          map[string]bool
	onNeedReconnect  func()
}

func (s *clientSession) attachLane(lane transportLane) {
	if s.closed.Load() || s.ctx.Err() != nil {
		lane.Close()
		return
	}
	s.sched.AddLane(lane)
	select {
	case s.firstLaneCh <- struct{}{}:
	default:
	}
}

func (s *clientSession) dialQUICLane(laneID, label string, ps *punchSocket, hostCandidates []string, certSHA256 string) {
	tr := &quic.Transport{Conn: ps.demux}
	dialCtx, cancelDial := context.WithTimeout(s.ctx, 14*time.Second)
	defer cancelDial()

	punchCtx, stopPunch := context.WithCancel(dialCtx)
	go firePunchBursts(punchCtx, ps.demux, hostCandidates, s.sessionToken, 10*time.Second)

	select {
	case <-time.After(120 * time.Millisecond):
	case <-dialCtx.Done():
		stopPunch()
		_ = tr.Close()
		ps.close()
		return
	}

	conn, chosenAddr, err := raceQUICDial(dialCtx, tr, hostCandidates, certSHA256)
	stopPunch()
	if err != nil {
		_ = tr.Close()
		ps.close()
		return
	}
	if err := authenticateClientConn(dialCtx, conn, s.sessionToken); err != nil {
		_ = conn.CloseWithError(1, "auth_failed")
		_ = tr.Close()
		ps.close()
		return
	}
	lane := newQUICLane(
		laneID,
		classifyCandidatePath(chosenAddr),
		label,
		chosenAddr.String(),
		ps,
		tr,
		nil,
		conn,
		s.handleIncomingUDP,
		nil,
		nil,
	)
	s.attachLane(lane)
}

func (s *clientSession) dialDirectTCPMuxLane(laneID, label string) {
	// Preparing a session over HTTP does not prove the same route can
	// upgrade to WebSocket. Keep a single TCP lane and try verified alternates.
	for _, route := range s.muxRoutes {
		if s.ctx.Err() != nil || s.tryTCPMux(route, laneID, label) {
			return
		}
	}
}

func (s *clientSession) tryTCPMux(route ManagementRoute, laneID, label string) bool {
	u, err := url.Parse(strings.TrimRight(route.Endpoint, "/"))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	family := "direct-tcp"
	if host == "127.0.0.1" || host == "localhost" || host == "::1" {
		family = "ssh-standby"
		label = "管理隧道热备 (SSH)"
	} else if networktransport.IsTailscaleHost(host) {
		family = "tailscale-stream"
		label = "Tailscale TCP-MUX"
	}
	switch strings.ToLower(u.Scheme) {
	case "https", "wss":
		u.Scheme = "wss"
	default:
		u.Scheme = "ws"
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/v1/management/webui/remote-desktop/host/session/mux"
	q := u.Query()
	q.Set("sessionId", s.sessionID)
	q.Set("token", s.sessionToken)
	q.Set("lane", laneID)
	q.Set("family", family)
	u.RawQuery = q.Encode()

	lane, err := dialDirectTCPMuxWS(
		s.ctx,
		s.homeDir,
		laneID,
		family,
		label,
		u.Host,
		u.String(),
		route,
		s.handleIncomingUDP,
		nil,
		nil,
	)
	if err != nil {
		return false
	}
	s.attachLane(lane)
	return true
}

func (s *clientSession) handleLaneDown(dead transportLane, onAllDown func(reason string)) {
	if s.closed.Load() || s.ctx.Err() != nil {
		return
	}
	// Automatically self-heal dropped lanes in the background without interrupting active streams.
	switch dead.Family() {
	case "direct-udp":
		go s.autoHealQUICLane(dead.ID(), dead.Label())
	case "cloud-relay":
		go s.autoHealRelayLane(dead.ID(), dead.Label(), dead.RemoteAddr())
	case "direct-tcp", "ssh-standby", "tailscale-stream":
		go s.autoHealDirectTCPMux(dead.ID(), dead.Label())
	}
	if s.sched.ActiveCount() == 0 {
		// Give auto-heal 8 seconds before declaring session closed.
		time.AfterFunc(8*time.Second, func() {
			if !s.closed.Load() && s.sched.ActiveCount() == 0 {
				s.close()
				if onAllDown != nil {
					onAllDown("all_multipath_lanes_disconnected")
				}
			}
		})
	}
}

func (s *clientSession) autoHealQUICLane(laneID, label string) {
	ep, planned := s.quicEndpoints[laneID]
	if !planned {
		return
	}
	if !s.beginHeal(laneID) {
		return
	}
	defer s.endHeal(laneID)
	for _, delay := range []time.Duration{2 * time.Second, 5 * time.Second} {
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(delay):
		}
		ps, err := openPunchSocketAt(s.ctx, ep)
		if err != nil {
			continue
		}
		resp, err := callHostAddLane(s.ctx, s.homeDir, s.route, AddLaneRequest{
			SessionID:        s.sessionID,
			SessionToken:     s.sessionToken,
			LaneID:           laneID,
			ClientCandidates: ps.candidates,
		})
		if err != nil || !resp.OK || len(resp.HostCandidates) == 0 {
			ps.close()
			continue
		}
		s.dialQUICLane(laneID, label, ps, resp.HostCandidates, resp.HostCertSHA256)
		return
	}
}

func (s *clientSession) autoHealRelayLane(laneID, label, relayID string) {
	if !s.beginHeal(laneID) {
		return
	}
	defer s.endHeal(laneID)
	cfg := LoadMultipathConfig(s.homeDir)
	var node *RelayNodeConfig
	for i := range cfg.Relays {
		if cfg.Relays[i].ID == relayID && cfg.Relays[i].Enabled {
			node = &cfg.Relays[i]
			break
		}
	}
	if node == nil {
		return
	}
	for _, delay := range []time.Duration{2 * time.Second, 5 * time.Second} {
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(delay):
		}
		hostWS, errH := SignRelayWSURL(node.URL, node.Secret, s.sessionID, laneID, "host")
		clientWS, errC := SignRelayWSURL(node.URL, node.Secret, s.sessionID, laneID, "client")
		if errH != nil || errC != nil {
			return
		}
		var hostFB, clientFB string
		if strings.TrimSpace(node.FallbackURL) != "" {
			hostFB, _ = SignRelayWSURL(node.FallbackURL, node.Secret, s.sessionID, laneID, "host")
			clientFB, _ = SignRelayWSURL(node.FallbackURL, node.Secret, s.sessionID, laneID, "client")
		}
		resp, err := callHostAddLane(s.ctx, s.homeDir, s.route, AddLaneRequest{
			SessionID:    s.sessionID,
			SessionToken: s.sessionToken,
			LaneID:       laneID,
			Relay: &RelayJoinSpec{
				RelayID:            node.ID,
				RelayName:          node.Name,
				LaneID:             laneID,
				WSURL:              hostWS,
				FallbackWSURL:      hostFB,
				InsecureSkipVerify: node.InsecureSkipVerify,
			},
		})
		if err != nil || !resp.OK {
			continue
		}
		lane, err := dialRelayWS(s.ctx, laneID, label, node.ID, clientWS, clientFB, node.InsecureSkipVerify, s.handleIncomingUDP, nil, nil)
		if err == nil {
			s.attachLane(lane)
			return
		}
	}
}

func (s *clientSession) beginHeal(laneID string) bool {
	s.healMu.Lock()
	defer s.healMu.Unlock()
	if s.healing == nil {
		s.healing = make(map[string]bool)
	}
	if s.healing[laneID] {
		return false
	}
	s.healing[laneID] = true
	return true
}

func (s *clientSession) endHeal(laneID string) {
	s.healMu.Lock()
	delete(s.healing, laneID)
	s.healMu.Unlock()
}

func (s *clientSession) autoHealDirectTCPMux(laneID, label string) {
	if !s.beginHeal(laneID) {
		return
	}
	defer s.endHeal(laneID)

	for _, delay := range []time.Duration{2 * time.Second, 5 * time.Second} {
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(delay):
		}
		s.dialDirectTCPMuxLane(laneID, label)
		if s.sched.ActiveCount() > 0 {
			return
		}
	}
}

func (s *clientSession) status() BridgeStatus {
	lanes, primaryPath, primaryAddr, bestRTT, txBytes, rxBytes, dSent, dRecv, dDrop := s.sched.Snapshots()
	state := "connected"
	if s.closed.Load() || len(lanes) == 0 {
		state = "disconnected"
	}
	return BridgeStatus{
		State:              state,
		HostID:             s.hostID,
		ProfileID:          s.profileID,
		ProfileName:        s.profileName,
		SessionID:          s.sessionID,
		TransportPath:      primaryPath,
		MultipathMode:      s.sched.Mode(),
		ActiveLanes:        len(lanes),
		PhysicalInterfaces: verifiedEgressCount(lanes),
		AggregationActive:  s.sched.Mode() == MultipathModeAggregate && hasBondingLane(lanes),
		Lanes:              lanes,
		RemotePeerAddr:     primaryAddr,
		LocalEndpoint:      "127.0.0.1",
		TCPPorts:           DefaultTCPPorts,
		UDPPorts:           DefaultUDPPorts,
		RTTMs:              bestRTT,
		TxBytes:            txBytes,
		RxBytes:            rxBytes,
		DatagramsSent:      dSent,
		DatagramsRecv:      dRecv,
		DatagramsDropped:   dDrop,
		ActiveTCPStreams:   s.activeTCPStreams.Load(),
		ConnectedAtMs:      s.connectedAtMs,
		RemoteHostInfo:     s.remoteHost,
	}
}

func (s *clientSession) bindLoopbackListeners() error {
	for _, port := range DefaultTCPPorts {
		ln4, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			return fmt.Errorf("bind_local_tcp_%d_failed: %w", port, err)
		}
		list := []net.Listener{ln4}
		// Best-effort IPv6 loopback listener so https://localhost:47990 also resolves cleanly.
		if ln6, err6 := net.Listen("tcp6", fmt.Sprintf("[::1]:%d", port)); err6 == nil {
			list = append(list, ln6)
		}
		s.tcpListeners[port] = list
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

func (s *clientSession) startLoops() {
	for port, listeners := range s.tcpListeners {
		for _, ln := range listeners {
			go s.acceptTCPLoop(port, ln)
		}
	}
	for port, uc := range s.udpListeners {
		go s.readUDPLoop(port, uc)
	}
	go s.sched.RunHealthLoop(s.ctx)
	go s.maintainLanesLoop()
}

// maintainLanesLoop continuously restores any dropped QUIC P2P, BGP Relay, or
// TCP-MUX lanes every 10s, and triggers a full automatic session rebind if all
// lanes ever go zombie/down (preventing Moonlight RTSP handshake -1 failures).
func (s *clientSession) maintainLanesLoop() {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	zeroHealthyTicks := 0
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			if s.closed.Load() {
				return
			}
			if s.sched.HealthyCount() == 0 {
				zeroHealthyTicks++
				if zeroHealthyTicks >= 2 && s.onNeedReconnect != nil {
					s.onNeedReconnect()
					return
				}
				continue
			}
			zeroHealthyTicks = 0
			cfg := LoadMultipathConfig(s.homeDir)
			for id := range s.quicEndpoints {
				if !s.sched.HasLaneID(id) {
					go s.autoHealQUICLane(id, "直连 QUIC (恢复)")
				}
			}
			if cfg.EnableDirectTCPMux && !s.sched.HasLaneID("tcp-mux-direct") {
				go s.autoHealDirectTCPMux("tcp-mux-direct", "直连 TCP-MUX")
			}
			for _, rel := range cfg.Relays {
				if !rel.Enabled || strings.TrimSpace(rel.URL) == "" {
					continue
				}
				nLanes := 1
				for li := 1; li <= nLanes; li++ {
					id := fmt.Sprintf("relay-%s-%d", rel.ID, li)
					if !s.sched.HasLaneID(id) {
						go s.autoHealRelayLane(id, fmt.Sprintf("%s #%d", rel.Name, li), rel.ID)
					}
				}
			}
		}
	}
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
	stream, lane, err := s.sched.OpenTCPStream(s.ctx, port)
	if err != nil {
		if s.sched.HealthyCount() == 0 && s.onNeedReconnect != nil {
			s.onNeedReconnect()
		}
		return
	}
	defer stream.Close()
	s.activeTCPStreams.Add(1)
	defer s.activeTCPStreams.Add(-1)
	var txPtr, rxPtr *atomic.Int64
	if lane != nil && lane.Kind() != "tcp-mux-direct" && lane.Kind() != "relay-ws" {
		// wsMuxLane already tracks stream tx/rx bytes internally; quicLane tracks datagrams only.
		txPtr = &lane.Metrics().txBytes
		rxPtr = &lane.Metrics().rxBytes
	}
	spliceBidirectional(localConn, stream, rxPtr, txPtr)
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
		_, _ = s.sched.SendUDP(targetPort, srcAddr.Port(), buf[:nRead])
	}
}

func (s *clientSession) handleIncomingUDP(_ string, targetPort, clientPort uint16, msgSeq uint32, payload []byte) {
	if clientPort == 0 || len(payload) == 0 {
		return
	}
	if s.sched.dedup.seenBefore(targetPort, clientPort, msgSeq) {
		return
	}
	uc, ok := s.udpListeners[targetPort]
	if !ok {
		return
	}
	dst := netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), clientPort)
	_, _ = uc.WriteToUDPAddrPort(payload, dst)
}

func (s *clientSession) close() {
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		s.cancel()
		for _, list := range s.tcpListeners {
			for _, ln := range list {
				_ = ln.Close()
			}
		}
		for _, uc := range s.udpListeners {
			_ = uc.Close()
		}
		if s.sched != nil {
			s.sched.CloseAll()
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
			if i > 0 {
				select {
				case <-time.After(120 * time.Millisecond):
				case <-raceCtx.Done():
					ch <- dialOutcome{err: raceCtx.Err()}
					return
				}
			}
			var lastErr error
			for attempt := 0; attempt < 3; attempt++ {
				if raceCtx.Err() != nil {
					ch <- dialOutcome{err: raceCtx.Err()}
					return
				}
				attemptCtx, cancelAttempt := context.WithTimeout(raceCtx, 4200*time.Millisecond)
				conn, err := tr.Dial(attemptCtx, net.UDPAddrFromAddrPort(target), clientPinnedTLSConfig(certSHA256), bridgeQUICConfig())
				cancelAttempt()
				if err == nil {
					ch <- dialOutcome{conn: conn, addr: target}
					return
				}
				lastErr = err
				select {
				case <-time.After(220 * time.Millisecond):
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
	defer stream.CancelRead(0)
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

func callHostPrepare(ctx context.Context, homeDir string, route ManagementRoute, payload PrepareRequest) (PrepareResponse, error) {
	var out PrepareResponse
	body, err := json.Marshal(payload)
	if err != nil {
		return out, err
	}
	targetURL := route.Endpoint + "/v1/management/webui/remote-desktop/host/session/prepare"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := networktransport.NewTailscaleHTTPClient(homeDir, 22*time.Second)
	defer client.CloseIdleConnections()
	resp, err := route.do(client, req)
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

func callHostAddLane(ctx context.Context, homeDir string, route ManagementRoute, payload AddLaneRequest) (AddLaneResponse, error) {
	var out AddLaneResponse
	body, err := json.Marshal(payload)
	if err != nil {
		return out, err
	}
	targetURL := route.Endpoint + "/v1/management/webui/remote-desktop/host/session/add-lane"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/json")
	client := networktransport.NewTailscaleHTTPClient(homeDir, 12*time.Second)
	defer client.CloseIdleConnections()
	resp, err := route.do(client, req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<10))
	if resp.StatusCode != http.StatusOK {
		return out, fmt.Errorf("add_lane_rejected (%d)", resp.StatusCode)
	}
	_ = json.Unmarshal(raw, &out)
	return out, nil
}

// SubmitRemotePin forwards a 4-digit Moonlight pairing PIN to a remote paired AIH server.
func SubmitRemotePin(ctx context.Context, route ManagementRoute, pin, clientName string) error {
	body, _ := json.Marshal(map[string]string{
		"pin":  strings.TrimSpace(pin),
		"name": strings.TrimSpace(clientName),
	})
	targetURL := route.Endpoint + "/v1/management/webui/remote-desktop/host/pin"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	// The remote host keeps /host/pin open until Sunshine finishes the pairing
	// handshake, so this relay hop needs the same pairing-sized budget.
	client := networktransport.NewTailscaleHTTPClient("", 60*time.Second)
	defer client.CloseIdleConnections()
	resp, err := route.do(client, req)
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
func ApplyRemoteHostPreset(ctx context.Context, route ManagementRoute, updates map[string]any) error {
	body, err := json.Marshal(map[string]any{"config": updates})
	if err != nil {
		return err
	}
	targetURL := route.Endpoint + "/v1/management/webui/remote-desktop/host/preset"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	client := networktransport.NewTailscaleHTTPClient("", 15*time.Second)
	defer client.CloseIdleConnections()
	resp, err := route.do(client, req)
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
func FetchRemoteHostCredentials(ctx context.Context, route ManagementRoute) (HostCredentials, error) {
	var out HostCredentials
	targetURL := route.Endpoint + "/v1/management/webui/remote-desktop/host/credentials"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return out, err
	}
	client := networktransport.NewTailscaleHTTPClient("", 12*time.Second)
	defer client.CloseIdleConnections()
	resp, err := route.do(client, req)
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
	targetURL := strings.TrimRight(endpoint, "/") + "/v1/management/webui/remote-desktop/host/tls-cert"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+managementKey)
	req.Header.Set("Content-Type", "application/json")
	client := networktransport.NewTailscaleHTTPClient("", 30*time.Second)
	defer client.CloseIdleConnections()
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
