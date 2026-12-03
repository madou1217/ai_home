package networkfabric

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/netip"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

// ClipboardMailboxPaths is an immutable, explicitly selected pair of
// registry candidates. Both channels target the same trusted issuer and
// adapter/mode, on different ports. It cannot discover or fall back.
type ClipboardMailboxPaths struct {
	d            *Dialer
	https, token network.Candidate
	address      netip.AddrPort
}

func NewClipboardMailboxPaths(d *Dialer, issuer network.NodeID, httpsID, tokenID network.PathID) (*ClipboardMailboxPaths, error) {
	if d == nil || !network.ValidNodeID(issuer) || issuer == d.manager.NodeID() {
		return nil, network.ErrIdentity
	}
	if httpsID == tokenID {
		return nil, network.ErrPath
	}
	h, e := d.registry.Get(httpsID)
	if e != nil {
		return nil, e
	}
	t, e := d.registry.Get(tokenID)
	if e != nil {
		return nil, e
	}
	for _, c := range []network.Candidate{h, t} {
		if c.Source != d.manager.NodeID() || c.Target != issuer {
			return nil, network.ErrIdentity
		}
		if c.Service != network.ClipboardE2EESyncService {
			return nil, network.ErrService
		}
		if d.adapters[c.Transport] == nil {
			return nil, network.ErrPath
		}
	}
	if h.Mode != t.Mode || h.Transport != t.Transport {
		return nil, network.ErrPathMode
	}
	ha, e := netip.ParseAddrPort(h.Endpoint)
	if e != nil {
		return nil, network.ErrPath
	}
	ta, e := netip.ParseAddrPort(t.Endpoint)
	if e != nil {
		return nil, network.ErrPath
	}
	ip := ha.Addr()
	if ha.String() != h.Endpoint || ta.String() != t.Endpoint || ip != ta.Addr() || ha.Port() == 0 || ta.Port() == 0 || ha == ta || ip.Zone() != "" || ip.Is4In6() {
		return nil, network.ErrPath
	}
	switch h.Transport {
	case "tcp":
		if h.Mode != network.TCP || (!ip.IsPrivate() && !ip.IsLoopback()) {
			return nil, network.ErrPathMode
		}
	case "tailscale":
		if h.Mode != network.TailscaleStream || (!netip.MustParsePrefix("100.64.0.0/10").Contains(ip) && !netip.MustParsePrefix("fd7a:115c:a1e0::/48").Contains(ip)) {
			return nil, network.ErrPathMode
		}
	default:
		return nil, network.ErrPathMode
	}
	p := &ClipboardMailboxPaths{d: d, https: h, token: t, address: ha}
	if e = p.checkRegistry(); e != nil {
		return nil, e
	}
	return p, nil
}
func (p *ClipboardMailboxPaths) Issuer() network.NodeID       { return p.https.Target }
func (p *ClipboardMailboxPaths) HTTPSAddress() netip.AddrPort { return p.address }
func (p *ClipboardMailboxPaths) OwnedBy(m *Manager) bool {
	return m != nil && p != nil && p.d != nil && p.d.manager == m
}
func (p *ClipboardMailboxPaths) checkRegistry() error {
	// Check both snapshots at one registry read boundary. Do not hold its
	// lock across network I/O. Identical remove/re-add is not a new revision.
	r := p.d.registry
	r.mu.RLock()
	defer r.mu.RUnlock()
	if h, ok := r.paths[p.https.ID]; !ok || h != p.https {
		return network.ErrPath
	}
	if t, ok := r.paths[p.token.ID]; !ok || t != p.token {
		return network.ErrPath
	}
	return nil
}

// Check revalidates both paths and the service trust epoch. Zero epoch
// means current trust, used before issuing a fresh service token.
func (p *ClipboardMailboxPaths) Check(ctx context.Context, epoch uint64) error {
	if p == nil || p.d == nil {
		return network.ErrPath
	}
	if e := p.checkRegistry(); e != nil {
		return e
	}
	if epoch == 0 {
		r, e := p.d.manager.authorize(ctx, p.Issuer(), network.ClipboardE2EESyncService)
		if e != nil {
			return e
		}
		epoch = r.Epoch
	}
	if e := p.d.manager.CheckClipboardServicePeer(ctx, p.Issuer(), epoch); e != nil {
		return e
	}
	return p.checkRegistry()
}
func mailboxPathRequest(c network.Candidate) network.Request {
	return network.Request{Source: c.Source, Target: c.Target, Service: c.Service, Path: c.ID, AllowedModes: map[network.Mode]bool{c.Mode: true}}
}
func (p *ClipboardMailboxPaths) DialToken(ctx context.Context, target network.NodeID) (*Channel, error) {
	if p == nil || p.d == nil || target != p.Issuer() {
		return nil, network.ErrIdentity
	}
	if e := p.Check(ctx, 0); e != nil {
		return nil, e
	}
	ch, e := p.d.DialPathPinned(ctx, mailboxPathRequest(p.token), p.token)
	if e != nil {
		return nil, e
	}
	if e = p.Check(ctx, ch.Epoch()); e != nil {
		ch.Close()
		return nil, e
	}
	return ch, nil
}

// DialHTTPS authenticates the actual selected raw stream with CA verification,
// literal endpoint SAN and Ed25519 issuer pin, then authorizes its observed
// route against the SAME local epoch used for the token. No HTTP bytes or
// bearer token are sent before this returns successfully.
func (p *ClipboardMailboxPaths) DialHTTPS(ctx context.Context, addr string, epoch uint64, roots *x509.CertPool, cert tls.Certificate) (conn net.Conn, resultErr error) {
	if p == nil || p.d == nil || addr != p.address.String() || epoch == 0 || roots == nil || len(cert.Certificate) == 0 {
		return nil, network.ErrPath
	}
	if e := p.Check(ctx, epoch); e != nil {
		return nil, e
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
	if e != nil || id != p.https.Source {
		return nil, network.ErrIdentity
	}
	c := p.https
	start := time.Now()
	defer func() { p.d.recordHealth(c, time.Since(start), resultErr) }()
	raw, obs, e := p.d.adapters[c.Transport].Dial(ctx, c)
	if e != nil {
		if raw != nil {
			raw.Close()
		}
		if c.Transport == "tcp" {
			return nil, classifyTCPDial(ctx, e)
		}
		return nil, e
	}
	if raw == nil {
		return nil, network.ErrPath
	}
	defer func() {
		if resultErr != nil {
			raw.Close()
		}
	}()
	if obs.Mode != c.Mode || obs.Source != c.Source || obs.Target != c.Target || obs.Path != c.ID || obs.Service != c.Service {
		return nil, network.ErrEvidence
	}
	// Verify the actual issuer before the TLS client authenticates itself,
	// and recheck after handshake completion. No caller override or fallback.
	verify := func(state tls.ConnectionState) error {
		if state.Version != tls.VersionTLS13 || len(state.PeerCertificates) == 0 || len(state.VerifiedChains) == 0 || (state.NegotiatedProtocol != "" && state.NegotiatedProtocol != "http/1.1") {
			return network.ErrEncryption
		}
		peer, ok := state.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
		if !ok {
			return network.ErrIdentity
		}
		actual, e := network.DeriveNodeID(peer)
		if e != nil || actual != p.Issuer() {
			return network.ErrIdentity
		}
		trust, e := p.d.manager.authorize(ctx, c.Target, c.Service)
		if e != nil {
			return e
		}
		e = network.Authorize(time.Now(), 30*time.Second, mailboxPathRequest(c), trust, obs, network.AuthenticatedChannel{Source: c.Source, Target: actual, Service: c.Service, Path: c.ID, Epoch: epoch, PeerKey: peer, Encrypted: true, ChannelBound: true})
		if e != nil {
			return e
		}
		return p.Check(ctx, epoch)
	}
	tc := &tls.Config{MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13, ServerName: p.address.Addr().String(), RootCAs: roots, Certificates: []tls.Certificate{cert}, SessionTicketsDisabled: true, NextProtos: []string{"http/1.1"}, VerifyConnection: verify}
	ch := tls.Client(raw, tc)
	handshake, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if e = ch.HandshakeContext(handshake); e != nil {
		return nil, e
	}
	state := ch.ConnectionState()
	if !state.HandshakeComplete {
		return nil, network.ErrEncryption
	}
	if e = verify(state); e != nil {
		return nil, e
	}
	return ch, nil
}
