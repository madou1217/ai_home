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
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

// IsTailscaleHost recognizes literal overlay addresses only. DNS names must
// keep using the normal resolver; they cannot select a local daemon stream.
func IsTailscaleHost(host string) bool {
	ip, err := netip.ParseAddr(host)
	return err == nil && IsTailscaleIP(ip.Unmap())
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
	endpoint, err := netip.ParseAddrPort(address)
	if err != nil || endpoint.Port() == 0 || !IsTailscaleIP(endpoint.Addr().Unmap()) {
		return nil, network.ErrPath
	}
	binary, socket, status, err := d.localStatus(ctx)
	if err != nil {
		return nil, err
	}
	matches := 0
	for _, peer := range status.Peer {
		if !peer.Online {
			continue
		}
		for _, raw := range peer.TailscaleIPs {
			ip, e := netip.ParseAddr(raw)
			if e == nil && ip.Unmap() == endpoint.Addr().Unmap() {
				matches++
			}
		}
	}
	if matches != 1 {
		return nil, network.ErrIdentity
	}
	host, port := endpointParts(endpoint)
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
// official system daemon. Literal Tailnet targets use only that daemon and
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
