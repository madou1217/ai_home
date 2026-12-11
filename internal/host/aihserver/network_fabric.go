package aihserver

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
	"github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/adapters/networkidentity"
	"github.com/madou1217/ai_home/internal/adapters/networktransport"
	"github.com/madou1217/ai_home/internal/runtime/clipboardruntime"
	"github.com/madou1217/ai_home/internal/runtime/networkfabric"
	"github.com/madou1217/ai_home/internal/runtime/pluginhost"
	"github.com/madou1217/ai_home/internal/runtime/proxytransport"
	"github.com/madou1217/ai_home/internal/runtime/sshproxy"
)

const fabricManagementPrefix = "/v1/management/network-fabric/"

var (
	errFabricStopping = errors.New("network fabric is stopping")
	// Do not confuse an internal activation timeout with the caller's
	// cooperative shutdown, even if both contexts expire together.
	errFabricActivationDeadline = errors.New("network fabric activation deadline exceeded")
)

const (
	fabricAdmissionDormant uint32 = iota
	fabricAdmissionStarted
	fabricAdmissionStopped
)

type fabricRuntime struct {
	overlayMu          sync.Mutex
	overlays           map[string]*clipboardOverlay
	overlayWG          sync.WaitGroup
	overlayChecked     time.Time
	overlayRefreshing  bool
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
	proxyBorrow        proxytransport.ProxyBorrowBackend
	ctx                context.Context
	cancel             context.CancelFunc
	listener           net.Listener
	done               chan struct{}
	mu                 sync.Mutex
	stopping           bool
	started            bool
	runtimeWitness     bool
	activated          bool
	admission          atomic.Uint32
	startErr           error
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
	if options.NetworkFabricReceiptIndex != nil {
		if !options.NetworkFabricRuntimeWitness || options.NetworkFabricWitnessDirectory == nil {
			return nil, networkidentity.ErrReceiptIndex
		}
		store, err = networkidentity.OpenWithRuntimeReceiptIndex(ctx, root, *options.NetworkFabricWitnessDirectory, *options.NetworkFabricReceiptIndex)
	} else if options.NetworkFabricRuntimeWitness {
		store, err = networkidentity.OpenWithRuntimeWitness(ctx, root, *options.NetworkFabricWitnessDirectory)
	} else if options.NetworkFabricWitnessDirectory != nil {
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
	f := &fabricRuntime{runtimeWitness: options.NetworkFabricRuntimeWitness, p2p: p2p, store: store, manager: m, registry: registry, dialer: dialer, ctx: life, cancel: cancel, listener: l, done: make(chan struct{}), clipboardListener: cl, clipboardDone: make(chan struct{}), discoveryInterface: options.NetworkFabricDiscoveryInterface, discoveryIP: discoveryIP, discoveryDone: make(chan struct{}), discoveryScan: make(chan struct{}, 1), discoveryState: "disabled"}
	keep = true
	return f, nil
}
func (f *fabricRuntime) start(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	// A real activation failure remains visible even when shutdown has
	// subsequently stopped admission. Waiting callers must not mistake
	// a failed proof for an ordinary shutdown.
	if f.startErr != nil {
		return f.startErr
	}
	if f.stopping || (f.runtimeWitness && f.admission.Load() == fabricAdmissionStopped) {
		if err := ctx.Err(); err != nil {
			return err
		}
		return errFabricStopping
	}
	if f.started {
		return nil
	}
	if f.runtimeWitness {
		// The caller owns a fully composed Server. No management request or
		// listener can use Fabric until its initial independent proof is durable.
		// Do not start a durable activation on a canceled caller. Once
		// admitted, the bounded internal operation must reach a known outcome;
		// SIGTERM closes service admission rather than canceling a witness
		// transaction between its image check and BEGIN.
		if err := ctx.Err(); err != nil {
			f.startErr = err
			return err
		}
		activation, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		stopCancellation := context.AfterFunc(ctx, f.stopAdmission)
		defer stopCancellation()
		canceled := func() error {
			if activation.Err() != nil {
				return errFabricActivationDeadline
			}
			return ctx.Err()
		}
		if err := canceled(); err != nil {
			f.startErr = err
			return err
		}
		if f.admission.Load() != fabricAdmissionDormant {
			f.startErr = errFabricStopping
			if err := canceled(); err != nil {
				f.startErr = err
			}
			return f.startErr
		}
		if err := f.store.ActivateRuntimeWitness(activation); err != nil {
			f.startErr = err
			if activation.Err() != nil {
				f.startErr = errFabricActivationDeadline
			}
			return f.startErr
		}
		// Publication can finish after caller cancellation. That store has a
		// valid runtime checkpoint and needs normal close, even if no service
		// is ever started. Admission is decided atomically against Shutdown.
		f.activated = true
		if err := canceled(); err != nil {
			f.startErr = err
			return err
		}
		if !f.admission.CompareAndSwap(fabricAdmissionDormant, fabricAdmissionStarted) {
			f.startErr = errFabricStopping
			if err := canceled(); err != nil {
				f.startErr = err
			}
			return f.startErr
		}
		// Recheck after the CAS. Cancellation or Shutdown that has already
		// closed admission must not launch any service workers. The successful
		// final check is the service-start decision; later stops are shutdown.
		if err := canceled(); err != nil {
			f.stopAdmission()
			f.startErr = err
			return err
		}
		if f.admission.Load() != fabricAdmissionStarted {
			f.startErr = errFabricStopping
			if err := canceled(); err != nil {
				f.startErr = err
			}
			return f.startErr
		}
	}
	f.started = true
	if f.p2p != nil {
		f.p2p.start(f.ctx, f.manager, f.clipboard, f.proxyBorrow)
	}
	f.startDiscovery()
	if f.listener == nil {
		close(f.done)
	} else {
		proxyBorrow := f.proxyBorrow
		go func() {
			defer close(f.done)
			svc, err := networkfabric.NewServiceListener(f.manager)
			if err != nil {
				_ = f.manager.ServeProbe(f.ctx, f.listener)
				return
			}
			defer svc.Close()
			_ = svc.HandleService(networkfabric.ProbeService, func(_ context.Context, ch *networkfabric.Channel) error {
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
			if f.clipboard != nil {
				_ = svc.HandleService(clipboardruntime.FabricTextService, func(ctx context.Context, ch *networkfabric.Channel) error {
					return clipboardruntime.ReceiveFabricText(ctx, f.clipboard, ch)
				})
			}
			if proxyBorrow != nil {
				_ = svc.HandleService(network.ServiceProxyBorrow, func(ctx context.Context, ch *networkfabric.Channel) error {
					return proxytransport.ServeProxyBorrow(ctx, ch, proxyBorrow)
				})
			}
			_ = svc.ServeTCP(f.ctx, f.listener)
		}()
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
	return nil
}

// setProxyBorrowBackend binds the server's sshproxy.LeaseManager to Fabric's
// peer-scoped ServiceProxyBorrow handler before fabricRuntime.start().
func (f *fabricRuntime) setProxyBorrowBackend(leases *sshproxy.LeaseManager) {
	if f == nil || leases == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.started {
		return
	}
	f.proxyBorrow = proxytransport.NewPeerScopedProxyBorrowBackend(
		func(ctx context.Context, selector string) (proxytransport.FabricProxyLease, error) {
			view, err := leases.Acquire(ctx, selector)
			if err != nil {
				return proxytransport.FabricProxyLease{}, err
			}
			user, pass, err := proxytransport.ParseLeaseCredentials(view.ProxyURL)
			if err != nil {
				leases.Release(view.ID)
				return proxytransport.FabricProxyLease{}, err
			}
			return proxytransport.FabricProxyLease{
				ID:       view.ID,
				Name:     view.Name,
				Username: user,
				Password: pass,
			}, nil
		},
		leases.Connect,
		leases.Renew,
		leases.Release,
	)
}

// Stop admission without waiting on a possibly slow durable publication.
// A concurrent successful start wins only if its CAS preceded this store.
func (f *fabricRuntime) stopAdmission() {
	if f.runtimeWitness {
		f.admission.Store(fabricAdmissionStopped)
	}
}

// begin excludes shutdown races and bounds each request to the runtime life.
func (f *fabricRuntime) begin(parent context.Context, budget time.Duration) (context.Context, func(), bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopping || (f.runtimeWitness && f.admission.Load() != fabricAdmissionStarted) {
		return nil, nil, false
	}
	f.requests.Add(1)
	ctx, cancel := context.WithTimeout(parent, budget)
	stop := context.AfterFunc(f.ctx, cancel)
	return ctx, func() { stop(); cancel(); f.requests.Done() }, true
}
func (f *fabricRuntime) Close() error {
	f.closeOnce.Do(func() {
		f.stopAdmission()
		f.mu.Lock()
		f.stopping = true
		started := f.started
		activated := f.activated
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
		f.closeClipboardOverlays()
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
			if started || activated {
				f.closeErr = f.store.Close()
			} else {
				f.closeErr = f.store.AbortOpen()
			}
		}
	})
	return f.closeErr
}
