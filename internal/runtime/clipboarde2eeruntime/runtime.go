package clipboarde2eeruntime

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"

	app "github.com/madou1217/ai_home/application/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
	nt "github.com/madou1217/ai_home/internal/adapters/networktransport"
	"github.com/madou1217/ai_home/internal/runtime/clipboarde2eeclient"
	"github.com/madou1217/ai_home/internal/runtime/networkfabric"
	"github.com/madou1217/ai_home/internal/transport/http/clipboarde2eeapi"
	"github.com/madou1217/ai_home/internal/transport/http/clipboardlocalui"
)

var ErrEndpoint = errors.New("clipboard_e2ee_endpoint_invalid")

func Endpoint(s string) (netip.AddrPort, error) {
	a, e := netip.ParseAddrPort(s)
	if e != nil || !privateIP(a.Addr()) || a.Port() == 0 {
		return netip.AddrPort{}, ErrEndpoint
	}
	return a, nil
}

type Mailbox interface {
	clipboarde2eeapi.Mailbox
	PruneExpired(context.Context) (int64, error)
}
type Relay struct {
	manager      *networkfabric.Manager
	mailbox      Mailbox
	certs        *Certificates
	http         *http.Server
	https, token net.Listener
	ctx          context.Context
	cancel       context.CancelFunc
	done         chan struct{}
	errors       chan error
	wg           sync.WaitGroup
}

// OpenRelay binds both explicitly configured private endpoints before starting
// either. It owns listeners, not manager, certificates or storage.
func OpenRelay(parent context.Context, m *networkfabric.Manager, mb Mailbox, certs *Certificates, https, token netip.AddrPort) (*Relay, error) {
	if !privateIP(https.Addr()) {
		return nil, ErrEndpoint
	}
	return openRelay(parent, m, mb, certs, https, token)
}

// OpenTailnetRelay requires an explicit daemon and actual native local bind.
// No wildcard listener, userspace ingress configuration or route mutation.
func OpenTailnetRelay(ctx context.Context, m *networkfabric.Manager, mb Mailbox, certs *Certificates, https, token netip.AddrPort, binary, socket string) (*Relay, error) {
	if https.Addr() != token.Addr() {
		return nil, ErrEndpoint
	}
	if e := nt.ValidateLocalTailscaleIP(ctx, binary, socket, https.Addr()); e != nil {
		return nil, e
	}
	return openRelay(ctx, m, mb, certs, https, token)
}
func openRelay(parent context.Context, m *networkfabric.Manager, mb Mailbox, certs *Certificates, https, token netip.AddrPort) (*Relay, error) {
	if m == nil || mb == nil || certs == nil || certs.usage != x509.ExtKeyUsageServerAuth || https.Addr() != token.Addr() || https == token || https.Port() == 0 || token.Port() == 0 || certs.ip != https.Addr() {
		return nil, ErrEndpoint
	}
	if _, err := certs.Current(); err != nil {
		return nil, err
	}
	a, err := clipboarde2eeapi.NewAuthorizer(m)
	if err != nil {
		return nil, err
	}
	h, err := clipboarde2eeapi.NewHandler(a, m, mb)
	if err != nil {
		return nil, err
	}
	l, err := listenRelayExact(parent, https)
	if err != nil {
		return nil, err
	}
	t, err := listenRelayExact(parent, token)
	if err != nil {
		l.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: certs.Roots(), SessionTicketsDisabled: true, NextProtos: []string{"http/1.1"},
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { c, e := certs.Current(); return &c, e },
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return network.ErrIdentity
			}
			return ctx.Err()
		}}
	cfg.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		cloned := cfg.Clone()
		cloned.ClientCAs = certs.Roots()
		return cloned, nil
	}
	// Bound concurrent connections including stalled TLS handshakes/body reads.
	slots := make(chan struct{}, 32)
	limited := &boundedListener{Listener: l, slots: slots}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 12 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 16 << 10, TLSConfig: cfg, ErrorLog: log.New(io.Discard, "", 0), BaseContext: func(net.Listener) context.Context { return ctx }}
	srv.SetKeepAlivesEnabled(false)
	r := &Relay{manager: m, mailbox: mb, certs: certs, http: srv, https: l, token: t, ctx: ctx, cancel: cancel, done: make(chan struct{}), errors: make(chan error, 3)}
	r.wg.Add(3)
	go r.run(func() error { return srv.ServeTLS(limited, "", "") })
	go r.run(func() error { return r.serveTokens() })
	go r.run(func() error { return r.maintenance() })
	go func() { <-ctx.Done(); limited.Close(); t.Close(); r.wg.Wait(); close(r.done) }()
	return r, nil
}

// The foreground relay owns its two listeners and never mounts the shared
// management handler. Exact socket binding (no reuse-port or wildcard) is
// the admission check for collisions with other applications/installations.
func listenRelayExact(ctx context.Context, addr netip.AddrPort) (net.Listener, error) {
	if addr.Port() == 0 || addr.Addr().Zone() != "" || addr.Addr().Is4In6() || (!privateIP(addr.Addr()) && !nt.IsTailscaleIP(addr.Addr())) {
		return nil, ErrEndpoint
	}
	family := "tcp4"
	if addr.Addr().Is6() {
		family = "tcp6"
	}
	cfg := net.ListenConfig{Control: relaySocketControl}
	l, e := cfg.Listen(ctx, family, addr.String())
	if e != nil {
		return nil, e
	}
	actual, ok := l.Addr().(*net.TCPAddr)
	if !ok || actual.AddrPort() != addr {
		l.Close()
		return nil, ErrEndpoint
	}
	return l, nil
}

type boundedListener struct {
	net.Listener
	slots     chan struct{}
	closeOnce sync.Once
	closeErr  error
}

// Both the cancellation coordinator and http.Server.Shutdown own a
// reference to this listener. Closing the same native socket twice is
// normal shutdown, not a failed service lifecycle.
func (l *boundedListener) Close() error {
	l.closeOnce.Do(func() {
		l.closeErr = l.Listener.Close()
		if errors.Is(l.closeErr, net.ErrClosed) {
			l.closeErr = nil
		}
	})
	return l.closeErr
}

type boundedConn struct {
	net.Conn
	once  sync.Once
	slots chan struct{}
}

func (c *boundedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { <-c.slots })
	return err
}
func (l *boundedListener) Accept() (net.Conn, error) {
	for {
		c, e := l.Listener.Accept()
		if e != nil {
			return nil, e
		}
		select {
		case l.slots <- struct{}{}:
			return &boundedConn{Conn: c, slots: l.slots}, nil
		default:
			c.Close()
		}
	}
}
func (r *Relay) run(f func() error) {
	defer r.wg.Done()
	e := f()
	if r.ctx.Err() == nil {
		if e == nil {
			e = errors.New("clipboard_e2ee_worker_stopped")
		}
		r.errors <- e
		r.cancel()
	}
}
func (r *Relay) serveTokens() error {
	var wg sync.WaitGroup
	slots := make(chan struct{}, 16)
	defer wg.Wait()
	for {
		raw, e := r.token.Accept()
		if e != nil {
			return e
		}
		select {
		case slots <- struct{}{}:
		default:
			raw.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			defer raw.Close()
			stop := context.AfterFunc(r.ctx, func() { raw.Close() })
			defer stop()
			c, e := r.manager.Accept(r.ctx, raw, network.ClipboardE2EESyncService)
			if e != nil {
				return
			}
			defer c.Close()
			_ = c.ServeClipboardServiceToken(r.ctx)
		}()
	}
}
func (r *Relay) maintenance() error {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		ctx, cancel := context.WithTimeout(r.ctx, 8*time.Second)
		_, e := r.mailbox.PruneExpired(ctx)
		cancel()
		if e != nil {
			return e
		}
		select {
		case <-r.ctx.Done():
			return r.ctx.Err()
		case <-t.C:
		}
	}
}
func (r *Relay) Wait(ctx context.Context) error {
	select {
	case e := <-r.errors:
		return e
	case <-r.ctx.Done():
		select {
		case e := <-r.errors:
			return e
		default:
			return r.ctx.Err()
		}
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close joins HTTP handlers and dedicated token workers before callers close
// storage or clear the signing key. A timeout is not a successful shutdown.
func (r *Relay) Close(ctx context.Context) error {
	r.cancel()
	e := r.http.Shutdown(ctx)
	select {
	case <-r.done:
		// Preserve a worker failure that raced with the caller's Wait cancel.
		for {
			select {
			case failure := <-r.errors:
				e = errors.Join(e, failure)
			default:
				return e
			}
		}
	case <-ctx.Done():
		return errors.Join(e, ctx.Err())
	}
}

// TokenDial uses the explicitly paired same literal private IP; trust/scope
// is verified before connecting and the dedicated mTLS channel pins NodeID.
// This is direct TCP only, no path discovery, proxies, or fallback.
func TokenDial(m *networkfabric.Manager, store networkfabric.IdentityStore, issuer network.NodeID, endpoint netip.AddrPort) clipboarde2eeclient.DialTokenChannel {
	return func(ctx context.Context, target network.NodeID) (*networkfabric.Channel, error) {
		if target != issuer || !privateIP(endpoint.Addr()) || endpoint.Port() == 0 {
			return nil, ErrEndpoint
		}
		r, e := store.Get(ctx, target)
		if e != nil {
			return nil, e
		}
		if e = m.CheckClipboardServicePeer(ctx, target, r.Epoch); e != nil {
			return nil, e
		}
		raw, e := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", endpoint.String())
		if e != nil {
			return nil, e
		}
		return m.Dial(ctx, raw, target, network.ClipboardE2EESyncService)
	}
}

type DeviceStore interface {
	networkfabric.IdentityStore
	app.InboxStore
	app.ConfirmedKeySource
}

// NewDeviceClient composes the only explicitly selected direct private route.
func NewDeviceClient(ctx context.Context, m *networkfabric.Manager, s networkfabric.IdentityStore, issuer network.NodeID, https, token netip.AddrPort, certs *Certificates) (*clipboarde2eeclient.Client, error) {
	if m == nil || s == nil || certs == nil || certs.usage != x509.ExtKeyUsageClientAuth || https.Addr() != token.Addr() || https == token || !privateIP(https.Addr()) || https.Port() == 0 || token.Port() == 0 || !network.ValidNodeID(issuer) || issuer == m.NodeID() {
		return nil, ErrEndpoint
	}
	tr, e := s.Get(ctx, issuer)
	if e != nil {
		return nil, e
	}
	if e = m.CheckClipboardServicePeer(ctx, issuer, tr.Epoch); e != nil {
		return nil, e
	}
	client, err := clipboarde2eeclient.NewReloading("https://"+https.String(), m, issuer, certs.Current, certs.Roots(), TokenDial(m, s, issuer, token))
	if err != nil {
		return nil, err
	}
	client.SetRootsSupplier(certs.Roots)
	return client, nil
}

func OpenConsole(ctx context.Context, m *networkfabric.Manager, s DeviceStore, issuer network.NodeID, https, token netip.AddrPort, certs *Certificates) (*clipboardlocalui.Console, clipboardlocalui.Access, error) {
	c, e := NewDeviceClient(ctx, m, s, issuer, https, token, certs)
	if e != nil {
		return nil, clipboardlocalui.Access{}, e
	}
	return OpenDeviceConsole(ctx, m, s, c)
}

// OpenDeviceConsole accepts only the already composed pinned device client.
// It does not expose a remote console listener or choose another route.
func OpenDeviceConsole(ctx context.Context, m *networkfabric.Manager, s DeviceStore, c *clipboarde2eeclient.Client) (*clipboardlocalui.Console, clipboardlocalui.Access, error) {
	if m == nil || s == nil || c == nil || !c.OwnedBy(m) {
		return nil, clipboardlocalui.Access{}, network.ErrIdentity
	}
	codec, e := app.New(m.NodeID(), s)
	if e != nil {
		return nil, clipboardlocalui.Access{}, e
	}
	recv, e := app.NewReceiver(c, s, codec)
	if e != nil {
		return nil, clipboardlocalui.Access{}, e
	}
	return clipboardlocalui.Open(ctx, recv)
}
