package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	n "github.com/madou1217/ai_home/core/network"
	nt "github.com/madou1217/ai_home/internal/adapters/networktransport"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

// The offline administrative CLI owns the installation lease exclusively.
// Stop probe-listen before changing its trust; no remote management API exists.
func runNetwork(ctx context.Context, args []string, r commandRuntime) (retErr error) {
	if len(args) > 0 && (args[0] == "p2p-coordinator" || args[0] == "p2p-probe") {
		return runNetworkP2P(ctx, args, r)
	}
	if len(args) > 0 && args[0] == "clipboard-e2ee" {
		return runNetworkClipboardE2EE(ctx, args[1:], r)
	}
	if len(args) == 2 && (args[0] == "identity" || args[0] == "peers" || args[0] == "paths") && isRootHelp(args[1]) {
		return runNetwork(ctx, []string{args[1]}, r)
	}
	if len(args) == 0 || isRootHelp(args[0]) {
		helpOut, helpDone := ofHelpOutput(r.stdout)
		defer helpDone()
		_, err := fmt.Fprintln(helpOut, `aih network — experimental Fabric administration (Darwin/Linux/Windows)
  clipboard-e2ee --help (explicit experimental E2EE foreground commands)
  identity [--json]
  peers [--json]
  paths [--json]
  pair-begin <base64-public-key>
  pair-confirm <node-id> <independently-verified-node-id> <epoch> <service>...
  revoke <node-id> <epoch>
  path-add <path-id> <node-id> <literal-ip:port> [--service <service-id>]
  path-add-overlay <path-id> <node-id> <literal-ip:port> <tailscale|wireguard|lan> [--service <service-id>]
  probe-overlay <path-id> <absolute-binary> <socket-or-interface> <peer-id-or-public-key>
  probe-lan <path-id> <interface> <source-ip>
  path-remove <path-id>
  probe-listen <literal-ip:port> [--allow-non-loopback]
  discover-scan <interface> <private-ip> <seconds>
  discover-serve <interface> <private-ip:port> --announce-node
  p2p-gather [--stun host:port] [--timeout seconds] [--interface name --local-ip IPv4]
  p2p-coordinator <loopback-ipv4:port> (TCP control only; maximum120s)
  p2p-probe <dial|accept> <coordinator-node> <peer-node> <loopback-coordinator-ip:port> <physical-interface> <source-ipv4> <stun-ipv4:port> [second-stun-ipv4:port] (public UDP only; one64KiB echo, maximum120s)
  rendezvous-serve <literal-ipv4-or-ipv6:port> [--allow-non-loopback]
  rendezvous-listen <coordinator-node> <source-node> <coordinator-ip:port> <local-ipv4-or-ipv6>
  path-add-rendezvous <path-id> <target-node> <coordinator-ipv4-or-ipv6:port> [--service <service-id>]
  probe-rendezvous <path-id> <coordinator-node> <local-ipv4-or-ipv6>
  quic-listen <literal-ip:port> [--allow-non-loopback]
  path-add-quic <path-id> <node-id> <literal-ip:port> [--service <service-id>]
  probe-quic <path-id>
  relay-serve <literal-ip:port> [--allow-non-loopback]
  relay-listen <coordinator-node> <source-node> <literal-ip:port>
  path-add-relay <path-id> <target-node> <literal-ip:port> [--service <service-id>]
  probe-relay <path-id> <coordinator-node>
  probe-dial <path-id>
  probe-any <node-id> <path-id> <path-id>...
  probe-happy-eyeballs <node-id> <path-id> <path-id>...
  probe-watch <node-id> <interval-seconds> <cycles> <path-id>...
Stop the foreground listener before editing trust. E2EE commands are separate explicit foreground roles.
Never copy an identity database to another device.`)
		return err
	}
	if args[0] == "p2p-gather" {
		var stunServers []string
		var interfaceName, localIP string
		var interfaceSet, localIPSet bool
		timeout := 6 * time.Second
		for i := 1; i < len(args); i++ {
			switch args[i] {
			case "--json":
				// p2p-gather always emits structured JSON; accept --json explicitly.
			case "--interface":
				if interfaceSet || i+1 >= len(args) {
					return errInvalidCommand
				}
				i++
				interfaceName, interfaceSet = args[i], true
			case "--local-ip":
				if localIPSet || i+1 >= len(args) {
					return errInvalidCommand
				}
				i++
				localIP, localIPSet = args[i], true
			case "--stun":
				if i+1 >= len(args) {
					return errInvalidCommand
				}
				i++
				for _, part := range strings.Split(args[i], ",") {
					if trimmed := strings.TrimSpace(part); trimmed != "" {
						stunServers = append(stunServers, trimmed)
					}
				}
			case "--timeout":
				if i+1 >= len(args) {
					return errInvalidCommand
				}
				i++
				sec, e := strconv.Atoi(args[i])
				if e != nil || sec < 1 || sec > 30 {
					return errInvalidCommand
				}
				timeout = time.Duration(sec) * time.Second
			default:
				return errInvalidCommand
			}
		}
		var localV4 *nf.PhysicalEndpoint
		if interfaceSet || localIPSet {
			if !interfaceSet || !localIPSet {
				return errInvalidCommand
			}
			var e error
			localV4, e = networkP2PGatherLocalV4(interfaceName, localIP)
			if e != nil {
				return e
			}
		}
		res, e := nf.GatherCandidates(ctx, nf.GatherOptions{
			LocalV4:     localV4,
			STUNServers: stunServers,
			Timeout:     timeout,
		})
		if e != nil {
			return e
		}
		enc := json.NewEncoder(r.stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	}
	if args[0] == "discover-scan" {
		if len(args) != 4 {
			return errInvalidCommand
		}
		src, e := netip.ParseAddr(args[2])
		if e != nil {
			return n.ErrPath
		}
		seconds, e := strconv.Atoi(args[3])
		if e != nil || seconds < 1 || seconds > 10 {
			return errInvalidCommand
		}
		candidates, e := nf.Discover(ctx, args[1], src, time.Duration(seconds)*time.Second)
		if e != nil {
			return e
		}
		return json.NewEncoder(r.stdout).Encode(map[string]any{"candidates": candidates, "trusted": false, "reachable": false})
	}
	jsonInventory := false
	if (args[0] == "identity" || args[0] == "peers" || args[0] == "paths") && len(args) == 2 && args[1] == "--json" {
		jsonInventory = true
		args = args[:1]
	}
	// Reject malformed commands before creating local identity.
	switch args[0] {
	case "identity", "peers", "paths":
		if len(args) != 1 {
			return errInvalidCommand
		}
	case "pair-begin", "path-remove", "probe-dial", "probe-quic":
		if len(args) != 2 {
			return errInvalidCommand
		}
	case "probe-watch":
		if len(args) < 5 || len(args) > 12 {
			return errInvalidCommand
		}
	case "probe-any", "probe-happy-eyeballs":
		if len(args) < 4 || len(args) > 10 {
			return errInvalidCommand
		}
	case "revoke":
		if len(args) != 3 {
			return errInvalidCommand
		}
	case "discover-serve":
		if len(args) != 4 || args[3] != "--announce-node" {
			return errInvalidCommand
		}
	case "probe-lan":
		if len(args) != 4 {
			return errInvalidCommand
		}
	case "probe-overlay", "rendezvous-listen":
		if len(args) != 5 {
			return errInvalidCommand
		}
	case "path-add-overlay":
		if len(args) != 5 && (len(args) != 7 || args[5] != "--service") {
			return errInvalidCommand
		}
	case "relay-listen", "probe-rendezvous":
		if len(args) != 4 {
			return errInvalidCommand
		}
	case "path-add-relay", "path-add-quic", "path-add-rendezvous", "path-add":
		if len(args) != 4 && (len(args) != 6 || args[4] != "--service") {
			return errInvalidCommand
		}
	case "pair-confirm":
		if len(args) < 5 {
			return errInvalidCommand
		}
	case "probe-relay":
		if len(args) != 3 {
			return errInvalidCommand
		}
	case "quic-listen", "relay-serve", "rendezvous-serve", "probe-listen":
		if len(args) != 2 && (len(args) != 3 || args[2] != "--allow-non-loopback") {
			return errInvalidCommand
		}
	default:
		return errInvalidCommand
	}
	home, err := resolveAIHomeDir(r)
	if err != nil {
		return err
	}
	store, err := openNetworkStore(ctx, filepath.Join(home, "network-fabric"), r)
	if err != nil {
		return err
	}
	m, err := nf.New(ctx, store)
	if err != nil {
		return errors.Join(err, store.AbortOpen())
	}
	if err = store.ActivateRuntimeWitness(ctx); err != nil {
		return errors.Join(err, m.Close(), store.AbortOpen())
	}
	defer func() {
		if e := m.Close(); e != nil {
			retErr = errors.Join(retErr, e)
			return
		}
		retErr = errors.Join(retErr, store.Close())
	}()
	out := json.NewEncoder(r.stdout)
	switch args[0] {
	case "identity":
		if !jsonInventory && renderNetworkIdentityHUD(r, m.NodeID(), base64.StdEncoding.EncodeToString(m.PublicKey())) {
			return nil
		}
		return out.Encode(map[string]any{"nodeId": m.NodeID(), "publicKey": base64.StdEncoding.EncodeToString(m.PublicKey())})
	case "peers":
		peers, err := store.ListPeers(ctx)
		if err != nil {
			return err
		}
		if !jsonInventory && renderNetworkPeersHUD(r, m.NodeID(), peers) {
			return nil
		}
		return out.Encode(map[string]any{"nodeId": m.NodeID(), "peers": peers})
	case "pair-begin":
		key, err := base64.StdEncoding.DecodeString(args[1])
		if err != nil || len(key) != ed25519.PublicKeySize {
			return n.ErrIdentity
		}
		id, err := m.BeginPair(ctx, ed25519.PublicKey(key))
		if err != nil {
			return err
		}
		return out.Encode(map[string]any{"nodeId": id, "state": "pending", "epoch": 1})
	case "pair-confirm":
		epoch, err := strconv.ParseUint(args[3], 10, 64)
		if err != nil {
			return n.ErrEpoch
		}
		scopes := make([]n.ServiceID, 0, len(args)-4)
		for _, s := range args[4:] {
			scopes = append(scopes, n.ServiceID(s))
		}
		if err = m.ConfirmPair(ctx, n.NodeID(args[1]), n.NodeID(args[2]), scopes, epoch); err != nil {
			return err
		}
		return out.Encode(map[string]any{"nodeId": args[1], "state": "trusted", "epoch": epoch + 1})
	case "revoke":
		epoch, err := strconv.ParseUint(args[2], 10, 64)
		if err != nil {
			return n.ErrEpoch
		}
		if err = m.Revoke(ctx, n.NodeID(args[1]), epoch); err != nil {
			return err
		}
		return out.Encode(map[string]any{"nodeId": args[1], "state": "revoked", "epoch": epoch + 1})
	case "discover-serve":
		addr, e := netip.ParseAddrPort(args[2])
		if e != nil || !addr.Addr().Is4() || !addr.Addr().IsPrivate() {
			return n.ErrPath
		}
		l, e := net.Listen("tcp4", addr.String())
		if e != nil {
			return e
		}
		defer l.Close()
		endpoint, e := netip.ParseAddrPort(l.Addr().String())
		if e != nil {
			return e
		}
		life, cancel := context.WithCancel(ctx)
		defer cancel()
		done := make(chan error, 1)
		go func() { err := m.ServeProbe(life, l); cancel(); done <- err }()
		if e = out.Encode(map[string]any{"nodeId": m.NodeID(), "listen": endpoint.String(), "announcementRequested": true}); e != nil {
			cancel()
			<-done
			return e
		}
		e = m.AnnounceProbe(life, args[1], endpoint)
		cancel()
		return errors.Join(e, <-done)
	case "probe-listen":
		addr, err := netip.ParseAddrPort(args[1])
		if err != nil || addr.Addr().Is4In6() || addr.Addr().Zone() != "" || addr.Addr().IsUnspecified() || addr.Addr().IsMulticast() || addr.Addr().IsLinkLocalUnicast() {
			return n.ErrPath
		}
		if n.IsFakeIP(addr.Addr()) {
			return n.ErrFakeIP
		}
		if !addr.Addr().IsLoopback() && len(args) != 3 {
			return errors.New("explicit --allow-non-loopback is required")
		}
		tcpNet := "tcp4"
		if addr.Addr().Is6() {
			tcpNet = "tcp6"
		}
		l, err := net.Listen(tcpNet, addr.String())
		if err != nil {
			return err
		}
		defer l.Close()
		if err = out.Encode(map[string]any{"nodeId": m.NodeID(), "service": nf.ProbeService, "listen": l.Addr().String()}); err != nil {
			return err
		}
		return m.ServeProbe(ctx, l)
	}
	if args[0] == "rendezvous-serve" {
		addr, e := netip.ParseAddrPort(args[1])
		if e != nil || (!addr.Addr().IsLoopback() && len(args) != 3) {
			return n.ErrPath
		}
		l, e := nf.OpenRendezvous(addr)
		if e != nil {
			return e
		}
		defer l.Close()
		if e = out.Encode(map[string]any{"nodeId": m.NodeID(), "listen": l.Addr().String(), "service": nf.RendezvousService}); e != nil {
			return e
		}
		return m.ServeRendezvous(ctx, l)
	}
	if args[0] == "rendezvous-listen" {
		local, e := netip.ParseAddr(args[4])
		if e != nil {
			return n.ErrPath
		}
		if e = out.Encode(map[string]any{"nodeId": m.NodeID(), "registrationRequested": true}); e != nil {
			return e
		}
		return m.ReceiveRendezvousProbe(ctx, n.NodeID(args[1]), n.NodeID(args[2]), args[3], local)
	}
	if args[0] == "quic-listen" {
		addr, e := netip.ParseAddrPort(args[1])
		if e != nil || addr.Addr().Is4In6() || addr.Addr().Zone() != "" || addr.Addr().IsUnspecified() || addr.Addr().IsMulticast() || addr.Addr().IsLinkLocalUnicast() || (!addr.Addr().IsLoopback() && len(args) != 3) {
			return n.ErrPath
		}
		if n.IsFakeIP(addr.Addr()) {
			return n.ErrFakeIP
		}
		l, e := m.ListenQUICProbe(ctx, addr)
		if e != nil {
			return e
		}
		defer l.Close()
		if e = out.Encode(map[string]any{"nodeId": m.NodeID(), "listen": l.Addr().String(), "mode": n.QUICEndpoint}); e != nil {
			return e
		}
		return m.ServeQUICProbe(ctx, l)
	}
	if args[0] == "relay-serve" {
		addr, e := netip.ParseAddrPort(args[1])
		if e != nil || addr.Addr().Is4In6() || addr.Addr().Zone() != "" || addr.Addr().IsUnspecified() || addr.Addr().IsMulticast() || addr.Addr().IsLinkLocalUnicast() || (!addr.Addr().IsLoopback() && len(args) != 3) {
			return n.ErrPath
		}
		if n.IsFakeIP(addr.Addr()) {
			return n.ErrFakeIP
		}
		tcpNet := "tcp4"
		if addr.Addr().Is6() {
			tcpNet = "tcp6"
		}
		l, e := net.Listen(tcpNet, addr.String())
		if e != nil {
			return e
		}
		defer l.Close()
		if e = out.Encode(map[string]any{"nodeId": m.NodeID(), "listen": l.Addr().String(), "mode": n.PeerRelay}); e != nil {
			return e
		}
		return m.ServeRelay(ctx, l)
	}
	if args[0] == "relay-listen" {
		if e := out.Encode(map[string]any{"nodeId": m.NodeID(), "registrationRequested": true}); e != nil {
			return e
		}
		return m.ReceiveRelayProbe(ctx, n.NodeID(args[1]), n.NodeID(args[2]), args[3])
	}
	reg, err := nf.OpenRegistry(ctx, m.NodeID(), store)
	if err != nil {
		return err
	}
	switch args[0] {
	case "paths":
		paths := reg.Snapshot()
		if !jsonInventory && renderNetworkPathsHUD(r, m.NodeID(), paths) {
			return nil
		}
		return out.Encode(map[string]any{"nodeId": m.NodeID(), "paths": paths})
	case "path-add", "path-add-overlay", "path-add-relay", "path-add-quic", "path-add-rendezvous":
		addr, err := netip.ParseAddrPort(args[3])
		if err != nil || addr.Port() == 0 || addr.Addr().Is4In6() || addr.Addr().Zone() != "" || addr.Addr().IsUnspecified() || addr.Addr().IsMulticast() || addr.Addr().IsLinkLocalUnicast() {
			return n.ErrPath
		}
		if args[0] == "path-add-rendezvous" {
			if err := nf.ValidateRendezvousIP(addr.Addr()); err != nil {
				return err
			}
		} else if n.IsFakeIP(addr.Addr()) {
			return n.ErrFakeIP
		}
		svc := nf.ProbeService
		if args[0] == "path-add-overlay" && len(args) == 7 {
			svc = n.ServiceID(args[6])
		} else if args[0] != "path-add-overlay" && len(args) == 6 {
			svc = n.ServiceID(args[5])
		}
		if !n.ValidServiceID(svc) || svc == nf.RelayService || svc == nf.RendezvousService || svc == nf.SignalingV3Service {
			return n.ErrService
		}
		c := n.Candidate{ID: n.PathID(args[1]), Source: m.NodeID(), Target: n.NodeID(args[2]), Service: svc, Transport: "tcp", Endpoint: addr.String(), Mode: n.TCP}
		if args[0] == "path-add-rendezvous" {
			c.Transport, c.Mode = "rendezvous", n.QUICRendezvous
		}
		if args[0] == "path-add-quic" {
			c.Transport, c.Mode = "quic", n.QUICEndpoint
		}
		if args[0] == "path-add-relay" {
			c.Transport, c.Mode = "relay", n.PeerRelay
		}
		if args[0] == "path-add-overlay" {
			if addr.Addr().IsLoopback() {
				return n.ErrPath
			}
			switch args[4] {
			case "tailscale":
				c.Transport, c.Mode = "tailscale", n.TailscaleStream
			case "wireguard":
				c.Transport, c.Mode = "wireguard", n.WireGuard
			case "lan":
				c.Transport, c.Mode = "lan", n.LANInterface
			default:
				return n.ErrPathMode
			}
		}
		if err = reg.RegisterContext(ctx, c); err != nil {
			return err
		}
		return out.Encode(map[string]any{"pathId": c.ID, "mode": c.Mode, "service": c.Service, "configured": true})
	case "path-remove":
		if err = reg.RemoveContext(ctx, n.PathID(args[1])); err != nil {
			return err
		}
		return out.Encode(map[string]any{"pathId": args[1], "removed": true})
	case "probe-watch":
		seconds, err := strconv.Atoi(args[2])
		if err != nil || seconds < 5 || seconds > 600 {
			return errInvalidCommand
		}
		cycles, err := strconv.Atoi(args[3])
		if err != nil || cycles < 1 || cycles > 1000 {
			return errInvalidCommand
		}
		d, err := nf.NewDialer(m, reg, map[string]nf.Transport{"tcp": nt.TCP{}})
		if err != nil {
			return err
		}
		ids := make([]n.PathID, 0, len(args)-4)
		for _, v := range args[4:] {
			ids = append(ids, n.PathID(v))
		}
		return d.WatchProbes(ctx, n.Request{Source: m.NodeID(), Target: n.NodeID(args[1]), Service: nf.ProbeService, AllowedModes: map[n.Mode]bool{n.TCP: true}}, ids, time.Duration(seconds)*time.Second, cycles, func(sample nf.ProbeSample) error { return out.Encode(sample) })
	case "probe-any":
		d, err := nf.NewDialer(m, reg, map[string]nf.Transport{"tcp": nt.TCP{}})
		if err != nil {
			return err
		}
		ids := make([]n.PathID, 0, len(args)-2)
		for _, v := range args[2:] {
			ids = append(ids, n.PathID(v))
		}
		id, elapsed, err := d.ProbeAny(ctx, n.Request{Source: m.NodeID(), Target: n.NodeID(args[1]), Service: nf.ProbeService, AllowedModes: map[n.Mode]bool{n.TCP: true}}, ids)
		if err != nil {
			return err
		}
		observed := make([]nf.PathHealth, 0, len(ids))
		for _, v := range ids {
			if h, ok := d.Health(v); ok {
				observed = append(observed, h)
			}
		}
		return out.Encode(map[string]any{"ok": true, "nodeId": args[1], "pathId": id, "mode": n.TCP, "connectionAndProbeMs": elapsed.Milliseconds(), "pathHealth": observed})
	case "probe-happy-eyeballs":
		d, err := nf.NewDialer(m, reg, map[string]nf.Transport{
			"tcp":  nt.TCP{},
			"quic": nf.QUICTransport{Manager: m},
		})
		if err != nil {
			return err
		}
		ids := make([]n.PathID, 0, len(args)-2)
		for _, v := range args[2:] {
			ids = append(ids, n.PathID(v))
		}
		scorer := nf.NewPathScorer()
		start := time.Now()
		ch, id, obs, err := nf.DialHappyEyeballs(ctx, d, scorer, n.Request{
			Source:       m.NodeID(),
			Target:       n.NodeID(args[1]),
			Service:      nf.ProbeService,
			AllowedModes: map[n.Mode]bool{n.TCP: true, n.QUICEndpoint: true},
		}, ids)
		if err != nil {
			return err
		}
		var challenge, reply [32]byte
		if _, err := rand.Read(challenge[:]); err != nil {
			_ = ch.Close()
			return err
		}
		_ = ch.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := ch.Write(challenge[:]); err != nil {
			_ = ch.Close()
			return err
		}
		if _, err := io.ReadFull(ch, reply[:]); err != nil {
			_ = ch.Close()
			return err
		}
		_ = ch.Close()
		if !bytes.Equal(challenge[:], reply[:]) {
			return n.ErrEvidence
		}
		elapsed := time.Since(start)
		endpoint := ""
		family := 0
		if c, getErr := reg.Get(id); getErr == nil {
			endpoint = c.Endpoint
			if ap, parseErr := netip.ParseAddrPort(c.Endpoint); parseErr == nil {
				if ap.Addr().Is6() {
					family = 6
				} else {
					family = 4
				}
			}
		}
		scores := make([]nf.PathScore, 0, len(ids))
		for _, v := range ids {
			var mode n.Mode
			if c, getErr := reg.Get(v); getErr == nil {
				mode = c.Mode
			}
			scores = append(scores, scorer.Score(v, mode))
		}
		return out.Encode(map[string]any{
			"ok":                   true,
			"nodeId":               args[1],
			"pathId":               id,
			"mode":                 obs.Mode,
			"endpoint":             endpoint,
			"family":               family,
			"connectionAndProbeMs": elapsed.Milliseconds(),
			"pathScores":           scores,
		})
	case "probe-lan":
		c, err := reg.Get(n.PathID(args[1]))
		if err != nil {
			return err
		}
		if c.Transport != "lan" || c.Mode != n.LANInterface {
			return n.ErrPathMode
		}
		src, err := netip.ParseAddr(args[3])
		if err != nil {
			return n.ErrPath
		}
		cfg := nt.LANConfig{Interface: args[2], SourceIP: src}
		d, err := nf.NewDialer(m, reg, map[string]nf.Transport{"lan": nt.LAN{Resolve: func(context.Context, n.Candidate) (nt.LANConfig, error) { return cfg, nil }}})
		if err != nil {
			return err
		}
		elapsed, err := d.ProbePath(ctx, n.Request{Source: m.NodeID(), Target: c.Target, Service: nf.ProbeService, Path: c.ID, AllowedModes: map[n.Mode]bool{n.LANInterface: true}})
		if err != nil {
			return err
		}
		return out.Encode(map[string]any{"ok": true, "nodeId": c.Target, "pathId": c.ID, "mode": c.Mode, "connectionAndProbeMs": elapsed.Milliseconds()})
	case "probe-overlay":
		c, err := reg.Get(n.PathID(args[1]))
		if err != nil {
			return err
		}
		var adapter nf.Transport
		switch c.Transport {
		case "tailscale":
			cfg := nt.TailscaleConfig{Binary: args[2], Socket: args[3], PeerID: args[4]}
			adapter = nt.Tailscale{Resolve: func(context.Context, n.Candidate) (nt.TailscaleConfig, error) { return cfg, nil }}
		case "wireguard":
			cfg := nt.WireGuardConfig{Binary: args[2], Interface: args[3], PeerKey: args[4]}
			adapter = nt.WireGuard{Resolve: func(context.Context, n.Candidate) (nt.WireGuardConfig, error) { return cfg, nil }}
		default:
			return n.ErrPathMode
		}
		d, err := nf.NewDialer(m, reg, map[string]nf.Transport{c.Transport: adapter})
		if err != nil {
			return err
		}
		elapsed, err := d.ProbePath(ctx, n.Request{Source: m.NodeID(), Target: c.Target, Service: nf.ProbeService, Path: c.ID, AllowedModes: map[n.Mode]bool{c.Mode: true}})
		if err != nil {
			return err
		}
		return out.Encode(map[string]any{"ok": true, "nodeId": c.Target, "pathId": c.ID, "mode": c.Mode, "connectionAndProbeMs": elapsed.Milliseconds()})
	case "probe-rendezvous":
		c, e := reg.Get(n.PathID(args[1]))
		if e != nil {
			return e
		}
		local, e := netip.ParseAddr(args[3])
		if e != nil {
			return n.ErrPath
		}
		d, e := nf.NewDialer(m, reg, map[string]nf.Transport{"rendezvous": nf.RendezvousTransport{Manager: m, Coordinator: n.NodeID(args[2]), LocalIP: local}})
		if e != nil {
			return e
		}
		elapsed, e := d.ProbePath(ctx, n.Request{Source: m.NodeID(), Target: c.Target, Path: c.ID, Service: nf.ProbeService, AllowedModes: map[n.Mode]bool{n.QUICRendezvous: true}})
		if e != nil {
			return e
		}
		return out.Encode(map[string]any{"ok": true, "nodeId": c.Target, "pathId": c.ID, "mode": n.QUICRendezvous, "connectionAndProbeMs": elapsed.Milliseconds()})
	case "probe-quic":
		c, e := reg.Get(n.PathID(args[1]))
		if e != nil {
			return e
		}
		d, e := nf.NewDialer(m, reg, map[string]nf.Transport{"quic": nf.QUICTransport{Manager: m}})
		if e != nil {
			return e
		}
		elapsed, e := d.ProbePath(ctx, n.Request{Source: m.NodeID(), Target: c.Target, Path: c.ID, Service: nf.ProbeService, AllowedModes: map[n.Mode]bool{n.QUICEndpoint: true}})
		if e != nil {
			return e
		}
		return out.Encode(map[string]any{"ok": true, "nodeId": c.Target, "pathId": c.ID, "mode": n.QUICEndpoint, "connectionAndProbeMs": elapsed.Milliseconds()})
	case "probe-relay":
		c, e := reg.Get(n.PathID(args[1]))
		if e != nil {
			return e
		}
		d, e := nf.NewDialer(m, reg, map[string]nf.Transport{"relay": nf.RelayTransport{Manager: m, Coordinator: n.NodeID(args[2])}})
		if e != nil {
			return e
		}
		elapsed, e := d.ProbePath(ctx, n.Request{Source: m.NodeID(), Target: c.Target, Path: c.ID, Service: nf.ProbeService, AllowedModes: map[n.Mode]bool{n.PeerRelay: true}})
		if e != nil {
			return e
		}
		return out.Encode(map[string]any{"ok": true, "nodeId": c.Target, "pathId": c.ID, "mode": n.PeerRelay, "connectionAndProbeMs": elapsed.Milliseconds()})
	case "probe-dial":
		c, err := reg.Get(n.PathID(args[1]))
		if err != nil {
			return err
		}
		d, err := nf.NewDialer(m, reg, map[string]nf.Transport{"tcp": nt.TCP{}})
		if err != nil {
			return err
		}
		elapsed, err := d.ProbePath(ctx, n.Request{Source: m.NodeID(), Target: c.Target, Service: nf.ProbeService, Path: c.ID, AllowedModes: map[n.Mode]bool{n.TCP: true}})
		if err != nil {
			return err
		}
		return out.Encode(map[string]any{"ok": true, "nodeId": c.Target, "pathId": c.ID, "mode": c.Mode, "connectionAndProbeMs": elapsed.Milliseconds()})
	}
	return errInvalidCommand
}
