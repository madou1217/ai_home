// Package workspacelink connects one Workspace Connector to its selected Hub
// through an owner-private SSH control socket and an sshd-allocated data port.
package workspacelink

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

const (
	socketName       = "control.sock"
	dirPrefix        = "aih-workspace-link-"
	hubName          = "hub.workspace-link.invalid"
	authorityName    = "authority.workspace-link.invalid"
	admissionTimeout = 25 * time.Second
	heartbeat        = 5 * time.Second
	idleTimeout      = 20 * time.Second
)

// ControlPath restricts direct-streamlocal to the private socket published
// by workspace connect. This command accepts no arbitrary Unix service.
func ControlPath(name string) bool {
	dir := path.Base(path.Dir(name))
	suffix, found := strings.CutPrefix(dir, dirPrefix)
	return found && suffix != "" && len(name) < 104 && path.IsAbs(name) && path.Clean(name) == name &&
		path.Base(name) == socketName && !strings.ContainsAny(name, "\x00\r\n")
}

func LoopbackAddress(endpoint string) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", errors.New("workspace SSH link requires a loopback HTTP(S) server profile")
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return "", errors.New("workspace SSH link server profile must use loopback")
	}
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return "", errors.New("invalid workspace profile port")
	}
	return net.JoinHostPort(host, port), nil
}

// Use literal loopback addresses even when an operator used localhost in
// the profile. The URL retains its original hostname for HTTP and HTTPS.
func dialLoopback(ctx context.Context, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{}
	if host == "localhost" {
		c, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", port))
		if err == nil {
			return c, nil
		}
		return dialer.DialContext(ctx, "tcp", net.JoinHostPort("::1", port))
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return nil, errors.New("workspace SSH link requires a loopback target")
	}
	return dialer.DialContext(ctx, "tcp", address)
}

type dialFunc func(context.Context) (net.Conn, error)

// HTTPClient keeps the original HTTP(S) endpoint, TLS verification and
// WebSocket upgrade. The selected workspace is the only user of this dialer.
func HTTPClient(address string, dial dialFunc) *http.Client {
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{DialContext: func(ctx context.Context, network, target string) (net.Conn, error) {
			if network != "tcp" || target != address {
				return nil, errors.New("workspace SSH link target differs from the selected profile")
			}
			return dial(ctx)
		}, TLSHandshakeTimeout: 10 * time.Second, IdleConnTimeout: 30 * time.Second}}
}

type identity struct {
	Workspace string
	Connector string
}

// VerifyHub performs the ordinary authenticated Workspace inventory request.
type VerifyHub func(context.Context, *http.Client, string, string) (string, error)

type frame struct {
	Kind       string `json:"kind"`
	Owner      string `json:"owner,omitempty"`
	Generation uint64 `json:"generation,omitempty"`
	Server     string `json:"server,omitempty"`
	Address    string `json:"address,omitempty"`
	Cert       []byte `json:"cert,omitempty"`
}

func writeFrame(w io.Writer, f frame) error {
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if len(data) > 4096 {
		return errors.New("workspace control frame is too large")
	}
	var prefix [4]byte
	binary.BigEndian.PutUint32(prefix[:], uint32(len(data)))
	_, err = io.Copy(w, bytes.NewReader(append(prefix[:], data...)))
	return err
}

func readFrame(r io.Reader) (frame, error) {
	var prefix [4]byte
	if _, err := io.ReadFull(r, prefix[:]); err != nil {
		return frame{}, err
	}
	n := binary.BigEndian.Uint32(prefix[:])
	if n == 0 || n > 4096 {
		return frame{}, errors.New("invalid workspace control frame length")
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(r, data); err != nil {
		return frame{}, err
	}
	var f frame
	err := json.Unmarshal(data, &f)
	return f, err
}

func certificate(name string) (tls.Certificate, error) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	template := &x509.Certificate{SerialNumber: serial, NotBefore: now.Add(-time.Minute), NotAfter: now.AddDate(1, 0, 0),
		DNSNames: []string{name}, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, pub, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

func peerTLS(local tls.Certificate, peer []byte, name string) (*tls.Config, error) {
	cert, err := x509.ParseCertificate(peer)
	if err != nil {
		return nil, err
	}
	if err := cert.VerifyHostname(name); err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	return &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{local},
		RootCAs: roots, ClientCAs: roots, ServerName: name, ClientAuth: tls.RequireAndVerifyClientCert, SessionTicketsDisabled: true}, nil
}

// Bind both roles' existing profile credential to this TLS 1.3 handshake.
// The Connector verifies the Hub before sending application credentials.
// The Hub verifies the Connector before connecting to the local service.
func authenticateProfile(ctx context.Context, conn *tls.Conn, managementKey string, hub bool) error {
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	state := conn.ConnectionState()
	exported, err := state.ExportKeyingMaterial("EXPORTER-ai-home-workspace-ssh-link-v1", nil, sha256.Size)
	if err != nil {
		return err
	}
	proof := func(role string) []byte {
		mac := hmac.New(sha256.New, []byte(managementKey))
		_, _ = mac.Write(exported)
		_, _ = mac.Write([]byte(role))
		return mac.Sum(nil)
	}
	write := func(role string) error { _, err := conn.Write(proof(role)); return err }
	read := func(role string) error {
		var received [sha256.Size]byte
		if _, err := io.ReadFull(conn, received[:]); err != nil {
			return err
		}
		if !hmac.Equal(received[:], proof(role)) {
			return errors.New("workspace SSH link profile credential mismatch")
		}
		return nil
	}
	if hub {
		if err = write("hub"); err == nil {
			err = read("connector")
		}
	} else {
		if err = read("hub"); err == nil {
			err = write("connector")
		}
	}
	if err != nil {
		return err
	}
	return conn.SetDeadline(time.Time{})
}

type ownedConn struct {
	net.Conn
	stop func() bool
}

func (c *ownedConn) Close() error {
	c.stop()
	return c.Conn.Close()
}

// Tie a stream to its exact generation, including after Dial returns.
func owned(ctx context.Context, c net.Conn) net.Conn {
	return &ownedConn{Conn: c, stop: context.AfterFunc(ctx, func() { _ = c.Close() })}
}

func relay(a, b net.Conn) {
	copyHalf := func(dst, src net.Conn) {
		_, err := io.Copy(dst, src)
		if end, ok := dst.(interface{ CloseWrite() error }); ok && err == nil {
			_ = end.CloseWrite()
			return
		}
		_ = a.Close()
		_ = b.Close()
	}
	done := make(chan struct{})
	go func() { defer close(done); copyHalf(a, b) }()
	copyHalf(b, a)
	<-done
}
