package aihserver

import (
	"context"
	"errors"
	"net/netip"
	"sort"
	"time"

	n "github.com/madou1217/ai_home/core/network"
	cr "github.com/madou1217/ai_home/internal/runtime/clipboardruntime"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
	"github.com/madou1217/ai_home/internal/runtime/proxytransport"
)

type fabricReceiver struct {
	state                         receiverState
	sourceEpoch, coordinatorEpoch uint64
	cancel                        context.CancelFunc
	done                          chan struct{}
}
type receiverState struct {
	Service     n.ServiceID `json:"service"`
	ID          string      `json:"id"`
	Source      n.NodeID    `json:"sourceNodeId"`
	Coordinator n.NodeID    `json:"coordinatorNodeId"`
	Endpoint    string      `json:"endpoint"`
	State       string      `json:"state"`
	Received    int         `json:"received"`
	Renewed     int         `json:"renewed"`
}

func (p *fabricP2P) receiverStatesLocked() []receiverState {
	out := make([]receiverState, 0, len(p.receivers))
	for _, r := range p.receivers {
		out = append(out, r.state)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
func (f *fabricRuntime) receiverValid(ctx context.Context, r *fabricReceiver) bool {
	for _, v := range []struct {
		node    n.NodeID
		epoch   uint64
		service n.ServiceID
	}{{r.state.Source, r.sourceEpoch, nf.RelayBusinessScope(r.state.Service)}, {r.state.Coordinator, r.coordinatorEpoch, nf.RelayService}} {
		peer, e := f.store.Get(ctx, v.node)
		if e != nil || peer.State != n.Trusted || peer.Epoch != v.epoch || !peer.AllowedServices[v.service] {
			return false
		}
	}
	return true
}
func (f *fabricRuntime) startReceiver(ctx context.Context, id string, source, coordinator n.NodeID, endpoint string, service n.ServiceID) error {
	p := f.p2p
	if p == nil {
		return n.ErrService
	}
	if service == "" {
		service = nf.ProbeService
	}
	switch service {
	case nf.ProbeService:
	case n.ServiceProxyBorrow:
		if f.proxyBorrow == nil {
			return n.ErrService
		}
	case cr.FabricTextService:
		if f.clipboardListener == nil || f.clipboard == nil {
			return n.ErrService
		}
	case cr.FabricBulkService, nf.RelayBulkSession:
		if f.clipboardListener == nil || f.clipboard == nil || !p.bulkRelayEnabled || p.bulk == nil {
			return n.ErrService
		}
	default:
		return n.ErrService
	}
	if !n.ValidServiceID(n.ServiceID(id)) || source == coordinator || coordinator == f.manager.NodeID() || source == f.manager.NodeID() {
		return n.ErrPath
	}
	a, e := netip.ParseAddrPort(endpoint)
	if e != nil {
		return n.ErrPath
	}
	a = netip.AddrPortFrom(a.Addr().Unmap(), a.Port())
	if a.Port() == 0 || a.Addr().Zone() != "" || n.IsFakeIP(a.Addr()) || (!a.Addr().IsGlobalUnicast() && !a.Addr().IsLoopback()) || a.Addr().IsLinkLocalUnicast() {
		return n.ErrPath
	}
	src, e := f.store.Get(ctx, source)
	if e != nil {
		return n.ErrTrust
	}
	hub, e := f.store.Get(ctx, coordinator)
	if e != nil {
		return n.ErrTrust
	}
	life, cancel := context.WithCancel(f.ctx)
	r := &fabricReceiver{state: receiverState{Service: service, ID: id, Source: source, Coordinator: coordinator, Endpoint: a.String(), State: "registration-requested"}, sourceEpoch: src.Epoch, coordinatorEpoch: hub.Epoch, cancel: cancel, done: make(chan struct{})}
	if !f.receiverValid(ctx, r) {
		cancel()
		return n.ErrTrust
	}
	// Same admission mutex as runtime shutdown prevents Add/Wait races.
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopping {
		cancel()
		return n.ErrPath
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, ok := p.receivers[id]; ok || len(p.receivers) >= 2 {
		cancel()
		return nf.ErrCapacity
	}
	for _, old := range p.receivers {
		if old.state.Source == source && old.state.Coordinator == coordinator && old.state.Service == service {
			cancel()
			return n.ErrPath
		}
	}
	p.receivers[id] = r
	p.wg.Add(1)
	go f.runReceiver(life, r)
	return nil
}
func (f *fabricRuntime) runReceiver(ctx context.Context, r *fabricReceiver) {
	p := f.p2p
	defer p.wg.Done()
	defer close(r.done)
	defer r.cancel()
	terminal := "stopped"
	defer func() { p.mu.Lock(); r.state.State = terminal; p.mu.Unlock() }()
	// An epoch change cancels a waiting connection promptly, without relying on
	// the 20-second rendezvous timeout. No automatic trust renewal.
	monitorDone := make(chan struct{})
	go func() {
		defer close(monitorDone)
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if !f.receiverValid(ctx, r) {
					r.cancel()
					return
				}
			}
		}
	}()
	defer func() { r.cancel(); <-monitorDone }()
	for {
		if ctx.Err() != nil {
			return
		}
		if !f.receiverValid(ctx, r) {
			terminal = "authorization-changed"
			return
		}
		var e error
		if r.state.Service == cr.FabricBulkService || r.state.Service == nf.RelayBulkSession {
			e = f.manager.ReceiveRelayService(ctx, r.state.Coordinator, r.state.Source, r.state.Endpoint, r.state.Service, func(ctx context.Context, ch *nf.Channel) error {
				if ch.Epoch() != r.sourceEpoch {
					return n.ErrEpoch
				}
				if r.state.Service == nf.RelayBulkSession {
					return p.bulk.ReceiveSession(ctx, f.clipboard, ch, func() bool { return f.receiverValid(ctx, r) })
				}
				return p.bulk.Receive(ctx, f.clipboard, ch)
			})
		} else if r.state.Service == cr.FabricTextService {
			e = f.manager.ReceiveRelayService(ctx, r.state.Coordinator, r.state.Source, r.state.Endpoint, r.state.Service, func(ctx context.Context, ch *nf.Channel) error { return cr.ReceiveFabricText(ctx, f.clipboard, ch) })
		} else if r.state.Service == n.ServiceProxyBorrow {
			e = f.manager.ReceiveRelayService(ctx, r.state.Coordinator, r.state.Source, r.state.Endpoint, r.state.Service, func(ctx context.Context, ch *nf.Channel) error {
				if ch.Epoch() != r.sourceEpoch {
					return n.ErrEpoch
				}
				return proxytransport.ServeProxyBorrow(ctx, ch, f.proxyBorrow)
			})
		} else {
			e = f.manager.ReceiveRelayProbe(ctx, r.state.Coordinator, r.state.Source, r.state.Endpoint)
		}
		if ctx.Err() != nil {
			return
		}
		if !f.receiverValid(ctx, r) {
			terminal = "authorization-changed"
			return
		}
		p.mu.Lock()
		if e == nil {
			r.state.Received++
		} else if errors.Is(e, nf.ErrRelayIdle) {
			r.state.Renewed++
		} else {
			p.mu.Unlock()
			terminal = "rejected"
			return
		}
		p.mu.Unlock()
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
func (f *fabricRuntime) stopReceiver(id string) error {
	p := f.p2p
	if p == nil {
		return n.ErrService
	}
	p.mu.Lock()
	r, ok := p.receivers[id]
	if ok {
		r.cancel()
	}
	p.mu.Unlock()
	if !ok {
		return n.ErrPath
	}
	<-r.done
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.receivers[id] == r {
		delete(p.receivers, id)
	}
	return nil
}
