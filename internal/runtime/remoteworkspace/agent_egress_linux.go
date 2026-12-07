//go:build linux

package remoteworkspace

import (
	"context"
	"errors"
	"fmt"
	"io"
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

	"golang.org/x/sys/unix"
)

const egressConnections = 16
const egressConnectionLifetime = 30 * time.Minute

type agentEgress struct {
	server *http.Server
	cancel context.CancelFunc
	once   sync.Once
	err    error
}

func (p *agentEgress) Close() error {
	p.once.Do(func() { p.cancel(); p.err = p.server.Close() })
	return p.err
}
func allowedEgressHosts(hosts []string) (map[string]bool, error) {
	if len(hosts) == 0 || len(hosts) > 32 {
		return nil, errors.New("1..32 explicit HTTPS egress domains required")
	}
	out := map[string]bool{}
	for _, raw := range hosts {
		host := strings.ToLower(strings.TrimSpace(raw))
		if len(host) < 4 || len(host) > 253 || !strings.Contains(host, ".") || net.ParseIP(host) != nil {
			return nil, errors.New("exact DNS egress names required")
		}
		for _, label := range strings.Split(host, ".") {
			if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
				return nil, errors.New("invalid HTTPS egress domain")
			}
			for _, r := range label {
				if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
					return nil, errors.New("invalid HTTPS egress domain")
				}
			}
		}
		if strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".internal") {
			return nil, errors.New("local egress domains forbidden")
		}
		out[host] = true
	}
	return out, nil
}

var blockedEgressIPv4 = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"), netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("224.0.0.0/3"),
}

func publicEgressIP(ip netip.Addr) bool {
	if !ip.Is4() || !ip.IsGlobalUnicast() {
		return false
	}
	for _, prefix := range blockedEgressIPv4 {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}
func dialEgress(ctx context.Context, host string) (net.Conn, error) {
	budget, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(budget, "ip4", host+".")
	if err != nil || len(ips) == 0 || len(ips) > 64 {
		return nil, errors.New("egress DNS resolution failed")
	}
	// Refuse the entire mixed answer, not just its nonpublic entries.
	for _, ip := range ips {
		if !publicEgressIP(ip) {
			return nil, errors.New("nonpublic egress destination denied")
		}
	}
	d := net.Dialer{Timeout: 4 * time.Second}
	for _, ip := range ips {
		conn, e := d.DialContext(budget, "tcp4", net.JoinHostPort(ip.String(), "443"))
		if e == nil {
			return conn, nil
		}
	}
	return nil, errors.New("HTTPS egress unavailable")
}

// relayConnections does not retain payload bytes. Bound lifetime and close
// both directions on cancellation/EOF, including hijacked HTTP connections.
func relayConnections(ctx context.Context, left, right net.Conn, fromLeft io.Reader) {
	deadline := time.Now().Add(egressConnectionLifetime)
	_ = left.SetDeadline(deadline)
	_ = right.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { _ = left.Close(); _ = right.Close() })
	defer stop()
	defer left.Close()
	defer right.Close()
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(right, fromLeft); done <- struct{}{} }()
	go func() { _, _ = io.Copy(left, right); done <- struct{}{} }()
	<-done
}
func startAgentEgress(parent context.Context, dir string, hosts []string) (*agentEgress, error) {
	allow, err := allowedEgressHosts(hosts)
	if err != nil {
		return nil, err
	}
	socket := filepath.Join(dir, "egress.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(socket, 0600); err != nil {
		listener.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	slots := make(chan struct{}, egressConnections)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ctx.Err() != nil || r.Method != http.MethodConnect || r.Host != r.RequestURI || r.ContentLength > 0 || len(r.TransferEncoding) != 0 {
			http.Error(w, "CONNECT required", http.StatusForbidden)
			return
		}
		host, port, e := net.SplitHostPort(r.Host)
		host = strings.ToLower(host)
		if e != nil || port != "443" || !allow[host] {
			http.Error(w, "HTTPS destination denied", http.StatusForbidden)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "egress connection limit", http.StatusServiceUnavailable)
			return
		}
		upstream, e := dialEgress(ctx, host)
		if e != nil {
			http.Error(w, "HTTPS upstream unavailable", http.StatusBadGateway)
			return
		}
		defer upstream.Close()
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "egress transport unsupported", http.StatusInternalServerError)
			return
		}
		client, rw, e := hijacker.Hijack()
		if e != nil {
			return
		}
		defer client.Close()
		if _, e = rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); e != nil {
			return
		}
		if e = rw.Flush(); e != nil {
			return
		}
		// Only a TLS ClientHello with the exact approved cleartext SNI
		// may cross the proxy. ECH is refused because its inner name is
		// not observable; no TLS interception or certificate rewriting.
		_ = client.SetReadDeadline(time.Now().Add(10 * time.Second))
		hello, e := approvedClientHello(rw.Reader, host)
		if e != nil {
			return
		}
		_ = upstream.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if n, e := upstream.Write(hello); e != nil || n != len(hello) {
			return
		}
		relayConnections(ctx, client, upstream, rw.Reader)
	})
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 8192}
	p := &agentEgress{server: server, cancel: cancel}
	go func() { _ = server.Serve(listener) }()
	return p, nil
}

func validateStrictBootstrapArgs(harness string, args []string) error {
	if len(args) > 256 {
		return errors.New("strict bootstrap argument count exceeds limit")
	}
	for _, arg := range args {
		if strings.ContainsRune(arg, 0) {
			return errors.New("strict bootstrap argument contains NUL byte")
		}
	}
	if strings.TrimSpace(harness) != "" {
		normalized, ok := AuthorizedStrictHarness(harness)
		if !ok {
			return fmt.Errorf("unauthorized strict bootstrap harness: %q", harness)
		}
		if normalized == "agy" && (len(args) == 0 || strings.TrimSpace(args[0]) == "") {
			return errors.New("AGY strict bootstrap requires a subcommand")
		}
		if len(args) > 0 && strings.TrimSpace(args[0]) == "" {
			return errors.New("strict bootstrap requires a non-empty command argument")
		}
		return nil
	}
	// Legacy invocation without AIH_STRICT_HARNESS: accept authorized harness
	// subcommands and flag-driven provider entrypoints uniformly across AGY,
	// Claude, Codex, Pi, DSH, and OpenCode.
	if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
		return errors.New("strict bootstrap requires an authorized harness command")
	}
	first := args[0]
	if strings.HasPrefix(first, "-") {
		return nil
	}
	switch first {
	case "acp", "app-server", "serve", "run", "chat", "exec", "mcp", "rpc", "session", "agent":
		return nil
	default:
		return fmt.Errorf("unauthorized strict bootstrap command: %q", first)
	}
}

// RunStrictAgentBootstrap starts the private loopback-to-Unix relay and
// replaces itself with the only allowed provider executable. The parent
// bwrap PID namespace owns both processes. No host TCP address is bound.
// Landlock execute restriction and SNI-checked HTTPS egress proxying are
// enforced uniformly across AGY, Claude, Codex, Pi, DSH, and OpenCode.
func RunStrictAgentBootstrap(interpreter string, args []string) error {
	if err := validateStrictBootstrapArgs(os.Getenv(strictHarnessEnv), args); err != nil {
		return err
	}
	runtime.LockOSThread()
	// Landlock is thread-scoped and inherited across exec/fork. Apply on
	// this locked thread before spawning the relay or executing the harness.
	if err := restrictAgentExec(interpreter); err != nil {
		runtime.UnlockOSThread()
		return err
	}
	defer runtime.UnlockOSThread()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		return err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	f, err := listener.File()
	if err != nil {
		listener.Close()
		return err
	}
	relay := exec.Command(strictHelper, "agent-egress-relay")
	relay.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	relay.ExtraFiles = []*os.File{f}
	relay.Stderr = os.Stderr
	if err = relay.Start(); err != nil {
		f.Close()
		listener.Close()
		return err
	}
	f.Close()
	listener.Close()
	proxy := fmt.Sprintf("http://127.0.0.1:%d", port)
	env := append(os.Environ(), "HTTP_PROXY="+proxy, "HTTPS_PROXY="+proxy, "http_proxy="+proxy, "https_proxy="+proxy, "NO_PROXY=", "no_proxy=")
	err = unix.Exec(strictAgent, append([]string{strictAgent}, args...), env)
	_ = relay.Process.Kill()
	_ = relay.Wait()
	return err
}
func RunStrictEgressRelay(ctx context.Context) error {
	f := os.NewFile(3, "private-proxy-listener")
	if f == nil {
		return errors.New("strict proxy listener unavailable")
	}
	listener, err := net.FileListener(f)
	f.Close()
	if err != nil {
		return err
	}
	defer listener.Close()
	addr, ok := listener.Addr().(*net.TCPAddr)
	if !ok || !addr.IP.IsLoopback() {
		return errors.New("strict proxy listener must be private loopback")
	}
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	slots := make(chan struct{}, egressConnections)
	for {
		c, e := listener.Accept()
		if e != nil {
			return e
		}
		select {
		case slots <- struct{}{}:
			go func() {
				defer func() { <-slots }()
				defer c.Close()
				upstream, e := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", strictEgressSocket)
				if e != nil {
					return
				}
				relayConnections(ctx, c, upstream, c)
			}()
		default:
			_ = c.Close()
		}
	}
}
