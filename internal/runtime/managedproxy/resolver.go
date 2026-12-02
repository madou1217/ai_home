package managedproxy

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// Resolver performs certificate-verified DoH through the selected network
// outlet. It neither trusts the caller's DNS nor asks sshd to resolve again.
type Resolver struct {
	dial      Dialer
	endpoints []dohEndpoint
	mu        sync.Mutex
	cache     map[string]resolved
}

type dohEndpoint struct {
	URL     string
	Address string
}

var defaultDoHEndpoints = []dohEndpoint{
	{URL: "https://cloudflare-dns.com/dns-query", Address: "1.1.1.1:443"},
	{URL: "https://dns.google/resolve", Address: "8.8.8.8:443"},
	{URL: "https://dns.alidns.com/resolve", Address: "223.5.5.5:443"},
}

type resolved struct {
	ips   []net.IPAddr
	until time.Time
}

func NewResolver(dial Dialer) *Resolver {
	return &Resolver{dial: dial, endpoints: append([]dohEndpoint(nil), defaultDoHEndpoints...), cache: map[string]resolved{}}
}
func (r *Resolver) Resolve(ctx context.Context, address string) (string, error) {
	return publicAddress(ctx, address, r.lookup)
}
func (r *Resolver) lookup(ctx context.Context, host string) ([]net.IPAddr, error) {
	r.mu.Lock()
	hit, ok := r.cache[host]
	r.mu.Unlock()
	if ok && time.Now().Before(hit.until) {
		return hit.ips, nil
	}
	var addresses []net.IPAddr
	var lastErr error
	for _, endpoint := range r.endpoints {
		for _, queryType := range []string{"A", "AAAA"} {
			endpointCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			values := url.Values{"name": {host}, "type": {queryType}}
			request, err := http.NewRequestWithContext(endpointCtx, http.MethodGet, endpoint.URL+"?"+values.Encode(), nil)
			if err != nil {
				cancel()
				lastErr = err
				break
			}
			request.Header.Set("Accept", "application/dns-json")
			transport := &http.Transport{Proxy: nil, DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return r.dial(ctx, network, endpoint.Address)
			}, DisableKeepAlives: true, TLSHandshakeTimeout: 4 * time.Second, ResponseHeaderTimeout: 4 * time.Second}
			response, err := (&http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(request)
			if err != nil {
				cancel()
				transport.CloseIdleConnections()
				lastErr = fmt.Errorf("trusted proxy DNS unavailable")
				break
			}
			var payload struct {
				Status int `json:"Status"`
				Answer []struct {
					Type int    `json:"type"`
					Data string `json:"data"`
				} `json:"Answer"`
			}
			decodeErr := json.NewDecoder(http.MaxBytesReader(nil, response.Body, 64*1024)).Decode(&payload)
			statusCode := response.StatusCode
			_ = response.Body.Close()
			cancel()
			transport.CloseIdleConnections()
			if decodeErr != nil || statusCode != http.StatusOK || payload.Status != 0 {
				lastErr = fmt.Errorf("trusted proxy DNS failed")
				break
			}
			lastErr = nil
			for _, answer := range payload.Answer {
				if answer.Type == 1 || answer.Type == 28 {
					if ip := net.ParseIP(answer.Data); ip != nil {
						addresses = append(addresses, net.IPAddr{IP: ip})
					}
				}
			}
			if len(addresses) > 0 {
				break
			}
		}
		if len(addresses) > 0 {
			break
		}
	}

	if len(addresses) == 0 {
		if lastErr != nil {
			return nil, fmt.Errorf("trusted proxy DNS unavailable: %w", lastErr)
		}
		return nil, fmt.Errorf("public hostname has no address")
	}
	r.mu.Lock()
	if len(r.cache) > 1024 {
		r.cache = map[string]resolved{}
	}
	r.cache[host] = resolved{ips: addresses, until: time.Now().Add(time.Minute)}
	r.mu.Unlock()
	return addresses, nil
}
