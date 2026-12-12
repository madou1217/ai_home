package aihserver

import (
	"context"
	"io"
	"net"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
	n "github.com/madou1217/ai_home/core/network"
	cr "github.com/madou1217/ai_home/internal/runtime/clipboardruntime"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
	"github.com/madou1217/ai_home/internal/runtime/proxytransport"
)

type fabricP2P struct {
	local               netip.Addr
	local6              netip.Addr
	quic6               *nf.QUICProbeListener
	clipboardQUIC6      *nf.QUICProbeListener
	bulkQUIC6           *nf.QUICProbeListener
	quicSocket          *net.UDPConn
	clipboardQUIC       *nf.QUICProbeListener
	bulkTCP             net.Listener
	bulkTCPSession      net.Listener
	bulkQUIC            *nf.QUICProbeListener
	bulk                *cr.BulkReceiver
	bulkSend            chan struct{}
	bulkCache           *nf.QUICBulkCache
	bulkJobs            map[string]*fabricBulkJob
	bulkGate            cr.BulkGate
	bulkRoot            string
	bulkMaxBytes        int
	bulkMinFree         int64
	bulkRelayEnabled    bool
	relayAdvertise      string
	rendezvousAdvertise string
	relay               net.Listener
	rendezvous          []*nf.RendezvousListener
	wg                  sync.WaitGroup
	mu                  sync.Mutex
	active              map[string]string
	slots               chan struct{}
	receivers           map[string]*fabricReceiver
}

func openFabricP2P(ctx context.Context, m *nf.Manager, o Options, trust func(context.Context, n.NodeID) (n.TrustRecord, error)) (result *fabricP2P, err error) {
	if !o.NetworkFabricP2PEnabled {
		if o.NetworkFabricRelayAdvertise != "" || o.NetworkFabricRendezvousAdvertise != "" || o.NetworkFabricP2PBindIP != "" || o.NetworkFabricP2PBindIPv6 != "" || o.NetworkFabricQUICListen != "" || o.NetworkFabricClipboardQUICListen != "" || o.NetworkFabricBulkTCPListen != "" || o.NetworkFabricBulkTCPSessionListen != "" || o.NetworkFabricBulkQUICListen != "" || o.NetworkFabricBulkMaxMiB != "" || o.NetworkFabricBulkMinFreeMiB != "" || o.NetworkFabricBulkRelayEnabled || o.NetworkFabricRelayListen != "" || o.NetworkFabricRendezvousListen != "" || o.NetworkFabricRendezvousListenIPv6 != "" {
			return nil, n.ErrPath
		}
		return nil, nil
	}
	maxBytes := cr.DefaultBulkMaxBytes
	if o.NetworkFabricBulkMaxMiB != "" {
		v, e := strconv.Atoi(o.NetworkFabricBulkMaxMiB)
		if e != nil || v < 32 || v > cr.MaxBulkBytes/(1<<20) || o.NetworkFabricClipboardListen == "" {
			return nil, n.ErrPath
		}
		maxBytes = v << 20
	}
	minFree := cr.DefaultBulkMinFreeBytes
	if o.NetworkFabricBulkMinFreeMiB != "" {
		v, e := strconv.ParseInt(o.NetworkFabricBulkMinFreeMiB, 10, 64)
		if e != nil || v < 64 || v > 1048576 || o.NetworkFabricClipboardListen == "" {
			return nil, n.ErrPath
		}
		minFree = v << 20
	}
	local := netip.MustParseAddr("127.0.0.1")
	var autoOutbound *nf.PhysicalOutbound
	resolveAuto := func() (nf.PhysicalOutbound, error) {
		if autoOutbound != nil {
			return *autoOutbound, nil
		}
		out, e := nf.SelectPhysicalOutbound()
		if e != nil {
			return nf.PhysicalOutbound{}, e
		}
		autoOutbound = &out
		return out, nil
	}
	if o.NetworkFabricP2PBindIP != "" {
		if strings.EqualFold(strings.TrimSpace(o.NetworkFabricP2PBindIP), "auto") {
			out, e := resolveAuto()
			if e != nil || out.IPv4 == nil {
				return nil, n.ErrPath
			}
			local = out.IPv4.IP
		} else {
			local, err = netip.ParseAddr(o.NetworkFabricP2PBindIP)
		}
	}
	if err != nil || !local.Is4() || (!local.IsGlobalUnicast() && !local.IsLoopback()) || local.IsLinkLocalUnicast() || n.IsFakeIP(local) {
		return nil, n.ErrPath
	}
	local6 := netip.Addr{}
	if o.NetworkFabricP2PBindIPv6 != "" {
		if strings.EqualFold(strings.TrimSpace(o.NetworkFabricP2PBindIPv6), "auto") {
			if out, e := resolveAuto(); e == nil && out.IPv6 != nil {
				local6 = out.IPv6.IP
			}
		} else {
			local6, err = netip.ParseAddr(o.NetworkFabricP2PBindIPv6)
			if err != nil || !local6.Is6() || local6.Is4In6() || (!local6.IsGlobalUnicast() && !local6.IsLoopback()) || local6.IsLinkLocalUnicast() || local6.Zone() != "" || n.IsFakeIP(local6) {
				return nil, n.ErrPath
			}
		}
		if local6.IsValid() {
			if !local6.Is6() || local6.Is4In6() || (!local6.IsGlobalUnicast() && !local6.IsLoopback()) || local6.IsLinkLocalUnicast() || local6.Zone() != "" || n.IsFakeIP(local6) {
				return nil, n.ErrPath
			}
			check6, e := net.ListenUDP("udp6", net.UDPAddrFromAddrPort(netip.AddrPortFrom(local6, 0)))
			if e != nil {
				return nil, e
			}
			check6.Close()
		}
	}
	// Each selected address must actually belong to this host, including sender-only mode.
	check, e := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(local, 0)))
	if e != nil {
		return nil, e
	}
	check.Close()
	p := &fabricP2P{local: local, local6: local6, rendezvous: make([]*nf.RendezvousListener, 0, 2), active: make(map[string]string), slots: make(chan struct{}, 4), receivers: make(map[string]*fabricReceiver), bulkSend: make(chan struct{}, 1), bulkJobs: make(map[string]*fabricBulkJob), bulkRoot: filepath.Join(o.AIHomeDir, "network-fabric"), bulkMaxBytes: maxBytes, bulkMinFree: minFree, bulkRelayEnabled: o.NetworkFabricBulkRelayEnabled}
	defer func() {
		if result == nil {
			p.close()
		}
	}()
	parse := func(s string) (netip.AddrPort, error) {
		a, e := netip.ParseAddrPort(s)
		if e != nil || a.Addr().Is4In6() || n.IsFakeIP(a.Addr()) || a.Addr().Zone() != "" || a.Addr().IsLinkLocalUnicast() {
			return netip.AddrPort{}, n.ErrPath
		}
		if a.Addr() != local && !(local6.IsValid() && a.Addr() == local6) {
			return netip.AddrPort{}, n.ErrPath
		}
		return a, nil
	}
	tcpNetworkFor := func(a netip.AddrPort) string {
		if a.Addr().Is6() {
			return "tcp6"
		}
		return "tcp4"
	}
	udpNetworkFor := func(a netip.AddrPort) string {
		if a.Addr().Is6() {
			return "udp6"
		}
		return "udp4"
	}
	if o.NetworkFabricQUICListen != "" {
		a, e := parse(o.NetworkFabricQUICListen)
		if e != nil {
			return nil, e
		}
		p.quicSocket, e = net.ListenUDP(udpNetworkFor(a), net.UDPAddrFromAddrPort(a))
		if e != nil {
			return nil, e
		}
	}
	if o.NetworkFabricClipboardQUICListen != "" {
		if o.NetworkFabricClipboardListen == "" {
			return nil, n.ErrService
		}
		a, e := parse(o.NetworkFabricClipboardQUICListen)
		if e != nil {
			return nil, e
		}
		p.clipboardQUIC, e = m.ListenQUICService(ctx, a, cr.FabricTextService)
		if e != nil {
			return nil, e
		}
	}
	if o.NetworkFabricBulkTCPListen != "" || o.NetworkFabricBulkTCPSessionListen != "" || o.NetworkFabricBulkQUICListen != "" || o.NetworkFabricBulkRelayEnabled {
		p.bulk, err = cr.OpenBulkReceiver(ctx, filepath.Join(o.AIHomeDir, "network-fabric"), p.bulkMaxBytes, p.bulkMinFree, trust)
		if err != nil {
			return nil, err
		}

		if o.NetworkFabricClipboardListen == "" {
			return nil, n.ErrService
		}
	}
	if o.NetworkFabricBulkTCPListen != "" {
		a, e := parse(o.NetworkFabricBulkTCPListen)
		if e != nil {
			return nil, e
		}
		p.bulkTCP, e = net.Listen(tcpNetworkFor(a), a.String())
		if e != nil {
			return nil, e
		}
	}
	if o.NetworkFabricBulkTCPSessionListen != "" {
		a, e := parse(o.NetworkFabricBulkTCPSessionListen)
		if e != nil {
			return nil, e
		}
		p.bulkTCPSession, e = net.Listen(tcpNetworkFor(a), a.String())
		if e != nil {
			return nil, e
		}
	}
	if o.NetworkFabricBulkQUICListen != "" {
		a, e := parse(o.NetworkFabricBulkQUICListen)
		if e != nil {
			return nil, e
		}
		p.bulkQUIC, e = m.ListenQUICService(ctx, a, cr.FabricBulkService)
		if e != nil {
			return nil, e
		}
	}
	if local6.IsValid() && !local6.IsPrivate() {
		addr6 := netip.AddrPortFrom(local6, 0)
		if p.quicSocket != nil {
			p.quic6, err = m.ListenQUICProbe(ctx, addr6)
			if err != nil {
				return nil, err
			}
		}
		if p.clipboardQUIC != nil {
			p.clipboardQUIC6, err = m.ListenQUICService(ctx, addr6, cr.FabricTextService)
			if err != nil {
				return nil, err
			}
		}
		if p.bulkQUIC != nil {
			p.bulkQUIC6, err = m.ListenQUICService(ctx, addr6, cr.FabricBulkService)
			if err != nil {
				return nil, err
			}
		}
	}
	if o.NetworkFabricRelayListen != "" {
		a, e := parse(o.NetworkFabricRelayListen)
		if e != nil {
			return nil, e
		}
		p.relay, e = net.Listen(tcpNetworkFor(a), a.String())
		if e != nil {
			return nil, e
		}
	}
	if o.NetworkFabricRendezvousListen != "" {
		a, e := parse(o.NetworkFabricRendezvousListen)
		if e != nil {
			return nil, e
		}
		l, e := nf.OpenRendezvous(a)
		if e != nil {
			return nil, e
		}
		p.rendezvous = append(p.rendezvous, l)
	}
	if o.NetworkFabricRendezvousListenIPv6 != "" {
		if !local6.IsValid() {
			return nil, n.ErrPath
		}
		a, e := netip.ParseAddrPort(o.NetworkFabricRendezvousListenIPv6)
		if e != nil || a.Addr() != local6 {
			return nil, n.ErrPath
		}
		l, e := nf.OpenRendezvous(a)
		if e != nil {
			return nil, e
		}
		p.rendezvous = append(p.rendezvous, l)
	}
	p.relayAdvertise, err = fabricAdvertisedEndpoint(o.NetworkFabricRelayAdvertise, p.relay != nil)
	if err != nil {
		return nil, err
	}
	hasAdvertisedFamily := false
	if advertised, parseErr := netip.ParseAddrPort(strings.TrimSpace(o.NetworkFabricRendezvousAdvertise)); parseErr == nil {
		for _, listener := range p.rendezvous {
			if local, parseErr := netip.ParseAddrPort(listener.Addr().String()); parseErr == nil && local.Addr().Is4() == advertised.Addr().Is4() {
				hasAdvertisedFamily = true
			}
		}
	}
	p.rendezvousAdvertise, err = fabricAdvertisedEndpoint(o.NetworkFabricRendezvousAdvertise, hasAdvertisedFamily)
	if err != nil {
		return nil, err
	}
	return p, nil
}
func (p *fabricP2P) start(ctx context.Context, m *nf.Manager, s *clipboard.Service, proxyBorrow proxytransport.ProxyBorrowBackend) {
	if p.bulkCache != nil {
		p.wg.Add(1)
		go func() { defer p.wg.Done(); p.bulkCache.Run(ctx) }()
	}
	if p.bulk != nil {
		p.wg.Add(1)
		go func() { defer p.wg.Done(); p.bulk.RunCleanup(ctx) }()
	}
	launch := func(name, addr string, serve func() error) {
		p.mu.Lock()
		p.active[name] = addr
		p.mu.Unlock()
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			defer func() { p.mu.Lock(); delete(p.active, name); p.mu.Unlock() }()
			_ = serve()
		}()
	}
	if p.quicSocket != nil {
		launch("quic", p.quicSocket.LocalAddr().String(), func() error {
			svc, err := nf.NewServiceListener(m)
			if err != nil {
				return err
			}
			defer svc.Close()
			_ = svc.HandleService(nf.ProbeService, func(_ context.Context, ch *nf.Channel) error {
				if err := ch.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
					return err
				}
				var challenge [32]byte
				if _, err := io.ReadFull(ch, challenge[:]); err != nil {
					return err
				}
				_, err := ch.Write(challenge[:])
				return err
			})
			if proxyBorrow != nil {
				_ = svc.HandleService(n.ServiceProxyBorrow, func(ctx context.Context, ch *nf.Channel) error {
					return proxytransport.ServeProxyBorrow(ctx, ch, proxyBorrow)
				})
			}
			return svc.ServeQUIC(ctx, p.quicSocket)
		})
	}
	if p.quic6 != nil {
		launch("quic-ipv6", p.quic6.Addr().String(), func() error { return m.ServeQUICProbe(ctx, p.quic6) })
	}
	if p.clipboardQUIC6 != nil {
		launch("clipboard-quic-ipv6", p.clipboardQUIC6.Addr().String(), func() error {
			return m.ServeQUICService(ctx, p.clipboardQUIC6, func(ctx context.Context, ch *nf.Channel) error { return cr.ReceiveFabricText(ctx, s, ch) })
		})
	}
	if p.bulkQUIC6 != nil {
		launch("clipboard-bulk-quic-ipv6", p.bulkQUIC6.Addr().String(), func() error {
			return m.ServeQUICService(ctx, p.bulkQUIC6, func(ctx context.Context, ch *nf.Channel) error { return p.bulk.Receive(ctx, s, ch) })
		})
	}
	if p.clipboardQUIC != nil {
		launch("clipboard-quic", p.clipboardQUIC.Addr().String(), func() error {
			return m.ServeQUICService(ctx, p.clipboardQUIC, func(ctx context.Context, ch *nf.Channel) error { return cr.ReceiveFabricText(ctx, s, ch) })
		})
	}
	if p.bulkTCP != nil {
		launch("clipboard-bulk-tcp", p.bulkTCP.Addr().String(), func() error { return cr.ServeBulkTCP(ctx, p.bulkTCP, m, s, p.bulk) })
	}
	if p.bulkTCPSession != nil {
		launch("clipboard-bulk-tcp-session", p.bulkTCPSession.Addr().String(), func() error { return cr.ServeBulkTCPSession(ctx, p.bulkTCPSession, m, s, p.bulk) })
	}
	if p.bulkQUIC != nil {
		launch("clipboard-bulk-quic", p.bulkQUIC.Addr().String(), func() error {
			return m.ServeQUICService(ctx, p.bulkQUIC, func(ctx context.Context, ch *nf.Channel) error { return p.bulk.Receive(ctx, s, ch) })
		})
	}
	if p.relay != nil {
		launch("relay", p.relay.Addr().String(), func() error { return m.ServeRelay(ctx, p.relay) })
	}
	for _, listener := range p.rendezvous {
		addr := listener.Addr().String()
		name := "rendezvous-ipv4"
		if ap, err := netip.ParseAddrPort(addr); err == nil && ap.Addr().Is6() {
			name = "rendezvous-ipv6"
		}
		launch(name, addr, func() error { return m.ServeRendezvous(ctx, listener) })
	}
}
func (p *fabricP2P) close() {
	if p.quic6 != nil {
		p.quic6.Close()
	}
	if p.clipboardQUIC6 != nil {
		p.clipboardQUIC6.Close()
	}
	if p.bulkQUIC6 != nil {
		p.bulkQUIC6.Close()
	}
	if p.bulkCache != nil {
		p.bulkCache.Close()
	}
	if p.bulkTCPSession != nil {
		p.bulkTCPSession.Close()
	}
	if p.bulkTCP != nil {
		p.bulkTCP.Close()
	}
	if p.bulkQUIC != nil {
		p.bulkQUIC.Close()
	}
	if p.clipboardQUIC != nil {
		p.clipboardQUIC.Close()
	}
	p.mu.Lock()
	for _, r := range p.receivers {
		r.cancel()
	}
	p.mu.Unlock()
	if p.quicSocket != nil {
		p.quicSocket.Close()
	}
	if p.relay != nil {
		p.relay.Close()
	}
	for _, listener := range p.rendezvous {
		_ = listener.Close()
	}
	p.wg.Wait()
	if p.bulk != nil {
		_ = p.bulk.Close()
	}
}

// A fresh listener snapshot without probing unrelated transfer or receiver state.
func (p *fabricP2P) advertisedListeners() map[string]string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.advertisedListenersLocked()
}

func (p *fabricP2P) advertisedListenersLocked() map[string]string {
	listeners := make(map[string]string, len(p.active))
	for k, v := range p.active {
		listeners[k] = v
	}
	// Listening addresses stay local; advertised addresses describe the operator's
	// explicit public NAT mapping. Reachability still requires a peer probe.
	if _, ready := listeners["relay"]; ready && p.relayAdvertise != "" {
		listeners["relay"] = p.relayAdvertise
	}
	if p.rendezvousAdvertise != "" {
		address, _ := netip.ParseAddrPort(p.rendezvousAdvertise)
		name := "rendezvous-ipv4"
		if address.Addr().Is6() {
			name = "rendezvous-ipv6"
		}
		if _, ready := listeners[name]; ready {
			listeners[name] = p.rendezvousAdvertise
		}
	}
	return listeners
}

func (f *fabricRuntime) p2pSnapshot() map[string]any {
	result := map[string]any{"enabled": false, "listeners": map[string]string{}}
	if f.p2p == nil {
		return result
	}
	p := f.p2p
	p.mu.Lock()
	defer p.mu.Unlock()
	listeners := p.advertisedListenersLocked()
	localIPv6 := ""
	if p.local6.IsValid() {
		localIPv6 = p.local6.String()
	}
	return map[string]any{"enabled": true, "localIP": p.local.String(), "localIPv6": localIPv6, "listeners": listeners, "receivers": p.receiverStatesLocked(), "bulkMaxBytes": p.bulkMaxBytes, "bulkMinFreeBytes": p.bulkMinFree, "bulkRelayEnabled": p.bulkRelayEnabled, "bulkQUICCache": p.bulkCache.State()}
}
func (f *fabricRuntime) p2pTrust(ctx context.Context, id n.NodeID, service n.ServiceID) error {
	_, err := f.p2pTrustEpoch(ctx, id, service)
	return err
}

func (f *fabricRuntime) p2pTrustEpoch(ctx context.Context, id n.NodeID, service n.ServiceID) (uint64, error) {
	peer, e := f.store.Get(ctx, id)
	if e != nil || peer.State != n.Trusted {
		return 0, n.ErrTrust
	}
	if !peer.AllowedServices[service] {
		return 0, n.ErrService
	}
	return peer.Epoch, nil
}
func (f *fabricRuntime) p2pCandidate(ctx context.Context, id n.PathID, node n.NodeID, transport, endpoint string, service n.ServiceID) (n.Candidate, error) {
	var c n.Candidate
	if f.p2p == nil {
		return c, n.ErrService
	}
	if service == "" {
		service = nf.ProbeService
	}
	if service != nf.ProbeService && !(service == n.ServiceProxyBorrow && (transport == "quic" || transport == "relay")) {
		return c, n.ErrService
	}
	a, e := netip.ParseAddrPort(endpoint)
	if e != nil || a.Port() == 0 || a.Addr().Is4In6() || a.Addr().Zone() != "" || a.Addr().IsLinkLocalUnicast() {
		return c, n.ErrPath
	}
	if n.IsFakeIP(a.Addr()) {
		return c, n.ErrFakeIP
	}
	familyAllowed := a.Addr().Is4() || (a.Addr().Is6() && (transport != "rendezvous" || f.p2p.local6.IsValid()))
	if !familyAllowed || (!a.Addr().IsGlobalUnicast() && !a.Addr().IsLoopback()) {
		return c, n.ErrPath
	}
	if e = f.p2pTrust(ctx, node, service); e != nil {
		return c, e
	}
	c = n.Candidate{ID: id, Source: f.manager.NodeID(), Target: node, Service: service, Transport: transport, Endpoint: a.String()}
	switch transport {
	case "quic":
		c.Mode = n.QUICEndpoint
	case "relay":
		c.Mode = n.PeerRelay
	case "rendezvous":
		c.Mode = n.QUICRendezvous
	default:
		return c, n.ErrPathMode
	}
	return c, c.Validate()
}
func (f *fabricRuntime) p2pDialer(ctx context.Context, coordinator n.NodeID, needsRelay, needsRendezvous bool) (*nf.Dialer, error) {
	if f.p2p == nil {
		return nil, n.ErrService
	}
	if needsRelay {
		if e := f.p2pTrust(ctx, coordinator, nf.RelayService); e != nil {
			return nil, e
		}
	}
	if needsRendezvous {
		if e := f.p2pTrust(ctx, coordinator, nf.RendezvousService); e != nil {
			return nil, e
		}
	}
	return nf.NewDialer(f.manager, f.registry, map[string]nf.Transport{
		"quic":       nf.QUICTransport{Manager: f.manager},
		"relay":      nf.RelayTransport{Manager: f.manager, Coordinator: coordinator},
		"rendezvous": nf.RendezvousTransport{Manager: f.manager, Coordinator: coordinator, LocalIP: f.p2p.local, LocalIPv6: f.p2p.local6},
	})
}
func (f *fabricRuntime) p2pProbe(ctx context.Context, id, alternate n.PathID, node, coordinator n.NodeID) (n.PathID, n.Mode, time.Duration, error) {
	if f.p2p == nil {
		return "", "", 0, n.ErrService
	}
	select {
	case f.p2p.slots <- struct{}{}:
		defer func() { <-f.p2p.slots }()
	default:
		return "", "", 0, nf.ErrCapacity
	}
	c, e := f.registry.Get(id)
	if e != nil {
		return "", "", 0, e
	}
	validated, e := f.p2pCandidate(ctx, id, node, c.Transport, c.Endpoint, nf.ProbeService)
	if e != nil || validated != c {
		return "", "", 0, n.ErrPath
	}
	if alternate != "" {
		v, e := f.registry.Get(alternate)
		if e != nil {
			return "", "", 0, e
		}
		validated, e := f.p2pCandidate(ctx, alternate, node, "relay", v.Endpoint, nf.ProbeService)
		if e != nil || validated != v {
			return "", "", 0, n.ErrPath
		}
	}
	if (c.Transport != "quic" || alternate != "") && (coordinator == node || coordinator == f.manager.NodeID()) {
		return "", "", 0, n.ErrIdentity
	}
	d, e := f.p2pDialer(ctx, coordinator, c.Transport == "relay" || alternate != "", c.Transport == "rendezvous")
	if e != nil {
		return "", "", 0, e
	}
	if alternate != "" {
		return d.ProbePreferred(ctx, node, id, alternate)
	}
	elapsed, e := d.ProbePath(ctx, n.Request{Source: c.Source, Target: node, Path: c.ID, Service: c.Service, AllowedModes: map[n.Mode]bool{c.Mode: true}})
	return c.ID, c.Mode, elapsed, e
}
func (f *fabricRuntime) p2pReceive(ctx context.Context, node, coordinator n.NodeID, transport, endpoint string) error {
	if f.p2p == nil {
		return n.ErrService
	}
	if coordinator == node || coordinator == f.manager.NodeID() {
		return n.ErrIdentity
	}
	a, e := netip.ParseAddrPort(endpoint)
	if e != nil {
		return n.ErrPath
	}
	a = netip.AddrPortFrom(a.Addr().Unmap(), a.Port())
	familyAllowed := a.Addr().Is4() || (a.Addr().Is6() && (transport != "rendezvous" || f.p2p.local6.IsValid()))
	if a.Port() == 0 || !familyAllowed || a.Addr().Zone() != "" || n.IsFakeIP(a.Addr()) || (!a.Addr().IsGlobalUnicast() && !a.Addr().IsLoopback()) || a.Addr().IsLinkLocalUnicast() {
		return n.ErrPath
	}
	if e = f.p2pTrust(ctx, node, nf.ProbeService); e != nil {
		return e
	}
	select {
	case f.p2p.slots <- struct{}{}:
		defer func() { <-f.p2p.slots }()
	default:
		return nf.ErrCapacity
	}
	switch transport {
	case "relay":
		return f.manager.ReceiveRelayProbe(ctx, coordinator, node, a.String())
	case "rendezvous":
		local := f.p2p.local
		if a.Addr().Is6() {
			local = f.p2p.local6
		}
		if !local.IsValid() {
			return n.ErrPath
		}
		return f.manager.ReceiveRendezvousProbe(ctx, coordinator, node, a.String(), local)
	default:
		return n.ErrPathMode
	}
}
