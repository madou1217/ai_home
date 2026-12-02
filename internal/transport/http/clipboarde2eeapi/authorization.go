// Package clipboarde2eeapi defines an isolated authorization boundary for
// opaque clipboard mailboxes. It is intentionally not a management authorizer.
package clipboarde2eeapi

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"net/http"
	"strings"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

const ItemsPath = wire.ItemsPath

type TokenConsumer interface {
	ConsumeClipboardServiceToken(context.Context, network.NodeID, string, network.ClipboardSyncOperation) (network.ClipboardServiceGrant, error)
}
type Authorizer struct{ tokens TokenConsumer }

func NewAuthorizer(tokens TokenConsumer) (*Authorizer, error) {
	if tokens == nil {
		return nil, network.ErrClipboardServiceToken
	}
	return &Authorizer{tokens: tokens}, nil
}

// Authorize accepts only the exact E2EE mailbox route, GET or POST, and
// a single scoped token on a verified TLS 1.3 client-authenticated connection.
// The TLS listener must require and verify pinned device client certificates;
// no proxy-header identity, URL token, management-key fallback or plaintext
// loopback exception is permitted. The handler must use the returned subject
// as the mailbox principal, never an untrusted request field.
func (a *Authorizer) Authorize(r *http.Request) (network.ClipboardServiceGrant, error) {
	var zero network.ClipboardServiceGrant
	if a == nil || a.tokens == nil || r == nil || r.URL == nil || r.URL.Path != ItemsPath || r.URL.RawPath != "" || r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.Fragment != "" || r.URL.User != nil {
		return zero, network.ErrClipboardServiceToken
	}
	var op network.ClipboardSyncOperation
	switch r.Method {
	case http.MethodGet:
		op = network.ClipboardSyncPull
	case http.MethodPost:
		op = network.ClipboardSyncPush
	default:
		return zero, network.ErrService
	}
	t := r.TLS
	if t == nil || !t.HandshakeComplete || t.Version != tls.VersionTLS13 || len(t.PeerCertificates) == 0 || len(t.VerifiedChains) == 0 || len(t.VerifiedChains[0]) == 0 || !t.PeerCertificates[0].Equal(t.VerifiedChains[0][0]) {
		return zero, network.ErrEncryption
	}
	now := time.Now()
	if now.Before(t.PeerCertificates[0].NotBefore) || !now.Before(t.PeerCertificates[0].NotAfter) {
		return zero, network.ErrIdentity
	}
	pub, ok := t.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
	if !ok {
		return zero, network.ErrIdentity
	}
	subject, err := network.DeriveNodeID(pub)
	if err != nil {
		return zero, err
	}
	headers := r.Header.Values("Authorization")
	if len(headers) != 1 || !strings.HasPrefix(headers[0], "Bearer "+network.ClipboardServiceTokenPrefix) {
		return zero, network.ErrClipboardServiceToken
	}
	token := strings.TrimPrefix(headers[0], "Bearer ")
	if len(token) != len(network.ClipboardServiceTokenPrefix)+43 {
		return zero, network.ErrClipboardServiceToken
	}
	return a.tokens.ConsumeClipboardServiceToken(r.Context(), subject, token, op)
}
