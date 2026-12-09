package aihserver

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	n "github.com/madou1217/ai_home/core/network"
	cr "github.com/madou1217/ai_home/internal/runtime/clipboardruntime"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

type fabricAuthorizer interface{ Authorized(*http.Request) bool }
type fabricManagementHandler struct {
	f     *fabricRuntime
	auth  fabricAuthorizer
	slots chan struct{}
}

func newFabricManagementHandler(f *fabricRuntime, a fabricAuthorizer) http.Handler {
	return &fabricManagementHandler{f: f, auth: a, slots: make(chan struct{}, 8)}
}
func fabricJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func fabricError(w http.ResponseWriter, status int, code string) {
	fabricJSON(w, status, map[string]any{"ok": false, "error": map[string]string{"code": code}})
}

// Only fixed failure categories are exposed; never serialize raw OS errors.
func fabricProbeError(w http.ResponseWriter, code string, err error) {
	fabricJSON(w, 409, map[string]any{"ok": false, "error": map[string]string{"code": code, "failureReason": nf.TransportFailureReason(err)}})
}
func fabricLoopback(s string) bool {
	host, _, err := net.SplitHostPort(s)
	if err != nil {
		return false
	}
	a, err := netip.ParseAddr(host)
	return err == nil && a.IsLoopback()
}

// No /v0 aliases and no proxy-header trust. Require local transport and local
// Host plus explicit bearer authentication. A local proxy must not expose this
// prefix or rewrite external traffic to a local management Host.
func (h *fabricManagementHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !fabricLoopback(r.RemoteAddr) || !fabricLoopback(r.Host) {
		fabricError(w, 403, "fabric_local_management_only")
		return
	}
	for _, header := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-IP", "CF-Connecting-IP", "Via"} {
		if r.Header.Get(header) != "" {
			fabricError(w, 403, "fabric_proxy_denied")
			return
		}
	}
	if !h.auth.Authorized(r) {
		fabricError(w, 401, "unauthorized")
		return
	}
	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
	default:
		fabricError(w, 429, "fabric_management_capacity")
		return
	}
	op := strings.TrimPrefix(r.URL.Path, fabricManagementPrefix)
	budget := 20 * time.Second
	if op == "p2p-probe" || op == "p2p-receive" || op == "clipboard-send" || op == "clipboard-bulk-send" {
		budget = 55 * time.Second
	}
	ctx, finish, ok := h.f.begin(r.Context(), budget)
	if !ok {
		fabricError(w, 503, "fabric_stopping")
		return
	}
	defer finish()
	path := strings.TrimPrefix(r.URL.Path, fabricManagementPrefix)
	if r.URL.RawQuery != "" {
		fabricError(w, 400, "fabric_query_denied")
		return
	}
	if r.Method == "GET" && path == "connectors" {
		fabricJSON(w, 200, map[string]any{"ok": true, "connectors": h.f.connectors()})
		return
	}
	if r.Method == "GET" && path == "sessions" {
		// Report independent observations, never synthesize an online state.
		watches := h.f.healthSnapshot(ctx)
		fabricJSON(w, 200, map[string]any{"ok": true, "nodeId": h.f.manager.NodeID(), "channels": h.f.manager.Sessions(), "watches": watches})
		return
	}
	if r.Method == "GET" && path == "health" {
		fabricJSON(w, 200, map[string]any{"ok": true, "watches": h.f.healthSnapshot(ctx)})
		return
	}
	if r.Method == "GET" && path == "clipboard-bulk-path-health" {
		if h.f.p2p == nil {
			fabricError(w, 409, "fabric_bulk_disabled")
			return
		}
		fabricJSON(w, 200, map[string]any{"ok": true, "nodeId": h.f.manager.NodeID(), "ttlSeconds": int(bulkEvidenceTTL.Seconds()), "paths": h.f.bulkEvidenceSnapshot(ctx)})
		return
	}
	if r.Method == "GET" && path == "clipboard-bulk-jobs" {
		if h.f.p2p == nil {
			fabricError(w, 409, "fabric_bulk_disabled")
			return
		}
		fabricJSON(w, 200, map[string]any{"ok": true, "jobs": h.f.bulkJobStates()})
		return
	}
	if r.Method == "GET" && path == "snapshot" {
		peers, err := h.f.store.ListPeers(ctx)
		if err != nil {
			fabricError(w, 500, "fabric_snapshot_failed")
			return
		}
		listen := ""
		if h.f.listener != nil {
			select {
			case <-h.f.done:
			default:
				listen = h.f.listener.Addr().String()
			}
		}
		clipboardListen := ""
		if h.f.clipboardListener != nil {
			select {
			case <-h.f.clipboardDone:
			default:
				clipboardListen = h.f.clipboardListener.Addr().String()
			}
		}
		paths := h.f.registry.Snapshot()
		fabricJSON(w, 200, map[string]any{"ok": true, "nodeId": h.f.manager.NodeID(), "publicKey": h.f.manager.PublicKey(), "probeListen": listen, "clipboardListen": clipboardListen, "discoveryState": h.f.getDiscoveryState(), "p2p": h.f.p2pSnapshot(), "discoveryInterface": h.f.discoveryInterface, "peers": peers, "paths": paths})
		return
	}
	if r.Method != "POST" {
		fabricError(w, 405, "fabric_method_denied")
		return
	}
	// No remote transport credentials, commands, arbitrary service activation
	// or browser cookie authentication in this experimental management API.
	if strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0])) != "application/json" {
		fabricError(w, 415, "fabric_json_required")
		return
	}
	var in struct {
		PublicKey     []byte          `json:"publicKey"`
		Node          n.NodeID        `json:"nodeId"`
		Confirmed     n.NodeID        `json:"confirmedNodeId"`
		Epoch         uint64          `json:"epoch"`
		Path          n.PathID        `json:"pathId"`
		Endpoint      string          `json:"endpoint"`
		Transport     string          `json:"transport"`
		InstanceID    string          `json:"instanceId"`
		Contribution  string          `json:"contributionId"`
		Generation    int64           `json:"generation"`
		Selector      string          `json:"selector"`
		Peer          string          `json:"peer"`
		ClipboardText bool            `json:"clipboardText"`
		ClipboardBulk bool            `json:"clipboardBulk"`
		BulkSchedule  cr.BulkSchedule `json:"bulkSchedule"`
		BulkPaths     []struct {
			ID       n.PathID `json:"pathId"`
			Endpoint string   `json:"endpoint"`
		} `json:"bulkPaths"`
		JobID           string      `json:"jobId"`
		ItemID          string      `json:"itemId"`
		ConfirmSend     bool        `json:"confirmSend"`
		Interval        int         `json:"intervalSeconds"`
		RelayScope      bool        `json:"relayScope"`
		RendezvousScope bool        `json:"rendezvousScope"`
		ProxyBorrow     bool        `json:"proxyBorrow"`
		Coordinator     n.NodeID    `json:"coordinatorNodeId"`
		Alternate       n.PathID    `json:"alternatePathId"`
		Service         n.ServiceID `json:"service"`
	}
	// Keep the administrative body budget independent of long inference uploads.
	controller := http.NewResponseController(w)
	if err := controller.SetReadDeadline(time.Now().Add(5 * time.Second)); err == nil {
		defer controller.SetReadDeadline(time.Time{})
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		fabricError(w, 400, "fabric_invalid_input")
		return
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		fabricError(w, 400, "fabric_invalid_input")
		return
	}
	var err error
	switch path {
	case "health-start":
		err = h.f.startWatch(ctx, in.Path, in.Interval)
	case "health-stop":
		err = h.f.stopWatch(in.Path)
	case "discover":
		found, e := h.f.scanDiscovery(ctx)
		if e != nil {
			fabricError(w, 409, "fabric_discovery_unavailable")
			return
		}
		fabricJSON(w, 200, map[string]any{"ok": true, "candidates": found, "trusted": false, "reachable": false})
		return
	case "path-add-lan":
		a, e := netip.ParseAddrPort(in.Endpoint)
		if !h.f.discoveryIP.IsValid() || e != nil || a.Port() == 0 || !a.Addr().Is4() || !a.Addr().IsPrivate() {
			err = n.ErrPath
			break
		}
		peer, e := h.f.store.Get(ctx, in.Node)
		if e != nil || peer.State != n.Trusted || !peer.AllowedServices[nf.ProbeService] {
			err = n.ErrTrust
			break
		}
		err = h.f.registry.RegisterContext(ctx, n.Candidate{ID: in.Path, Source: h.f.manager.NodeID(), Target: in.Node, Service: nf.ProbeService, Transport: "lan", Endpoint: a.String(), Mode: n.LANInterface})
	case "pair-begin":
		if len(in.PublicKey) != ed25519.PublicKeySize {
			err = n.ErrIdentity
			break
		}
		id, e := h.f.manager.BeginPair(ctx, ed25519.PublicKey(in.PublicKey))
		if e != nil {
			err = e
			break
		}
		fabricJSON(w, 200, map[string]any{"ok": true, "nodeId": id, "epoch": 1, "state": "pending"})
		return
	case "pair-confirm":
		// Probe is the default scope; clipboard-text requires an explicit opt-in.
		scopes := []n.ServiceID{nf.ProbeService}
		if in.ClipboardText {
			if h.f.clipboardListener == nil || h.f.clipboard == nil {
				err = n.ErrService
				break
			}
			scopes = append(scopes, cr.FabricTextService)
		}
		if in.RelayScope || in.RendezvousScope {
			if h.f.p2p == nil {
				err = n.ErrService
				break
			}
			if in.RelayScope {
				scopes = append(scopes, nf.RelayService)
			}
			if in.RendezvousScope {
				scopes = append(scopes, nf.RendezvousService)
			}
		}
		if in.ProxyBorrow {
			if h.f.proxyBorrow == nil {
				err = n.ErrService
				break
			}
			scopes = append(scopes, n.ServiceProxyBorrow)
		}
		err = h.f.manager.ConfirmPair(ctx, in.Node, in.Confirmed, scopes, in.Epoch)
	case "proxy-borrow-authorize":
		if h.f.proxyBorrow == nil || !in.ProxyBorrow {
			err = n.ErrService
			break
		}
		if in.Node != in.Confirmed {
			err = n.ErrIdentity
			break
		}
		peer, e := h.f.store.Get(ctx, in.Node)
		if e != nil || peer.State != n.Trusted {
			err = n.ErrTrust
			break
		}
		if peer.Epoch != in.Epoch {
			err = n.ErrEpoch
			break
		}
		peer.AllowedServices[n.ServiceProxyBorrow] = true
		peer.Epoch++
		err = h.f.manager.ApplyTrust(ctx, peer, in.Epoch)
	case "p2p-authorize":
		if h.f.p2p == nil || (!in.RelayScope && !in.RendezvousScope) {
			err = n.ErrService
			break
		}
		if in.Node != in.Confirmed {
			err = n.ErrIdentity
			break
		}
		peer, e := h.f.store.Get(ctx, in.Node)
		if e != nil || peer.State != n.Trusted {
			err = n.ErrTrust
			break
		}
		if peer.Epoch != in.Epoch {
			err = n.ErrEpoch
			break
		}
		if in.RelayScope {
			peer.AllowedServices[nf.RelayService] = true
		}
		if in.RendezvousScope {
			peer.AllowedServices[nf.RendezvousService] = true
		}
		peer.Epoch++
		err = h.f.manager.ApplyTrust(ctx, peer, in.Epoch)
	case "p2p-path-add":
		c, e := h.f.p2pCandidate(ctx, in.Path, in.Node, in.Transport, in.Endpoint, in.Service)
		if e != nil {
			err = e
			break
		}
		err = h.f.registry.RegisterContext(ctx, c)
	case "p2p-probe":
		selected, mode, elapsed, e := h.f.p2pProbe(ctx, in.Path, in.Alternate, in.Node, in.Coordinator)
		if e != nil {
			fabricProbeError(w, "fabric_p2p_probe_rejected", e)
			return
		}
		fabricJSON(w, 200, map[string]any{"ok": true, "pathId": selected, "mode": mode, "outcome": "reachable", "connectionAndProbeMs": elapsed.Milliseconds()})
		return
	case "p2p-receiver-start":
		err = h.f.startReceiver(ctx, string(in.Path), in.Node, in.Coordinator, in.Endpoint, in.Service)
	case "p2p-receiver-stop":
		err = h.f.stopReceiver(string(in.Path))
	case "p2p-receive":
		e := h.f.p2pReceive(ctx, in.Node, in.Coordinator, in.Transport, in.Endpoint)
		if e != nil {
			fabricError(w, 409, "fabric_p2p_receive_rejected")
			return
		}
		fabricJSON(w, 200, map[string]any{"ok": true, "outcome": "received", "transport": in.Transport})
		return

	case "clipboard-bulk-authorize":
		if h.f.p2p == nil || h.f.clipboardListener == nil || h.f.clipboard == nil || !in.ClipboardBulk {
			err = n.ErrService
			break
		}
		if in.Node != in.Confirmed {
			err = n.ErrIdentity
			break
		}
		peer, e := h.f.store.Get(ctx, in.Node)
		if e != nil || peer.State != n.Trusted {
			err = n.ErrTrust
			break
		}
		if peer.Epoch != in.Epoch {
			err = n.ErrEpoch
			break
		}
		peer.AllowedServices[cr.FabricBulkService] = true
		peer.Epoch++
		err = h.f.manager.ApplyTrust(ctx, peer, in.Epoch)
	case "clipboard-bulk-path-add":
		c, e := h.f.bulkCandidate(ctx, in.Path, in.Node, in.Transport, in.Endpoint, in.Coordinator)
		if e != nil {
			err = e
			break
		}
		err = h.f.registry.RegisterContext(ctx, c)
	case "clipboard-bulk-job-status", "clipboard-bulk-job-cancel":
		state, e := h.f.bulkJobState(in.JobID, path == "clipboard-bulk-job-cancel")
		if e != nil {
			err = e
			break
		}
		fabricJSON(w, 200, map[string]any{"ok": true, "job": state})
		return
	case "clipboard-bulk-send", "clipboard-bulk-job-start", "clipboard-bulk-weight-plan":
		planOnly := path == "clipboard-bulk-weight-plan"
		if planOnly && (in.ConfirmSend || in.ItemID != "" || in.Coordinator != "" || in.BulkSchedule != "" || len(in.BulkPaths) != 2) {
			err = n.ErrPath
			break
		}
		if h.f.p2p == nil || h.f.clipboard == nil || h.f.clipboardListener == nil || (!planOnly && (!in.ConfirmSend || in.ItemID == "")) || len(in.BulkPaths) < 1 || len(in.BulkPaths) > 2 {
			err = n.ErrService
			break
		}
		ids := make([]n.PathID, len(in.BulkPaths))
		for i, v := range in.BulkPaths {
			ids[i] = v.ID
		}
		versions, e := h.f.registry.Versions(ctx, ids...)
		if e != nil {
			err = e
			break
		}
		candidates := make([]n.Candidate, 0, len(versions))
		modes := map[n.Mode]bool{}
		for i, v := range in.BulkPaths {
			c := versions[i].Candidate
			if c.Endpoint != v.Endpoint || modes[c.Mode] {
				err = n.ErrPath
				break
			}
			var coordinator n.NodeID
			if c.Mode == n.PeerRelay {
				coordinator = in.Coordinator
			}
			check, e := h.f.bulkCandidate(ctx, c.ID, in.Node, c.Transport, v.Endpoint, coordinator)
			if e != nil || check != c {
				err = n.ErrPath
				break
			}
			modes[c.Mode] = true
			candidates = append(candidates, c)
		}
		if err != nil {
			break
		}
		if (in.Coordinator != "") != modes[n.PeerRelay] {
			err = n.ErrPath
			break
		}
		if planOnly {
			d, pool, e := h.f.bulkDialer(ctx, candidates, "")
			if e != nil {
				err = e
				break
			}
			defer pool.Close()
			epoch, e := d.PinnedVersionsEpoch(ctx, versions, 0)
			if e != nil {
				err = e
				break
			}
			plan, e := h.f.planBulkWeights(versions, epoch)
			if e != nil {
				err = e
				break
			}
			if _, e = d.PinnedVersionsEpoch(ctx, versions, epoch); e != nil {
				err = e
				break
			}
			fabricJSON(w, 200, map[string]any{"ok": true, "nodeId": h.f.manager.NodeID(), "plan": plan})
			return
		}
		if path == "clipboard-bulk-job-start" {
			state, e := h.f.startBulkJob(ctx, in.ItemID, versions, in.BulkSchedule, in.Coordinator)
			if errors.Is(e, nf.ErrCapacity) {
				fabricError(w, 429, "fabric_bulk_capacity")
				return
			}
			if e != nil {
				err = e
				break
			}
			fabricJSON(w, 202, map[string]any{"ok": true, "job": state})
			return
		}
		select {
		case h.f.p2p.bulkSend <- struct{}{}:
			defer func() { <-h.f.p2p.bulkSend }()
		default:
			fabricError(w, 429, "fabric_bulk_capacity")
			return
		}
		d, pool, e := h.f.bulkDialer(ctx, candidates, in.Coordinator)
		if e != nil {
			err = e
			break
		}
		defer pool.Close()
		epoch, e := d.PinnedVersionsEpoch(ctx, versions, 0)
		if e != nil {
			err = e
			break
		}
		revision := h.f.bulkHistory.generation()
		selected, schedule, selection, e := h.f.chooseBulkPath(versions, epoch, in.BulkSchedule)
		if e != nil {
			err = e
			break
		}
		if _, e = d.PinnedVersionsEpoch(ctx, versions, epoch); e != nil {
			err = e
			break
		}
		result, e := cr.SendFabricBulkVersioned(ctx, h.f.clipboard, d, &h.f.p2p.bulkGate, in.ItemID, h.f.p2p.bulkRoot, min(h.f.p2p.bulkMaxBytes, cr.MaxSynchronousBulkBytes), h.f.p2p.bulkMinFree, selected, schedule, epoch, "", nil)
		if e != nil {
			if errors.Is(e, cr.ErrBulkHeartbeat) {
				fabricError(w, 409, "fabric_bulk_heartbeat_failed")
			} else {
				fabricError(w, 409, "fabric_bulk_send_rejected")
			}
			return
		}
		result.MuxConnections, result.MuxStreams = pool.Stats()
		result.MuxReusedConnections = pool.Reused()
		pool.Finish(ctx.Err() == nil)
		h.f.recordBulkEvidence(ctx, selected, epoch, revision, result)
		response := map[string]any{"ok": true, "outcome": "received", "result": result}
		if selection != nil {
			response["selection"] = selection
		}
		fabricJSON(w, 200, response)
		return
	case "clipboard-authorize":
		if h.f.clipboardListener == nil || h.f.clipboard == nil || !in.ClipboardText {
			err = n.ErrService
			break
		}
		if in.Node != in.Confirmed {
			err = n.ErrIdentity
			break
		}
		peer, e := h.f.store.Get(ctx, in.Node)
		if e != nil || peer.State != n.Trusted {
			err = n.ErrTrust
			break
		}
		if peer.Epoch != in.Epoch {
			err = n.ErrEpoch
			break
		}
		peer.AllowedServices[cr.FabricTextService] = true
		peer.Epoch++
		err = h.f.manager.ApplyTrust(ctx, peer, in.Epoch)
	case "clipboard-quic-path-add":
		if h.f.p2p == nil || h.f.clipboardListener == nil || h.f.clipboard == nil {
			err = n.ErrService
			break
		}
		a, e := netip.ParseAddrPort(in.Endpoint)
		if e != nil || a.Port() == 0 || a.Addr().Is4In6() || a.Addr().Zone() != "" || a.Addr().IsLinkLocalUnicast() {
			err = n.ErrPath
			break
		}
		if n.IsFakeIP(a.Addr()) {
			err = n.ErrFakeIP
			break
		}
		if !a.Addr().IsGlobalUnicast() && !a.Addr().IsLoopback() {
			err = n.ErrPath
			break
		}
		if e = h.f.p2pTrust(ctx, in.Node, cr.FabricTextService); e != nil {
			err = e
			break
		}
		err = h.f.registry.RegisterContext(ctx, n.Candidate{ID: in.Path, Source: h.f.manager.NodeID(), Target: in.Node, Service: cr.FabricTextService, Transport: "quic", Endpoint: a.String(), Mode: n.QUICEndpoint})
	case "clipboard-relay-path-add":
		if h.f.p2p == nil || h.f.clipboardListener == nil || h.f.clipboard == nil {
			err = n.ErrService
			break
		}
		a, e := netip.ParseAddrPort(in.Endpoint)
		if e != nil || a.Port() == 0 || a.Addr().Is4In6() || a.Addr().Zone() != "" || a.Addr().IsLinkLocalUnicast() {
			err = n.ErrPath
			break
		}
		if n.IsFakeIP(a.Addr()) {
			err = n.ErrFakeIP
			break
		}
		if !a.Addr().IsGlobalUnicast() && !a.Addr().IsLoopback() {
			err = n.ErrPath
			break
		}
		if e = h.f.p2pTrust(ctx, in.Node, cr.FabricTextService); e != nil {
			err = e
			break
		}
		if e = h.f.p2pTrust(ctx, in.Coordinator, nf.RelayService); e != nil || in.Coordinator == in.Node || in.Coordinator == h.f.manager.NodeID() {
			err = n.ErrTrust
			break
		}
		err = h.f.registry.RegisterContext(ctx, n.Candidate{ID: in.Path, Source: h.f.manager.NodeID(), Target: in.Node, Service: cr.FabricTextService, Transport: "relay", Endpoint: a.String(), Mode: n.PeerRelay})
	case "clipboard-path-add":
		if h.f.clipboardListener == nil || h.f.clipboard == nil {
			err = n.ErrService
			break
		}
		a, e := netip.ParseAddrPort(in.Endpoint)
		if e != nil || a.Port() == 0 || a.Addr().Is4In6() || a.Addr().Zone() != "" {
			err = n.ErrPath
			break
		}
		if n.IsFakeIP(a.Addr()) {
			err = n.ErrFakeIP
			break
		}
		if !a.Addr().IsLoopback() {
			err = n.ErrPath
			break
		}
		peer, e := h.f.store.Get(ctx, in.Node)
		if e != nil || peer.State != n.Trusted || !peer.AllowedServices[cr.FabricTextService] {
			err = n.ErrTrust
			break
		}
		err = h.f.registry.RegisterContext(ctx, n.Candidate{ID: in.Path, Source: h.f.manager.NodeID(), Target: in.Node, Service: cr.FabricTextService, Transport: "tcp", Endpoint: a.String(), Mode: n.TCP})
	case "clipboard-send":
		if h.f.clipboardListener == nil || h.f.clipboard == nil || !in.ConfirmSend || in.ItemID == "" {
			err = n.ErrService
			break
		}
		version, e := h.f.registry.Version(ctx, in.Path)
		c := version.Candidate
		if e != nil {
			err = e
			break
		}
		a, e := netip.ParseAddrPort(c.Endpoint)
		// Bind the confirmation to the displayed destination, not a reusable
		// path identifier alone. DialPath additionally pins the target node.
		if in.Node != c.Target || in.Endpoint != c.Endpoint {
			err = n.ErrPath
			break
		}
		if e != nil || c.Service != cr.FabricTextService {
			err = n.ErrPath
			break
		}
		d := h.f.dialer
		switch {
		case c.Transport == "tcp" && c.Mode == n.TCP && a.Addr().IsLoopback():
			if in.Coordinator != "" {
				err = n.ErrPath
			}
		case c.Transport == "quic" && c.Mode == n.QUICEndpoint:
			if a.Addr().Is4In6() {
				err = n.ErrPath
				break
			}
			ip := a.Addr()
			if h.f.p2p == nil || in.Coordinator != "" || ip.Zone() != "" || n.IsFakeIP(ip) || (!ip.IsGlobalUnicast() && !ip.IsLoopback()) || ip.IsLinkLocalUnicast() {
				err = n.ErrPath
				break
			}
			d, err = h.f.p2pDialer(ctx, "", false, false)
		case c.Transport == "relay" && c.Mode == n.PeerRelay:
			if a.Addr().Is4In6() {
				err = n.ErrPath
				break
			}
			ip := a.Addr()
			if h.f.p2p == nil || in.Coordinator == c.Target || in.Coordinator == h.f.manager.NodeID() || ip.Zone() != "" || n.IsFakeIP(ip) || (!ip.IsGlobalUnicast() && !ip.IsLoopback()) || ip.IsLinkLocalUnicast() {
				err = n.ErrPath
				break
			}
			d, err = h.f.p2pDialer(ctx, in.Coordinator, true, false)
		default:
			err = n.ErrPath
		}
		if err != nil {
			break
		}
		if h.f.p2p != nil {
			h.f.p2p.bulkGate.BeginPriority()
			defer h.f.p2p.bulkGate.EndPriority()
		}
		e = cr.SendFabricTextVersioned(ctx, h.f.clipboard, d, n.Request{Source: h.f.manager.NodeID(), Target: c.Target, Service: c.Service, Path: c.ID, AllowedModes: map[n.Mode]bool{c.Mode: true}}, in.ItemID, version)
		if e != nil {
			fabricError(w, 409, "fabric_clipboard_send_rejected")
			return
		}
		fabricJSON(w, 200, map[string]any{"ok": true, "pathId": c.ID, "outcome": "received"})
		return

	case "revoke":
		err = h.f.manager.Revoke(ctx, in.Node, in.Epoch)
	case "path-add":
		a, e := netip.ParseAddrPort(in.Endpoint)
		// Management API intentionally only registers local/private TCP paths.
		// No arbitrary public target, Fake-IP, IPv4-mapped IPv6, link-local or cloud metadata scanning.
		if e != nil || a.Port() == 0 || a.Addr().Is4In6() || a.Addr().Zone() != "" || a.Addr().IsLinkLocalUnicast() {
			err = n.ErrPath
			break
		}
		if n.IsFakeIP(a.Addr()) {
			err = n.ErrFakeIP
			break
		}
		if !(a.Addr().IsLoopback() || a.Addr().IsPrivate()) {
			err = n.ErrPath
			break
		}
		svc := in.Service
		if svc == "" {
			svc = nf.ProbeService
		}
		if svc != nf.ProbeService && svc != n.ServiceProxyBorrow {
			err = n.ErrService
			break
		}
		peer, e := h.f.store.Get(ctx, in.Node)
		if e != nil || peer.State != n.Trusted || !peer.AllowedServices[svc] {
			err = n.ErrTrust
			break
		}
		err = h.f.registry.RegisterContext(ctx, n.Candidate{ID: in.Path, Source: h.f.manager.NodeID(), Target: in.Node, Service: svc, Transport: "tcp", Endpoint: a.String(), Mode: n.TCP})
	case "path-add-overlay":
		a, e := netip.ParseAddrPort(in.Endpoint)
		if e != nil || a.Port() == 0 || a.Addr().Is4In6() || a.Addr().Zone() != "" || a.Addr().IsLoopback() || a.Addr().IsLinkLocalUnicast() {
			err = n.ErrPath
			break
		}
		if n.IsFakeIP(a.Addr()) {
			err = n.ErrFakeIP
			break
		}
		var mode n.Mode
		switch in.Transport {
		case "tailscale":
			if !netip.MustParsePrefix("100.64.0.0/10").Contains(a.Addr()) && !netip.MustParsePrefix("fd7a:115c:a1e0::/48").Contains(a.Addr()) {
				err = n.ErrPath
				break
			}
			mode = n.TailscaleStream
		case "wireguard":
			if !a.Addr().IsPrivate() {
				err = n.ErrPath
				break
			}
			mode = n.WireGuard
		default:
			err = n.ErrPathMode
		}
		if err != nil {
			break
		}
		peer, e := h.f.store.Get(ctx, in.Node)
		if e != nil || peer.State != n.Trusted || !peer.AllowedServices[nf.ProbeService] {
			err = n.ErrTrust
			break
		}
		if !h.f.connectorCurrent(fabricConnector{InstanceID: in.InstanceID, Contribution: in.Contribution, Generation: in.Generation, Transport: in.Transport, AdapterSupported: true}) {
			err = n.ErrEvidence
			break
		}
		err = h.f.registry.RegisterContext(ctx, n.Candidate{ID: in.Path, Source: h.f.manager.NodeID(), Target: in.Node, Service: nf.ProbeService, Transport: in.Transport, Endpoint: a.String(), Mode: mode})
	case "probe-connector":
		elapsed, e := h.f.probeConnector(ctx, in.Path, in.InstanceID, in.Contribution, in.Generation, in.Selector, in.Peer)
		if e != nil {
			fabricProbeError(w, "fabric_connector_probe_rejected", e)
			return
		}
		fabricJSON(w, 200, map[string]any{"ok": true, "pathId": in.Path, "outcome": "reachable", "connectionAndProbeMs": elapsed.Milliseconds()})
		return
	case "path-remove":
		_ = h.f.stopWatch(in.Path)
		err = h.f.registry.RemoveContext(ctx, in.Path)
		if err == nil {
			h.f.bulkHistory.invalidate(in.Path)
		}
	case "probe":
		c, e := h.f.registry.Get(in.Path)
		if e != nil {
			err = e
			break
		}
		a, e := netip.ParseAddrPort(c.Endpoint)
		if e != nil || a.Addr().Is4In6() || a.Addr().Zone() != "" || a.Addr().IsLinkLocalUnicast() || n.IsFakeIP(a.Addr()) || !(a.Addr().IsLoopback() || a.Addr().IsPrivate()) {
			err = n.ErrPath
			break
		}
		if !((c.Transport == "tcp" && c.Mode == n.TCP) || (h.f.discoveryIP.IsValid() && c.Transport == "lan" && c.Mode == n.LANInterface)) || c.Service != nf.ProbeService {
			err = n.ErrPathMode
			break
		}
		elapsed, e := h.f.dialer.ProbePath(ctx, n.Request{Source: h.f.manager.NodeID(), Target: c.Target, Path: c.ID, Service: c.Service, AllowedModes: map[n.Mode]bool{c.Mode: true}})
		if e != nil {
			fabricProbeError(w, "fabric_probe_failed", e)
			return
		}
		fabricJSON(w, 200, map[string]any{"ok": true, "pathId": c.ID, "outcome": "reachable", "connectionAndProbeMs": elapsed.Milliseconds()})
		return
	default:
		fabricError(w, 404, "fabric_unknown_operation")
		return
	}
	if err != nil {
		code := "fabric_operation_failed"
		status := 500
		for _, known := range []error{n.ErrIdentity, n.ErrTrust, n.ErrEpoch, n.ErrRevoked, n.ErrService, n.ErrPath, n.ErrPathMode, n.ErrFakeIP, n.ErrEvidence, nf.ErrCapacity} {
			if errors.Is(err, known) {
				code = known.Error()
				status = 409
				break
			}
		}
		fabricError(w, status, code)
		return
	}
	fabricJSON(w, 200, map[string]any{"ok": true})
}
