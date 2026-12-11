package networktransport

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

// IsTailscaleHost recognizes overlay literals and MagicDNS names. A name is
// accepted for dialing only when it exactly matches an online local peer.
func IsTailscaleHost(host string) bool {
	ip, err := netip.ParseAddr(host)
	return err == nil && IsTailscaleIP(ip.Unmap()) || strings.HasSuffix(strings.ToLower(strings.TrimSuffix(host, ".")), ".ts.net")
}

type tailscaleTCPDialer struct {
	home           string
	mu             sync.Mutex
	binary, socket string
	status         tailscaleStatus
	checked        time.Time
}

func (d *tailscaleTCPDialer) localStatus(ctx context.Context) (string, string, tailscaleStatus, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if time.Since(d.checked) < 5*time.Second && d.binary != "" {
		return d.binary, d.socket, d.status, nil
	}
	binary, err := exec.LookPath("tailscale")
	if err != nil {
		candidates := []string{"/opt/homebrew/bin/tailscale", "/usr/local/bin/tailscale", "/Applications/Tailscale.app/Contents/MacOS/Tailscale"}
		if runtime.GOOS == "windows" {
			candidates = []string{`C:\Program Files\Tailscale\tailscale.exe`}
		}
		for _, candidate := range candidates {
			if checkBinary(candidate) == nil {
				binary, err = candidate, nil
				break
			}
		}
	}
	if err != nil || checkBinary(binary) != nil {
		return "", "", tailscaleStatus{}, network.ErrPath
	}
	home := strings.TrimSpace(d.home)
	if home == "" {
		home = strings.TrimSpace(os.Getenv("AIH_HOME_DIR"))
	}
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return "", "", tailscaleStatus{}, err
		}
		home = filepath.Join(userHome, ".ai_home")
	}
	socket := WindowsTailscaleSocket
	if runtime.GOOS != "windows" {
		socket = filepath.Join(home, "run", "tailscale", "tailscaled.sock")
		if _, err := os.Lstat(socket); os.IsNotExist(err) {
			socket = "/var/run/tailscaled.socket"
		}
	}
	if !TailscaleSocketSupported(socket) {
		return "", "", tailscaleStatus{}, network.ErrPath
	}
	raw, err := commandOutput(ctx, binary, "--socket", socket, "status", "--json")
	if err != nil {
		return "", "", tailscaleStatus{}, err
	}
	var status tailscaleStatus
	if json.Unmarshal(raw, &status) != nil || status.BackendState != "Running" {
		return "", "", status, network.ErrEvidence
	}
	d.binary, d.socket, d.status, d.checked = binary, socket, status, time.Now()
	return binary, socket, status, nil
}

func (d *tailscaleTCPDialer) dial(ctx context.Context, netName, address string) (net.Conn, error) {
	if netName != "tcp" && netName != "tcp4" && netName != "tcp6" {
		return nil, network.ErrPath
	}
	host, port := "", ""
	host, port, err := net.SplitHostPort(address)
	if err != nil || !IsTailscaleHost(host) {
		return nil, network.ErrPath
	}
	portNumber, err := strconv.ParseUint(port, 10, 16)
	if err != nil || portNumber == 0 {
		return nil, network.ErrPath
	}
	ip, literalErr := netip.ParseAddr(host)
	if literalErr == nil {
		ip = ip.Unmap()
	}
	canonicalHost := strings.ToLower(strings.TrimSuffix(host, "."))
	binary, socket, status, err := d.localStatus(ctx)
	if err != nil {
		return nil, err
	}
	matches := 0
	var selected netip.Addr
	for _, peer := range status.Peer {
		if !peer.Online {
			continue
		}
		if literalErr != nil && canonicalHost != strings.ToLower(strings.TrimSuffix(peer.DNSName, ".")) {
			continue
		}
		for _, raw := range peer.TailscaleIPs {
			candidate, e := netip.ParseAddr(raw)
			if e != nil || !IsTailscaleIP(candidate.Unmap()) {
				continue
			}
			if literalErr == nil && candidate.Unmap() != ip {
				continue
			}
			selected = candidate.Unmap()
			matches++
			break
		}
	}
	if matches != 1 {
		return nil, network.ErrIdentity
	}
	endpoint := netip.AddrPortFrom(selected, uint16(portNumber))
	host, port = endpointParts(endpoint)
	// Keep the process stream for the connection lifetime. The caller owns
	// deadlines and Close; the HTTP dial context expires before response reads.
	return startStream(ctx, binary, endpoint.String(), "--socket", socket, "nc", host, port)
}

type tailscaleHTTPTransport struct {
	normal  http.RoundTripper
	overlay *http.Transport
}

func (t *tailscaleHTTPTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if IsTailscaleHost(req.URL.Hostname()) {
		return t.overlay.RoundTrip(req)
	}
	return t.normal.RoundTrip(req)
}
func (t *tailscaleHTTPTransport) CloseIdleConnections() {
	if closer, ok := t.normal.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
	t.overlay.CloseIdleConnections()
}

// NewTailscaleHTTPClient supports the AIH-managed userspace daemon and the
// official system daemon. Tailnet targets use only that daemon and
// an online peer from its current map. No proxy or ordinary TCP fallback can
// receive their management credentials. Other targets retain normal HTTP.
func NewTailscaleHTTPClient(home string, timeout time.Duration) *http.Client {
	normal := http.DefaultTransport
	// The application installs its outbound proxy manager as DefaultTransport.
	// Preserve that RoundTripper for ordinary targets without a concrete cast.
	overlay := &http.Transport{
		DialContext:           (&tailscaleTCPDialer{home: home}).dial,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	return &http.Client{
		Transport:     &tailscaleHTTPTransport{normal: normal, overlay: overlay},
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
