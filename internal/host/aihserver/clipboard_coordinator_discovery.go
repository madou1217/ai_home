package aihserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"time"

	n "github.com/madou1217/ai_home/core/network"
	cr "github.com/madou1217/ai_home/internal/runtime/clipboardruntime"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

const coordinatorTTL = 30 * time.Second

type clipboardCoordinator struct {
	node      n.NodeID
	endpoint  string
	discovery *coordinatorDiscovery
}

type coordinatorTarget struct {
	profile, endpoint string
	keyHash           [32]byte
}

// A peer-pair exchange advertises both listeners. Retain neither the profile
// secret nor the rest of the peer's network inventory in this cache.
type coordinatorDiscovery struct {
	target            coordinatorTarget
	done              chan struct{}
	node              n.NodeID
	publicKey         []byte
	epoch             uint64
	relay, rendezvous string
	checkedAt         time.Time
	cancelRenewal     context.CancelFunc
	err               error
	// Only pending discovery can issue tickets. Replacing the slot or a
	// failed discovery invalidates them all without any background jobs.
	tickets map[string]prepareTicket // protected by coordinatorMu
}

func (b *clipboardFabricBridge) coordinatorTarget(ctx context.Context, kind string) (coordinatorTarget, string, error) {
	var target coordinatorTarget
	settings, err := b.clipboard.GetSettings(ctx)
	if err != nil {
		return target, "", err
	}
	target.profile = settings.TransportProfiles[kind]
	if target.profile == "" {
		return target, "", errors.New("请绑定独立协调 Server")
	}
	endpoint, key, err := (clipboardServerProfiles{home: b.aiHomeDir}).Resolve(ctx, target.profile)
	if err != nil {
		return target, "", err
	}
	if n.ValidateEndpoint(endpoint) != nil {
		return target, "", n.ErrPath
	}
	target.endpoint, target.keyHash = endpoint, sha256.Sum256([]byte(key))
	return target, key, nil
}

func (b *clipboardFabricBridge) coordinator(ctx context.Context, kind string) (clipboardCoordinator, error) {
	d, pending, err := b.startCoordinator(ctx, kind)
	if err != nil {
		return clipboardCoordinator{}, err
	}
	if pending {
		select {
		case <-ctx.Done():
			return clipboardCoordinator{}, ctx.Err()
		case <-d.done:
		}
	}
	return b.verifiedCoordinator(ctx, kind, d, pending)
}

func (b *clipboardFabricBridge) startCoordinator(ctx context.Context, kind string) (*coordinatorDiscovery, bool, error) {
	if b.fabric == nil || b.fabric.p2p == nil || (kind != "rendezvous" && kind != "fabric-relay") {
		return nil, false, n.ErrService
	}
	target, key, err := b.coordinatorTarget(ctx, kind)
	if err != nil {
		return nil, false, err
	}
	b.coordinatorMu.Lock()
	var discovery *coordinatorDiscovery
	// At most two slots per bridge, independent of profile churn. Never hold
	// the admission mutex over network, settings or trust store I/O.
	for _, d := range b.coordinators {
		if d.target == target && (d.checkedAt.IsZero() || (time.Since(d.checkedAt) < coordinatorTTL && d.listener(kind) != "")) {
			discovery = d
			break
		}
	}
	if discovery == nil {
		if d := b.coordinators[kind]; d != nil && d.checkedAt.IsZero() {
			// A different profile is still draining in this slot.
			b.coordinatorMu.Unlock()
			return nil, false, nf.ErrCapacity
		}
		call, finish, ok := b.fabric.begin(b.fabric.ctx, 5*time.Second)
		if !ok {
			b.coordinatorMu.Unlock()
			return nil, false, errFabricStopping
		}
		// Both kinds can select the same target. Replace its old snapshot
		// even if this lookup came through the other slot; a late renewal
		// must never resurrect a parallel copy of the same identity.
		for slot, old := range b.coordinators {
			if slot == kind || old.target == target {
				b.forgetCoordinatorLocked(old)
			}
		}
		discovery = &coordinatorDiscovery{target: target, done: make(chan struct{})}
		b.coordinators[kind] = discovery
		go func() {
			defer finish()
			err := b.discoverCoordinator(call, kind, key, discovery)
			b.coordinatorMu.Lock()
			discovery.checkedAt, discovery.err = time.Now(), err
			if err != nil {
				b.forgetCoordinatorLocked(discovery)
			}
			close(discovery.done)
			b.coordinatorMu.Unlock()
		}()
	}
	pending := discovery.checkedAt.IsZero()
	b.coordinatorMu.Unlock()
	return discovery, pending, nil
}

// Call only after completion. Re-read the selected profile if a network wait
// or a continuation separated the initial request from admission.
func (b *clipboardFabricBridge) verifiedCoordinator(ctx context.Context, kind string, discovery *coordinatorDiscovery, recheck bool) (clipboardCoordinator, error) {
	var zero clipboardCoordinator
	if discovery.err != nil {
		return zero, discovery.err
	}
	if recheck {
		current, _, err := b.coordinatorTarget(ctx, kind)
		if err != nil {
			return zero, err
		}
		if current != discovery.target {
			return zero, n.ErrIdentity
		}
	}
	listener := discovery.listener(kind)
	if listener == "" {
		return zero, errMissingCoordinatorListener
	}
	service := nf.RelayService
	if kind == "rendezvous" {
		service = nf.RendezvousService
	}
	trust, err := b.fabric.store.Get(ctx, discovery.node)
	if err != nil || trust.State != n.Trusted || trust.Epoch != discovery.epoch || !trust.AllowedServices[service] {
		b.coordinatorMu.Lock()
		b.forgetCoordinatorLocked(discovery)
		b.coordinatorMu.Unlock()
		return zero, n.ErrTrust
	}
	return clipboardCoordinator{node: discovery.node, endpoint: listener, discovery: discovery}, nil
}

func (b *clipboardFabricBridge) forgetCoordinatorLocked(d *coordinatorDiscovery) {
	for k, entry := range b.coordinators {
		if entry == d {
			if d.cancelRenewal != nil {
				d.cancelRenewal()
			}
			delete(b.coordinators, k)
		}
	}
}

var errMissingCoordinatorListener = errors.New("协调 Server 未广播可达监听")

func (d *coordinatorDiscovery) listener(kind string) string {
	if kind == "rendezvous" {
		return d.rendezvous
	}
	return d.relay
}

func coordinatorListener(raw string) string {
	addr, err := netip.ParseAddrPort(raw)
	if err != nil || addr.Port() == 0 || nf.ValidateRendezvousIP(addr.Addr()) != nil || addr.Addr().IsLoopback() {
		return ""
	}
	return addr.String()
}

// A coordinator only needs the authenticated node identity. Do not wait for
// STUN or enumerate local business paths on either side of the exchange.
func (b *clipboardFabricBridge) coordinatorAdvertisement(ctx context.Context, reply bool) cr.PeerTransportInfo {
	info := cr.PeerTransportInfo{CoordinatorOnly: true}
	if b.fabric == nil {
		return info
	}
	if device, err := b.clipboard.LocalDevice(ctx); err == nil {
		info.DeviceID = device.ID
	}
	info.Fabric = cr.PeerFabricInfo{
		Enabled: true, P2PEnabled: b.fabric.p2p != nil,
		NodeID:          string(b.fabric.manager.NodeID()),
		PublicKeyBase64: base64.StdEncoding.EncodeToString(b.fabric.manager.PublicKey()),
	}
	if reply && b.fabric.p2p != nil {
		active := b.fabric.p2p.advertisedListeners()
		info.Fabric.Listeners = make(map[string]string, 3)
		for _, name := range []string{"relay", "rendezvous-ipv4", "rendezvous-ipv6"} {
			if address := active[name]; address != "" {
				info.Fabric.Listeners[name] = address
			}
		}
	}
	return info
}

func (b *clipboardFabricBridge) discoverCoordinator(call context.Context, kind, key string, d *coordinatorDiscovery) error {
	info := b.coordinatorAdvertisement(call, false)
	raw, err := json.Marshal(info)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(call, http.MethodPost, d.target.endpoint+"/v1/management/webui/clipboard/sync/peer-pair", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if err := b.readCoordinator(req, kind, key, d); err != nil {
		return err
	}
	pub := d.publicKey
	node := d.node
	if err := b.ensureCoordinatorTrust(call, node, pub); err != nil {
		return err
	}
	trust, err := b.fabric.store.Get(call, node)
	if err != nil || trust.State != n.Trusted || !bytes.Equal(trust.Key, pub) {
		return n.ErrTrust
	}
	d.epoch = trust.Epoch
	return call.Err()
}

func (b *clipboardFabricBridge) readCoordinator(req *http.Request, kind, key string, d *coordinatorDiscovery) error {
	call := req.Context()
	req.Header.Set("Authorization", "Bearer "+key)
	response, err := b.httpClient.Do(req)
	if err != nil {
		return errors.New("协调 Server 连接失败")
	}
	defer response.Body.Close()
	var remote cr.PeerTransportInfo
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 256<<10)).Decode(&remote) != nil {
		return n.ErrIdentity
	}
	pub, err := base64.StdEncoding.DecodeString(remote.Fabric.PublicKeyBase64)
	if err != nil {
		return n.ErrIdentity
	}
	node, err := n.DeriveNodeID(pub)
	if err != nil || node == b.fabric.manager.NodeID() || string(node) != remote.Fabric.NodeID {
		return n.ErrIdentity
	}
	d.relay = coordinatorListener(remote.Fabric.Listeners["relay"])
	if b.fabric.p2p.local6.IsValid() {
		d.rendezvous = coordinatorListener(remote.Fabric.Listeners["rendezvous-ipv6"])
	}
	if d.rendezvous == "" {
		d.rendezvous = coordinatorListener(remote.Fabric.Listeners["rendezvous-ipv4"])
	}
	if d.relay == "" && d.rendezvous == "" {
		return errMissingCoordinatorListener
	}
	current, _, err := b.coordinatorTarget(call, kind)
	if err != nil {
		return err
	}
	if current != d.target {
		return n.ErrIdentity
	}
	d.node, d.publicKey = node, pub
	return call.Err()
}
