package proxytransport

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

const (
	proxyBorrowProtocolVersion = 1
	proxyBorrowMaxControlBytes = 4096
)

// ErrProxyBorrowRejected reports that the peer rejected a proxy-borrow control
// request or returned a malformed frame.
var ErrProxyBorrowRejected = errors.New("proxytransport: fabric proxy-borrow rejected")

// ProxyBorrowRequest is the bounded JSON control header sent over an
// authenticated Fabric "proxy-borrow" channel. No Management Key or remote
// shell command is ever transmitted; authorization is enforced solely by
// Fabric mTLS peer identity and TrustRecord.AllowedServices["proxy-borrow"].
type ProxyBorrowRequest struct {
	Version  int    `json:"v"`
	Action   string `json:"action"` // "lease" | "connect" | "renew" | "release"
	Selector string `json:"selector,omitempty"`
	LeaseID  string `json:"leaseId,omitempty"`
}

// ProxyBorrowResponse is the bounded JSON control response for proxy-borrow.
type ProxyBorrowResponse struct {
	OK       bool   `json:"ok"`
	LeaseID  string `json:"leaseId,omitempty"`
	Name     string `json:"name,omitempty"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	Error    string `json:"error,omitempty"`
}

// FabricProxyLease describes an active proxy lease borrowed over Fabric mTLS.
type FabricProxyLease struct {
	ID       string
	Name     string
	Username string
	Password string
}

// ProxyBorrowBackend is the minimal server-side lease interface required by
// ServeProxyBorrow (satisfied directly by a thin adapter over *sshproxy.LeaseManager).
// Every operation receives the cryptographically authenticated Fabric peer NodeID
// so leases are strictly bound to their acquiring peer.
type ProxyBorrowBackend interface {
	Acquire(ctx context.Context, peer network.NodeID, selector string) (FabricProxyLease, error)
	Connect(ctx context.Context, peer network.NodeID, leaseID string) (net.Conn, error)
	Renew(peer network.NodeID, leaseID string) bool
	Release(peer network.NodeID, leaseID string) bool
}

// PeerScopedProxyBorrowBackend wraps a non-peer-aware lease implementation and
// enforces cryptographic peer->leaseID ownership in memory.
type PeerScopedProxyBorrowBackend struct {
	mu      sync.Mutex
	owners  map[string]network.NodeID
	acquire func(ctx context.Context, selector string) (FabricProxyLease, error)
	connect func(ctx context.Context, leaseID string) (net.Conn, error)
	renew   func(leaseID string) bool
	release func(leaseID string) bool
}

// NewPeerScopedProxyBorrowBackend creates a peer-scoped adapter over raw lease callbacks.
func NewPeerScopedProxyBorrowBackend(
	acquire func(ctx context.Context, selector string) (FabricProxyLease, error),
	connect func(ctx context.Context, leaseID string) (net.Conn, error),
	renew func(leaseID string) bool,
	release func(leaseID string) bool,
) *PeerScopedProxyBorrowBackend {
	return &PeerScopedProxyBorrowBackend{
		owners:  make(map[string]network.NodeID),
		acquire: acquire,
		connect: connect,
		renew:   renew,
		release: release,
	}
}

func (b *PeerScopedProxyBorrowBackend) Acquire(ctx context.Context, peer network.NodeID, selector string) (FabricProxyLease, error) {
	if b == nil || b.acquire == nil || !network.ValidNodeID(peer) {
		return FabricProxyLease{}, ErrProxyBorrowRejected
	}
	lease, err := b.acquire(ctx, selector)
	if err != nil {
		return FabricProxyLease{}, err
	}
	b.mu.Lock()
	b.owners[lease.ID] = peer
	b.mu.Unlock()
	return lease, nil
}

func (b *PeerScopedProxyBorrowBackend) owns(peer network.NodeID, leaseID string) bool {
	if !network.ValidNodeID(peer) || leaseID == "" {
		return false
	}
	b.mu.Lock()
	owner, ok := b.owners[leaseID]
	b.mu.Unlock()
	return ok && owner == peer
}

func (b *PeerScopedProxyBorrowBackend) Connect(ctx context.Context, peer network.NodeID, leaseID string) (net.Conn, error) {
	if b == nil || b.connect == nil || !b.owns(peer, leaseID) {
		return nil, ErrProxyBorrowRejected
	}
	return b.connect(ctx, leaseID)
}

func (b *PeerScopedProxyBorrowBackend) Renew(peer network.NodeID, leaseID string) bool {
	if b == nil || b.renew == nil || !b.owns(peer, leaseID) {
		return false
	}
	ok := b.renew(leaseID)
	if !ok {
		b.mu.Lock()
		delete(b.owners, leaseID)
		b.mu.Unlock()
	}
	return ok
}

func (b *PeerScopedProxyBorrowBackend) Release(peer network.NodeID, leaseID string) bool {
	if b == nil || b.release == nil || !b.owns(peer, leaseID) {
		return false
	}
	b.mu.Lock()
	delete(b.owners, leaseID)
	b.mu.Unlock()
	return b.release(leaseID)
}

func writeProxyBorrowFrame(w io.Writer, v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(payload) == 0 || len(payload) > proxyBorrowMaxControlBytes {
		return ErrProxyBorrowRejected
	}
	buf := make([]byte, 2+len(payload))
	binary.BigEndian.PutUint16(buf[:2], uint16(len(payload)))
	copy(buf[2:], payload)
	for len(buf) > 0 {
		n, err := w.Write(buf)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		buf = buf[n:]
	}
	return nil
}

func readProxyBorrowFrame(r io.Reader, dst any) error {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err
	}
	size := int(binary.BigEndian.Uint16(hdr[:]))
	if size <= 0 || size > proxyBorrowMaxControlBytes {
		return ErrProxyBorrowRejected
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(r, payload); err != nil {
		return err
	}
	if err := json.Unmarshal(payload, dst); err != nil {
		return ErrProxyBorrowRejected
	}
	return nil
}

// ParseLeaseCredentials extracts username and password from a lease ProxyURL.
func ParseLeaseCredentials(proxyURL string) (username, password string, err error) {
	parsed, parseErr := url.Parse(strings.TrimSpace(proxyURL))
	if parseErr != nil || parsed == nil || parsed.User == nil {
		return "", "", errors.New("proxytransport: lease URL missing credentials")
	}
	username = parsed.User.Username()
	password, ok := parsed.User.Password()
	if username == "" || !ok || password == "" {
		return "", "", errors.New("proxytransport: lease URL missing credentials")
	}
	return username, password, nil
}

// ServeProxyBorrow handles one authenticated Fabric "proxy-borrow" channel.
// For "lease", "renew", and "release", it replies with one JSON control frame.
// For "connect", after confirming the lease and replying {ok:true}, it pipes
// raw proxy stream bytes directly over the same Fabric mTLS channel.
func ServeProxyBorrow(ctx context.Context, ch *networkfabric.Channel, backend ProxyBorrowBackend) error {
	if ch == nil || backend == nil {
		return ErrProxyBorrowRejected
	}
	if ch.Service() != network.ServiceProxyBorrow {
		return network.ErrService
	}
	peer := ch.Peer()
	if !network.ValidNodeID(peer) {
		return network.ErrIdentity
	}
	if err := ch.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		return err
	}
	var req ProxyBorrowRequest
	if err := readProxyBorrowFrame(ch, &req); err != nil {
		return err
	}
	if req.Version != proxyBorrowProtocolVersion {
		_ = writeProxyBorrowFrame(ch, ProxyBorrowResponse{OK: false, Error: "unsupported_version"})
		return ErrProxyBorrowRejected
	}

	switch req.Action {
	case "lease":
		selector := strings.TrimSpace(req.Selector)
		if selector == "" || len(selector) > 256 || strings.ContainsAny(selector, "\r\n\x00") {
			_ = writeProxyBorrowFrame(ch, ProxyBorrowResponse{OK: false, Error: "invalid_selector"})
			return ErrProxyBorrowRejected
		}
		lease, err := backend.Acquire(ctx, peer, selector)
		if err != nil {
			_ = writeProxyBorrowFrame(ch, ProxyBorrowResponse{OK: false, Error: "proxy_unavailable"})
			return err
		}
		return writeProxyBorrowFrame(ch, ProxyBorrowResponse{
			OK:       true,
			LeaseID:  lease.ID,
			Name:     lease.Name,
			Username: lease.Username,
			Password: lease.Password,
		})

	case "renew":
		if !validBorrowLeaseID(req.LeaseID) {
			_ = writeProxyBorrowFrame(ch, ProxyBorrowResponse{OK: false, Error: "invalid_lease_id"})
			return ErrProxyBorrowRejected
		}
		if !backend.Renew(peer, req.LeaseID) {
			return writeProxyBorrowFrame(ch, ProxyBorrowResponse{OK: false, Error: "proxy_lease_expired"})
		}
		return writeProxyBorrowFrame(ch, ProxyBorrowResponse{OK: true, LeaseID: req.LeaseID})

	case "release":
		if !validBorrowLeaseID(req.LeaseID) {
			_ = writeProxyBorrowFrame(ch, ProxyBorrowResponse{OK: false, Error: "invalid_lease_id"})
			return ErrProxyBorrowRejected
		}
		if !backend.Release(peer, req.LeaseID) {
			return writeProxyBorrowFrame(ch, ProxyBorrowResponse{OK: false, Error: "proxy_lease_forbidden"})
		}
		return writeProxyBorrowFrame(ch, ProxyBorrowResponse{OK: true, LeaseID: req.LeaseID})

	case "connect":
		if !validBorrowLeaseID(req.LeaseID) {
			_ = writeProxyBorrowFrame(ch, ProxyBorrowResponse{OK: false, Error: "invalid_lease_id"})
			return ErrProxyBorrowRejected
		}
		upstream, err := backend.Connect(ctx, peer, req.LeaseID)
		if err != nil {
			_ = writeProxyBorrowFrame(ch, ProxyBorrowResponse{OK: false, Error: "proxy_lease_lost"})
			return err
		}
		defer upstream.Close()
		if err := writeProxyBorrowFrame(ch, ProxyBorrowResponse{OK: true, LeaseID: req.LeaseID}); err != nil {
			return err
		}
		if err := ch.SetDeadline(time.Time{}); err != nil {
			return err
		}
		stop := context.AfterFunc(ctx, func() {
			_ = ch.Close()
			_ = upstream.Close()
		})
		defer stop()
		relay(ch, upstream)
		return nil

	default:
		_ = writeProxyBorrowFrame(ch, ProxyBorrowResponse{OK: false, Error: "unknown_action"})
		return ErrProxyBorrowRejected
	}
}

func validBorrowLeaseID(id string) bool {
	return id != "" && len(id) <= 256 && !strings.ContainsAny(id, "/\\\r\n\x00 ")
}

// FabricProxyConnector borrows proxy leases and streams data over Network
// Fabric ServiceProxyBorrow without needing a remote Management Key or shell.
type FabricProxyConnector struct {
	dialer *networkfabric.ServiceDialer
	target network.NodeID
	policy networkfabric.RoutePolicy

	mu         sync.RWMutex
	closed     bool
	lastStream *networkfabric.DialedStream
	defaultID  string
}

// NewFabricProxyConnector creates a Fabric-backed proxy borrowing connector.
func NewFabricProxyConnector(dialer *networkfabric.ServiceDialer, target network.NodeID, policy networkfabric.RoutePolicy) (*FabricProxyConnector, error) {
	if dialer == nil {
		return nil, errors.New("proxytransport: fabric service dialer is required")
	}
	if !network.ValidNodeID(target) {
		return nil, network.ErrIdentity
	}
	return &FabricProxyConnector{
		dialer: dialer,
		target: target,
		policy: policy,
	}, nil
}

// LastStream returns the most recently established Fabric DialedStream for
// honest path evidence reporting.
func (c *FabricProxyConnector) LastStream() *networkfabric.DialedStream {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.lastStream
}

func (c *FabricProxyConnector) dialControl(ctx context.Context) (*networkfabric.DialedStream, error) {
	c.mu.RLock()
	closed := c.closed
	c.mu.RUnlock()
	if closed {
		return nil, ErrConnectorClosed
	}
	stream, err := c.dialer.DialService(ctx, c.target, network.ServiceProxyBorrow, c.policy)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.lastStream = stream
	c.mu.Unlock()
	return stream, nil
}

// Lease requests a task-scoped proxy lease from the trusted Fabric peer.
func (c *FabricProxyConnector) Lease(ctx context.Context, selector string) (FabricProxyLease, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		selector = "auto"
	}
	stream, err := c.dialControl(ctx)
	if err != nil {
		return FabricProxyLease{}, err
	}
	defer stream.Close()

	deadline := time.Now().Add(15 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = stream.SetDeadline(deadline)

	if err := writeProxyBorrowFrame(stream, ProxyBorrowRequest{
		Version:  proxyBorrowProtocolVersion,
		Action:   "lease",
		Selector: selector,
	}); err != nil {
		return FabricProxyLease{}, err
	}
	var resp ProxyBorrowResponse
	if err := readProxyBorrowFrame(stream, &resp); err != nil {
		return FabricProxyLease{}, err
	}
	if !resp.OK || !validBorrowLeaseID(resp.LeaseID) || resp.Username == "" || resp.Password == "" {
		if resp.Error != "" {
			return FabricProxyLease{}, fmt.Errorf("%w: %s", ErrProxyBorrowRejected, resp.Error)
		}
		return FabricProxyLease{}, ErrProxyBorrowRejected
	}
	c.mu.Lock()
	c.defaultID = resp.LeaseID
	c.mu.Unlock()
	return FabricProxyLease{
		ID:       resp.LeaseID,
		Name:     resp.Name,
		Username: resp.Username,
		Password: resp.Password,
	}, nil
}

// Connect opens a raw proxy stream bound to leaseID over Fabric mTLS.
func (c *FabricProxyConnector) Connect(ctx context.Context, leaseID string) (io.ReadWriteCloser, error) {
	conn, err := c.connectConn(ctx, leaseID)
	if err != nil {
		return nil, err
	}
	return conn, nil
}

func (c *FabricProxyConnector) connectConn(ctx context.Context, leaseID string) (net.Conn, error) {
	if !validBorrowLeaseID(leaseID) {
		return nil, ErrProxyBorrowRejected
	}
	stream, err := c.dialControl(ctx)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(15 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = stream.SetDeadline(deadline)
	if err := writeProxyBorrowFrame(stream, ProxyBorrowRequest{
		Version: proxyBorrowProtocolVersion,
		Action:  "connect",
		LeaseID: leaseID,
	}); err != nil {
		_ = stream.Close()
		return nil, err
	}
	var resp ProxyBorrowResponse
	if err := readProxyBorrowFrame(stream, &resp); err != nil {
		_ = stream.Close()
		return nil, err
	}
	if !resp.OK {
		_ = stream.Close()
		if resp.Error != "" {
			return nil, fmt.Errorf("%w: %s", ErrProxyBorrowRejected, resp.Error)
		}
		return nil, ErrProxyBorrowRejected
	}
	if err := stream.SetDeadline(time.Time{}); err != nil {
		_ = stream.Close()
		return nil, err
	}
	return stream.Channel, nil
}

// Renew extends leaseID on the Fabric peer.
func (c *FabricProxyConnector) Renew(ctx context.Context, leaseID string) error {
	if !validBorrowLeaseID(leaseID) {
		return ErrProxyBorrowRejected
	}
	stream, err := c.dialControl(ctx)
	if err != nil {
		return err
	}
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(10 * time.Second))
	if err := writeProxyBorrowFrame(stream, ProxyBorrowRequest{
		Version: proxyBorrowProtocolVersion,
		Action:  "renew",
		LeaseID: leaseID,
	}); err != nil {
		return err
	}
	var resp ProxyBorrowResponse
	if err := readProxyBorrowFrame(stream, &resp); err != nil {
		return err
	}
	if !resp.OK {
		if resp.Error != "" {
			return fmt.Errorf("%w: %s", ErrProxyBorrowRejected, resp.Error)
		}
		return ErrProxyBorrowRejected
	}
	return nil
}

// Release releases leaseID on the Fabric peer using a bounded background timeout.
// A nil error confirms the peer acknowledged release; an unavailable or rejected
// acknowledgement must not be presented as successful lease cleanup.
func (c *FabricProxyConnector) Release(leaseID string) (retErr error) {
	if c == nil || !validBorrowLeaseID(leaseID) {
		return ErrProxyBorrowRejected
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream, err := c.dialControl(ctx)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, stream.Close()) }()
	if err := stream.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	if err := writeProxyBorrowFrame(stream, ProxyBorrowRequest{
		Version: proxyBorrowProtocolVersion,
		Action:  "release",
		LeaseID: leaseID,
	}); err != nil {
		return err
	}
	var resp ProxyBorrowResponse
	if err := readProxyBorrowFrame(stream, &resp); err != nil {
		return err
	}
	if !resp.OK || resp.LeaseID != leaseID {
		return ErrProxyBorrowRejected
	}
	c.mu.Lock()
	if c.defaultID == leaseID {
		c.defaultID = ""
	}
	c.mu.Unlock()
	return nil
}

// DialTCP satisfies Connector using the most recently leased proxy ID.
func (c *FabricProxyConnector) DialTCP(ctx context.Context, _, _ string) (net.Conn, error) {
	c.mu.RLock()
	leaseID := c.defaultID
	c.mu.RUnlock()
	if leaseID == "" {
		return nil, ErrProxyBorrowRejected
	}
	return c.connectConn(ctx, leaseID)
}

// Close marks the connector closed; active streams remain owned by callers.
func (c *FabricProxyConnector) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	return nil
}

var _ Connector = (*FabricProxyConnector)(nil)
