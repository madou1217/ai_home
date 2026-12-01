package remoteworkspace

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/madou1217/ai_home/internal/contracts/workspaceexec"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

const authorityPTYLimit = 4

type ptyOwnership interface {
	RecordPTY(p.PTYOpenRequest) error
	ForgetPTY(string) error
}

// AuthorityPTYHost owns a set of isolated terminals for one trusted
// harness supervisor. The returned object is the identity, not a
// provider-supplied ID. Never forward arbitrary IDs to the authority.
type AuthorityPTYHost struct {
	host                              *AuthorityTerminalHost
	rpc                               PTYRPC
	ctx                               context.Context
	cancel                            context.CancelFunc
	admission                         sync.Mutex
	mu                                sync.Mutex
	items                             map[*AuthorityPTY]struct{}
	ownership                         ptyOwnership
	ptyJournal, ptyRootIdentity       string
	ownershipMu                       sync.Mutex
	ownershipFailed, ownershipRetired bool
}
type AuthorityPTY struct {
	owner                    *AuthorityPTYHost
	ref                      p.PTYRef
	request                  p.PTYOpenRequest
	ctx                      context.Context
	cancel                   context.CancelFunc
	readMu, inputMu, closeMu sync.Mutex
	offset                   int64
	sequence                 uint64
	failed, closing, exited  atomic.Bool
	confirmed                bool // protected by closeMu
	heartbeatDone            chan struct{}
}

func NewAuthorityPTYHost(ctx context.Context, host *AuthorityTerminalHost, rpc PTYRPC) (*AuthorityPTYHost, error) {
	if ctx == nil || host == nil || rpc == nil {
		return nil, errors.New("explicit authority PTY transport and terminal host required")
	}
	lifetime, cancel := context.WithCancel(ctx)
	return &AuthorityPTYHost{host: host, rpc: rpc, ctx: lifetime, cancel: cancel, items: make(map[*AuthorityPTY]struct{})}, nil
}
func validAuthorityPTYSize(s workspaceexec.PTYSize) bool {
	return s.Rows >= 1 && s.Rows <= 200 && s.Cols >= 2 && s.Cols <= 500
}
func scopedPTYContext(ctx, lifetime context.Context) (context.Context, func()) {
	scoped, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(lifetime, cancel)
	if lifetime.Err() != nil {
		cancel()
	}
	return scoped, func() { stop(); cancel() }
}

// Open uses an explicitly authority-targeted structured command. No shell
// syntax is inferred. A caller may explicitly request a supported shell
// process, subject to the authority's isolated launch and approval policy.
func (h *AuthorityPTYHost) Open(ctx context.Context, spec ExecSpec, size workspaceexec.PTYSize) (*AuthorityPTY, error) {
	r, err := PrepareAuthority(h.host.root, spec)
	if err != nil {
		return nil, err
	}
	return h.openPrepared(ctx, r, size)
}

// OpenTerminal adapts the portable legacy terminal contract. It preserves
// the existing terminal argument translation, not a provider terminal ID.
func (h *AuthorityPTYHost) OpenTerminal(ctx context.Context, spec workspaceexec.TerminalSpec, size workspaceexec.PTYSize, timeoutMS int) (*AuthorityPTY, error) {
	r, err := h.host.prepare(spec)
	if err != nil {
		return nil, err
	}
	r.TimeoutMS = timeoutMS
	return h.openPrepared(ctx, r, size)
}
func (h *AuthorityPTYHost) forget(s *AuthorityPTY) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.items, s)
}
func (h *AuthorityPTYHost) openPrepared(ctx context.Context, r p.RemoteExecStartRequest, size workspaceexec.PTYSize) (*AuthorityPTY, error) {
	if !validAuthorityPTYSize(size) || r.TimeoutMS < 0 || int64(r.TimeoutMS) > p.MaxJobTimeout.Milliseconds() {
		return nil, errors.New("invalid authority PTY size or timeout")
	}
	h.admission.Lock()
	defer h.admission.Unlock()
	scoped, stop := scopedPTYContext(ctx, h.ctx)
	defer stop()
	if err := scoped.Err(); err != nil {
		return nil, err
	}
	h.ownershipMu.Lock()
	if h.ownershipFailed || h.ownershipRetired {
		h.ownershipMu.Unlock()
		return nil, errors.New("PTY ownership unavailable")
	}
	h.ownershipMu.Unlock()
	h.mu.Lock()
	if len(h.items) >= authorityPTYLimit {
		h.mu.Unlock()
		return nil, p.NewProtocolError(p.CodeMountLimit, "owned PTY limit")
	}
	r.ConnectorID = h.host.connectorID
	r.RootIdentity = h.host.rootIdentity
	if h.ptyJournal != "" {
		r.AuthorityJournal = h.ptyJournal
	}
	request := p.PTYOpenRequest{RemoteExecStartRequest: r, Rows: size.Rows, Cols: size.Cols}
	if h.ownership != nil {
		h.ownershipMu.Lock()
		err := h.ownership.RecordPTY(request)
		if err != nil {
			h.ownershipFailed = true
		}
		h.ownershipMu.Unlock()
		if err != nil {
			h.mu.Unlock()
			return nil, err
		}
	}
	lifetime, cancel := context.WithCancel(h.ctx)
	s := &AuthorityPTY{owner: h, ref: p.PTYRef{ID: r.ID}, request: request, ctx: lifetime, cancel: cancel}
	h.items[s] = struct{}{}
	h.mu.Unlock()
	maybeLaunched, err := h.openRPC(scoped, r, size)
	if err == nil && request.AuthorityJournal != "" {
		err = s.acquireInitialLease(scoped)
	}
	if err == nil {
		err = scoped.Err()
	}
	if err == nil {
		if s.ref.Generation != 0 {
			s.heartbeatDone = make(chan struct{})
			go s.renewLease()
		}
		return s, nil
	}
	// The launch UUID is allocated before dispatch. An uncertain launch
	// remains owned, even when the caller never receives its handle.
	if !maybeLaunched && h.ownership == nil {
		cancel()
		h.forget(s)
		return nil, err
	}
	cleanup, finish := context.WithTimeout(context.Background(), 5*time.Second)
	closeErr := s.Close(cleanup)
	finish()
	return nil, errors.Join(err, closeErr)
}
func (s *AuthorityPTY) usable() error {
	if s.closing.Load() {
		return errors.New("authority PTY closing")
	}
	if s.failed.Load() {
		return p.NewProtocolError(p.CodeRemoteExecUnresolved, "authority PTY state uncertain")
	}
	return s.ctx.Err()
}
func (s *AuthorityPTY) Read(ctx context.Context, wait time.Duration) (workspaceexec.PTYFrame, error) {
	var frame workspaceexec.PTYFrame
	if wait < 0 || wait > 2*time.Second {
		return frame, errors.New("invalid authority PTY read wait")
	}
	s.readMu.Lock()
	defer s.readMu.Unlock()
	if err := s.usable(); err != nil {
		return frame, err
	}
	scoped, stop := scopedPTYContext(ctx, s.ctx)
	defer stop()
	request := p.PTYReadRequest{PTYRef: s.ref, Offset: s.offset, WaitMS: int(wait.Milliseconds())}
	var result p.PTYReadResult
	if err := s.owner.call(scoped, s.ioOperation(p.OperationPTYRead, p.OperationPTYLeaseRead), request, &result); err != nil {
		if s.ref.Generation != 0 && p.ErrorCode(err) == p.CodeVersionConflict {
			s.failed.Store(true)
			s.cancel()
		}
		return frame, err
	}
	if err := scoped.Err(); err != nil {
		return frame, err
	}
	if err := p.ValidatePTYRead(request, result); err != nil {
		s.failed.Store(true)
		return frame, err
	}
	s.offset = result.Next
	frame = workspaceexec.PTYFrame{Data: result.Data, Dropped: result.Dropped, Incomplete: result.Incomplete, Exited: result.Exited, ExitCode: result.ExitCode}
	if result.Dropped || result.Incomplete {
		s.failed.Store(true)
	}
	if result.Exited {
		s.exited.Store(true)
	}
	return frame, nil
}
func (s *AuthorityPTY) Write(ctx context.Context, data []byte) error {
	if len(data) == 0 || len(data) > p.PTYInputLimit {
		return errors.New("invalid authority PTY input length")
	}
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	if err := s.usable(); err != nil {
		return err
	}
	if s.exited.Load() {
		return errors.New("authority PTY already exited")
	}
	if s.sequence == ^uint64(0) {
		s.failed.Store(true)
		return errors.New("authority PTY input sequence exhausted")
	}
	scoped, stop := scopedPTYContext(ctx, s.ctx)
	defer stop()
	if err := scoped.Err(); err != nil {
		return err
	}
	sequence := s.sequence + 1
	// Retry the same sequence and bytes only. A caller never allocates
	// another sequence if acknowledgement remains uncertain.
	request := p.PTYInputRequest{PTYRef: s.ref, Sequence: sequence, Data: append([]byte(nil), data...)}
	if err := s.owner.call(scoped, s.ioOperation(p.OperationPTYInput, p.OperationPTYLeaseInput), request, nil); err != nil {
		s.failed.Store(true)
		return errors.Join(p.NewProtocolError(p.CodeRemoteExecUnresolved, "authority PTY input outcome uncertain"), err)
	}
	s.sequence = sequence
	return nil
}
func (s *AuthorityPTY) Resize(ctx context.Context, size workspaceexec.PTYSize) error {
	if !validAuthorityPTYSize(size) {
		return errors.New("invalid authority PTY size")
	}
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	if err := s.usable(); err != nil {
		return err
	}
	if s.exited.Load() {
		return errors.New("authority PTY already exited")
	}
	scoped, stop := scopedPTYContext(ctx, s.ctx)
	defer stop()
	if err := scoped.Err(); err != nil {
		return err
	}
	if err := s.owner.call(scoped, s.ioOperation(p.OperationPTYResize, p.OperationPTYLeaseResize), p.PTYResizeRequest{PTYRef: s.ref, Rows: size.Rows, Cols: size.Cols}, nil); err != nil {
		s.failed.Store(true)
		return err
	}
	return nil
}
func (s *AuthorityPTY) Close(ctx context.Context) error {
	s.closing.Store(true)
	s.cancel()
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	if s.confirmed {
		return nil
	}
	if s.heartbeatDone != nil {
		select {
		case <-s.heartbeatDone:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	// An unavailable/stale response is not a confirmed process exit.
	// Retain this exact object for cleanup retries; never open another
	// terminal in its place.
	if s.request.AuthorityJournal != "" {
		if err := s.owner.cancelOwned(ctx, s.request); err != nil {
			return err
		}
		h := s.owner
		h.ownershipMu.Lock()
		if h.ownershipRetired || h.ownership == nil {
			h.ownershipMu.Unlock()
			return errors.New("PTY ownership store retired; recover on restart")
		}
		err := h.ownership.ForgetPTY(s.ref.ID)
		if err != nil {
			h.ownershipFailed = true
		}
		h.ownershipMu.Unlock()
		if err != nil {
			return err
		}
	} else if err := s.owner.call(ctx, p.OperationPTYClose, s.ref, nil); err != nil {
		return err
	}
	s.confirmed = true
	s.owner.forget(s)
	return nil
}
func (h *AuthorityPTYHost) Close(ctx context.Context) error {
	h.cancel()
	// Cancel approval and wait for any in-progress open to settle before
	// enumerating handles. A compliant approval callback honors context.
	h.admission.Lock()
	h.admission.Unlock()
	h.mu.Lock()
	items := make([]*AuthorityPTY, 0, len(h.items))
	for s := range h.items {
		items = append(items, s)
	}
	h.mu.Unlock()
	var err error
	for _, s := range items {
		err = errors.Join(err, s.Close(ctx))
	}
	h.ownershipMu.Lock()
	h.ownershipRetired = true
	h.ownershipMu.Unlock()
	return err
}

var _ workspaceexec.InteractiveTerminal = (*AuthorityPTY)(nil)
