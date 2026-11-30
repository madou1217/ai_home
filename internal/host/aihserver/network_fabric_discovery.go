package aihserver

import (
	"context"
	"net/netip"
	"time"

	n "github.com/madou1217/ai_home/core/network"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

func (f *fabricRuntime) setDiscoveryState(v string) {
	f.discoveryMu.Lock()
	defer f.discoveryMu.Unlock()
	f.discoveryState = v
}
func (f *fabricRuntime) getDiscoveryState() string {
	f.discoveryMu.Lock()
	defer f.discoveryMu.Unlock()
	return f.discoveryState
}

// startDiscovery is called once inside the Server lifetime. Scan-only mode
// does not publish an identity; announcement requires an actual LAN listener.
func (f *fabricRuntime) startDiscovery() {
	if !f.discoveryIP.IsValid() {
		close(f.discoveryDone)
		return
	}
	f.setDiscoveryState("scan-only")
	if f.listener == nil {
		close(f.discoveryDone)
		return
	}
	endpoint, err := netip.ParseAddrPort(f.listener.Addr().String())
	if err != nil || endpoint.Addr() != f.discoveryIP {
		close(f.discoveryDone)
		return
	}
	life, cancel := context.WithCancel(f.ctx)
	f.setDiscoveryState("announcement-requested")
	go func() {
		defer close(f.discoveryDone)
		defer cancel()
		stop := make(chan struct{})
		go func() {
			defer close(stop)
			select {
			case <-f.done:
				cancel()
			case <-life.Done():
			}
		}()
		err := f.manager.AnnounceProbe(life, f.discoveryInterface, endpoint)
		cancel()
		<-stop
		if err != nil && f.ctx.Err() == nil {
			f.setDiscoveryState("failed")
		} else {
			f.setDiscoveryState("stopped")
		}
	}()
}
func (f *fabricRuntime) scanDiscovery(ctx context.Context) ([]nf.DiscoveryCandidate, error) {
	if !f.discoveryIP.IsValid() {
		return nil, n.ErrPath
	}
	select {
	case f.discoveryScan <- struct{}{}:
		defer func() { <-f.discoveryScan }()
	default:
		return nil, nf.ErrCapacity
	}
	found, err := nf.Discover(ctx, f.discoveryInterface, f.discoveryIP, 4*time.Second)
	if err != nil {
		return nil, err
	}
	result := make([]nf.DiscoveryCandidate, 0, len(found))
	for _, v := range found {
		if v.NodeID != f.manager.NodeID() {
			result = append(result, v)
		}
	}
	return result, nil
}
