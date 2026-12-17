package proxyingress

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// Ingress owns loopback HTTP and/or SOCKS5 listeners. URLs returned by the
// accessors embed credentials and must not be logged. Close is idempotent.
type Ingress struct {
	// upstreamMu guards the lease token and dial function so a long-running
	// entry can replace its upstream without closing listeners. Readers always
	// take the current values; a rotation never leaves a half-swapped pair.
	upstreamMu         sync.RWMutex
	dial               Dial
	ensureUpstreamFn   func(ctx context.Context) error
	credentials        Credentials
	authorization      string
	authorizationValue string
	maxHeaderBytes     int
	allowAnonymous     bool
	handshakeTimeout   time.Duration
	dialTimeout        time.Duration
	shutdownTimeout    time.Duration

	privateHTTPAuth string
	httpTransport   *http.Transport
	httpServer      *http.Server
	httpListener    net.Listener
	socksListener   net.Listener
	httpAddress     string
	socksAddress    string
	httpURL         string
	socksURL        string

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	mu       sync.Mutex
	closed   bool
	reserved bool
	clients  map[*trackedConn]struct{}
	streams  map[*trackedStream]struct{}
	wg       sync.WaitGroup

	active    atomic.Int64
	closeOnce sync.Once
	closeErr  error
}

// Start binds the requested loopback listeners and begins serving. The parent
// context controls the lifetime; canceling it closes the ingress.
func Start(ctx context.Context, config Config) (*Ingress, error) {
	normalized, err := normalizeConfig(config)
	if err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}

	lifetime, cancel := context.WithCancel(ctx)
	encoded := encodeBasic(normalized.Credentials)
	ingress := &Ingress{
		dial:               normalized.Dial,
		ensureUpstreamFn:   normalized.EnsureUpstream,
		credentials:        normalized.Credentials,
		authorization:      "Basic " + encoded,
		authorizationValue: encoded,
		maxHeaderBytes:     normalized.MaxHeaderBytes,
		allowAnonymous:     normalized.AllowAnonymous,
		handshakeTimeout:   normalized.HandshakeTimeout,
		dialTimeout:        normalized.DialTimeout,
		shutdownTimeout:    normalized.ShutdownTimeout,
		ctx:                lifetime,
		cancel:             cancel,
		done:               make(chan struct{}),
		clients:            map[*trackedConn]struct{}{},
		streams:            map[*trackedStream]struct{}{},
	}

	var httpListener net.Listener
	var socksListener net.Listener
	if normalized.HTTP {
		httpListener, err = net.Listen("tcp", normalized.HTTPListenAddress)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("proxyingress: listen http: %w", err)
		}
	}
	if normalized.SOCKS5 {
		socksListener, err = net.Listen("tcp", normalized.SOCKSListenAddress)
		if err != nil {
			if httpListener != nil {
				_ = httpListener.Close()
			}
			cancel()
			return nil, fmt.Errorf("proxyingress: listen socks5: %w", err)
		}
	}

	ingress.httpListener = httpListener
	ingress.socksListener = socksListener
	if httpListener != nil {
		ingress.httpAddress = httpListener.Addr().String()
		local := normalized.Credentials
		if normalized.PrivateHTTP {
			local = Credentials{Username: "aih", Password: rand.Text()}
			ingress.privateHTTPAuth = encodeBasic(local)
		}
		ingress.httpURL = credentialURL("http", ingress.httpAddress, local, normalized.AllowAnonymous)
		ingress.httpServer = &http.Server{
			Handler:           http.HandlerFunc(ingress.serveHTTP),
			ReadHeaderTimeout: normalized.HandshakeTimeout,
			MaxHeaderBytes:    normalized.MaxHeaderBytes,
		}
		ingress.httpTransport = ingress.newHTTPTransport()
	}
	if socksListener != nil {
		ingress.socksAddress = socksListener.Addr().String()
		ingress.socksURL = credentialURL("socks5", ingress.socksAddress, normalized.Credentials, normalized.AllowAnonymous)
	}

	go ingress.watch(lifetime)
	if ingress.httpServer != nil {
		listener := &trackingListener{Listener: ingress.httpListener, ingress: ingress}
		go func() {
			_ = ingress.httpServer.Serve(listener)
		}()
	}
	if ingress.socksListener != nil {
		go ingress.serveSOCKS()
	}
	return ingress, nil
}

func (i *Ingress) watch(ctx context.Context) {
	select {
	case <-ctx.Done():
		_ = i.Close()
	case <-i.done:
	}
}

// UpdateUpstream swaps the lease credentials and dial function in place.
// Listeners and client URLs stay intact; only new connections use the new
// upstream. This is what makes first-request recovery possible after a server
// restart: the failing CONNECT can wait for this swap and retry.
func (i *Ingress) UpdateUpstream(credentials Credentials, dial Dial) error {
	if i == nil {
		return ErrClosed
	}
	if err := validateCredentials(credentials); err != nil {
		return err
	}
	if dial == nil {
		return errors.New("proxyingress: dial is required")
	}
	encoded := encodeBasic(credentials)
	i.upstreamMu.Lock()
	i.credentials = credentials
	i.authorization = "Basic " + encoded
	i.authorizationValue = encoded
	i.dial = dial
	i.upstreamMu.Unlock()
	return nil
}

func (i *Ingress) currentDial() Dial {
	i.upstreamMu.RLock()
	defer i.upstreamMu.RUnlock()
	return i.dial
}

func (i *Ingress) ensureUpstream(ctx context.Context) error {
	i.upstreamMu.RLock()
	fn := i.ensureUpstreamFn
	i.upstreamMu.RUnlock()
	if fn == nil {
		return nil
	}
	return fn(ctx)
}

func (i *Ingress) currentCredentials() Credentials {
	i.upstreamMu.RLock()
	defer i.upstreamMu.RUnlock()
	return i.credentials
}

func (i *Ingress) currentAuthorization() string {
	i.upstreamMu.RLock()
	defer i.upstreamMu.RUnlock()
	return i.authorization
}

func (i *Ingress) currentAuthorizationValue() string {
	if i.privateHTTPAuth != "" {
		return i.privateHTTPAuth
	}
	i.upstreamMu.RLock()
	defer i.upstreamMu.RUnlock()
	return i.authorizationValue
}

// HTTPAddress returns the loopback host:port of the HTTP listener, or "" when
// HTTP is disabled.
func (i *Ingress) HTTPAddress() string {
	if i == nil {
		return ""
	}
	return i.httpAddress
}

// SOCKS5Address returns the loopback host:port of the SOCKS5 listener, or ""
// when SOCKS5 is disabled.
func (i *Ingress) SOCKS5Address() string {
	if i == nil {
		return ""
	}
	return i.socksAddress
}

// HTTPURL returns the authenticated HTTP proxy URL, or "" when HTTP is
// disabled. The URL embeds credentials and must never be logged.
func (i *Ingress) HTTPURL() string {
	if i == nil {
		return ""
	}
	return i.httpURL
}

// SOCKS5URL returns the authenticated SOCKS5 proxy URL, or "" when SOCKS5 is
// disabled. The URL embeds credentials and must never be logged.
func (i *Ingress) SOCKS5URL() string {
	if i == nil {
		return ""
	}
	return i.socksURL
}

// ReserveIdle serializes the last connection check with HTTP and SOCKS5
// admission. Resuming leaves both original listener addresses intact.
func (i *Ingress) ReserveIdle(hold bool) (resume func(), ok bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.closed || i.reserved || len(i.clients) != 0 {
		return nil, false
	}
	if !hold {
		return nil, true
	}
	i.reserved = true
	return func() { i.mu.Lock(); i.reserved = false; i.mu.Unlock() }, true
}

// ActiveConnections reports the number of live client proxy connections.
func (i *Ingress) ActiveConnections() int {
	if i == nil {
		return 0
	}
	return int(i.active.Load())
}

// Close stops both listeners, closes live connections, and waits for handlers.
// Repeated calls return the same result.
func (i *Ingress) Close() error {
	if i == nil {
		return nil
	}
	i.closeOnce.Do(func() {
		i.cancel()
		i.mu.Lock()
		i.closed = true
		i.mu.Unlock()
		close(i.done)

		if i.httpServer != nil {
			_ = i.httpServer.Close()
		}
		if i.socksListener != nil {
			_ = i.socksListener.Close()
		}
		if i.httpTransport != nil {
			i.httpTransport.CloseIdleConnections()
		}

		i.mu.Lock()
		clients := make([]*trackedConn, 0, len(i.clients))
		for connection := range i.clients {
			clients = append(clients, connection)
		}
		streams := make([]*trackedStream, 0, len(i.streams))
		for stream := range i.streams {
			streams = append(streams, stream)
		}
		i.mu.Unlock()

		// Bound the whole drain: a misbehaving stream Close must not make
		// Ingress.Close hang past ShutdownTimeout.
		drained := make(chan struct{})
		go func() {
			for _, connection := range clients {
				_ = connection.Close()
			}
			for _, stream := range streams {
				_ = stream.Close()
			}
			i.wg.Wait()
			close(drained)
		}()
		select {
		case <-drained:
		case <-time.After(i.shutdownTimeout):
			i.closeErr = ErrShutdownTimeout
		}
	})
	return i.closeErr
}

func (i *Ingress) isClosed() bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.closed
}

func (i *Ingress) serveSOCKS() {
	for {
		connection, err := i.socksListener.Accept()
		if err != nil {
			if i.isClosed() || errors.Is(err, net.ErrClosed) {
				return
			}
			// A transient accept failure must not spin or stop the listener.
			time.Sleep(10 * time.Millisecond)
			continue
		}
		tracked, ok := i.trackClient(connection)
		if !ok {
			continue
		}
		go func() {
			defer tracked.Close()
			i.serveSOCKSConn(tracked)
		}()
	}
}
