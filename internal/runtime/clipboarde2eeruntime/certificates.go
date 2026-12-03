package clipboarde2eeruntime

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"time"

	"github.com/madou1217/ai_home/core/network"
	nt "github.com/madou1217/ai_home/internal/adapters/networktransport"
)

var ErrCertificate = errors.New("clipboard_e2ee_certificate_invalid")

type Identity interface {
	Identity(context.Context) (ed25519.PrivateKey, error)
}

const maxPEM = 128 << 10

func privateIP(ip netip.Addr) bool {
	return ip.IsValid() && ip.Zone() == "" && (ip.IsLoopback() || ip.IsPrivate()) && !ip.Is4In6()
}

func CSR(ctx context.Context, store Identity, id network.NodeID, ip netip.Addr) ([]byte, error) {
	if !privateIP(ip) {
		return nil, network.ErrUnsafeEndpoint
	}
	return createCSR(ctx, store, id, ip)
}

// TailnetCSR binds the CSR to the chosen daemon's live local address.
// Issuance remains external and must independently verify device identity.
func TailnetCSR(ctx context.Context, store Identity, id network.NodeID, ip netip.Addr, binary, socket string) ([]byte, error) {
	if e := nt.ValidateLocalTailscaleIP(ctx, binary, socket, ip); e != nil {
		return nil, e
	}
	return createCSR(ctx, store, id, ip)
}
func createCSR(ctx context.Context, store Identity, id network.NodeID, ip netip.Addr) ([]byte, error) {
	k, err := store.Identity(ctx)
	if err != nil {
		return nil, err
	}
	defer clear(k)
	if len(k) != ed25519.PrivateKeySize {
		return nil, ErrCertificate
	}
	actual, err := network.DeriveNodeID(k.Public().(ed25519.PublicKey))
	if err != nil || actual != id {
		return nil, ErrCertificate
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: string(id)}, IPAddresses: []net.IP{net.IP(ip.AsSlice())}}, k)
	if err != nil {
		return nil, ErrCertificate
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}), nil
}
func readCerts(path string) ([]*x509.Certificate, error) {
	if !filepath.IsAbs(path) {
		return nil, ErrCertificate
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxPEM {
		return nil, ErrCertificate
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, ErrCertificate
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return nil, ErrCertificate
	}
	data, err := io.ReadAll(io.LimitReader(f, maxPEM+1))
	if err != nil || len(data) > maxPEM {
		return nil, ErrCertificate
	}
	var certs []*x509.Certificate
	for len(bytes.TrimSpace(data)) > 0 {
		data = bytes.TrimSpace(data)
		if !bytes.HasPrefix(data, []byte("-----BEGIN CERTIFICATE-----")) {
			return nil, ErrCertificate
		}
		block, rest := pem.Decode(data)
		if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) != 0 || len(certs) >= 8 {
			return nil, ErrCertificate
		}
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, ErrCertificate
		}
		certs = append(certs, c)
		data = rest
	}
	if len(certs) == 0 {
		return nil, ErrCertificate
	}
	return certs, nil
}

type Certificates struct {
	path            string
	caPath          string
	rootFingerprint [32]byte
	roots           *x509.CertPool
	key             ed25519.PrivateKey
	ip              netip.Addr
	usage           x509.ExtKeyUsage
}

func OpenCertificates(ctx context.Context, store Identity, id network.NodeID, caPath, leafPath string, ip netip.Addr, server bool) (*Certificates, error) {
	if !privateIP(ip) {
		return nil, network.ErrUnsafeEndpoint
	}
	return openCertificates(ctx, store, id, caPath, leafPath, ip, server)
}

// OpenTailnetRelayCertificates does not infer a local bind from an online
// peer. The relay must separately validate and bind that exact address.
func OpenTailnetRelayCertificates(ctx context.Context, store Identity, id network.NodeID, caPath, leafPath string, ip netip.Addr, binary, socket string) (*Certificates, error) {
	if e := nt.ValidateLocalTailscaleIP(ctx, binary, socket, ip); e != nil {
		return nil, e
	}
	return openCertificates(ctx, store, id, caPath, leafPath, ip, true)
}

func openCertificates(ctx context.Context, store Identity, id network.NodeID, caPath, leafPath string, ip netip.Addr, server bool) (*Certificates, error) {
	ca, err := readCerts(caPath)
	if err != nil {
		return nil, err
	}
	fingerprint, err := rootSet(ca)
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	for _, c := range ca {
		roots.AddCert(c)
	}
	key, err := store.Identity(ctx)
	if err != nil {
		return nil, err
	}
	if len(key) != ed25519.PrivateKeySize {
		clear(key)
		return nil, ErrCertificate
	}
	node, err := network.DeriveNodeID(key.Public().(ed25519.PublicKey))
	if err != nil || node != id {
		clear(key)
		return nil, ErrCertificate
	}
	usage := x509.ExtKeyUsageClientAuth
	if server {
		usage = x509.ExtKeyUsageServerAuth
	}
	s := &Certificates{path: leafPath, caPath: caPath, rootFingerprint: fingerprint, roots: roots, key: key, ip: ip, usage: usage}
	if _, err = s.Current(); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}
func (s *Certificates) Roots() *x509.CertPool { return s.roots.Clone() }

// RootFingerprint binds managed starts to the loaded root set, not the current disk file.
func (s *Certificates) RootFingerprint() [32]byte { return s.rootFingerprint }

// Current reloads a bounded certificate-only PEM chain on each new use.
// Atomic replacement is the operator's responsibility. Invalid, expired,
// wrong-key or wrong-purpose replacement fails closed, never falls back.
func (s *Certificates) Current() (tls.Certificate, error) {
	c, _, e := s.current(time.Now())
	if e != nil {
		return tls.Certificate{}, ErrCertificate
	}
	return c, nil
}
func (s *Certificates) current(now time.Time) (tls.Certificate, time.Time, error) {
	certs, err := readCerts(s.path)
	if err != nil {
		return tls.Certificate{}, time.Time{}, err
	}
	leaf := certs[0]
	pub, ok := leaf.PublicKey.(ed25519.PublicKey)
	if len(s.key) != ed25519.PrivateKeySize || !ok || !pub.Equal(s.key.Public()) || leaf.IsCA || leaf.KeyUsage&x509.KeyUsageDigitalSignature == 0 {
		return tls.Certificate{}, time.Time{}, ErrCertificate
	}
	allowed := false
	for _, u := range leaf.ExtKeyUsage {
		if u == s.usage {
			allowed = true
		}
	}
	if !allowed {
		return tls.Certificate{}, time.Time{}, ErrCertificate
	}
	opts := x509.VerifyOptions{Roots: s.roots, Intermediates: x509.NewCertPool(), CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{s.usage}}
	if s.usage == x509.ExtKeyUsageServerAuth {
		opts.DNSName = s.ip.String()
	}
	for _, c := range certs[1:] {
		opts.Intermediates.AddCert(c)
	}
	chains, err := leaf.Verify(opts)
	if err != nil {
		return tls.Certificate{}, time.Time{}, fmt.Errorf("%w: %w", ErrCertificate, err)
	}
	// Report the longest usable verified chain's earliest expiry. This is
	// the current local verifier's bound, not a remote peer guarantee.
	var until time.Time
	for _, chain := range chains {
		end := leaf.NotAfter
		for _, v := range chain {
			if v.NotAfter.Before(end) {
				end = v.NotAfter
			}
		}
		if end.After(until) {
			until = end
		}
	}
	if until.IsZero() {
		return tls.Certificate{}, time.Time{}, ErrCertificate
	}
	out := tls.Certificate{PrivateKey: s.key, Leaf: leaf}
	for _, c := range certs {
		out.Certificate = append(out.Certificate, c.Raw)
	}
	return out, until, nil
}

// Close only after all consumers and handshakes have joined.
func (s *Certificates) Close() { clear(s.key); s.key = nil }
