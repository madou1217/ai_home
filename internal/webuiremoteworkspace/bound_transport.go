package webuiremoteworkspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// BoundTransport retains only the launch identity, never the credentials.
// With no shared pool (e.g. the standalone MCP process), each call owns and
// closes its SSH connection, with the same checks as a pooled checkout.
type BoundTransport struct {
	transport *Transports
	pooled    bool
	identity  transportIdentity // guarded by transport.mu; may acquire first-use pins
}

func BindTransport(ctx context.Context, pool *Transports, aiHome, hostHome string, c Connection) (*BoundTransport, error) {
	pooled := pool != nil
	if !pooled {
		pool = NewTransports(aiHome)
	} else if pool.home != aiHome {
		return nil, configChanged()
	}
	identity, err := pool.identity(ctx, c, hostHome)
	if err != nil {
		return nil, configChanged()
	}
	return &BoundTransport{transport: pool, pooled: pooled, identity: identity}, nil
}

func (b *BoundTransport) snapshot() transportIdentity {
	b.transport.mu.Lock()
	defer b.transport.mu.Unlock()
	return b.identity
}

// WorkspaceKey crosses the checkpoint/launch and MCP process boundaries.
// Each nonempty records digest already includes that hop's fingerprint.
func (b *BoundTransport) WorkspaceKey(id, root string) string {
	identity := b.snapshot()
	h := sha256.New()
	fmt.Fprintf(h, "%q %q\n", id, root)
	h.Write(identity.source[:])
	for _, pin := range identity.pins {
		h.Write(pin.records[:])
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (b *BoundTransport) Dial(ctx context.Context, current Connection, hostHome string) (SessionRunner, error) {
	p := b.transport
	if b.pooled {
		return p.dial(ctx, current, hostHome, &b.identity)
	}
	before := b.snapshot()
	identity, err := p.identity(ctx, current, hostHome)
	if err != nil || identity != before {
		return nil, configChanged()
	}
	runner, verified, err := p.dialVerified(ctx, current, hostHome, before)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	valid := b.identity.accepts(verified)
	if valid {
		b.identity = verified
	}
	p.mu.Unlock()
	if !valid {
		_ = runner.Close()
		return nil, configChanged()
	}
	return runner, nil
}
