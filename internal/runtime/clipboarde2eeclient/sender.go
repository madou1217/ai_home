package clipboarde2eeclient

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"time"

	app "github.com/madou1217/ai_home/application/clipboarde2ee"
	wire "github.com/madou1217/ai_home/core/clipboarde2ee"
	"github.com/madou1217/ai_home/core/network"
)

type OutboxStore interface {
	EnqueueClipboardOutbox(context.Context, network.NodeID, wire.Envelope) (wire.OutboxStatus, error)
	ClaimClipboardOutbox(context.Context, network.NodeID) (wire.OutboxClaim, error)
	CheckClipboardOutboxClaim(context.Context, wire.OutboxClaim) error
	FinishClipboardOutbox(context.Context, wire.OutboxClaim, wire.OutboxOutcome, int64) (wire.OutboxStatus, error)
}

// Sender is explicitly composed for one pinned issuer. It never captures the
// clipboard. Durable leases serialize attempts even across Sender instances
// sharing the same exclusive device store. Run has no implicit startup.
type Sender struct {
	client  *Client
	store   OutboxStore
	running atomic.Bool
}

func NewSender(client *Client, store OutboxStore) (*Sender, error) {
	if client == nil || store == nil {
		return nil, network.ErrIdentity
	}
	return &Sender{client: client, store: store}, nil
}
func (s *Sender) Enqueue(ctx context.Context, e wire.Envelope) (wire.OutboxStatus, error) {
	if e.Header.Sender != s.client.local || e.Header.Recipient == s.client.issuer {
		return wire.OutboxStatus{}, wire.ErrEnvelope
	}
	return s.store.EnqueueClipboardOutbox(ctx, s.client.issuer, e)
}

// SendOnce claims only the oldest unresolved item. A failure before a durable
// finish leaves the lease to expire; it must not be reset blindly on restart.
func (s *Sender) SendOnce(ctx context.Context) (wire.OutboxStatus, error) {
	c, err := s.store.ClaimClipboardOutbox(ctx, s.client.issuer)
	if err != nil {
		return wire.OutboxStatus{}, err
	}
	if c.Lease == "" {
		return c.Status, nil
	}
	// Bound the network attempt within both the durable lease and message TTL.
	deadline := time.Unix(c.LeaseUntil-1, 0)
	if expiry := time.Unix(c.Envelope.Header.ExpiresAt, 0); expiry.Before(deadline) {
		deadline = expiry
	}
	attempt, cancel := context.WithDeadline(ctx, deadline)
	cursor, err := s.client.pushOutbox(attempt, c, func(x context.Context) error { return s.store.CheckClipboardOutboxClaim(x, c) })
	cancel()
	if ctx.Err() != nil {
		return wire.OutboxStatus{}, ctx.Err()
	}
	outcome := wire.OutboxSuccess
	if err != nil {
		cursor = 0
		_, retry := classifyPullError(&app.ReceiveError{Phase: app.ReceiveFetch, Cause: err})
		outcome = wire.OutboxReject
		if retry || errors.Is(err, context.DeadlineExceeded) {
			outcome = wire.OutboxRetry
		}
	}
	finish, done := context.WithTimeout(ctx, 5*time.Second)
	defer done()
	// The durable status is authoritative; never log the raw transport error.
	return s.store.FinishClipboardOutbox(finish, c, outcome, cursor)
}

func (c *Client) pushOutbox(ctx context.Context, claim wire.OutboxClaim, check func(context.Context) error) (int64, error) {
	e := claim.Envelope
	if claim.Status.Issuer != c.issuer || claim.IssuerEpoch == 0 || e.Header.Sender != c.local || e.Header.Recipient == c.issuer || check == nil {
		return 0, network.ErrIdentity
	}
	if err := e.Validate(time.Now()); err != nil {
		return 0, err
	}
	if err := check(ctx); err != nil {
		return 0, err
	}
	raw, err := json.Marshal(e)
	if err != nil || len(raw) > wire.MaxEnvelopeJSON {
		return 0, wire.ErrEnvelope
	}
	var receipt wire.PushReceipt
	var epoch uint64
	if err = c.request(ctx, network.ClipboardSyncPush, raw, 0, &receipt, &epoch, claim.IssuerEpoch, check); err != nil {
		return 0, err
	}
	if epoch != claim.IssuerEpoch || receipt.Cursor <= 0 {
		return 0, wire.ErrEnvelope
	}
	return receipt.Cursor, nil
}

// Run polls the durable head until canceled or blocked. It is synchronous;
// the owner must join Run before closing the identity store. Retry deadlines
// are persistent, not reset by process restart. No background capture.
func (s *Sender) Run(ctx context.Context) error {
	if !s.running.CompareAndSwap(false, true) {
		return ErrSchedulerRunning
	}
	defer s.running.Store(false)
	for ctx.Err() == nil {
		st, err := s.SendOnce(ctx)
		if err != nil {
			return err
		}
		if st.State == wire.OutboxBlocked {
			return wire.ErrOutboxBlocked
		}
		delay := time.Second
		if st.MessageID == "" {
			delay = 5 * time.Second
		}
		if st.NextAttempt > 0 {
			delay = time.Until(time.Unix(st.NextAttempt, 0))
			if delay < time.Second {
				delay = time.Second
			}
			if delay > 15*time.Second {
				delay = 15 * time.Second
			}
		}
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
	return ctx.Err()
}
