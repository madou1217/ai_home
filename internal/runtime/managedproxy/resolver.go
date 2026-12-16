package managedproxy

import (
	"context"
	"encoding/json"
	"errors"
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

// Stagger the existing verified resolvers instead of charging two full
// timeouts before trying the third. Never fall back to the host's DNS. A
// cached address is scoped to this lease and rechecked by publicAddress.
func (r *Resolver) lookup(ctx context.Context, host string) ([]net.IPAddr, error) {
	r.mu.Lock()
	hit, ok := r.cache[host]
	r.mu.Unlock()
	if ok && time.Now().Before(hit.until) {
		return hit.ips, nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	answers := make(chan []net.IPAddr, len(r.endpoints))
	for i, endpoint := range r.endpoints {
		go func() {
			if i > 0 {
				timer := time.NewTimer(time.Duration(i) * 200 * time.Millisecond)
				defer timer.Stop()
				select {
				case <-timer.C:
				case <-ctx.Done():
					return
				}
			}
			answers <- r.query(ctx, host, endpoint)
		}()
	}
	for range r.endpoints {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case ips := <-answers:
			if len(ips) == 0 {
				continue
			}
			r.mu.Lock()
			if len(r.cache) >= 1024 {
				r.cache = map[string]resolved{}
			}
			r.cache[host] = resolved{ips: ips, until: time.Now().Add(time.Minute)}
			r.mu.Unlock()
			return ips, nil
		}
	}
	return nil, errors.New("trusted proxy DNS unavailable")
}

func (r *Resolver) query(ctx context.Context, host string, endpoint dohEndpoint) []net.IPAddr {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	transport := &http.Transport{DialContext: func(_ context.Context, network, _ string) (net.Conn, error) {
		return r.dial(ctx, network, endpoint.Address)
	}, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, queryType := range []string{"A", "AAAA"} {
		values := url.Values{"name": {host}, "type": {queryType}}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.URL+"?"+values.Encode(), nil)
		if err != nil {
			return nil
		}
		request.Header.Set("Accept", "application/dns-json")
		response, err := client.Do(request)
		if err != nil {
			return nil
		}
		var payload struct {
			Status int `json:"Status"`
			Answer []struct {
				Type int    `json:"type"`
				Data string `json:"data"`
			} `json:"Answer"`
		}
		decodeErr := json.NewDecoder(http.MaxBytesReader(nil, response.Body, 64*1024)).Decode(&payload)
		_ = response.Body.Close()
		if decodeErr != nil || response.StatusCode != http.StatusOK || payload.Status != 0 {
			return nil
		}
		var ips []net.IPAddr
		for _, answer := range payload.Answer {
			if answer.Type == 1 || answer.Type == 28 {
				if ip := net.ParseIP(answer.Data); ip != nil {
					ips = append(ips, net.IPAddr{IP: ip})
				}
			}
		}
		if len(ips) > 0 {
			return ips
		}
	}
	return nil
}
