package remoteworkspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// PTYCheckpoint is owned by the trusted terminal supervisor. The persistence
// callback MUST atomically replace and durably flush this record, under an
// exclusive controller lock held for the whole attachment. A remote UUID
// does not grant a separate security principal. Do not share the management
// RPC or checkpoint with a model process.
//
// PendingInput is written BEFORE dispatch, and never stores input bytes
// (which may be secrets). A caller must explicitly supply the exact bytes
// if retrying an unacknowledged sequence.
type PTYCheckpoint struct {
	Workspace          string
	ID                 string
	Journal            string
	RootIdentity       string
	Offset             int64
	Sequence           uint64
	InputSHA256        string
	PendingInputSHA256 string
}
type SavePTYCheckpoint func(PTYCheckpoint) error

type PTYAttachment struct {
	rpc              PTYRPC
	save             SavePTYCheckpoint
	mu               sync.Mutex
	checkpoint       PTYCheckpoint
	lease            p.PTYRef
	output           *p.PTYReadResult
	failed, detached bool
}

func validPTYCheckpoint(c PTYCheckpoint) bool {
	id, e := uuid.Parse(c.ID)
	j, je := uuid.Parse(c.Journal)
	return e == nil && id != uuid.Nil && id.String() == c.ID && je == nil && j != uuid.Nil && j.String() == c.Journal && c.RootIdentity != "" && c.Workspace != "" && c.Offset >= 0 && ((c.Sequence == 0 && c.InputSHA256 == "") || (c.Sequence != 0 && p.ValidPTYDigest(c.InputSHA256))) && (c.PendingInputSHA256 == "" || (c.Sequence != ^uint64(0) && p.ValidPTYDigest(c.PendingInputSHA256)))
}
func (a *PTYAttachment) status(ctx context.Context) (p.PTYStatusResult, error) {
	var s p.PTYStatusResult
	c := a.checkpoint
	ref := a.lease
	if err := a.rpc.PTY(ctx, c.Workspace, p.OperationPTYLeaseStatus, ref, &s); err != nil {
		return s, err
	}
	if err := p.ValidatePTYStatus(ref, s); err != nil {
		return s, err
	}
	if !s.Owned || !s.Isolated || s.Journal != c.Journal || s.RootIdentity != c.RootIdentity || !s.LeaseActive || s.LeaseGeneration != a.lease.Generation {
		return s, errors.New("owned PTY authority identity differs")
	}
	if s.InputFailed || s.Incomplete || s.Floor > c.Offset || s.End < c.Offset {
		return s, p.NewProtocolError(p.CodeRemoteExecUnresolved, "PTY input or transcript continuity unavailable")
	}
	return s, nil
}

// AttachOwnedPTY does not launch or replay anything. It reuses exactly the
// live, owned terminal, requiring the prior journal/root and input/output
// checkpoint. If a pending input was fully acknowledged, persist that fact;
// otherwise retain its digest and block all new input until explicit retry
// or observed acknowledgement. Exited retained output may still be read.
func AttachOwnedPTY(ctx context.Context, rpc PTYRPC, c PTYCheckpoint, save SavePTYCheckpoint) (*PTYAttachment, error) {
	if ctx == nil || rpc == nil || save == nil || !validPTYCheckpoint(c) {
		return nil, errors.New("explicit durable PTY checkpoint and owner required")
	}
	// Acquire before any reconciliation or input. Distinct versioned
	// operations prevent an older authority from silently ignoring a token.
	ref := p.PTYRef{ID: c.ID}
	var status p.PTYStatusResult
	if err := rpc.PTY(ctx, c.Workspace, p.OperationPTYStatus, ref, &status); err != nil {
		return nil, err
	}
	if err := p.ValidatePTYStatus(ref, status); err != nil {
		return nil, err
	}
	if !status.Owned || !status.Isolated || status.Journal != c.Journal || status.RootIdentity != c.RootIdentity || status.LeaseGeneration == ^uint64(0) || status.InputFailed || status.Incomplete || status.Floor > c.Offset || status.End < c.Offset {
		return nil, errors.New("owned PTY continuity unavailable")
	}
	token, err := uuid.NewRandom()
	if err != nil {
		return nil, err
	}
	req := p.PTYLeaseAcquireRequest{PTYRef: p.PTYRef{ID: c.ID, Lease: token.String(), Generation: status.LeaseGeneration}, Journal: c.Journal, RootIdentity: c.RootIdentity, Offset: c.Offset, Sequence: c.Sequence, InputSHA256: c.InputSHA256, PendingInputSHA256: c.PendingInputSHA256}
	var grant p.PTYLeaseResult
	if err = rpc.PTY(ctx, c.Workspace, p.OperationPTYLeaseAcquire, req, &grant); err != nil {
		// A lost response can leave a live grant. Never guess its status
		// or automatically acquire another. The TTL bounds that orphan.
		return nil, err
	}
	a := &PTYAttachment{rpc: rpc, save: save, checkpoint: c, lease: p.PTYRef{ID: c.ID, Lease: token.String(), Generation: status.LeaseGeneration + 1}}
	if grant.Generation != a.lease.Generation || grant.TTLMS != p.PTYLeaseTTLMS {
		err = errors.New("invalid authority PTY lease grant")
	} else {
		_, err = a.reconcile(ctx)
	}
	if err != nil {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		return nil, errors.Join(err, a.Release(cleanup))
	}
	return a, nil
}
func (a *PTYAttachment) usable() error {
	if a.failed || a.detached {
		return errors.New("PTY attachment closed or checkpoint durability uncertain")
	}
	return nil
}
func (a *PTYAttachment) persist(c PTYCheckpoint) error {
	if err := a.save(c); err != nil {
		a.failed = true
		return errors.Join(errors.New("PTY checkpoint persistence unconfirmed"), err)
	}
	a.checkpoint = c
	return nil
}
func (a *PTYAttachment) reconcile(ctx context.Context) (p.PTYStatusResult, error) {
	s, err := a.status(ctx)
	if err != nil {
		return s, err
	}
	c := a.checkpoint
	if c.PendingInputSHA256 != "" && s.LastInputSequence == c.Sequence+1 && s.LastInputSHA256 == c.PendingInputSHA256 {
		c.Sequence++
		c.InputSHA256 = c.PendingInputSHA256
		c.PendingInputSHA256 = ""
		return s, a.persist(c)
	}
	if s.LastInputSequence != c.Sequence || s.LastInputSHA256 != c.InputSHA256 {
		a.failed = true
		return s, p.NewProtocolError(p.CodeVersionConflict, "PTY input acknowledgement differs from checkpoint")
	}
	return s, nil
}
func (a *PTYAttachment) Status(ctx context.Context) (p.PTYStatusResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.usable(); err != nil {
		return p.PTYStatusResult{}, err
	}
	return a.reconcile(ctx)
}
func (a *PTYAttachment) Checkpoint() PTYCheckpoint {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.checkpoint
}
func (a *PTYAttachment) Read(ctx context.Context, waitMS int) (p.PTYReadResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out p.PTYReadResult
	if err := a.usable(); err != nil {
		return out, err
	}
	if waitMS < 0 || waitMS > 2000 {
		return out, errors.New("invalid PTY read wait")
	}
	if a.output != nil {
		return clonePTYOutput(*a.output), nil
	}
	c := a.checkpoint
	r := p.PTYReadRequest{PTYRef: a.lease, Offset: c.Offset, WaitMS: waitMS}
	if err := a.rpc.PTY(ctx, c.Workspace, p.OperationPTYLeaseRead, r, &out); err != nil {
		return p.PTYReadResult{}, err
	}
	if err := p.ValidatePTYRead(r, out); err != nil {
		a.failed = true
		return p.PTYReadResult{}, err
	}
	if out.Dropped || out.Incomplete {
		a.failed = true
		return out, p.NewProtocolError(p.CodeRemoteExecUnresolved, "PTY transcript discontinuity")
	}
	if out.Next != c.Offset {
		a.output = &out
	}
	return clonePTYOutput(out), nil
}
func clonePTYOutput(r p.PTYReadResult) p.PTYReadResult {
	r.Data = append([]byte(nil), r.Data...)
	return r
}

// AckOutput must follow successful consumption, not merely receipt.
// Output may be redelivered after a crash between consumption and save.
func (a *PTYAttachment) AckOutput(next int64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.usable(); err != nil {
		return err
	}
	if a.output == nil || a.output.Next != next {
		return errors.New("PTY output acknowledgement does not match pending frame")
	}
	c := a.checkpoint
	c.Offset = next
	if err := a.persist(c); err != nil {
		return err
	}
	a.output = nil
	return nil
}
func (a *PTYAttachment) Write(ctx context.Context, data []byte) error {
	return a.write(ctx, data, false)
}
func (a *PTYAttachment) RetryPending(ctx context.Context, data []byte) error {
	return a.write(ctx, data, true)
}
func (a *PTYAttachment) write(ctx context.Context, data []byte, retry bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.usable(); err != nil {
		return err
	}
	if len(data) == 0 || len(data) > p.PTYInputLimit {
		return errors.New("invalid PTY input length")
	}
	payload := append([]byte(nil), data...)
	sum := sha256.Sum256(payload)
	digest := hex.EncodeToString(sum[:])
	before := a.checkpoint
	if retry && (before.PendingInputSHA256 == "" || before.PendingInputSHA256 != digest) {
		return errors.New("retry requires exact pending input bytes")
	}
	s, err := a.reconcile(ctx)
	if err != nil {
		return err
	}
	c := a.checkpoint
	if retry && c.PendingInputSHA256 == "" {
		return nil
	} // status proved prior acknowledgement, no replay
	if s.Closing || s.Exited || c.Sequence == ^uint64(0) {
		return errors.New("PTY is not accepting input")
	}
	if !retry {
		if c.PendingInputSHA256 != "" {
			return p.NewProtocolError(p.CodeRemoteExecUnresolved, "prior PTY input acknowledgement pending")
		}
		c.PendingInputSHA256 = digest
		if err = a.persist(c); err != nil {
			return err
		}
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	r := p.PTYInputRequest{PTYRef: a.lease, Sequence: c.Sequence + 1, Data: payload}
	// No hidden retry. The persisted digest and same sequence allow explicit
	// reconciliation, even after an RPC timeout or client process restart.
	if err = a.rpc.PTY(ctx, c.Workspace, p.OperationPTYLeaseInput, r, nil); err != nil {
		return errors.Join(p.NewProtocolError(p.CodeRemoteExecUnresolved, "PTY input acknowledgement pending"), err)
	}
	c.Sequence++
	c.InputSHA256 = digest
	c.PendingInputSHA256 = ""
	return a.persist(c)
}
func (a *PTYAttachment) Resize(ctx context.Context, rows, cols uint16) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.usable(); err != nil {
		return err
	}
	if rows < 1 || rows > 200 || cols < 2 || cols > 500 {
		return errors.New("invalid PTY size")
	}
	s, err := a.reconcile(ctx)
	if err != nil {
		return err
	}
	if s.Closing || s.Exited || a.checkpoint.PendingInputSHA256 != "" {
		return errors.New("PTY not ready for resize")
	}
	c := a.checkpoint
	return a.rpc.PTY(ctx, c.Workspace, p.OperationPTYLeaseResize, p.PTYResizeRequest{PTYRef: a.lease, Rows: rows, Cols: cols}, nil)
}

// Detach is local only: leave the bounded authority terminal running.
// The durable launch receipt is still owned by its supervisor.
func (a *PTYAttachment) Detach() PTYCheckpoint {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.detached = true
	a.output = nil
	return a.checkpoint
}

// Release ends this controller's authority lease without terminating the
// Shell. It is safe to retry the exact release; a newer generation cannot
// be affected. A lost release expires naturally. No automatic reacquire.
func (a *PTYAttachment) Release(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.detached = true
	a.output = nil
	return a.rpc.PTY(ctx, a.checkpoint.Workspace, p.OperationPTYLeaseRelease, a.lease, nil)
}
