package aihserver

import (
	"context"
	"net/netip"
	"sort"
	"time"

	n "github.com/madou1217/ai_home/core/network"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

type fabricWatch struct {
	candidate n.Candidate
	epoch     uint64
	cancel    context.CancelFunc
	done      chan struct{}
	state     fabricWatchState
}
type fabricWatchState struct {
	Path     n.PathID        `json:"pathId"`
	Interval int             `json:"intervalSeconds"`
	State    string          `json:"state"`
	Samples  int             `json:"samples"`
	Last     *nf.ProbeSample `json:"last,omitempty"`
}

func (f *fabricRuntime) watchValid(ctx context.Context, w *fabricWatch) bool {
	c, e := f.registry.Get(w.candidate.ID)
	if e != nil || c != w.candidate {
		return false
	}
	peer, e := f.store.Get(ctx, c.Target)
	return e == nil && peer.State == n.Trusted && peer.Epoch == w.epoch && peer.AllowedServices[nf.ProbeService]
}
func (f *fabricRuntime) startWatch(ctx context.Context, id n.PathID, seconds int) error {
	if seconds < 5 || seconds > 600 {
		return n.ErrPath
	}
	c, e := f.registry.Get(id)
	if e != nil {
		return e
	}
	// Only pre-registered private/loopback TCP paths; no overlay or automatic
	// target expansion. LAN adapter errors currently are terminal.
	a, e := netip.ParseAddrPort(c.Endpoint)
	if e != nil || a.Port() == 0 || a.Addr().Zone() != "" || a.Addr().IsLinkLocalUnicast() || !(a.Addr().IsLoopback() || a.Addr().IsPrivate()) || c.Service != nf.ProbeService || c.Mode != n.TCP || c.Transport != "tcp" {
		return n.ErrPath
	}
	peer, e := f.store.Get(ctx, c.Target)
	if e != nil || peer.State != n.Trusted || !peer.AllowedServices[nf.ProbeService] {
		return n.ErrTrust
	}
	f.healthMu.Lock()
	defer f.healthMu.Unlock()
	if f.ctx.Err() != nil {
		return n.ErrPath
	}
	if f.watches == nil {
		f.watches = make(map[n.PathID]*fabricWatch)
	}
	if old, ok := f.watches[id]; ok {
		select {
		case <-old.done:
			delete(f.watches, id)
		default:
			return n.ErrPath
		}
	}
	if len(f.watches) >= 8 {
		return nf.ErrCapacity
	}
	life, cancel := context.WithCancel(f.ctx)
	w := &fabricWatch{candidate: c, epoch: peer.Epoch, cancel: cancel, done: make(chan struct{}), state: fabricWatchState{Path: id, Interval: seconds, State: "running"}}
	f.watches[id] = w
	f.healthWG.Add(1)
	go f.runWatch(life, w)
	return nil
}
func (f *fabricRuntime) runWatch(ctx context.Context, w *fabricWatch) {
	defer f.healthWG.Done()
	defer close(w.done)
	defer w.cancel()
	terminal := "stopped"
	defer func() { f.healthMu.Lock(); w.state.State = terminal; f.healthMu.Unlock() }()
	c := w.candidate
	for {
		if ctx.Err() != nil {
			return
		}
		if !f.watchValid(ctx, w) {
			terminal = "authorization-changed"
			return
		}
		err := f.dialer.WatchProbes(ctx, n.Request{Source: f.manager.NodeID(), Target: c.Target, Service: nf.ProbeService, AllowedModes: map[n.Mode]bool{n.TCP: true}}, []n.PathID{c.ID}, time.Duration(w.state.Interval)*time.Second, 1, func(sample nf.ProbeSample) error {
			if !f.watchValid(ctx, w) {
				return n.ErrTrust
			}
			f.healthMu.Lock()
			defer f.healthMu.Unlock()
			w.state.Samples++
			w.state.Last = &sample
			return nil
		})
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			terminal = "rejected"
			return
		}
		timer := time.NewTimer(time.Duration(w.state.Interval) * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
func (f *fabricRuntime) stopWatch(id n.PathID) error {
	f.healthMu.Lock()
	w, ok := f.watches[id]
	if ok {
		w.cancel()
	}
	f.healthMu.Unlock()
	if !ok {
		return n.ErrPath
	}
	<-w.done
	f.healthMu.Lock()
	defer f.healthMu.Unlock()
	if f.watches[id] == w {
		delete(f.watches, id)
	}
	return nil
}
func (f *fabricRuntime) healthSnapshot(ctx context.Context) []fabricWatchState {
	f.healthMu.Lock()
	type row struct {
		w *fabricWatch
		s fabricWatchState
	}
	rows := make([]row, 0, len(f.watches))
	for _, w := range f.watches {
		rows = append(rows, row{w, w.state})
	}
	f.healthMu.Unlock()
	result := make([]fabricWatchState, 0, len(rows))
	for _, v := range rows {
		if !f.watchValid(ctx, v.w) {
			v.s.Last = nil
			v.s.State = "authorization-changed"
			v.w.cancel()
		}
		if v.s.Last != nil && time.Since(v.s.Last.ObservedAt) > 60*time.Second {
			v.s.Last = nil
		}
		result = append(result, v.s)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Path < result[j].Path })
	return result
}
