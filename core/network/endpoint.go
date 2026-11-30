// Package network defines vendor-neutral network security boundaries.
package network

import (
	"errors"
	"net"
	"net/url"
	"strings"
)

var ErrUnsafeEndpoint = errors.New("network_endpoint_requires_tls_or_literal_loopback")

// ValidateEndpoint permits TLS or a literal loopback address only. Loopback is
// a legacy compatibility boundary, not proof of a remote node's identity.
// The caller must still authenticate the peer and reject redirects.
func ValidateEndpoint(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return ErrUnsafeEndpoint
	}
	switch strings.ToLower(u.Scheme) {
	case "https", "wss":
		return nil
	case "http", "ws":
		if ip := net.ParseIP(u.Hostname()); ip != nil && ip.IsLoopback() {
			return nil
		}
	}
	return ErrUnsafeEndpoint
}
