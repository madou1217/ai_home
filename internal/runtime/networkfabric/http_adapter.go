package networkfabric

import (
	"context"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

// FabricHTTPTransport is an http.RoundTripper that routes HTTP/1.1 and
// WebSocket upgrades over a Fabric ServiceDialer channel with an observable
// DialedStream callback. Optional Fallback preserves legacy SSH/HTTPS fallback
// ONLY for transport-level unavailability (never on security/trust/policy errors).
type FabricHTTPTransport struct {
	Dialer   *ServiceDialer
	Target   network.NodeID
	Service  network.ServiceID
	Policy   RoutePolicy
	OnDial   func(*DialedStream)
	Fallback http.RoundTripper

	mu         sync.RWMutex
	transport  *http.Transport
	lastStream *DialedStream
}

// NewFabricHTTPTransport constructs an HTTP/WebSocket RoundTripper over Fabric.
func NewFabricHTTPTransport(dialer *ServiceDialer, target network.NodeID, service network.ServiceID, policy RoutePolicy) *FabricHTTPTransport {
	t := &FabricHTTPTransport{
		Dialer:  dialer,
		Target:  target,
		Service: service,
		Policy:  policy,
	}
	t.transport = t.buildTransport()
	return t
}

func (t *FabricHTTPTransport) buildTransport() *http.Transport {
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		if t.Dialer == nil {
			return nil, network.ErrPath
		}
		stream, err := t.Dialer.DialService(ctx, t.Target, t.Service, t.Policy)
		if err != nil {
			return nil, err
		}
		t.mu.Lock()
		t.lastStream = stream
		t.mu.Unlock()
		if t.OnDial != nil {
			t.OnDial(stream)
		}
		return stream.Channel, nil
	}
	// Fabric Channel is already mutually authenticated TLS 1.3; both DialContext
	// (http/ws) and DialTLSContext (https/wss) return the authenticated Fabric
	// channel directly, avoiding double-TLS while keeping HTTP/1.1 Upgrade intact.
	return &http.Transport{
		DialContext:           dial,
		DialTLSContext:        dial,
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       60 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
}

// RoundTrip implements http.RoundTripper. If Fabric transport dialing fails
// with a dial-stage connectivity error and Fallback is configured, it falls
// back cleanly while never swallowing security, trust, or policy rejections.
func (t *FabricHTTPTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t == nil {
		return nil, network.ErrPath
	}
	t.mu.RLock()
	tr := t.transport
	t.mu.RUnlock()
	if tr == nil {
		t.mu.Lock()
		if t.transport == nil {
			t.transport = t.buildTransport()
		}
		tr = t.transport
		t.mu.Unlock()
	}
	resp, err := tr.RoundTrip(req)
	if err == nil {
		return resp, nil
	}
	if t.Fallback != nil && !isTerminalSecurityOrPolicyError(err) && req.Context().Err() == nil {
		if req.Body == nil || req.GetBody != nil {
			cloned := req.Clone(req.Context())
			if req.GetBody != nil {
				if body, bodyErr := req.GetBody(); bodyErr == nil {
					cloned.Body = body
				} else {
					return nil, err
				}
			}
			return t.Fallback.RoundTrip(cloned)
		}
	}
	return nil, err
}

// LastStream returns the most recently dialed Fabric stream metadata.
func (t *FabricHTTPTransport) LastStream() *DialedStream {
	if t == nil {
		return nil
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.lastStream
}

// CloseIdleConnections closes idle pooled Fabric HTTP connections.
func (t *FabricHTTPTransport) CloseIdleConnections() {
	if t == nil {
		return
	}
	t.mu.RLock()
	tr := t.transport
	t.mu.RUnlock()
	if tr != nil {
		tr.CloseIdleConnections()
	}
}

// HTTPClient returns a redirect-blocking *http.Client backed by this transport.
func (t *FabricHTTPTransport) HTTPClient() *http.Client {
	return &http.Client{
		Transport: t,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

var _ http.RoundTripper = (*FabricHTTPTransport)(nil)
