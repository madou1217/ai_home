package sshproxy

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/sshremote"
	"github.com/madou1217/ai_home/internal/runtime/managedproxy"
)

const egressProbeTimeout = 36 * time.Second

var outletProbeURLs = []string{
	"https://registry.npmjs.org/-/ping",
	"https://www.cloudflare.com/cdn-cgi/trace",
	"https://example.com/",
}

// Ready means SSH authentication and at least one independent public HTTPS
// route both work. A single registry/CDN outage must not mark the whole outlet
// unavailable.
func probeOutlet(ctx context.Context, client *sshremote.Client) error {
	ctx, cancel := context.WithTimeout(ctx, egressProbeTimeout)
	defer cancel()
	resolver := managedproxy.NewResolver(client.DialTCP)
	transport := &http.Transport{Proxy: nil, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		literal, err := resolver.Resolve(ctx, address)
		if err != nil {
			return nil, err
		}
		return client.DialTCP(ctx, network, literal)
	}, DisableKeepAlives: true, TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 5 * time.Second}
	defer transport.CloseIdleConnections()
	return probeHTTP(ctx, &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, outletProbeURLs)
}

func probeHTTP(ctx context.Context, client *http.Client, targets []string) error {
	var lastErr error
	for _, target := range targets {
		requestCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, target, nil)
		if err != nil {
			cancel()
			lastErr = err
			continue
		}
		response, err := client.Do(request)
		if err != nil {
			cancel()
			lastErr = err
			continue
		}
		status := response.StatusCode
		_ = response.Body.Close()
		cancel()
		if status >= http.StatusOK && status < http.StatusBadRequest {
			return nil
		}
		lastErr = fmt.Errorf("HTTP %d", status)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no public HTTPS probe targets configured")
	}
	return fmt.Errorf("SSH 已连接，但所有公共 HTTPS 探测均未通过: %w", lastErr)
}
