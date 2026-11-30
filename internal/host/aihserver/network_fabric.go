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
	"github.com/madou1217/ai_home/internal/adapters/networkidentity"
	"github.com/madou1217/ai_home/internal/adapters/networktransport"
	"github.com/madou1217/ai_home/internal/runtime/clipboardruntime"
	"github.com/madou1217/ai_home/internal/runtime/networkfabric"
	"github.com/madou1217/ai_home/internal/runtime/pluginhost"
)

const fabricManagementPrefix = "/v1/management/network-fabric/"

type fabricRuntime struct {
	clipboard         *clipboard.Service
	clipboardListener net.Listener
	clipboardDone     chan struct{}
	plugins           *pluginhost.Service
	store             *networkidentity.Store
	manager           *networkfabric.Manager
	registry          *networkfabric.Registry
	dialer            *networkfabric.Dialer
	ctx               context.Context
	cancel            context.CancelFunc
	listener          net.Listener
	done              chan struct{}
	mu                sync.Mutex
	stopping          bool
	started           bool
	requests          sync.WaitGroup
	closeOnce         sync.Once
	closeErr          error
}

func openFabric(ctx context.Context, options Options) (*fabricRuntime, error) {
	if !options.EnableNetworkFabric {
		return nil, nil
	}
	// Initial Server integration only permits a loopback probe listener.
	// Empty means management only; no new network listener.
	var l net.Listener
	if options.NetworkFabricProbeListen != "" {
		a, err := netip.ParseAddrPort(options.NetworkFabricProbeListen)
		if err != nil || !a.Addr().IsLoopback() {
			return nil, errors.New("fabric probe listener requires literal loopback address")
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
	store, err := networkidentity.Open(ctx, filepath.Join(options.AIHomeDir, "network-fabric"))
	if err != nil {
		return nil, err
	}
	defer func() {
		if !keep {
			store.Close()
		}
	}()
	m, err := networkfabric.New(ctx, store)
	if err != nil {
		return nil, err
	}
	defer func() {
		if !keep {
			m.Close()
		}
	}()
	registry, err := networkfabric.OpenRegistry(ctx, m.NodeID(), store)
	if err != nil {
		return nil, err
	}
	dialer, err := networkfabric.NewDialer(m, registry, map[string]networkfabric.Transport{"tcp": networktransport.TCP{}})
	if err != nil {
		return nil, err
	}
	life, cancel := context.WithCancel(context.Background())
	f := &fabricRuntime{store: store, manager: m, registry: registry, dialer: dialer, ctx: life, cancel: cancel, listener: l, done: make(chan struct{}), clipboardListener: cl, clipboardDone: make(chan struct{})}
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
func (f *fabricRuntime) begin(parent context.Context) (context.Context, func(), bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopping {
		return nil, nil, false
	}
	f.requests.Add(1)
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	stop := context.AfterFunc(f.ctx, cancel)
	return ctx, func() { stop(); cancel(); f.requests.Done() }, true
}
func (f *fabricRuntime) Close() error {
	f.closeOnce.Do(func() {
		f.mu.Lock()
		f.stopping = true
		if !f.started {
			close(f.done)
			close(f.clipboardDone)
		}
		f.cancel()
		f.mu.Unlock()
		if f.listener != nil {
			f.listener.Close()
		}
		if f.clipboardListener != nil {
			f.clipboardListener.Close()
		}
		f.requests.Wait()
		<-f.done
		<-f.clipboardDone
		f.closeErr = f.manager.Close()
		if f.closeErr == nil {
			f.closeErr = f.store.Close()
		}
	})
	return f.closeErr
}
