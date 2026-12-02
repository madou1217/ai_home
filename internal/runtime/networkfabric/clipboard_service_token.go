package networkfabric

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

type ClipboardServiceTokenStore interface {
	IssueClipboardServiceToken(context.Context, network.NodeID, network.NodeID, uint64, network.ClipboardSyncOperation) (string, network.ClipboardServiceGrant, error)
	ConsumeClipboardServiceToken(context.Context, network.NodeID, network.NodeID, string, network.ClipboardSyncOperation) (network.ClipboardServiceGrant, error)
}

// clipboardServiceAdmission validates the real authenticated channel and
// durable scope without using device key material or the key-service exporter.
func (c *Channel) clipboardServiceAdmission(ctx context.Context) error {
	if c == nil || c.manager == nil || c.tls == nil {
		return net.ErrClosed
	}
	if c.service != network.ClipboardE2EESyncService {
		return network.ErrService
	}
	m := c.manager
	m.mu.Lock()
	err := c.syncKeyAdmissionLocked(ctx)
	revision := m.trustRevision
	m.mu.Unlock()
	if err != nil {
		return err
	}
	r, err := m.authorize(ctx, c.peer, c.service)
	if err != nil {
		return err
	}
	if r.Epoch != c.epoch {
		return network.ErrEpoch
	}
	state := c.tls.ConnectionState()
	if !state.HandshakeComplete || state.Version != tls.VersionTLS13 || state.NegotiatedProtocol != "aih-fabric/1/"+string(c.service) {
		return network.ErrEncryption
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err = c.syncKeyAdmissionLocked(ctx); err != nil {
		return err
	}
	if revision != m.trustRevision {
		return network.ErrEpoch
	}
	return nil
}

// RequestClipboardServiceToken requests exactly one operation from the
// authenticated server. The returned token is not an encryption key.
// It may only be sent to the same pinned issuer through a separately
// authenticated TLS connection. No HTTP fallback is provided.
func (c *Channel) RequestClipboardServiceToken(ctx context.Context, op network.ClipboardSyncOperation) (token string, expiresAt int64, err error) {
	if err = c.clipboardServiceAdmission(ctx); err != nil {
		return "", 0, err
	}
	if c.incoming || !op.Valid() || !c.clipboardExchangeUsed.CompareAndSwap(false, true) {
		return "", 0, network.ErrClipboardServiceToken
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(ctx, clipboardExchangeTimeout)
	defer cancel()
	defer func() {
		if e := ctx.Err(); e != nil {
			err = e
		}
		if err != nil {
			token = ""
			expiresAt = 0
		}
	}()
	deadline, _ := ctx.Deadline()
	if err = c.SetDeadline(deadline); err != nil {
		return "", 0, err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.SetDeadline(time.Now()) })
	defer stop()
	if err = clipboardExchangeWrite(c, []byte{1, byte(op)}); err != nil {
		return "", 0, err
	}
	var frame [2 + 8 + len(network.ClipboardServiceTokenPrefix) + 43]byte
	defer clear(frame[:])
	if _, err = io.ReadFull(c, frame[:]); err != nil {
		return "", 0, err
	}
	expiresAt = int64(binary.BigEndian.Uint64(frame[2:10]))
	now := time.Now()
	if frame[0] != 1 || frame[1] != byte(op) || expiresAt <= now.Unix() || expiresAt > now.Add(network.ClipboardServiceTokenTTL+5*time.Second).Unix() {
		return "", 0, network.ErrClipboardServiceToken
	}
	token = string(frame[10:])
	if !strings.HasPrefix(token, network.ClipboardServiceTokenPrefix) {
		return "", 0, network.ErrClipboardServiceToken
	}
	b, e := base64.RawURLEncoding.Strict().DecodeString(token[len(network.ClipboardServiceTokenPrefix):])
	defer clear(b)
	if e != nil || len(b) != 32 {
		return "", 0, network.ErrClipboardServiceToken
	}
	if err = c.clipboardServiceAdmission(ctx); err != nil {
		return "", 0, err
	}
	return token, expiresAt, nil
}

// ServeClipboardServiceToken serves one bounded request on an explicitly
// accepted dedicated channel, and closes it. No production dispatch is wired.
func (c *Channel) ServeClipboardServiceToken(ctx context.Context) (err error) {
	if err = c.clipboardServiceAdmission(ctx); err != nil {
		return err
	}
	if !c.incoming || !c.clipboardExchangeUsed.CompareAndSwap(false, true) {
		return network.ErrClipboardServiceToken
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(ctx, clipboardExchangeTimeout)
	defer cancel()
	defer func() {
		if e := ctx.Err(); e != nil {
			err = e
		}
	}()
	store, ok := c.manager.store.(ClipboardServiceTokenStore)
	if !ok {
		return network.ErrClipboardServiceToken
	}
	deadline, _ := ctx.Deadline()
	if err = c.SetDeadline(deadline); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.SetDeadline(time.Now()) })
	defer stop()
	var request [2]byte
	if _, err = io.ReadFull(c, request[:]); err != nil {
		return err
	}
	op := network.ClipboardSyncOperation(request[1])
	if request[0] != 1 || !op.Valid() {
		return network.ErrClipboardServiceToken
	}
	if err = c.clipboardServiceAdmission(ctx); err != nil {
		return err
	}
	token, grant, err := store.IssueClipboardServiceToken(ctx, c.manager.id, c.peer, c.epoch, op)
	if err != nil {
		return err
	}
	if grant.Issuer != c.manager.id || grant.Subject != c.peer || grant.Epoch != c.epoch || grant.Operation != op || grant.ExpiresAt <= time.Now().Unix() || len(token) != len(network.ClipboardServiceTokenPrefix)+43 {
		return network.ErrClipboardServiceToken
	}
	if err = c.clipboardServiceAdmission(ctx); err != nil {
		return err
	}
	var frame [2 + 8 + len(network.ClipboardServiceTokenPrefix) + 43]byte
	defer clear(frame[:])
	frame[0] = 1
	frame[1] = byte(op)
	binary.BigEndian.PutUint64(frame[2:10], uint64(grant.ExpiresAt))
	copy(frame[10:], token)
	return clipboardExchangeWrite(c, frame[:])
}

// ConsumeClipboardServiceToken requires an already authenticated peer
// identity from the transport, never a client-supplied identity header.
// The local issuer is fixed by the manager. Check live trust and store CAS;
// callers must enforce the resulting grant's subject and operation and
// revalidate trust before irreversible application effects.
func (m *Manager) ConsumeClipboardServiceToken(ctx context.Context, subject network.NodeID, token string, op network.ClipboardSyncOperation) (grant network.ClipboardServiceGrant, err error) {
	defer func() {
		if e := ctx.Err(); e != nil {
			err = e
		}
		if err != nil {
			grant = network.ClipboardServiceGrant{}
		}
	}()
	store, ok := m.store.(ClipboardServiceTokenStore)
	if !ok {
		return grant, network.ErrClipboardServiceToken
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return grant, net.ErrClosed
	}
	if m.trustUpdating != "" {
		m.mu.Unlock()
		return grant, network.ErrEpoch
	}
	revision := m.trustRevision
	m.mu.Unlock()
	grant, err = store.ConsumeClipboardServiceToken(ctx, m.id, subject, token, op)
	if err != nil {
		return grant, err
	}
	if grant.Issuer != m.id || grant.Subject != subject || grant.Operation != op || grant.ExpiresAt <= time.Now().Unix() {
		return grant, network.ErrClipboardServiceToken
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return grant, net.ErrClosed
	}
	if m.trustUpdating != "" || revision != m.trustRevision {
		return grant, network.ErrEpoch
	}
	return grant, nil
}
