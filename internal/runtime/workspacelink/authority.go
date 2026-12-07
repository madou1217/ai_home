package workspacelink

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxRetiredControllers = 256

type generation struct {
	ctx           context.Context
	cancel        context.CancelFunc
	offer         frame
	config        *tls.Config
	managementKey string
}

func (g *generation) dial(ctx context.Context) (net.Conn, error) {
	dialer := &tls.Dialer{Config: g.config}
	// Retiring this generation must also interrupt a handshake already in flight.
	dialCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(g.ctx, cancel)
	defer stop()
	defer cancel()
	c, err := dialer.DialContext(dialCtx, "tcp", g.offer.Address)
	if err != nil {
		return nil, err
	}
	if err := authenticateProfile(dialCtx, c.(*tls.Conn), g.managementKey, false); err != nil {
		_ = c.Close()
		return nil, err
	}
	return owned(g.ctx, c), nil
}

type Authority struct {
	ctx           context.Context
	cancel        context.CancelFunc
	listener      net.Listener
	dir           string
	cert          tls.Certificate
	address       string
	managementKey string
	verify        VerifyHub

	mu             sync.Mutex
	identity       identity
	server         string
	active         *generation
	retired        map[string]struct{}
	lastOwner      string
	lastGeneration uint64
	nextTicket     uint64
	committed      uint64
	changed        chan struct{}
	workers        sync.WaitGroup
}

// Listen creates one private Unix socket. Only the owning SSH login can
// offer a data generation. Connector HTTP/WS sockets are never accepted here.
func Listen(ctx context.Context, address, managementKey, workspace, connector string, verify VerifyHub) (*Authority, error) {
	cert, err := certificate(authorityName)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", dirPrefix)
	if err != nil {
		return nil, err
	}
	socket := filepath.Join(dir, socketName)
	if !ControlPath(socket) {
		_ = os.Remove(dir)
		return nil, errors.New("workspace link needs a short absolute Unix temporary directory")
	}
	ln, err := net.Listen("unix", socket)
	if err != nil {
		_ = os.Remove(dir)
		return nil, err
	}
	if err = os.Chmod(socket, 0600); err != nil {
		_ = ln.Close()
		_ = os.Remove(dir)
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	a := &Authority{ctx: ctx, cancel: cancel, listener: ln, dir: dir, cert: cert, address: address, managementKey: managementKey, verify: verify,
		identity: identity{workspace, connector}, retired: make(map[string]struct{}), changed: make(chan struct{})}
	a.workers.Add(1)
	go a.accept()
	return a, nil
}

func (a *Authority) Socket() string { return a.listener.Addr().String() }
func (a *Authority) SetIdentity(workspace, connector string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.identity = identity{workspace, connector}
}
func (a *Authority) Client() *http.Client { return HTTPClient(a.address, a.dial) }
func (a *Authority) Close() {
	a.cancel()
	_ = a.listener.Close()
	a.workers.Wait()
	_ = os.Remove(a.dir)
}

func (a *Authority) current(ctx context.Context) (*generation, error) {
	for {
		a.mu.Lock()
		g, changed := a.active, a.changed
		a.mu.Unlock()
		if g != nil && g.ctx.Err() == nil {
			return g, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-a.ctx.Done():
			return nil, a.ctx.Err()
		case <-changed:
		}
	}
}
func (a *Authority) WaitReady(ctx context.Context) error { _, err := a.current(ctx); return err }
func (a *Authority) dial(ctx context.Context) (net.Conn, error) {
	g, err := a.current(ctx)
	if err != nil {
		return nil, err
	}
	return g.dial(ctx)
}

func (a *Authority) accept() {
	defer a.workers.Done()
	slots := make(chan struct{}, 12)
	for {
		c, err := a.listener.Accept()
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
		default:
			_ = c.Close()
			continue
		}
		a.workers.Add(1)
		go func() {
			defer a.workers.Done()
			defer func() { <-slots }()
			defer c.Close()
			stop := context.AfterFunc(a.ctx, func() { _ = c.Close() })
			defer stop()
			a.control(c)
		}()
	}
}

func validOffer(f frame) bool {
	h, p, err := net.SplitHostPort(f.Address)
	if err != nil || (h != "127.0.0.1" && h != "::1") {
		return false
	}
	port, err := strconv.Atoi(p)
	return err == nil && port >= 1 && port <= 65535 && f.Kind == "offer-v1" && f.Owner != "" && len(f.Owner) <= 64 &&
		f.Generation > 0 && f.Server != "" && len(f.Server) <= 256 && len(f.Cert) > 0
}

// A previous controller stays retired even when its successor goes offline.
// Bound this installation-lifetime history without evicting old identities.
func (a *Authority) rejection(f frame) string {
	if _, retired := a.retired[f.Owner]; retired {
		return "reject-retired-controller"
	}
	if (a.server != "" && a.server != f.Server) || (a.active != nil && a.active.offer.Owner != f.Owner) ||
		(a.lastOwner == f.Owner && f.Generation <= a.lastGeneration) {
		return "reject-identity-or-owner"
	}
	if a.lastOwner != "" && a.lastOwner != f.Owner && len(a.retired) >= maxRetiredControllers {
		return "reject-controller-limit"
	}
	return ""
}

// OpenSSH's port-allocation reply contains the port, not the kernel bind
// address. GatewayPorts policy can change the requested bind. On Linux,
// admit only an observed exact loopback listener and no public listener on
// that port in either family. This is checked once per offered generation.
func listenerRejection(address string) string {
	host, port, _ := net.SplitHostPort(address) // already checked by validOffer
	number, _ := strconv.Atoi(port)
	want := net.ParseIP(host)
	portHex := fmt.Sprintf("%04X", number)
	found := false
	for _, name := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		f, err := os.Open(name)
		if err != nil {
			return "reject-listener-unverified"
		}
		const maxTable = 8 << 20
		limited := &io.LimitedReader{R: f, N: maxTable + 1}
		lines := bufio.NewScanner(limited)
		for lines.Scan() {
			fields := strings.Fields(lines.Text())
			if len(fields) < 4 || fields[3] != "0A" {
				continue
			}
			raw, p, ok := strings.Cut(fields[1], ":")
			if !ok || p != portHex {
				continue
			}
			ip, err := hex.DecodeString(raw)
			if err != nil || (len(ip) != net.IPv4len && len(ip) != net.IPv6len) {
				_ = f.Close()
				return "reject-listener-unverified"
			}
			// Linux renders every 32-bit address word in host byte order.
			for i := 0; i < len(ip); i += 4 {
				n := binary.BigEndian.Uint32(ip[i : i+4])
				binary.NativeEndian.PutUint32(ip[i:i+4], n)
			}
			if !net.IP(ip).IsLoopback() {
				_ = f.Close()
				return "reject-public-listener"
			}
			found = found || net.IP(ip).Equal(want)
		}
		err = lines.Err()
		_ = f.Close()
		if err != nil || limited.N == 0 {
			return "reject-listener-unverified"
		}
	}
	if !found {
		return "reject-listener-unverified"
	}
	return ""
}

func (a *Authority) notify() {
	close(a.changed)
	a.changed = make(chan struct{})
}

func (a *Authority) control(c net.Conn) {
	_ = c.SetDeadline(time.Now().Add(admissionTimeout))
	f, err := readFrame(c)
	if err != nil || !validOffer(f) {
		return
	}
	a.mu.Lock()
	reject := a.rejection(f)
	a.nextTicket++
	ticket, id := a.nextTicket, a.identity
	a.mu.Unlock()
	if reject == "" {
		reject = listenerRejection(f.Address)
	}
	if reject != "" {
		_ = writeFrame(c, frame{Kind: reject})
		return
	}
	tlsCfg, err := peerTLS(a.cert, f.Cert, hubName)
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(a.ctx)
	g := &generation{ctx: ctx, cancel: cancel, offer: f, config: tlsCfg, managementKey: a.managementKey}
	defer cancel()
	if err = writeFrame(c, frame{Kind: "authority-v1", Cert: a.cert.Certificate[0]}); err != nil {
		return
	}
	verifyCtx, end := context.WithTimeout(ctx, admissionTimeout)
	hc := HTTPClient(a.address, g.dial)
	server, err := a.verify(verifyCtx, hc, id.Workspace, id.Connector)
	hc.CloseIdleConnections()
	end()
	if err != nil || server != f.Server {
		_ = writeFrame(c, frame{Kind: "reject-hub-or-workspace"})
		return
	}
	a.mu.Lock()
	if a.ctx.Err() != nil || ticket <= a.committed || id != a.identity || a.rejection(f) != "" {
		a.mu.Unlock()
		_ = writeFrame(c, frame{Kind: "reject-superseded"})
		return
	}
	old := a.active
	a.active = g
	a.committed = ticket
	if a.lastOwner != "" && a.lastOwner != f.Owner {
		a.retired[a.lastOwner] = struct{}{}
	}
	a.server, a.lastOwner, a.lastGeneration = server, f.Owner, f.Generation
	a.notify()
	a.mu.Unlock()
	if old != nil {
		old.cancel()
	}
	// A late EOF from the retired controller may only retire its own streams.
	defer func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.active == g {
			a.active = nil
			a.notify()
		}
	}()
	stopControl := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stopControl()
	if err = writeFrame(c, frame{Kind: "ready", Server: server}); err != nil {
		return
	}
	for {
		_ = c.SetDeadline(time.Now().Add(idleTimeout))
		ping, err := readFrame(c)
		if err != nil || ping.Kind != "ping" {
			return
		}
		if err = writeFrame(c, frame{Kind: "pong"}); err != nil {
			return
		}
	}
}

func expect(r net.Conn, kind string) (frame, error) {
	f, err := readFrame(r)
	if err != nil {
		return frame{}, err
	}
	if f.Kind != kind {
		switch f.Kind {
		case "reject-retired-controller":
			return frame{}, errRetiredController
		case "reject-controller-limit":
			return frame{}, errControllerLimit
		case "reject-identity-or-owner", "reject-hub-or-workspace", "reject-superseded", "reject-listener-unverified", "reject-public-listener":
			return frame{}, fmt.Errorf("workspace SSH link: %s", f.Kind)
		default:
			return frame{}, errors.New("unexpected workspace SSH link response")
		}
	}
	return f, nil
}
