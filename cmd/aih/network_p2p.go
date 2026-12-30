package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"path/filepath"
	"sync"

	n "github.com/madou1217/ai_home/core/network"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

// All parsing happens before opening a fresh installation. Existing Fabric
// roots and credentials are never selected implicitly by this new subcommand.
func parseNetworkP2P(args []string) (cfg nf.P2PProbeConfig, listen netip.AddrPort, err error) {
	if len(args) == 2 && args[0] == "p2p-coordinator" {
		listen, err = netip.ParseAddrPort(args[1])
		if err != nil || !listen.Addr().Is4() || !listen.Addr().IsLoopback() {
			return cfg, listen, errInvalidCommand
		}
		return cfg, listen, nil
	}
	if len(args) < 8 || len(args) > 9 || args[0] != "p2p-probe" {
		return cfg, listen, errInvalidCommand
	}
	ip, e := netip.ParseAddr(args[6])
	if e != nil {
		return cfg, listen, errInvalidCommand
	}
	cfg = nf.P2PProbeConfig{Role: args[1], Coordinator: n.NodeID(args[2]), Peer: n.NodeID(args[3]), Endpoint: args[4], Interface: args[5], LocalIP: ip, STUNServers: append([]string(nil), args[7:]...)}
	if e = cfg.Validate(); e != nil {
		return cfg, listen, e
	}
	return cfg, listen, nil
}

// Track the original listener's first close, including closes performed by
// ServeSignalingV3's existing cancellation/defer paths.
type p2pControlListener struct {
	net.Listener
	once sync.Once
	err  error
}

func (l *p2pControlListener) Close() error {
	l.once.Do(func() { l.err = l.Listener.Close() })
	return l.err
}

func runNetworkP2P(ctx context.Context, args []string, r commandRuntime) (retErr error) {
	cfg, bind, err := parseNetworkP2P(args)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, nf.P2PProbeLimit)
	defer cancel()
	if r.lookupEnv == nil {
		return errInvalidCommand
	}
	explicitHome, configured := r.lookupEnv("AIH_HOME_DIR")
	if !configured || !filepath.IsAbs(explicitHome) || filepath.Clean(explicitHome) != explicitHome {
		return errInvalidCommand
	}
	home, err := resolveAIHomeDir(r)
	if err != nil || home != explicitHome {
		return errors.Join(errInvalidCommand, err)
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
	var closeOnce sync.Once
	var closeErr error
	closeOwned := func() error {
		closeOnce.Do(func() {
			closeErr = m.Close()
			if closeErr == nil {
				closeErr = store.Close()
			}
		})
		return closeErr
	}
	defer func() { retErr = errors.Join(retErr, closeOwned()) }()
	out := json.NewEncoder(r.stdout)
	if args[0] == "p2p-probe" {
		result, e := m.ProbeP2P(ctx, cfg)
		ownerCloseErr := closeOwned()
		err = errors.Join(e, ownerCloseErr, ctx.Err())
		if err != nil {
			result.OK = false
			if result.ErrorCode == "" {
				result.ErrorCode = nf.P2PProbeErrorCode(err)
				result.Phase, result.Step = "finalize", "owner_finalize"
			}
		}
		result.FinalizeErrorCode = nf.P2PProbeErrorCode(ownerCloseErr)
		return errors.Join(err, out.Encode(result), ctx.Err())
	}
	listener, e := net.Listen("tcp4", bind.String())
	if e != nil {
		return e
	}
	original := &p2pControlListener{Listener: listener}
	defer func() { retErr = errors.Join(retErr, original.Close()) }()
	if e = out.Encode(map[string]any{"event": "ready", "nodeId": m.NodeID(), "listen": original.Addr().String(), "service": nf.SignalingV3Service, "controlOnly": true, "udpListener": false}); e != nil {
		return e
	}
	err = m.ServeSignalingV3(ctx, original)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = errors.Join(err, context.DeadlineExceeded)
	}
	err = errors.Join(err, original.Close(), closeOwned())
	writeErr := out.Encode(map[string]any{"event": "terminal", "ok": err == nil, "controlOnly": true, "notW4Pass": true})
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = errors.Join(err, context.DeadlineExceeded)
	}
	return errors.Join(err, writeErr)
}
