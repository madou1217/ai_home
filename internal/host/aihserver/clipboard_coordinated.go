package aihserver

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
	n "github.com/madou1217/ai_home/core/network"
	cr "github.com/madou1217/ai_home/internal/runtime/clipboardruntime"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

type clipboardCoordinator struct {
	node      n.NodeID
	endpoint  string
	epoch     uint64
	profile   string
	checkedAt time.Time
}

func primaryTransportKind(kinds []string) string {
	if len(kinds) == 1 {
		return kinds[0]
	}
	return ""
}

func (b *clipboardFabricBridge) coordinator(ctx context.Context, kind string) (clipboardCoordinator, error) {
	var zero clipboardCoordinator
	b.coordinatorRefresh.Lock()
	defer b.coordinatorRefresh.Unlock()
	if b.fabric == nil || b.fabric.p2p == nil || (kind != "rendezvous" && kind != "fabric-relay") {
		return zero, n.ErrService
	}
	settings, err := b.clipboard.GetSettings(ctx)
	if err != nil {
		return zero, err
	}
	profile := settings.TransportProfiles[kind]
	if profile == "" {
		return zero, errors.New("请绑定独立协调 Server")
	}
	b.coordinatorMu.Lock()
	cached, ok := b.coordinators[kind]
	b.coordinatorMu.Unlock()
	if ok && cached.profile == profile && time.Since(cached.checkedAt) < 30*time.Second {
		trust, e := b.fabric.store.Get(ctx, cached.node)
		if e == nil && trust.State == n.Trusted && trust.Epoch == cached.epoch {
			return cached, nil
		}
	}
	endpoint, key, err := (clipboardServerProfiles{home: b.aiHomeDir}).Resolve(ctx, profile)
	if err != nil {
		return zero, err
	}
	if n.ValidateEndpoint(endpoint) != nil {
		return zero, n.ErrPath
	}
	call, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	info := b.LocalPeerInfo(call)
	info.CoordinatorOnly = true
	raw, err := json.Marshal(info)
	if err != nil {
		return zero, err
	}
	req, err := http.NewRequestWithContext(call, http.MethodPost, strings.TrimRight(endpoint, "/")+"/v1/management/webui/clipboard/sync/peer-pair", bytes.NewReader(raw))
	if err != nil {
		return zero, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	response, err := b.httpClient.Do(req)
	if err != nil {
		return zero, errors.New("协调 Server 连接失败")
	}
	defer response.Body.Close()
	var remote cr.PeerTransportInfo
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 256<<10)).Decode(&remote) != nil {
		return zero, n.ErrIdentity
	}
	pub, err := base64.StdEncoding.DecodeString(remote.Fabric.PublicKeyBase64)
	if err != nil {
		return zero, n.ErrIdentity
	}
	node, err := n.DeriveNodeID(pub)
	if err != nil || node == b.fabric.manager.NodeID() || string(node) != remote.Fabric.NodeID {
		return zero, n.ErrIdentity
	}
	if err = b.ensureCoordinatorTrust(ctx, node, pub); err != nil {
		return zero, err
	}
	listener := ""
	if kind == "fabric-relay" {
		listener = remote.Fabric.Listeners["relay"]
	} else {
		if b.fabric.p2p.local6.IsValid() {
			listener = remote.Fabric.Listeners["rendezvous-ipv6"]
		}
		if listener == "" {
			listener = remote.Fabric.Listeners["rendezvous-ipv4"]
		}
	}
	addr, err := netip.ParseAddrPort(listener)
	if err != nil || addr.Port() == 0 || nf.ValidateRendezvousIP(addr.Addr()) != nil || addr.Addr().IsLoopback() {
		return zero, errors.New("协调 Server 未广播可达监听")
	}
	trust, err := b.fabric.store.Get(ctx, node)
	if err != nil {
		return zero, err
	}
	result := clipboardCoordinator{node: node, endpoint: addr.String(), epoch: trust.Epoch, profile: profile, checkedAt: time.Now()}
	b.coordinatorMu.Lock()
	b.coordinators[kind] = result
	b.coordinatorMu.Unlock()
	return result, nil
}

func (b *clipboardFabricBridge) ensureCoordinatorTrust(ctx context.Context, node n.NodeID, pub ed25519.PublicKey) error {
	trust, err := b.fabric.store.Get(ctx, node)
	if err != nil {
		if _, err = b.fabric.manager.BeginPair(ctx, pub); err != nil {
			return err
		}
		return b.fabric.manager.ConfirmPair(ctx, node, node, []n.ServiceID{nf.ProbeService, nf.RelayService, nf.RendezvousService}, 1)
	}
	if !bytes.Equal(trust.Key, pub) || (trust.State != n.Pending && trust.State != n.Trusted) {
		return n.ErrTrust
	}
	if trust.State == n.Pending {
		return b.fabric.manager.ConfirmPair(ctx, node, node, []n.ServiceID{nf.ProbeService, nf.RelayService, nf.RendezvousService}, trust.Epoch)
	}
	if trust.AllowedServices[nf.RelayService] && trust.AllowedServices[nf.RendezvousService] {
		return nil
	}
	updated := trust
	updated.AllowedServices = make(map[n.ServiceID]bool, len(trust.AllowedServices)+2)
	for s, allowed := range trust.AllowedServices {
		updated.AllowedServices[s] = allowed
	}
	updated.AllowedServices[nf.RelayService] = true
	updated.AllowedServices[nf.RendezvousService] = true
	updated.Epoch++
	return b.fabric.manager.ApplyTrust(ctx, updated, trust.Epoch)
}

// The request can only select a coordinator already configured on this host.
// It never registers a new endpoint or establishes trust on behalf of a caller.
func (b *clipboardFabricBridge) prepareCoordinatedTransport(ctx context.Context, in cr.FabricTransportPrepare) error {
	if b.fabric == nil || b.fabric.p2p == nil {
		return n.ErrService
	}
	service := n.ServiceID(in.Service)
	source := n.NodeID(in.SourceNodeID)
	if service != nf.ProbeService && service != cr.FabricTextService && service != cr.FabricBulkService {
		return n.ErrService
	}
	if err := b.fabric.p2pTrust(ctx, source, service); err != nil {
		return err
	}
	coord, err := b.coordinator(ctx, in.Transport)
	if err != nil {
		return err
	}
	if source == coord.node || source == b.fabric.manager.NodeID() || in.CoordinatorNodeID != string(coord.node) || in.Endpoint != coord.endpoint {
		return n.ErrIdentity
	}
	key := in.Transport + ":" + string(source) + ":" + string(service)
	b.coordinatorMu.Lock()
	if b.coordinatedPending[key] || len(b.coordinatedPending) >= 12 {
		b.coordinatorMu.Unlock()
		return nf.ErrCapacity
	}
	b.coordinatedPending[key] = true
	b.coordinatorMu.Unlock()
	life, finish, ok := b.fabric.begin(b.fabric.ctx, 15*time.Minute)
	if !ok {
		b.coordinatorMu.Lock()
		delete(b.coordinatedPending, key)
		b.coordinatorMu.Unlock()
		return errFabricStopping
	}
	go func() {
		defer finish()
		defer func() { b.coordinatorMu.Lock(); delete(b.coordinatedPending, key); b.coordinatorMu.Unlock() }()
		serve := func(ctx context.Context, ch *nf.Channel) error {
			switch service {
			case nf.ProbeService:
				if err := ch.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
					return err
				}
				var challenge [32]byte
				if _, err := io.ReadFull(ch, challenge[:]); err != nil {
					return err
				}
				if _, err := ch.Write(challenge[:]); err != nil {
					return err
				}
				_ = ch.CloseWrite()
				_ = ch.SetReadDeadline(time.Now().Add(2 * time.Second))
				var drained [1]byte
				_, _ = ch.Read(drained[:])
				return nil
			case cr.FabricTextService:
				return cr.ReceiveFabricText(ctx, b.clipboard, ch)
			default:
				return b.fabric.p2p.bulk.Receive(ctx, b.clipboard, ch)
			}
		}
		if in.Transport == "fabric-relay" {
			if err := b.fabric.manager.ReceiveRelayService(life, coord.node, source, coord.endpoint, service, serve); err != nil && life.Err() == nil {
				log.Printf("Lumen coordinated receiver %s/%s: %v", in.Transport, service, err)
			}
			return
		}
		addr, _ := netip.ParseAddrPort(coord.endpoint)
		local := b.fabric.p2p.local
		if addr.Addr().Is6() {
			local = b.fabric.p2p.local6
		}
		if err := b.fabric.manager.ReceiveRendezvousService(life, coord.node, source, coord.endpoint, local, service, serve); err != nil && life.Err() == nil {
			log.Printf("Lumen coordinated receiver %s/%s: %v", in.Transport, service, err)
		}
	}()
	return nil
}

type clipboardCoordinatedTransport struct {
	bridge  *clipboardFabricBridge
	binding cr.FabricPeerBinding
	kind    string
}

func (t clipboardCoordinatedTransport) Dial(ctx context.Context, c n.Candidate) (net.Conn, n.Observation, error) {
	var none n.Observation
	b := t.bridge
	coord, err := b.coordinator(ctx, t.kind)
	if err != nil {
		return nil, none, err
	}
	if coord.node == c.Target || c.Target != n.NodeID(t.binding.PeerNodeID) || c.Source != b.fabric.manager.NodeID() || c.Endpoint != coord.endpoint {
		return nil, none, n.ErrIdentity
	}
	endpoint, key, err := (clipboardServerProfiles{home: b.aiHomeDir}).Resolve(ctx, t.binding.ProfileID)
	if err != nil {
		return nil, none, err
	}
	body, _ := json.Marshal(cr.FabricTransportPrepare{SourceNodeID: string(c.Source), CoordinatorNodeID: string(coord.node), Endpoint: coord.endpoint, Transport: t.kind, Service: string(c.Service)})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(endpoint, "/")+"/v1/management/webui/clipboard/sync/transport-prepare", bytes.NewReader(body))
	if err != nil {
		return nil, none, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	response, err := b.httpClient.Do(req)
	if err != nil {
		return nil, none, err
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, none, errors.New("clipboard_coordinator_destination_not_ready")
	}
	if t.kind == "fabric-relay" {
		conn, observation, err := (nf.RelayTransport{Manager: b.fabric.manager, Coordinator: coord.node}).Dial(ctx, c)
		if err != nil {
			return nil, none, fmt.Errorf("relay-coordinator-dial: %w", err)
		}
		return conn, observation, nil
	}
	return (nf.RendezvousTransport{Manager: b.fabric.manager, Coordinator: coord.node, LocalIP: b.fabric.p2p.local, LocalIPv6: b.fabric.p2p.local6}).Dial(ctx, c)
}

func (b *clipboardFabricBridge) probeCoordinatedTransport(ctx context.Context, binding *cr.FabricPeerBinding, kind string, mu *sync.Mutex, bulk *[]bulkProbeHit, text *[]textProbeHit) clipboard.TransportStatus {
	status := clipboard.TransportStatus{Name: kind, Kind: kind, Label: cr.TransportLabel(kind), Priority: cr.TransportBasePriority(kind), State: "unavailable"}
	if binding == nil || !binding.Paired {
		status.Detail = "等待对端配对"
		return status
	}
	call, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	coord, err := b.coordinator(call, kind)
	if err != nil {
		status.Detail = "协调 Server 不可用：" + err.Error()
		return status
	}
	if coord.node == n.NodeID(binding.PeerNodeID) {
		status.Detail = "协调节点必须独立于同步双方"
		return status
	}
	status.Endpoint = coord.endpoint
	mode, transport := n.PeerRelay, "relay"
	if kind == "rendezvous" {
		mode, transport = n.QUICRendezvous, "rendezvous"
	}
	prefix := "auto-" + sanitizePathSegment(binding.ProfileID) + "-" + kind
	versions := make(map[n.ServiceID]n.PathVersion)
	b.candidateMu.Lock()
	for _, service := range []n.ServiceID{nf.ProbeService, cr.FabricTextService, cr.FabricBulkService} {
		candidate := n.Candidate{ID: n.PathID(prefix + "-" + string(service)), Source: b.fabric.manager.NodeID(), Target: n.NodeID(binding.PeerNodeID), Service: service, Transport: transport, Mode: mode, Endpoint: coord.endpoint}
		old, e := b.fabric.registry.Version(call, candidate.ID)
		if e == nil && old.Candidate != candidate {
			if e = b.fabric.registry.RemoveContext(call, candidate.ID); e != nil {
				err = e
				break
			}
		}
		if e = b.fabric.registry.RegisterContext(call, candidate); e != nil {
			err = e
			break
		}
		v, e := b.fabric.registry.Version(call, candidate.ID)
		if e != nil {
			err = e
			break
		}
		versions[service] = v
	}
	b.candidateMu.Unlock()
	if err != nil {
		status.Detail = "协调路径注册失败"
		return status
	}
	dialer, err := nf.NewDialer(b.fabric.manager, b.fabric.registry, map[string]nf.Transport{transport: clipboardCoordinatedTransport{bridge: b, binding: *binding, kind: kind}})
	if err != nil {
		status.Detail = "协调传输不可用"
		return status
	}
	started := time.Now()
	v := versions[nf.ProbeService]
	_, err = dialer.ProbePath(call, n.Request{Source: v.Candidate.Source, Target: v.Candidate.Target, Path: v.Candidate.ID, Service: nf.ProbeService, AllowedModes: map[n.Mode]bool{mode: true}})
	if err != nil {
		status.Detail = "协调握手或对端探测未通过：" + err.Error()
		return status
	}
	rtt := maxInt64(1, time.Since(started).Milliseconds())
	type serviceProbe struct {
		service n.ServiceID
		err     error
	}
	results := make(chan serviceProbe, 2)
	for _, service := range []n.ServiceID{cr.FabricTextService, cr.FabricBulkService} {
		version := versions[service]
		go func(service n.ServiceID, version n.PathVersion) {
			ch, e := dialer.DialPathVersion(call, n.Request{Source: version.Candidate.Source, Target: version.Candidate.Target, Path: version.Candidate.ID, Service: service, AllowedModes: map[n.Mode]bool{mode: true}}, version)
			if ch != nil {
				_ = ch.Close()
			}
			results <- serviceProbe{service, e}
		}(service, version)
	}
	var failed *serviceProbe
	for range 2 {
		result := <-results
		if result.err != nil && failed == nil {
			copy := result
			failed = &copy
		}
	}
	if failed != nil {
		status.Detail = "协调路径业务校验失败（" + string(failed.service) + "）：" + failed.err.Error()
		return status
	}
	status.Available, status.State, status.RTTMs = true, "ready", rtt
	status.Detail = "独立协调节点及对端文本、文件身份已验证"
	if kind == "rendezvous" {
		status.Detail = "协调交换地址后 QUIC 直接连接对端，文本及文件身份已验证"
	}
	mu.Lock()
	defer mu.Unlock()
	*bulk = append(*bulk, bulkProbeHit{kind: kind, version: versions[cr.FabricBulkService], rttMs: rtt, checkedAt: time.Now()})
	*text = append(*text, textProbeHit{kind: kind, version: versions[cr.FabricTextService], endpoint: coord.endpoint, rttMs: rtt, checkedAt: time.Now()})
	return status
}

func (b *clipboardFabricBridge) coordinatedBulkDialer(ctx context.Context, binding cr.FabricPeerBinding, candidates []n.Candidate, kind string) (*nf.Dialer, *nf.QUICBulkPool, error) {
	if kind != "rendezvous" && kind != "fabric-relay" {
		return b.fabric.bulkDialer(ctx, candidates, "")
	}
	pool := nf.NewSharedQUICBulkPool(b.fabric.manager, b.fabric.p2p.bulkCache)
	transport := "relay"
	if kind == "rendezvous" {
		transport = "rendezvous"
	}
	d, e := nf.NewDialer(b.fabric.manager, b.fabric.registry, map[string]nf.Transport{transport: clipboardCoordinatedTransport{bridge: b, binding: binding, kind: kind}})
	if e != nil {
		pool.Close()
	}
	return d, pool, e
}
