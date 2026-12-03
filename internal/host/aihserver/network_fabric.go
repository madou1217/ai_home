package aihserver

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"path/filepath"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
	"github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/adapters/networkidentity"
	"github.com/madou1217/ai_home/internal/adapters/networktransport"
	"github.com/madou1217/ai_home/internal/runtime/clipboardruntime"
	"github.com/madou1217/ai_home/internal/runtime/networkfabric"
	"github.com/madou1217/ai_home/internal/runtime/pluginhost"
)

const fabricManagementPrefix = "/v1/management/network-fabric/"

type fabricRuntime struct {
	p2p                *fabricP2P
	bulkHistory        fabricBulkHistory
	healthMu           sync.Mutex
	healthWG           sync.WaitGroup
	watches            map[network.PathID]*fabricWatch
	discoveryInterface string
	discoveryIP        netip.Addr
	discoveryDone      chan struct{}
	discoveryScan      chan struct{}
	discoveryMu        sync.Mutex
	discoveryState     string
	clipboard          *clipboard.Service
	clipboardListener  net.Listener
	clipboardDone      chan struct{}
	plugins            *pluginhost.Service
	store              *networkidentity.Store
	manager            *networkfabric.Manager
	registry           *networkfabric.Registry
	dialer             *networkfabric.Dialer
	ctx                context.Context
	cancel             context.CancelFunc
	listener           net.Listener
	done               chan struct{}
	mu                 sync.Mutex
	stopping           bool
	started            bool
	requests           sync.WaitGroup
	closeOnce          sync.Once
	closeErr           error
}

func openFabric(ctx context.Context, options Options) (result *fabricRuntime, retErr error) {
	if !options.EnableNetworkFabric {
		return nil, nil
	}
	var discoveryIP netip.Addr
	if options.NetworkFabricDiscoveryInterface != "" || options.NetworkFabricDiscoveryIP != "" {
		var err error
		discoveryIP, err = netip.ParseAddr(options.NetworkFabricDiscoveryIP)
		if err != nil || networkfabric.ValidateDiscoveryInterface(options.NetworkFabricDiscoveryInterface, discoveryIP) != nil {
			return nil, errors.New("fabric discovery requires explicit private IPv4 interface and address")
		}
	}
	// Non-loopback probe is only permitted on the explicit discovery address.
	// Clipboard remains loopback-only.

	// Empty means management only; no new network listener.
	var l net.Listener
	if options.NetworkFabricProbeListen != "" {
		a, err := netip.ParseAddrPort(options.NetworkFabricProbeListen)
		if err != nil || (!a.Addr().IsLoopback() && (!discoveryIP.IsValid() || a.Addr() != discoveryIP)) {
			return nil, errors.New("fabric probe listener requires loopback or explicit discovery address")
		}
		l, err = net.Listen("tcp", a.String())
		if err != nil {
			return nil, err
		}
	}
	var cl net.Listener
	if options.NetworkFabricClipboardListen != "" {
		a, err := netip.ParseAddrPort(options.NetworkFabricClipboardListen)
		if err != nil || !a.Addr().IsLoopback() {
			if l != nil {
				l.Close()
			}
			return nil, errors.New("fabric clipboard listener requires literal loopback address")
		}
		cl, err = net.Listen("tcp", a.String())
		if err != nil {
			if l != nil {
				l.Close()
			}
			return nil, err
		}
	}
	keep := false
	defer func() {
		if !keep && cl != nil {
			cl.Close()
		}
	}()

	defer func() {
		if !keep && l != nil {
			l.Close()
		}
	}()
	var store *networkidentity.Store
	var err error
	root := filepath.Join(options.AIHomeDir, "network-fabric")
	if options.NetworkFabricWitnessDirectory != nil {
		store, err = networkidentity.OpenWithRequiredWitness(ctx, root, *options.NetworkFabricWitnessDirectory)
	} else {
		store, err = networkidentity.Open(ctx, root)
	}
	if err != nil {
		return nil, err
	}
	defer func() {
		if !keep {
			retErr = errors.Join(retErr, store.AbortOpen())
		}
	}()
	m, err := networkfabric.New(ctx, store)
	if err != nil {
		return nil, err
	}
	defer func() {
		if !keep {
			retErr = errors.Join(retErr, m.Close())
		}
	}()
	registry, err := networkfabric.OpenRegistry(ctx, m.NodeID(), store)
	if err != nil {
		return nil, err
	}
	dialer, err := networkfabric.NewDialer(m, registry, func() map[string]networkfabric.Transport {
		adapters := map[string]networkfabric.Transport{"tcp": networktransport.TCP{}}
		if discoveryIP.IsValid() {
			cfg := networktransport.LANConfig{Interface: options.NetworkFabricDiscoveryInterface, SourceIP: discoveryIP}
			adapters["lan"] = networktransport.LAN{Resolve: func(context.Context, network.Candidate) (networktransport.LANConfig, error) { return cfg, nil }}
		}
		return adapters
	}())
	if err != nil {
		return nil, err
	}
	life, cancel := context.WithCancel(context.Background())
	p2p, err := openFabricP2P(life, m, options, store.Get)
	if err != nil {
		cancel()
		return nil, err
	}
	defer func() {
		if !keep {
			cancel()
			if p2p != nil {
				p2p.close()
			}
		}
	}()

	if p2p != nil {
		p2p.bulkCache = networkfabric.NewQUICBulkCache(m, registry)
	}
	f := &fabricRuntime{p2p: p2p, store: store, manager: m, registry: registry, dialer: dialer, ctx: life, cancel: cancel, listener: l, done: make(chan struct{}), clipboardListener: cl, clipboardDone: make(chan struct{}), discoveryInterface: options.NetworkFabricDiscoveryInterface, discoveryIP: discoveryIP, discoveryDone: make(chan struct{}), discoveryScan: make(chan struct{}, 1), discoveryState: "disabled"}
	keep = true
	return f, nil
}
func (f *fabricRuntime) start() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.started || f.stopping {
		return
	}
	f.started = true
	if f.p2p != nil {
		f.p2p.start(f.ctx, f.manager, f.clipboard)
	}
	f.startDiscovery()
	if f.listener == nil {
		close(f.done)
	} else {
		go func() { defer close(f.done); _ = f.manager.ServeProbe(f.ctx, f.listener) }()
	}
	if f.clipboardListener == nil {
		close(f.clipboardDone)
	} else {
		go func() {
			defer close(f.clipboardDone)
			defer f.clipboardListener.Close()
			_ = clipboardruntime.ServeFabricText(f.ctx, f.clipboardListener, f.manager, f.clipboard)
		}()
	}

}

// begin excludes shutdown races and bounds each request to the runtime life.
func (f *fabricRuntime) begin(parent context.Context, budget time.Duration) (context.Context, func(), bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopping {
		return nil, nil, false
	}
	f.requests.Add(1)
	ctx, cancel := context.WithTimeout(parent, budget)
	stop := context.AfterFunc(f.ctx, cancel)
	return ctx, func() { stop(); cancel(); f.requests.Done() }, true
}
func (f *fabricRuntime) Close() error {
	f.closeOnce.Do(func() {
		f.mu.Lock()
		f.stopping = true
		started := f.started
		if !started {
			close(f.done)
			close(f.clipboardDone)
			close(f.discoveryDone)
		}
		f.cancel()
		f.mu.Unlock()
		if f.listener != nil {
			f.listener.Close()
		}
		if f.clipboardListener != nil {
			f.clipboardListener.Close()
		}
		if f.p2p != nil {
			f.p2p.close()
		}
		f.requests.Wait()
		f.healthWG.Wait()
		<-f.done
		<-f.clipboardDone
		<-f.discoveryDone
		f.closeErr = f.manager.Close()
		if f.closeErr == nil {
			if started {
				f.closeErr = f.store.Close()
			} else {
				f.closeErr = f.store.AbortOpen()
			}
		}
	})
	return f.closeErr
}
