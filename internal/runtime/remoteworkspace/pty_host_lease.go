package remoteworkspace

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

const harnessPTYHeartbeat = 8 * time.Second

// Acquire before exposing a freshly launched owned terminal. Only
// generation zero and a pristine input/output cursor can be admitted.
// This is not an ownership transfer or restart recovery.
func (s *AuthorityPTY) acquireInitialLease(ctx context.Context) error {
	h := s.owner
	if h.ptyRootIdentity == "" || h.ptyJournal == "" || s.request.AuthorityJournal != h.ptyJournal {
		return errors.New("owned PTY authority scope unavailable")
	}
	var status p.PTYStatusResult
	if err := h.call(ctx, p.OperationPTYStatus, s.ref, &status); err != nil {
		return err
	}
	if err := p.ValidatePTYStatus(s.ref, status); err != nil {
		return err
	}
	if !status.Owned || !status.Isolated || status.Journal != h.ptyJournal || status.RootIdentity != h.ptyRootIdentity || status.LeaseGeneration != 0 || status.LeaseActive || status.LastInputSequence != 0 || status.Floor != 0 || status.InputFailed || status.Incomplete || (status.Closing && !status.Exited) {
		return errors.New("fresh owned PTY is not available for lease admission")
	}
	token, err := uuid.NewRandom()
	if err != nil {
		return err
	}
	req := p.PTYLeaseAcquireRequest{PTYRef: p.PTYRef{ID: s.ref.ID, Lease: token.String()}, Journal: h.ptyJournal, RootIdentity: h.ptyRootIdentity}
	var grant p.PTYLeaseResult
	if err = h.call(ctx, p.OperationPTYLeaseAcquire, req, &grant); err != nil {
		return err
	}
	if grant.Generation != 1 || grant.TTLMS != p.PTYLeaseTTLMS {
		return errors.New("unexpected initial authority lease grant")
	}
	s.ref = p.PTYRef{ID: s.ref.ID, Lease: token.String(), Generation: grant.Generation}
	return nil
}
func (s *AuthorityPTY) ioOperation(legacy, leased string) string {
	if s.ref.Generation != 0 {
		return leased
	}
	return legacy
}

// Lifetime-bound renewal. Never acquire another generation automatically.
// The durable launch receipt remains with the original supervisor.
func (s *AuthorityPTY) renewLease() {
	defer close(s.heartbeatDone)
	ticker := time.NewTicker(harnessPTYHeartbeat)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
		}
		if s.failed.Load() || s.closing.Load() || s.exited.Load() {
			return
		}
		var status p.PTYStatusResult
		err := s.owner.call(s.ctx, p.OperationPTYLeaseStatus, s.ref, &status)
		if s.ctx.Err() != nil {
			return
		}
		if err != nil || p.ValidatePTYStatus(s.ref, status) != nil || !status.Owned || !status.Isolated || !status.LeaseActive || status.LeaseGeneration != s.ref.Generation || status.Journal != s.owner.ptyJournal || status.RootIdentity != s.owner.ptyRootIdentity || status.InputFailed || status.Incomplete || (status.Closing && !status.Exited) {
			s.failed.Store(true)
			s.cancel()
			return
		}
		// Exited is not output consumption. Keep renewing while draining.
	}
}
