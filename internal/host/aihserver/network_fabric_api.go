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
	ctx, finish, ok := h.f.begin(r.Context())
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
		paths := h.f.registry.Snapshot()
		fabricJSON(w, 200, map[string]any{"ok": true, "nodeId": h.f.manager.NodeID(), "publicKey": h.f.manager.PublicKey(), "probeListen": listen, "peers": peers, "paths": paths})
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
		PublicKey []byte   `json:"publicKey"`
		Node      n.NodeID `json:"nodeId"`
		Confirmed n.NodeID `json:"confirmedNodeId"`
		Epoch     uint64   `json:"epoch"`
		Path      n.PathID `json:"pathId"`
		Endpoint  string   `json:"endpoint"`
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
		// Only the currently implemented probe service can be granted here.
		err = h.f.manager.ConfirmPair(ctx, in.Node, in.Confirmed, []n.ServiceID{nf.ProbeService}, in.Epoch)
	case "revoke":
		err = h.f.manager.Revoke(ctx, in.Node, in.Epoch)
	case "path-add":
		a, e := netip.ParseAddrPort(in.Endpoint)
		// Management API intentionally only registers local/private TCP probes.
		// No arbitrary public target, link-local or cloud metadata scanning.
		if e != nil || a.Port() == 0 || a.Addr().Zone() != "" || a.Addr().IsLinkLocalUnicast() || !(a.Addr().IsLoopback() || a.Addr().IsPrivate()) {
			err = n.ErrPath
			break
		}
		peer, e := h.f.store.Get(ctx, in.Node)
		if e != nil || peer.State != n.Trusted || !peer.AllowedServices[nf.ProbeService] {
			err = n.ErrTrust
			break
		}
		err = h.f.registry.RegisterContext(ctx, n.Candidate{ID: in.Path, Source: h.f.manager.NodeID(), Target: in.Node, Service: nf.ProbeService, Transport: "tcp", Endpoint: a.String(), Mode: n.TCP})
	case "path-remove":
		err = h.f.registry.RemoveContext(ctx, in.Path)
	case "probe":
		c, e := h.f.registry.Get(in.Path)
		if e != nil {
			err = e
			break
		}
		a, e := netip.ParseAddrPort(c.Endpoint)
		if e != nil || a.Addr().IsLinkLocalUnicast() || !(a.Addr().IsLoopback() || a.Addr().IsPrivate()) {
			err = n.ErrPath
			break
		}
		if c.Transport != "tcp" || c.Mode != n.TCP || c.Service != nf.ProbeService {
			err = n.ErrPathMode
			break
		}
		elapsed, e := h.f.dialer.ProbePath(ctx, n.Request{Source: h.f.manager.NodeID(), Target: c.Target, Path: c.ID, Service: c.Service, AllowedModes: map[n.Mode]bool{n.TCP: true}})
		if e != nil {
			fabricError(w, 409, "fabric_probe_failed")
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
		for _, known := range []error{n.ErrIdentity, n.ErrTrust, n.ErrEpoch, n.ErrRevoked, n.ErrService, n.ErrPath, n.ErrPathMode} {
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
