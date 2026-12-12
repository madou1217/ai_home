package aihserver

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
	n "github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/adapters/networktransport"
	cr "github.com/madou1217/ai_home/internal/runtime/clipboardruntime"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
	"github.com/madou1217/ai_home/internal/runtime/sshtunnel"
)

var errNoReachableFabricPath = errors.New("no_reachable_fabric_path")

type clipboardFabricBridge struct {
	coordinatorRefresh sync.Mutex
	coordinatorMu      sync.Mutex
	coordinators       map[string]clipboardCoordinator
	coordinatedPending map[string]bool
	httpClient         *http.Client
	aiHomeDir          string
	fabric             *fabricRuntime
	clipboard          *clipboard.Service
	reverseTunnels     *sshtunnel.Supervisor

	candidateMu      sync.Mutex
	mu               sync.RWMutex
	reachableBulk    map[n.NodeID][]bulkProbeHit
	reachableText    map[n.NodeID][]textProbeHit
	tsCacheAt        time.Time
	tsCacheState     string
	tsCacheIP        string
	tsCacheDetail    string
	tsRefreshing     bool
	wgCacheAt        time.Time
	wgCacheBin       string
	wgCacheIface     string
	wgCacheIP        string
	wgRefreshing     bool
	stunCacheAt      time.Time
	stunPublicIPv4   string
	stunPortPreserve bool
	stunRefreshing   bool
}

type bulkProbeHit struct {
	kind      string
	version   n.PathVersion
	rttMs     int64
	checkedAt time.Time
}

type textProbeHit struct {
	kind      string
	version   n.PathVersion
	endpoint  string
	rttMs     int64
	checkedAt time.Time
}

func newClipboardFabricBridge(aiHomeDir string, fabric *fabricRuntime, service *clipboard.Service, tunnels *sshtunnel.Supervisor) *clipboardFabricBridge {
	b := &clipboardFabricBridge{
		coordinators:       make(map[string]clipboardCoordinator),
		coordinatedPending: make(map[string]bool),
		httpClient:         networktransport.NewTailscaleHTTPClient(aiHomeDir, 30*time.Second),
		aiHomeDir:          aiHomeDir,
		fabric:             fabric,
		clipboard:          service,
		reverseTunnels:     tunnels,
		reachableBulk:      make(map[n.NodeID][]bulkProbeHit),
		reachableText:      make(map[n.NodeID][]textProbeHit),
	}
	go func() {
		warmCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		b.detectTailscale(warmCtx)
		b.detectWireGuard(warmCtx)
		b.detectSTUN(warmCtx)
	}()
	return b
}

func (b *clipboardFabricBridge) LocalPeerInfo(ctx context.Context) cr.PeerTransportInfo {
	info := cr.PeerTransportInfo{
		Platform: runtime.GOOS,
	}
	if b.clipboard != nil {
		if dev, err := b.clipboard.EnsureDevice(ctx); err == nil {
			info.DeviceID = dev.ID
			info.DeviceName = dev.Name
		}
	}
	tsState, tsIP, tsDetail := b.detectTailscale(ctx)
	wgBin, wgIface, wgIP := b.detectWireGuard(ctx)
	info.Fabric.TailscaleState = tsState
	info.Fabric.TailscaleIP = tsIP
	info.Fabric.TailscaleDetail = tsDetail
	info.Fabric.WireGuardIface = wgIface
	info.Fabric.WireGuardIP = wgIP
	if wgBin != "" && info.Fabric.WireGuardIface == "" {
		info.Fabric.WireGuardIface = ""
	}

	if out, err := nf.SelectPhysicalOutbound(); err == nil {
		if out.IPv4 != nil {
			info.Fabric.LocalIPv4 = out.IPv4.IP.String()
		}
		if out.IPv6 != nil {
			info.Fabric.LocalIPv6 = out.IPv6.IP.String()
		}
		for _, ep := range out.AllV4 {
			info.Fabric.LANIPs = append(info.Fabric.LANIPs, ep.IP.String())
		}
	}

	if b.fabric == nil {
		return info
	}
	info.Fabric.Enabled = true
	info.Fabric.NodeID = string(b.fabric.manager.NodeID())
	info.Fabric.PublicKeyBase64 = base64.StdEncoding.EncodeToString(b.fabric.manager.PublicKey())

	listeners := b.fabric.clipboardOverlayListeners(ctx)
	if b.fabric.listener != nil {
		listeners["probe"] = b.fabric.listener.Addr().String()
	}
	if b.fabric.clipboardListener != nil {
		listeners["clipboard-tcp"] = b.fabric.clipboardListener.Addr().String()
	}
	if b.fabric.listener != nil && b.clipboard != nil {
		listeners["clipboard-text-tcp"] = b.fabric.listener.Addr().String()
	}
	if b.fabric.p2p != nil {
		info.Fabric.P2PEnabled = true
		snap := b.fabric.p2pSnapshot()
		if rawListeners, ok := snap["listeners"].(map[string]string); ok {
			for k, v := range rawListeners {
				listeners[k] = v
			}
		}
		if v, ok := listeners["rendezvous-ipv4"]; ok {
			info.Fabric.RendezvousAddr = v
		}
		if v, ok := listeners["relay"]; ok {
			info.Fabric.RelayAddr = v
		}
		if pubIP, portPreserving := b.detectSTUN(ctx); pubIP != "" {
			info.Fabric.PublicIPv4 = pubIP
			info.Fabric.NATPortPreserving = portPreserving
			if portPreserving {
				if ap, err := netip.ParseAddrPort(listeners["quic"]); err == nil && ap.Port() != 0 {
					info.Fabric.ExternalQUICAddr = net.JoinHostPort(pubIP, strconv.Itoa(int(ap.Port())))
				}
				if ap, err := netip.ParseAddrPort(listeners["clipboard-bulk-quic"]); err == nil && ap.Port() != 0 {
					info.Fabric.ExternalBulkQUICAddr = net.JoinHostPort(pubIP, strconv.Itoa(int(ap.Port())))
				}
				if ap, err := netip.ParseAddrPort(listeners["clipboard-quic"]); err == nil && ap.Port() != 0 {
					info.Fabric.ExternalTextQUICAddr = net.JoinHostPort(pubIP, strconv.Itoa(int(ap.Port())))
				}
			}
		}
	}
	if len(listeners) > 0 {
		info.Fabric.Listeners = listeners
	}
	return info
}

func (b *clipboardFabricBridge) AutoPairPeer(ctx context.Context, profileID string, remote cr.PeerTransportInfo) (cr.FabricPeerBinding, error) {
	binding := cr.FabricPeerBinding{
		ProfileID:      profileID,
		PeerDeviceID:   remote.DeviceID,
		PeerDeviceName: remote.DeviceName,
		PeerInfo:       remote,
	}
	if b.fabric == nil || !remote.Fabric.Enabled || strings.TrimSpace(remote.Fabric.PublicKeyBase64) == "" {
		return binding, nil
	}
	pubRaw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(remote.Fabric.PublicKeyBase64))
	if err != nil || len(pubRaw) != ed25519.PublicKeySize {
		return binding, n.ErrIdentity
	}
	pubKey := ed25519.PublicKey(pubRaw)
	derivedID, err := n.DeriveNodeID(pubKey)
	if err != nil {
		return binding, err
	}
	if remote.Fabric.NodeID != "" && n.NodeID(remote.Fabric.NodeID) != derivedID {
		return binding, n.ErrIdentity
	}
	if derivedID == b.fabric.manager.NodeID() {
		return binding, nil
	}

	binding.PeerNodeID = string(derivedID)
	ensure := b.ensurePeerTrust
	if remote.CoordinatorOnly {
		ensure = b.ensureCoordinatorTrust
	}
	if err := ensure(ctx, derivedID, pubKey); err != nil {
		return binding, err
	}
	binding.Paired = true
	b.registerPeerCandidates(ctx, profileID, derivedID, remote.Fabric)
	for name, service := range map[string]n.ServiceID{"quic-ipv6": nf.ProbeService, "clipboard-quic-ipv6": cr.FabricTextService, "clipboard-bulk-quic-ipv6": cr.FabricBulkService} {
		b.fabric.manager.PunchQUICPeer(service, remote.Fabric.Listeners[name])
	}
	return binding, nil
}

func (b *clipboardFabricBridge) ensurePeerTrust(ctx context.Context, peerID n.NodeID, pubKey ed25519.PublicKey) error {
	scopes := []n.ServiceID{nf.ProbeService}
	if b.fabric.clipboardListener != nil && b.fabric.clipboard != nil {
		scopes = append(scopes, cr.FabricTextService)
	}
	if b.fabric.p2p != nil {
		scopes = append(scopes, nf.RelayService, nf.RendezvousService)
		if b.fabric.clipboardListener != nil && b.fabric.clipboard != nil {
			scopes = append(scopes, cr.FabricBulkService)
		}
	}

	existing, err := b.fabric.store.Get(ctx, peerID)
	if err != nil {
		// Peer not yet in store: begin + confirm pairing over the authenticated management link.
		if _, beginErr := b.fabric.manager.BeginPair(ctx, pubKey); beginErr != nil {
			return beginErr
		}
		return b.fabric.manager.ConfirmPair(ctx, peerID, peerID, scopes, 1)
	}
	if existing.State == n.Pending {
		return b.fabric.manager.ConfirmPair(ctx, peerID, peerID, scopes, existing.Epoch)
	}
	if existing.State != n.Trusted {
		return n.ErrTrust
	}
	if !pubKey.Equal(existing.Key) {
		return n.ErrIdentity
	}
	missing := false
	for _, svc := range scopes {
		if !existing.AllowedServices[svc] {
			missing = true
			break
		}
	}
	if !missing {
		return nil
	}
	updated := existing
	updated.AllowedServices = make(map[n.ServiceID]bool, len(existing.AllowedServices)+len(scopes))
	for k, v := range existing.AllowedServices {
		updated.AllowedServices[k] = v
	}
	for _, svc := range scopes {
		updated.AllowedServices[svc] = true
	}
	updated.Epoch = existing.Epoch + 1
	return b.fabric.manager.ApplyTrust(ctx, updated, existing.Epoch)
}

func (b *clipboardFabricBridge) registerPeerCandidates(ctx context.Context, profileID string, peerID n.NodeID, f cr.PeerFabricInfo) {
	if b.fabric == nil {
		return
	}
	prefix := "auto-" + sanitizePathSegment(profileID)
	src := b.fabric.manager.NodeID()
	b.candidateMu.Lock()
	defer b.candidateMu.Unlock()
	register := func(c n.Candidate) {
		if c.Validate() != nil {
			return
		}
		// Auto-advertised listener ports change on restart. Remove the prior
		// incarnation first so version-pinned transfers fail closed on stale routes.
		if old, err := b.fabric.registry.Version(ctx, c.ID); err == nil && old.Candidate != c {
			if old.Candidate.Source != c.Source || old.Candidate.Target != c.Target || old.Candidate.Service != c.Service {
				return
			}
			if b.fabric.registry.RemoveContext(ctx, c.ID) != nil {
				return
			}
		}
		_ = b.fabric.registry.RegisterContext(ctx, c)
	}

	if addr := strings.TrimSpace(f.Listeners["probe"]); addr != "" {
		if ap, err := netip.ParseAddrPort(addr); err == nil && ap.Port() != 0 {
			register(n.Candidate{
				ID:        n.PathID(prefix + "-lan-probe"),
				Source:    src,
				Target:    peerID,
				Service:   nf.ProbeService,
				Transport: "tcp",
				Endpoint:  ap.String(),
				Mode:      n.TCP,
			})
		}
	}
	if addr := strings.TrimSpace(f.Listeners["clipboard-text-tcp"]); addr != "" {
		if ap, err := netip.ParseAddrPort(addr); err == nil && ap.Port() != 0 && ap.Addr().IsPrivate() {
			register(n.Candidate{ID: n.PathID(prefix + "-text-tcp"), Source: src, Target: peerID, Service: cr.FabricTextService, Transport: "tcp", Endpoint: ap.String(), Mode: n.TCP})
		}
	}
	if addr := strings.TrimSpace(f.Listeners["quic"]); addr != "" {
		if c, err := b.fabric.p2pCandidate(ctx, n.PathID(prefix+"-quic-probe"), peerID, "quic", addr, nf.ProbeService); err == nil {
			register(c)
		}
	}
	if addr := strings.TrimSpace(f.Listeners["clipboard-quic"]); addr != "" {
		if ap, err := netip.ParseAddrPort(addr); err == nil && ap.Port() != 0 {
			register(n.Candidate{
				ID:        n.PathID(prefix + "-text-quic"),
				Source:    src,
				Target:    peerID,
				Service:   cr.FabricTextService,
				Transport: "quic",
				Endpoint:  ap.String(),
				Mode:      n.QUICEndpoint,
			})
		}
	}
	if addr := strings.TrimSpace(f.Listeners["clipboard-bulk-quic"]); addr != "" {
		if c, err := b.fabric.bulkCandidate(ctx, n.PathID(prefix+"-bulk-quic"), peerID, "quic-mux-shared", addr, ""); err == nil {
			register(c)
		}
	}
	if addr := strings.TrimSpace(f.Listeners["clipboard-bulk-tcp-session"]); addr != "" {
		if c, err := b.fabric.bulkCandidate(ctx, n.PathID(prefix+"-bulk-tcp-session"), peerID, "tcp-session", addr, ""); err == nil {
			register(c)
		}
	}
	if addr := strings.TrimSpace(f.Listeners["clipboard-bulk-tcp"]); addr != "" {
		if c, err := b.fabric.bulkCandidate(ctx, n.PathID(prefix+"-bulk-tcp"), peerID, "tcp", addr, ""); err == nil {
			register(c)
		}
	}

	localOverlays := b.fabric.clipboardOverlayListeners(ctx)
	for _, entry := range []struct {
		key, suffix string
		service     n.ServiceID
	}{{"wireguard-probe", "probe", nf.ProbeService}, {"wireguard-text", "text", cr.FabricTextService}, {"wireguard-bulk", "bulk", cr.FabricBulkService}} {
		if localOverlays[entry.key] == "" {
			continue
		}
		ap, err := netip.ParseAddrPort(f.Listeners[entry.key])
		if err != nil || !ap.Addr().IsPrivate() || !ap.Addr().Is4() || ap.Port() == 0 {
			continue
		}
		register(n.Candidate{ID: n.PathID(prefix + "-wireguard-" + entry.suffix), Source: src, Target: peerID, Service: entry.service, Transport: "tcp-wireguard", Endpoint: ap.String(), Mode: n.TCP})
	}
	// Register the actual IPv6 listeners, not an IPv4 port attached to an IPv6 address.
	if addr := strings.TrimSpace(f.Listeners["quic-ipv6"]); addr != "" {
		if c, err := b.fabric.p2pCandidate(ctx, n.PathID(prefix+"-quic-ipv6-probe"), peerID, "quic", addr, nf.ProbeService); err == nil {
			register(c)
		}
	}
	if addr := strings.TrimSpace(f.Listeners["clipboard-bulk-quic-ipv6"]); addr != "" {
		if c, err := b.fabric.bulkCandidate(ctx, n.PathID(prefix+"-bulk-quic-ipv6"), peerID, "quic-mux-shared", addr, ""); err == nil {
			register(c)
		}
	}
	if addr := strings.TrimSpace(f.Listeners["clipboard-quic-ipv6"]); addr != "" {
		if ap, err := netip.ParseAddrPort(addr); err == nil && ap.Port() != 0 {
			register(n.Candidate{ID: n.PathID(prefix + "-text-quic-ipv6"), Source: src, Target: peerID, Service: cr.FabricTextService, Transport: "quic", Endpoint: ap.String(), Mode: n.QUICEndpoint})
		}
	}
	// Register STUN-discovered public IPv4 P2P candidates (Cone NAT / metro direct hole-punching).
	if addr := strings.TrimSpace(f.ExternalQUICAddr); addr != "" {
		if c, err := b.fabric.p2pCandidate(ctx, n.PathID(prefix+"-quic-stun-probe"), peerID, "quic", addr, nf.ProbeService); err == nil {
			register(c)
		}
		b.sendUDPPunchHint(addr)
	}
	if addr := strings.TrimSpace(f.ExternalBulkQUICAddr); addr != "" {
		if c, err := b.fabric.bulkCandidate(ctx, n.PathID(prefix+"-bulk-stun-quic"), peerID, "quic-mux-shared", addr, ""); err == nil {
			register(c)
		}
	}
	if addr := strings.TrimSpace(f.ExternalTextQUICAddr); addr != "" {
		if ap, err := netip.ParseAddrPort(addr); err == nil && ap.Port() != 0 {
			register(n.Candidate{
				ID:        n.PathID(prefix + "-text-stun-quic"),
				Source:    src,
				Target:    peerID,
				Service:   cr.FabricTextService,
				Transport: "quic",
				Endpoint:  ap.String(),
				Mode:      n.QUICEndpoint,
			})
		}
	}
}

func (b *clipboardFabricBridge) ProbeTransports(ctx context.Context, binding *cr.FabricPeerBinding, primaryEndpoint string, primaryRTTMs int64, primaryHealthy bool) []clipboard.TransportStatus {
	tsState, tsIP, tsDetail := b.detectTailscale(ctx)

	var (
		peerID     n.NodeID
		peerFabric cr.PeerFabricInfo
		hasPeer    bool
	)
	if binding != nil && binding.PeerNodeID != "" {
		peerID = n.NodeID(binding.PeerNodeID)
		peerFabric = binding.PeerInfo.Fabric
		hasPeer = true
	}

	probeCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()

	// Parallel active probing of Fabric LAN TCP, Fabric QUIC P2P, and Tailscale/WireGuard reachability.
	var (
		wg         sync.WaitGroup
		lanStatus  clipboard.TransportStatus
		quicStatus clipboard.TransportStatus
		tsStatus   clipboard.TransportStatus
		wgStatus   clipboard.TransportStatus
		rdvStatus  clipboard.TransportStatus
		sshStatus  clipboard.TransportStatus
		relStatus  clipboard.TransportStatus
		srvStatus  clipboard.TransportStatus

		bulkHits    []bulkProbeHit
		textHit     *textProbeHit
		overlayText []textProbeHit
		hitMu       sync.Mutex
	)

	// 1. LAN Direct (Fabric TCP / Bulk TCP)
	wg.Add(1)
	go func() {
		defer wg.Done()
		lanStatus = clipboard.TransportStatus{
			Name:     "lan-direct",
			Kind:     "lan-direct",
			Label:    cr.TransportLabel("lan-direct"),
			Priority: cr.TransportBasePriority("lan-direct"),
			State:    "unavailable",
		}
		if !hasPeer || b.fabric == nil {
			lanStatus.Detail = "等待对端配对"
			return
		}
		prefix := "auto-" + sanitizePathSegment(binding.ProfileID)
		probeAddr := strings.TrimSpace(peerFabric.Listeners["probe"])
		bulkTCPAddr := strings.TrimSpace(peerFabric.Listeners["clipboard-bulk-tcp-session"])
		if bulkTCPAddr == "" {
			bulkTCPAddr = strings.TrimSpace(peerFabric.Listeners["clipboard-bulk-tcp"])
		}
		targetAddr := bulkTCPAddr
		if targetAddr == "" {
			targetAddr = probeAddr
		}
		if targetAddr == "" {
			lanStatus.Detail = "对端未广播局域网监听"
			return
		}
		lanStatus.Endpoint = targetAddr
		// A listening TCP port is not proof of the intended peer or business service.
		if probeAddr == "" || b.fabric.dialer == nil {
			lanStatus.Detail = "等待对端局域网身份服务"
			return
		}
		// Probe and business services must use the same registered adapters.
		// The shared probe dialer knows only plain TCP, while bulk advertises
		// tcp-session; using it for both made every bulk session fail locally.
		lanCtx, stop := context.WithTimeout(ctx, 10*time.Second)
		defer stop()
		lanDialer, err := nf.NewDialer(b.fabric.manager, b.fabric.registry, map[string]nf.Transport{
			"tcp": networktransport.TCP{}, "tcp-session": networktransport.TCP{},
		})
		if err != nil {
			lanStatus.Detail = "局域网业务适配器不可用"
			return
		}
		elapsed, err := lanDialer.ProbePath(lanCtx, n.Request{
			Source: b.fabric.manager.NodeID(), Target: peerID,
			Path: n.PathID(prefix + "-lan-probe"), Service: nf.ProbeService,
			AllowedModes: map[n.Mode]bool{n.TCP: true},
		})
		if err != nil {
			lanStatus.Detail = fmt.Sprintf("当前双方不在可达的局域网（对端 %s）", peerFabric.LocalIPv4)
			return
		}
		bulk, bulkOK := b.lookupPathVersion(n.PathID(prefix + "-bulk-tcp-session"))
		if !bulkOK {
			bulk, bulkOK = b.lookupPathVersion(n.PathID(prefix + "-bulk-tcp"))
		}
		text, textOK := b.lookupPathVersion(n.PathID(prefix + "-text-tcp"))
		if !bulkOK || !textOK {
			lanStatus.Detail = "等待对端局域网文本和文件服务"
			return
		}
		viaWireGuard := false
		_, _, localWireGuardIP := b.detectWireGuard(lanCtx)
		for _, version := range []n.PathVersion{bulk, text} {
			channel, err := lanDialer.DialPathVersion(lanCtx, n.Request{
				Source: b.fabric.manager.NodeID(), Target: peerID, Path: version.Candidate.ID,
				Service: version.Candidate.Service, AllowedModes: map[n.Mode]bool{n.TCP: true},
			}, version)
			if err != nil {
				lanStatus.Detail = "局域网文本或文件身份验证失败"
				return
			}
			if local, ok := channel.LocalAddr().(*net.TCPAddr); ok && localWireGuardIP != "" && local.IP.String() == localWireGuardIP {
				viaWireGuard = true
			}
			_ = channel.Close()
		}
		lanStatus.Available, lanStatus.State, lanStatus.RTTMs = true, "ready", maxInt64(1, elapsed.Milliseconds())
		lanStatus.Detail = "局域网对端身份、文本和文件监听已验证"
		if viaWireGuard {
			lanStatus.Label = "LAN 地址（WireGuard 路由）"
			lanStatus.Detail = "私网地址经 WireGuard 路由；对端身份、文本和文件已验证，共享隧道出口"
		}
		hitMu.Lock()
		defer hitMu.Unlock()
		bulkHits = append(bulkHits, bulkProbeHit{kind: "lan-direct", version: bulk, rttMs: lanStatus.RTTMs, checkedAt: time.Now()})
		overlayText = append(overlayText, textProbeHit{kind: "lan-direct", version: text, endpoint: text.Candidate.Endpoint, rttMs: lanStatus.RTTMs, checkedAt: time.Now()})
	}()

	// 2. QUIC P2P (Fabric QUIC)
	wg.Add(1)
	go func() {
		defer wg.Done()
		quicStatus = clipboard.TransportStatus{
			Name:     "quic-p2p",
			Kind:     "quic-p2p",
			Label:    cr.TransportLabel("quic-p2p"),
			Priority: cr.TransportBasePriority("quic-p2p"),
			State:    "unavailable",
		}
		if b.fabric == nil || b.fabric.p2p == nil {
			quicStatus.Detail = "本机 Fabric P2P 未启用"
			return
		}
		localSnap := b.fabric.p2pSnapshot()
		localListeners, _ := localSnap["listeners"].(map[string]string)
		if !hasPeer {
			if addr := localListeners["quic"]; addr != "" {
				quicStatus.State = "standby"
				quicStatus.Endpoint = addr
				quicStatus.Detail = "本机 QUIC 监听已就绪，等待对端配对"
			} else {
				quicStatus.Detail = "等待对端配对"
			}
			return
		}
		prefix := "auto-" + sanitizePathSegment(binding.ProfileID)
		if addr := strings.TrimSpace(peerFabric.Listeners["quic-ipv6"]); addr != "" {
			// Probe IPv6 concurrently with private IPv4; an unreachable private IP
			// must not consume the entire shared probe deadline before IPv6 is tried.
			pathID := n.PathID(prefix + "-quic-ipv6-probe")
			_, _, elapsed, err := b.fabric.p2pProbe(probeCtx, pathID, "", peerID, "")
			if err == nil {
				rtt := maxInt64(1, elapsed.Milliseconds())
				quicStatus.Available, quicStatus.State, quicStatus.Endpoint, quicStatus.RTTMs = true, "ready", addr, rtt
				quicStatus.Detail = "原生 IPv6 QUIC P2P 端到端加密直连已验证"
				if v, ok := b.lookupPathVersion(n.PathID(prefix + "-bulk-quic-ipv6")); ok {
					hitMu.Lock()
					bulkHits = append(bulkHits, bulkProbeHit{kind: "quic-p2p", version: v, rttMs: rtt, checkedAt: time.Now()})
					hitMu.Unlock()
				}
				if v, ok := b.lookupPathVersion(n.PathID(prefix + "-text-quic-ipv6")); ok {
					hitMu.Lock()
					textHit = &textProbeHit{kind: "quic-p2p", version: v, endpoint: peerFabric.Listeners["clipboard-quic-ipv6"], rttMs: rtt, checkedAt: time.Now()}
					hitMu.Unlock()
				}
				return
			}
		}
		quicAddr := strings.TrimSpace(peerFabric.Listeners["quic"])
		extQuicAddr := strings.TrimSpace(peerFabric.ExternalQUICAddr)
		if quicAddr == "" && extQuicAddr == "" {
			quicStatus.Detail = "对端未开启 Fabric QUIC P2P"
			return
		}
		if quicAddr != "" {
			quicStatus.Endpoint = quicAddr
			pathID := n.PathID(prefix + "-quic-probe")
			_, _, elapsed, err := b.fabric.p2pProbe(probeCtx, pathID, "", peerID, "")
			if err == nil {
				rtt := maxInt64(1, elapsed.Milliseconds())
				quicStatus.Available = true
				quicStatus.State = "ready"
				quicStatus.RTTMs = rtt
				quicStatus.Detail = "QUIC P2P 端到端加密直连已验证"
				if v, ok := b.lookupPathVersion(n.PathID(prefix + "-bulk-quic")); ok {
					hitMu.Lock()
					bulkHits = append(bulkHits, bulkProbeHit{kind: "quic-p2p", version: v, rttMs: rtt, checkedAt: time.Now()})
					hitMu.Unlock()
				}
				if v, ok := b.lookupPathVersion(n.PathID(prefix + "-text-quic")); ok {
					hitMu.Lock()
					textHit = &textProbeHit{kind: "quic-p2p", version: v, endpoint: peerFabric.Listeners["clipboard-quic"], rttMs: rtt, checkedAt: time.Now()}
					hitMu.Unlock()
				}
				return
			}
		}
		if extQuicAddr != "" {
			b.sendUDPPunchHint(extQuicAddr)
			quicStatus.Endpoint = extQuicAddr
			stunPathID := n.PathID(prefix + "-quic-stun-probe")
			_, _, elapsed, err := b.fabric.p2pProbe(probeCtx, stunPathID, "", peerID, "")
			if err == nil {
				rtt := maxInt64(1, elapsed.Milliseconds())
				quicStatus.Available = true
				quicStatus.State = "ready"
				quicStatus.RTTMs = rtt
				quicStatus.Detail = fmt.Sprintf("城域/公网 STUN QUIC P2P 打洞直连已验证（%s）", extQuicAddr)
				if v, ok := b.lookupPathVersion(n.PathID(prefix + "-bulk-stun-quic")); ok {
					hitMu.Lock()
					bulkHits = append(bulkHits, bulkProbeHit{kind: "quic-p2p", version: v, rttMs: rtt, checkedAt: time.Now()})
					hitMu.Unlock()
				}
				if v, ok := b.lookupPathVersion(n.PathID(prefix + "-text-stun-quic")); ok {
					hitMu.Lock()
					textHit = &textProbeHit{kind: "quic-p2p", version: v, endpoint: peerFabric.ExternalTextQUICAddr, rttMs: rtt, checkedAt: time.Now()}
					hitMu.Unlock()
				}
				return
			}
			quicStatus.Detail = fmt.Sprintf("公网 NAT 打洞探测未就绪（对端 %s）", extQuicAddr)
			return
		}
		quicStatus.Detail = fmt.Sprintf("直连受 NAT 阻隔（对端 %s）", quicAddr)
	}()

	// 3. Tailscale Overlay
	wg.Add(1)
	go func() {
		defer wg.Done()
		tsStatus = clipboard.TransportStatus{
			Name:     "tailscale",
			Kind:     "tailscale",
			Label:    cr.TransportLabel("tailscale"),
			Priority: cr.TransportBasePriority("tailscale"),
			State:    "unavailable",
		}
		peerTS := strings.TrimSpace(peerFabric.TailscaleIP)
		switch tsState {
		case "running":
			if u, e := url.Parse(primaryEndpoint); e == nil && primaryHealthy && networktransport.IsTailscaleHost(u.Hostname()) {
				tsStatus.Available = true
				tsStatus.State = "ready"
				tsStatus.Endpoint = primaryEndpoint
				tsStatus.RTTMs = maxInt64(1, primaryRTTMs)
				tsStatus.Detail = "已选 Tailnet 端点的认证 HTTP 同步已连通；direct/DERP 以 Tailscale 实测为准"
				return
			}
			tsStatus.Endpoint = tsIP
			if peerTS != "" {
				tsStatus.Endpoint = peerTS
				// If peer has a Tailscale IP and we can probe it (via peer's HTTP port or Fabric port), measure RTT.
				if peerFabric.HTTPPort > 0 && peerFabric.HTTPOpen {
					if rtt, ok := quickTCPProbe(probeCtx, net.JoinHostPort(peerTS, strconv.Itoa(peerFabric.HTTPPort))); ok {
						tsStatus.Available = true
						tsStatus.State = "ready"
						tsStatus.RTTMs = rtt
						tsStatus.Endpoint = fmt.Sprintf("http://%s:%d", peerTS, peerFabric.HTTPPort)
						tsStatus.Detail = fmt.Sprintf("本机 %s ↔ 对端 %s", tsIP, peerTS)
						return
					}
				}
				tsStatus.Available = true
				tsStatus.State = "standby"
				tsStatus.Detail = fmt.Sprintf("组网在线（本机 %s · 对端 %s，服务端仅监听本地回环）", tsIP, peerTS)
			} else {
				tsStatus.Available = true
				tsStatus.State = "standby"
				tsStatus.Detail = fmt.Sprintf("本机已上线 %s，等待对端上报 Tailscale IP", tsIP)
			}
		case "logged_out":
			tsStatus.State = "logged_out"
			if peerTS != "" {
				tsStatus.Endpoint = peerTS
				tsStatus.Detail = fmt.Sprintf("本机未登录 · 对端已在线 %s", peerTS)
			} else if tsDetail != "" {
				tsStatus.Detail = tsDetail
			} else {
				tsStatus.Detail = "本机 Tailscale 未登录"
			}
		default:
			if tsDetail != "" {
				tsStatus.Detail = tsDetail
			} else {
				tsStatus.Detail = "未检测到 Tailscale"
			}
		}
	}()

	// WireGuard performs three authenticated service handshakes. A shared 2.5s
	// LAN probe deadline can expire while the tunnel is healthy under load.
	wg.Add(1)
	go func() {
		defer wg.Done()
		probeCtx, stop := context.WithTimeout(ctx, 10*time.Second)
		defer stop()
		wgStatus = clipboard.TransportStatus{Name: "wireguard", Kind: "wireguard", Label: cr.TransportLabel("wireguard"), Priority: cr.TransportBasePriority("wireguard"), State: "unavailable"}
		if !hasPeer || b.fabric == nil {
			wgStatus.Detail = "等待对端配对"
			return
		}
		prefix := "auto-" + sanitizePathSegment(binding.ProfileID)
		v, ok := b.lookupPathVersion(n.PathID(prefix + "-wireguard-probe"))
		if !ok {
			wgStatus.Detail = "等待插件启用隧道并广播业务监听"
			return
		}
		dialer, err := nf.NewDialer(b.fabric.manager, b.fabric.registry, map[string]nf.Transport{"tcp-wireguard": clipboardOverlayTCP{fabric: b.fabric}})
		if err != nil {
			return
		}
		elapsed, err := dialer.ProbePath(probeCtx, n.Request{Source: b.fabric.manager.NodeID(), Target: peerID, Path: v.Candidate.ID, Service: nf.ProbeService, AllowedModes: map[n.Mode]bool{n.TCP: true}})
		if err != nil {
			wgStatus.Detail = "WireGuard 对端 Fabric 身份或业务路径验证失败"
			return
		}
		bulk, bulkOK := b.lookupPathVersion(n.PathID(prefix + "-wireguard-bulk"))
		text, textOK := b.lookupPathVersion(n.PathID(prefix + "-wireguard-text"))
		if !bulkOK || !textOK {
			wgStatus.Detail = "等待 WireGuard 文本和文件服务"
			return
		}
		for _, servicePath := range []n.PathVersion{bulk, text} {
			channel, serviceErr := dialer.DialPathVersion(probeCtx, n.Request{Source: b.fabric.manager.NodeID(), Target: peerID, Path: servicePath.Candidate.ID, Service: servicePath.Candidate.Service, AllowedModes: map[n.Mode]bool{n.TCP: true}}, servicePath)
			if serviceErr != nil {
				wgStatus.Detail = "WireGuard 业务监听或身份校验失败"
				return
			}
			_ = channel.Close()
		}
		wgStatus.Available, wgStatus.State, wgStatus.Endpoint, wgStatus.RTTMs = true, "ready", v.Candidate.Endpoint, maxInt64(1, elapsed.Milliseconds())
		wgStatus.Detail = "插件隧道内的对端身份、文本和文件监听已验证"
		hitMu.Lock()
		defer hitMu.Unlock()
		bulkHits = append(bulkHits, bulkProbeHit{kind: "wireguard", version: bulk, rttMs: wgStatus.RTTMs, checkedAt: time.Now()})
		overlayText = append(overlayText, textProbeHit{kind: "wireguard", version: text, endpoint: text.Candidate.Endpoint, rttMs: wgStatus.RTTMs, checkedAt: time.Now()})
	}()

	// 5. A coordinator declaration is not business reachability evidence.
	wg.Add(1)
	go func() {
		defer wg.Done()
		rdvStatus = b.probeCoordinatedTransport(ctx, binding, "rendezvous", &hitMu, &bulkHits, &overlayText)
	}()

	// 6. SSH Tunnel (local forwarded tunnel or managed reverse tunnels)
	wg.Add(1)
	go func() {
		defer wg.Done()
		sshStatus = clipboard.TransportStatus{
			Name:     "ssh-tunnel",
			Kind:     "ssh-tunnel",
			Label:    cr.TransportLabel("ssh-tunnel"),
			Priority: cr.TransportBasePriority("ssh-tunnel"),
			State:    "unavailable",
		}
		isLoopbackTunnel := isLoopbackForwardedEndpoint(primaryEndpoint)
		if isLoopbackTunnel {
			sshStatus.Endpoint = primaryEndpoint
			if primaryHealthy {
				sshStatus.Available = true
				sshStatus.State = "ready"
				sshStatus.RTTMs = maxInt64(1, primaryRTTMs)
				sshStatus.Detail = "SSH 双向直连加密隧道（已连通）"
				return
			}
			sshStatus.Detail = "SSH 隧道端点暂不可达"
			return
		}
		if b.reverseTunnels != nil {
			openCount := 0
			for _, st := range b.reverseTunnels.Status() {
				if st.State == "open" {
					openCount++
				}
			}
			if openCount > 0 {
				sshStatus.Available = true
				sshStatus.State = "standby"
				sshStatus.Detail = fmt.Sprintf("%d 条受管 SSH 反向隧道在线", openCount)
				return
			}
		}
		sshStatus.Detail = "未配置 SSH 隧道目标"
	}()

	// 7. An authenticated opaque relay must prove the destination services.
	wg.Add(1)
	go func() {
		defer wg.Done()
		relStatus = b.probeCoordinatedTransport(ctx, binding, "fabric-relay", &hitMu, &bulkHits, &overlayText)
	}()

	// 8. Server Relay (HTTP / HTTPS control-plane endpoint)
	wg.Add(1)
	go func() {
		defer wg.Done()
		srvStatus = clipboard.TransportStatus{
			Name:     "server-relay",
			Kind:     "server-relay",
			Label:    cr.TransportLabel("server-relay"),
			Priority: cr.TransportBasePriority("server-relay"),
			State:    "standby",
			Endpoint: primaryEndpoint,
		}
		if primaryEndpoint == "" {
			srvStatus.Available = false
			srvStatus.State = "unavailable"
			srvStatus.Detail = "未选择目标 Server"
			return
		}
		if isLoopbackForwardedEndpoint(primaryEndpoint) {
			srvStatus.Available = primaryHealthy
			srvStatus.State = "standby"
			if primaryHealthy {
				srvStatus.RTTMs = maxInt64(1, primaryRTTMs)
				srvStatus.Detail = "HTTP E2EE 同步兜底通道（经当前隧道承载）"
			} else {
				srvStatus.Detail = "等待同步通道连通"
			}
			return
		}
		srvStatus.Available = primaryHealthy
		if primaryHealthy {
			srvStatus.State = "ready"
			srvStatus.RTTMs = maxInt64(1, primaryRTTMs)
			srvStatus.Detail = "HTTPS/HTTP E2EE 服务端直连同步"
		} else {
			srvStatus.State = "unavailable"
			srvStatus.Detail = "目标 Server 暂不可达"
		}
	}()

	wg.Wait()

	if hasPeer {
		b.mu.Lock()
		b.reachableBulk[peerID] = bulkHits
		if textHit != nil {
			b.reachableText[peerID] = append([]textProbeHit{*textHit}, overlayText...)
		} else {
			b.reachableText[peerID] = overlayText
		}
		b.mu.Unlock()
	}

	return []clipboard.TransportStatus{
		lanStatus,
		quicStatus,
		tsStatus,
		wgStatus,
		rdvStatus,
		sshStatus,
		relStatus,
		srvStatus,
	}
}

func (b *clipboardFabricBridge) SendBulkViaFabric(ctx context.Context, binding cr.FabricPeerBinding, itemID string, preferred string, onProgress func(bytesDone, totalBytes int64, chunksDone, chunksTotal int, transport string)) (cr.BulkDeliveryResult, error) {
	if b.fabric == nil || b.fabric.p2p == nil || !binding.Paired || binding.PeerNodeID == "" {
		return cr.BulkDeliveryResult{}, errNoReachableFabricPath
	}
	// Respect explicit non-Fabric preference when operator pins ssh-tunnel or server-relay.
	if preferred != "" && preferred != "auto" && preferred != "lan-direct" && preferred != "quic-p2p" && preferred != "wireguard" && preferred != "rendezvous" && preferred != "fabric-relay" {
		return cr.BulkDeliveryResult{}, errNoReachableFabricPath
	}
	peerID := n.NodeID(binding.PeerNodeID)
	b.mu.RLock()
	hits := append([]bulkProbeHit(nil), b.reachableBulk[peerID]...)
	b.mu.RUnlock()

	now := time.Now()
	fresh := make([]bulkProbeHit, 0, len(hits))
	for _, h := range hits {
		if now.Sub(h.checkedAt) <= 90*time.Second {
			fresh = append(fresh, h)
		}
	}
	if len(fresh) == 0 {
		return cr.BulkDeliveryResult{}, errNoReachableFabricPath
	}

	selectedVersions := make([]n.PathVersion, 0, 2)
	selectedKinds := make([]string, 0, 2)

	// Pick one verified path. Distinct protocols alone do not prove independent capacity.
	for _, h := range fresh {
		if preferred != "" && preferred != clipboard.DefaultPreferredTransport && h.kind != preferred {
			continue
		}
		selectedVersions = append(selectedVersions, h.version)
		selectedKinds = append(selectedKinds, h.kind)
		break
	}
	if len(selectedVersions) == 0 {
		return cr.BulkDeliveryResult{}, errNoReachableFabricPath
	}

	candidates := make([]n.Candidate, len(selectedVersions))
	for i, v := range selectedVersions {
		candidates[i] = v.Candidate
	}
	dialer, pool, err := b.coordinatedBulkDialer(ctx, binding, candidates, primaryTransportKind(selectedKinds))
	if err != nil {
		return cr.BulkDeliveryResult{}, err
	}
	defer pool.Close()

	epoch, err := dialer.PinnedVersionsEpoch(ctx, selectedVersions, 0)
	if err != nil {
		return cr.BulkDeliveryResult{}, err
	}
	item, err := b.clipboard.Get(ctx, itemID)
	if err != nil {
		return cr.BulkDeliveryResult{}, err
	}
	if item.ByteSize <= 0 || item.ByteSize > int64(b.fabric.p2p.bulkMaxBytes) {
		return cr.BulkDeliveryResult{}, errNoReachableFabricPath
	}

	schedule := cr.BulkScheduleFixed
	if len(selectedVersions) == 2 {
		if cr.ValidateWeightedBulkPaths(candidates) == nil {
			schedule = cr.BulkScheduleWeighted
		} else {
			schedule = cr.BulkScheduleAdaptive
		}
	}
	primaryKind := selectedKinds[0]
	if len(selectedKinds) == 2 {
		primaryKind = selectedKinds[0] + "+" + selectedKinds[1]
	}

	started := time.Now()
	res, err := cr.SendFabricBulkVersioned(
		ctx,
		b.clipboard,
		dialer,
		&b.fabric.p2p.bulkGate,
		itemID,
		b.fabric.p2p.bulkRoot,
		b.fabric.p2p.bulkMaxBytes,
		b.fabric.p2p.bulkMinFree,
		selectedVersions,
		schedule,
		epoch,
		item.SHA256,
		func(p cr.BulkProgress) {
			if onProgress != nil {
				onProgress(int64(p.ConfirmedBytes), int64(p.TotalBytes), p.ConfirmedChunks, p.TotalChunks, selectedKinds[0])
			}
		},
	)
	pool.Finish(err == nil && ctx.Err() == nil)
	if err != nil {
		return cr.BulkDeliveryResult{}, err
	}
	dur := time.Since(started)
	return cr.BulkDeliveryResult{
		Transport:  primaryKind,
		Endpoint:   selectedVersions[0].Candidate.Endpoint,
		Lanes:      len(selectedVersions),
		Bytes:      int64(res.Bytes),
		DurationMs: maxInt64(1, dur.Milliseconds()),
	}, nil
}

func (b *clipboardFabricBridge) SendTextViaFabric(ctx context.Context, binding cr.FabricPeerBinding, itemID string, preferred string) (string, string, int64, error) {
	if b.fabric == nil || b.fabric.p2p == nil || !binding.Paired || binding.PeerNodeID == "" {
		return "", "", 0, errNoReachableFabricPath
	}
	if preferred != "" && preferred != "auto" && preferred != "lan-direct" && preferred != "quic-p2p" && preferred != "wireguard" && preferred != "rendezvous" && preferred != "fabric-relay" {
		return "", "", 0, errNoReachableFabricPath
	}
	peerID := n.NodeID(binding.PeerNodeID)
	b.mu.RLock()
	hits := append([]textProbeHit(nil), b.reachableText[peerID]...)
	b.mu.RUnlock()
	var hit textProbeHit
	for _, candidate := range hits {
		if time.Since(candidate.checkedAt) <= 90*time.Second && (preferred == "" || preferred == "auto" || candidate.kind == preferred) {
			hit = candidate
			break
		}
	}
	if hit.kind == "" {
		return "", "", 0, errNoReachableFabricPath
	}
	dialer, err := nf.NewDialer(b.fabric.manager, b.fabric.registry, map[string]nf.Transport{
		"quic":          nf.QUICTransport{Manager: b.fabric.manager},
		"tcp":           networktransport.TCP{},
		"tcp-wireguard": clipboardOverlayTCP{fabric: b.fabric},
		"relay":         clipboardCoordinatedTransport{bridge: b, binding: binding, kind: "fabric-relay"},
		"rendezvous":    clipboardCoordinatedTransport{bridge: b, binding: binding, kind: "rendezvous"},
	})
	if err != nil {
		return "", "", 0, err
	}
	started := time.Now()
	req := n.Request{
		Source:       b.fabric.manager.NodeID(),
		Target:       peerID,
		Path:         hit.version.Candidate.ID,
		Service:      cr.FabricTextService,
		AllowedModes: map[n.Mode]bool{hit.version.Candidate.Mode: true},
	}
	if err := cr.SendFabricTextVersioned(ctx, b.clipboard, dialer, req, itemID, hit.version); err != nil {
		return "", "", 0, err
	}
	return hit.kind, hit.endpoint, maxInt64(1, time.Since(started).Milliseconds()), nil
}

func (b *clipboardFabricBridge) lookupPathVersion(id n.PathID) (n.PathVersion, bool) {
	if b.fabric == nil || b.fabric.registry == nil {
		return n.PathVersion{}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	version, err := b.fabric.registry.Version(ctx, id)
	return version, err == nil
}

func (b *clipboardFabricBridge) detectTailscale(ctx context.Context) (state, ip, detail string) {
	b.mu.Lock()
	if b.tsCacheState != "" {
		s, i, d := b.tsCacheState, b.tsCacheIP, b.tsCacheDetail
		stale := time.Since(b.tsCacheAt) >= 60*time.Second
		if stale && !b.tsRefreshing {
			b.tsRefreshing = true
			go func() {
				bgCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				b.probeTailscaleNow(bgCtx)
			}()
		}
		b.mu.Unlock()
		return s, i, d
	}
	b.mu.Unlock()
	return b.probeTailscaleNow(ctx)
}

func (b *clipboardFabricBridge) probeTailscaleNow(ctx context.Context) (state, ip, detail string) {
	defer func() {
		b.mu.Lock()
		b.tsRefreshing = false
		b.mu.Unlock()
	}()

	bin, err := exec.LookPath("tailscale")
	if err != nil && runtime.GOOS == "darwin" {
		for _, cand := range []string{"/opt/homebrew/bin/tailscale", "/usr/local/bin/tailscale", "/Applications/Tailscale.app/Contents/MacOS/Tailscale"} {
			if st, statErr := os.Stat(cand); statErr == nil && !st.IsDir() {
				bin = cand
				err = nil
				break
			}
		}
	}
	if err != nil && runtime.GOOS == "windows" {
		cand := `C:\Program Files\Tailscale\tailscale.exe`
		if st, statErr := os.Stat(cand); statErr == nil && !st.IsDir() {
			bin = cand
			err = nil
		}
	}
	if err != nil || bin == "" {
		return b.cacheTailscale("unavailable", "", "未安装 Tailscale")
	}

	// Check AIH-managed userspace tailscaled socket first, then system default socket.
	var argSets [][]string
	if b.aiHomeDir != "" {
		sock := filepath.Join(b.aiHomeDir, "run", "tailscale", "tailscaled.sock")
		if _, sockErr := os.Stat(sock); sockErr == nil {
			argSets = append(argSets, []string{"--socket", sock, "status", "--json"})
		}
	}
	argSets = append(argSets, []string{"status", "--json"})

	var lastDetail string
	for _, args := range argSets {
		cmdCtx, cancel := context.WithTimeout(ctx, 450*time.Millisecond)
		out, runErr := exec.CommandContext(cmdCtx, bin, args...).Output()
		cancel()
		if runErr != nil && len(out) == 0 {
			continue
		}
		var parsed struct {
			BackendState string `json:"BackendState"`
			AuthURL      string `json:"AuthURL"`
			Self         struct {
				TailscaleIPs []string `json:"TailscaleIPs"`
				HostName     string   `json:"HostName"`
			} `json:"Self"`
		}
		if json.Unmarshal(out, &parsed) != nil {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(parsed.BackendState)) {
		case "running":
			tsIP := ""
			for _, candidate := range parsed.Self.TailscaleIPs {
				if addr, parseErr := netip.ParseAddr(strings.TrimSpace(candidate)); parseErr == nil && addr.Is4() {
					tsIP = addr.String()
					break
				}
			}
			if tsIP == "" && len(parsed.Self.TailscaleIPs) > 0 {
				tsIP = parsed.Self.TailscaleIPs[0]
			}
			return b.cacheTailscale("running", tsIP, "Tailscale 已在线")
		case "needslogin", "stopped":
			lastDetail = "Tailscale 未登录"
		}
	}
	if lastDetail != "" {
		return b.cacheTailscale("logged_out", "", lastDetail)
	}
	return b.cacheTailscale("unavailable", "", "Tailscale 服务未运行")
}

func (b *clipboardFabricBridge) cacheTailscale(state, ip, detail string) (string, string, string) {
	b.mu.Lock()
	b.tsCacheAt = time.Now()
	b.tsCacheState = state
	b.tsCacheIP = ip
	b.tsCacheDetail = detail
	b.mu.Unlock()
	return state, ip, detail
}

func (b *clipboardFabricBridge) detectWireGuard(ctx context.Context) (bin, iface, ip string) {
	b.mu.Lock()
	if !b.wgCacheAt.IsZero() {
		bn, ifc, i := b.wgCacheBin, b.wgCacheIface, b.wgCacheIP
		stale := time.Since(b.wgCacheAt) >= 60*time.Second
		if stale && !b.wgRefreshing {
			b.wgRefreshing = true
			go func() {
				bgCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				b.probeWireGuardNow(bgCtx)
			}()
		}
		b.mu.Unlock()
		return bn, ifc, i
	}
	b.mu.Unlock()
	return b.probeWireGuardNow(ctx)
}

func (b *clipboardFabricBridge) probeWireGuardNow(ctx context.Context) (bin, iface, ip string) {
	defer func() {
		b.mu.Lock()
		b.wgRefreshing = false
		b.mu.Unlock()
	}()

	foundBin := ""
	for _, name := range []string{"wg", "wireguard-go"} {
		if p, err := exec.LookPath(name); err == nil && p != "" {
			foundBin = p
			break
		}
	}
	if foundBin == "" && runtime.GOOS == "darwin" {
		for _, cand := range []string{"/opt/homebrew/bin/wg", "/usr/local/bin/wg"} {
			if st, statErr := os.Stat(cand); statErr == nil && !st.IsDir() {
				foundBin = cand
				break
			}
		}
	}
	if foundBin == "" && runtime.GOOS == "windows" {
		cand := `C:\Program Files\WireGuard\wg.exe`
		if st, statErr := os.Stat(cand); statErr == nil && !st.IsDir() {
			foundBin = cand
		}
	}
	activeIface := ""
	activeIP := ""
	lowerBin := strings.ToLower(foundBin)
	if foundBin != "" && (strings.HasSuffix(lowerBin, "wg") || strings.HasSuffix(lowerBin, "wg.exe")) {
		cmdCtx, cancel := context.WithTimeout(ctx, 450*time.Millisecond)
		out, err := exec.CommandContext(cmdCtx, foundBin, "show", "interfaces").Output()
		cancel()
		if err == nil {
			fields := strings.Fields(string(out))
			if len(fields) > 0 {
				activeIface = fields[0]
				if ifc, ifErr := net.InterfaceByName(activeIface); ifErr == nil {
					if addrs, addrErr := ifc.Addrs(); addrErr == nil {
						for _, a := range addrs {
							if ipNet, ok := a.(*net.IPNet); ok && ipNet.IP != nil {
								if v4 := ipNet.IP.To4(); v4 != nil {
									activeIP = v4.String()
									break
								}
							}
						}
					}
				}
			}
		}
	}
	b.mu.Lock()
	b.wgCacheAt = time.Now()
	b.wgCacheBin = foundBin
	b.wgCacheIface = activeIface
	b.wgCacheIP = activeIP
	b.mu.Unlock()
	return foundBin, activeIface, activeIP
}

func (b *clipboardFabricBridge) detectSTUN(ctx context.Context) (publicIPv4 string, portPreserving bool) {
	b.mu.Lock()
	if !b.stunCacheAt.IsZero() {
		ip, preserve := b.stunPublicIPv4, b.stunPortPreserve
		ttl := 60 * time.Second
		if ip == "" {
			ttl = 10 * time.Second
		}
		stale := time.Since(b.stunCacheAt) >= ttl
		if stale && !b.stunRefreshing {
			b.stunRefreshing = true
			go func() {
				bgCtx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
				defer cancel()
				b.probeSTUNNow(bgCtx)
			}()
		}
		b.mu.Unlock()
		return ip, preserve
	}
	b.mu.Unlock()
	return b.probeSTUNNow(ctx)
}

func (b *clipboardFabricBridge) probeSTUNNow(ctx context.Context) (publicIPv4 string, portPreserving bool) {
	defer func() {
		b.mu.Lock()
		b.stunRefreshing = false
		b.mu.Unlock()
	}()
	localIP := netip.Addr{}
	if b.fabric != nil && b.fabric.p2p != nil && b.fabric.p2p.local.Is4() && !b.fabric.p2p.local.IsLoopback() {
		localIP = b.fabric.p2p.local
	}
	if !localIP.IsValid() {
		if out, err := nf.SelectPhysicalOutbound(); err == nil && out.IPv4 != nil {
			localIP = out.IPv4.IP
		}
	}
	if !localIP.IsValid() {
		return b.keepOrCacheSTUNFailure()
	}
	conn, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(localIP, 0)))
	if err != nil {
		return b.keepOrCacheSTUNFailure()
	}
	defer func() { _ = conn.Close() }()
	localPort := 0
	if ua, ok := conn.LocalAddr().(*net.UDPAddr); ok {
		localPort = ua.Port
	}
	// Fast numeric/domestic STUN endpoints first so Fake-IP TUN DNS never breaks STUN.
	candidates := []netip.AddrPort{
		netip.MustParseAddrPort("111.206.174.3:3478"),
		netip.MustParseAddrPort("203.205.239.242:3478"),
		netip.MustParseAddrPort("74.125.250.129:19302"),
	}
	for _, srv := range candidates {
		probeCtx, cancel := context.WithTimeout(ctx, 1800*time.Millisecond)
		res, stunErr := nf.STUNBindOnConn(probeCtx, conn, srv)
		cancel()
		if stunErr == nil && res.MappedAddr.IsValid() && res.MappedAddr.Addr().Is4() {
			pub := res.MappedAddr.Addr().String()
			preserve := localPort > 0 && int(res.MappedAddr.Port()) == localPort
			b.cacheSTUN(pub, preserve)
			return pub, preserve
		}
	}
	return b.keepOrCacheSTUNFailure()
}

func (b *clipboardFabricBridge) keepOrCacheSTUNFailure() (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stunPublicIPv4 != "" && time.Since(b.stunCacheAt) < 10*time.Minute {
		// Preserve last-known-good STUN mapping during transient link congestion; retry on next TTL.
		b.stunCacheAt = time.Now()
		return b.stunPublicIPv4, b.stunPortPreserve
	}
	b.stunCacheAt = time.Now()
	b.stunPublicIPv4 = ""
	b.stunPortPreserve = false
	return "", false
}

func (b *clipboardFabricBridge) cacheSTUN(publicIPv4 string, portPreserving bool) {
	b.mu.Lock()
	b.stunCacheAt = time.Now()
	b.stunPublicIPv4 = publicIPv4
	b.stunPortPreserve = portPreserving
	b.mu.Unlock()
}

func (b *clipboardFabricBridge) sendUDPPunchHint(externalAddr string) {
	if b.fabric == nil || b.fabric.p2p == nil || b.fabric.p2p.quicSocket == nil {
		return
	}
	ap, err := netip.ParseAddrPort(strings.TrimSpace(externalAddr))
	if err != nil || !ap.IsValid() || ap.Port() == 0 || n.IsFakeIP(ap.Addr()) {
		return
	}
	target := net.UDPAddrFromAddrPort(ap)
	// Send 3 tiny NAT-pinhole keepalive datagrams asynchronously without blocking.
	go func() {
		pkt := []byte("AIHPUNCH")
		for i := 0; i < 3; i++ {
			_, _ = b.fabric.p2p.quicSocket.WriteToUDP(pkt, target)
			time.Sleep(35 * time.Millisecond)
		}
	}()
}

func quickTCPProbe(ctx context.Context, addr string) (int64, bool) {
	dialer := net.Dialer{Timeout: 1200 * time.Millisecond}
	started := time.Now()
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return 0, false
	}
	_ = conn.Close()
	return maxInt64(1, time.Since(started).Milliseconds()), true
}

func isLoopbackForwardedEndpoint(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return false
	}
	host := parsed.Hostname()
	port := parsed.Port()
	if port == "" || port == "9527" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}

func sanitizePathSegment(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "peer"
	}
	return b.String()
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

var _ cr.FabricBridge = (*clipboardFabricBridge)(nil)
