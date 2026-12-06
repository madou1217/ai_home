// Package clipboarde2eeclient is a pinned, opt-in HTTP transport for opaque
// envelopes. It does not access clipboard content or legacy management keys.
package clipboarde2eeclient

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

type DialTokenChannel func(context.Context, network.NodeID) (*networkfabric.Channel, error)

type Client struct {
	endpoint      string
	local, issuer network.NodeID
	manager       *networkfabric.Manager
	cert          tls.Certificate
	certificate   func() (tls.Certificate, error)
	rootsMu       sync.RWMutex
	roots         *x509.CertPool
	rootsSupplier func() *x509.CertPool
	dial          DialTokenChannel
	paths         *networkfabric.ClipboardMailboxPaths
}

// New requires an explicit HTTPS origin and separately provisioned TLS client
// certificate for this device, CA roots and pinned server NodeID. No implicit
// system proxy, trust-on-first-use, URL credentials or legacy fallback.
func New(origin string, manager *networkfabric.Manager, issuer network.NodeID, cert tls.Certificate, roots *x509.CertPool, dial DialTokenChannel) (*Client, error) {
	if manager == nil || roots == nil || dial == nil || !network.ValidNodeID(issuer) || issuer == manager.NodeID() || len(cert.Certificate) == 0 {
		return nil, network.ErrIdentity
	}
	u, e := url.Parse(origin)
	if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || u.RawPath != "" || (u.Path != "" && u.Path != "/") {
		return nil, network.ErrUnsafeEndpoint
	}
	leaf, e := x509.ParseCertificate(cert.Certificate[0])
	if e != nil {
		return nil, network.ErrIdentity
	}
	pub, ok := leaf.PublicKey.(ed25519.PublicKey)
	if !ok {
		return nil, network.ErrIdentity
	}
	id, e := network.DeriveNodeID(pub)
	if e != nil || id != manager.NodeID() {
		return nil, network.ErrIdentity
	}
	return &Client{endpoint: "https://" + u.Host + wire.ItemsPath, local: id, issuer: issuer, manager: manager, cert: cert, roots: roots.Clone(), dial: dial}, nil
}

// NewReloading is the explicit certificate lifecycle entry. The supplier
// must return a validated certificate for the same device, and remain alive
// until all requests have joined. Invalid replacement denies new requests.
func NewReloading(origin string, m *networkfabric.Manager, issuer network.NodeID, supplier func() (tls.Certificate, error), roots *x509.CertPool, dial DialTokenChannel) (*Client, error) {
	if supplier == nil {
		return nil, network.ErrIdentity
	}
	cert, err := supplier()
	if err != nil {
		return nil, err
	}
	c, err := New(origin, m, issuer, cert, roots, dial)
	if err != nil {
		return nil, err
	}
	c.certificate = supplier
	c.cert = tls.Certificate{}
	return c, nil
}

// NewRegisteredReloading is the paired-registry mode. Both the token and
// HTTPS connections must use the selected path snapshots; there is no direct
// TCP fallback. The existing explicit direct constructor is unchanged.
func NewRegisteredReloading(m *networkfabric.Manager, paths *networkfabric.ClipboardMailboxPaths, supplier func() (tls.Certificate, error), roots *x509.CertPool) (*Client, error) {
	if m == nil || !paths.OwnedBy(m) {
		return nil, network.ErrIdentity
	}
	c, e := NewReloading("https://"+paths.HTTPSAddress().String(), m, paths.Issuer(), supplier, roots, paths.DialToken)
	if e != nil {
		return nil, e
	}
	c.paths = paths
	return c, nil
}

// SetRootsSupplier attaches a live root CA pool supplier (for example
// Certificates.Roots after a SIGHUP/explicit CA reload).
func (c *Client) SetRootsSupplier(supplier func() *x509.CertPool) {
	if c == nil {
		return
	}
	c.rootsMu.Lock()
	c.rootsSupplier = supplier
	c.rootsMu.Unlock()
}

func (c *Client) activeRoots() *x509.CertPool {
	c.rootsMu.RLock()
	supplier := c.rootsSupplier
	static := c.roots
	c.rootsMu.RUnlock()
	if supplier != nil {
		if dynamic := supplier(); dynamic != nil {
			return dynamic
		}
	}
	return static
}

type StatusError struct{ Code int }

func (e StatusError) Error() string { return fmt.Sprintf("clipboard_e2ee_http_status_%d", e.Code) }

var ErrTransport = errors.New("clipboard_e2ee_transport_failed")

// Preserve authorization/TLS identity failures so an automatic poller
// cannot treat a bad pinned issuer or invalid certificate as an outage.
// Do not return raw URL, response body or credentials.
func transportError(err error) error {
	for _, known := range []error{network.ErrIdentity, network.ErrEncryption, network.ErrTrust, network.ErrRevoked, network.ErrService, network.ErrEpoch, network.ErrUnsafeEndpoint, network.ErrClipboardServiceToken, network.ErrEgress, network.ErrPathMode, network.ErrPath, network.ErrEvidence, wire.ErrEnvelope, wire.ErrOutboxLease, wire.ErrOutboxConflict, context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, known) {
			return known
		}
	}
	var certErr *tls.CertificateVerificationError
	if errors.As(err, &certErr) {
		return network.ErrIdentity
	}
	return ErrTransport
}

func (c *Client) request(ctx context.Context, op network.ClipboardSyncOperation, body []byte, after int64, dst any, acceptedEpoch *uint64, expectedEpoch uint64, preflight func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	if c.paths != nil {
		if e := c.paths.Check(ctx, expectedEpoch); e != nil {
			return e
		}
	}
	cert := c.cert
	if c.certificate != nil {
		var e error
		cert, e = c.certificate()
		if e != nil {
			return network.ErrIdentity
		}
		if len(cert.Certificate) == 0 {
			return network.ErrIdentity
		}
		leaf, e := x509.ParseCertificate(cert.Certificate[0])
		if e != nil {
			return network.ErrIdentity
		}
		pub, ok := leaf.PublicKey.(ed25519.PublicKey)
		if !ok {
			return network.ErrIdentity
		}
		id, e := network.DeriveNodeID(pub)
		if e != nil || id != c.local {
			return network.ErrIdentity
		}
	}
	ch, e := c.dial(ctx, c.issuer)
	if e != nil {
		return transportError(e)
	}
	if ch == nil {
		return ErrTransport
	}
	defer ch.Close()
	if ch.Peer() != c.issuer || ch.Service() != network.ClipboardE2EESyncService {
		return network.ErrIdentity
	}
	epoch := ch.Epoch()
	if expectedEpoch != 0 && epoch != expectedEpoch {
		return network.ErrEpoch
	}
	if c.paths != nil {
		if e := c.paths.Check(ctx, epoch); e != nil {
			return e
		}
	}
	token, expires, e := ch.RequestClipboardServiceToken(ctx, op)
	if e != nil {
		var nerr net.Error
		if errors.Is(e, io.EOF) || errors.Is(e, io.ErrUnexpectedEOF) || errors.As(e, &nerr) {
			return transportError(e)
		}
		return e
	}
	if expires <= time.Now().Unix() {
		return network.ErrClipboardServiceToken
	}
	if e = c.manager.CheckClipboardServicePeer(ctx, c.issuer, epoch); e != nil {
		return e
	}
	activeRoots := c.activeRoots()
	tc := &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: activeRoots, Certificates: []tls.Certificate{cert}, SessionTicketsDisabled: true,
		VerifyConnection: func(s tls.ConnectionState) error {
			if len(s.PeerCertificates) == 0 || len(s.VerifiedChains) == 0 {
				return network.ErrIdentity
			}
			pub, ok := s.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
			if !ok {
				return network.ErrIdentity
			}
			id, e := network.DeriveNodeID(pub)
			if e != nil || id != c.issuer {
				return network.ErrIdentity
			}
			if err := c.manager.CheckClipboardServicePeer(ctx, c.issuer, epoch); err != nil {
				return err
			}
			if preflight != nil {
				return preflight(ctx)
			}
			return nil
		}}
	transport := &http.Transport{TLSClientConfig: tc, DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext, TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 10 * time.Second, DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16384}
	if c.paths != nil {
		// Never let net/http dial a raw TCP fallback when using registered paths.
		transport.DialContext = func(context.Context, string, string) (net.Conn, error) { return nil, network.ErrPath }
		transport.DialTLSContext = func(dialCtx context.Context, netw, addr string) (net.Conn, error) {
			if netw != "tcp" {
				return nil, network.ErrPath
			}
			conn, e := c.paths.DialHTTPS(dialCtx, addr, epoch, activeRoots, cert)
			if e != nil {
				return nil, e
			}
			if e = c.paths.Check(dialCtx, epoch); e == nil && preflight != nil {
				e = preflight(dialCtx)
			}
			if e != nil {
				conn.Close()
				return nil, e
			}
			return conn, nil
		}
	}
	defer transport.CloseIdleConnections()
	httpClient := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	method := http.MethodGet
	var reader io.Reader
	if op == network.ClipboardSyncPush {
		method = http.MethodPost
		reader = bytes.NewReader(body)
	}
	req, e := http.NewRequestWithContext(ctx, method, c.endpoint, reader)
	if e != nil {
		return ErrTransport
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if op == network.ClipboardSyncPush {
		req.Header.Set("Content-Type", "application/json")
	} else {
		req.Header.Set(wire.CursorHeader, strconv.FormatInt(after, 10))
	}
	if preflight != nil {
		if e = preflight(ctx); e != nil {
			return e
		}
	}
	if c.paths != nil {
		if e = c.paths.Check(ctx, epoch); e != nil {
			return e
		}
	}
	resp, e := httpClient.Do(req)
	if e != nil {
		return transportError(e)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return StatusError{resp.StatusCode}
	}
	if resp.Header.Get("Content-Type") != "application/json" || resp.Header.Get("Content-Encoding") != "" || resp.ContentLength > wire.MaxPageJSON {
		return wire.ErrEnvelope
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, wire.MaxPageJSON+1))
	if e != nil || len(b) > wire.MaxPageJSON {
		return ErrTransport
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if e = dec.Decode(dst); e != nil {
		return wire.ErrEnvelope
	}
	var extra any
	if e = dec.Decode(&extra); e != io.EOF {
		return wire.ErrEnvelope
	}
	if e = c.manager.CheckClipboardServicePeer(ctx, c.issuer, epoch); e != nil {
		return e
	}
	if c.paths != nil {
		if e = c.paths.Check(ctx, epoch); e != nil {
			return e
		}
	}
	if acceptedEpoch != nil {
		*acceptedEpoch = epoch
	}
	return nil
}

func (c *Client) Push(ctx context.Context, e wire.Envelope) (int64, error) {
	if e.Header.Sender != c.local || e.Header.Recipient == c.issuer {
		return 0, wire.ErrEnvelope
	}
	if err := e.Validate(time.Now()); err != nil {
		return 0, err
	}
	raw, err := json.Marshal(e)
	if err != nil || len(raw) > wire.MaxEnvelopeJSON {
		return 0, wire.ErrEnvelope
	}
	var receipt wire.PushReceipt
	if err = c.request(ctx, network.ClipboardSyncPush, raw, 0, &receipt, nil, 0, nil); err != nil {
		return 0, err
	}
	if receipt.Cursor <= 0 {
		return 0, wire.ErrEnvelope
	}
	return receipt.Cursor, nil
}
func (c *Client) Issuer() network.NodeID { return c.issuer }

// OwnedBy binds a composed client to its local manager.
func (c *Client) OwnedBy(m *networkfabric.Manager) bool {
	return c != nil && m != nil && c.manager == m
}

func (c *Client) Pull(ctx context.Context, after int64) ([]wire.Item, error) {
	items, _, err := c.PullWithEpoch(ctx, after)
	return items, err
}

// PullWithEpoch returns the local issuer trust epoch of the actual
// authenticated request for the device inbox transaction.
func (c *Client) PullWithEpoch(ctx context.Context, after int64) ([]wire.Item, uint64, error) {
	if after < 0 {
		return nil, 0, wire.ErrEnvelope
	}
	var page wire.PullPage
	var epoch uint64
	if err := c.request(ctx, network.ClipboardSyncPull, nil, after, &page, &epoch, 0, nil); err != nil {
		return nil, 0, err
	}
	if page.Items == nil || len(page.Items) > wire.MaxPageItems {
		return nil, 0, wire.ErrEnvelope
	}
	for _, item := range page.Items {
		if item.Cursor <= after || item.Envelope.Header.Recipient != c.local || item.Envelope.Validate(time.Now()) != nil {
			return nil, 0, wire.ErrEnvelope
		}
		after = item.Cursor
	}
	return page.Items, epoch, nil
}

// UsesRegisteredPaths reports the explicitly selected paired path mode.
func (c *Client) UsesRegisteredPaths() bool { return c != nil && c.paths != nil }
