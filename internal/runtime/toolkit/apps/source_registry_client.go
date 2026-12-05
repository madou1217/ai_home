package apps

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/outboundproxy"
	"golang.org/x/net/http/httpproxy"
)

// Catalog probes and preparation downloads use the task's egress and trusted
// CA configuration. Add Apple's system PEM alongside Keychain trust because
// non-GUI service processes may have no usable Security.framework session.
func sourceRegistryClient(opts Options, timeout time.Duration) (*http.Client, error) {
	env := resolveEnvMap(opts)
	proxy := (&httpproxy.Config{HTTPProxy: envLookup(env, "HTTP_PROXY"), HTTPSProxy: envLookup(env, "HTTPS_PROXY"), NoProxy: envLookup(env, "NO_PROXY")}).ProxyFunc()
	transport := outboundproxy.BaseTransport()
	explicitProxy := envLookup(opts.Env, "HTTP_PROXY", "HTTPS_PROXY") != ""
	switch current := http.DefaultTransport.(type) {
	case *http.Transport:
		transport = current.Clone()
		transport.Proxy = func(req *http.Request) (*url.URL, error) { return proxy(req.URL) }
	case *outboundproxy.Manager:
		// The service's pool decides its own egress. Only an explicit task
		// proxy overrides that choice; an empty configured pool means direct.
		if !explicitProxy && current.Count() > 0 {
			return &http.Client{Transport: current, Timeout: timeout}, nil
		}
		transport.Proxy = nil
		if explicitProxy {
			transport.Proxy = func(req *http.Request) (*url.URL, error) { return proxy(req.URL) }
		}
	default:
		if !explicitProxy && current != nil {
			return &http.Client{Transport: current, Timeout: timeout}, nil
		}
		transport.Proxy = func(req *http.Request) (*url.URL, error) { return proxy(req.URL) }
	}
	rootsFile := envLookup(env, "SSL_CERT_FILE")
	if rootsFile == "" && resolvePlatform(opts) == platformMacOS && fileExists("/etc/ssl/cert.pem") {
		rootsFile = "/etc/ssl/cert.pem"
	}
	if rootsFile != "" {
		if !filepath.IsAbs(rootsFile) {
			return nil, fmt.Errorf("TLS CA bundle must be an absolute path")
		}
		f, err := os.Open(rootsFile)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		const maxPEM = 4 << 20
		pem, err := io.ReadAll(io.LimitReader(f, maxPEM+1))
		if err != nil {
			return nil, err
		}
		roots, err := x509.SystemCertPool()
		if err != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		if len(pem) > maxPEM || !roots.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("invalid TLS CA bundle %s", rootsFile)
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	return &http.Client{Transport: transport, Timeout: timeout}, nil
}
