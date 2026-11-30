package workspaceconnector

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"github.com/madou1217/ai_home/internal/runtime/pty"
	"github.com/madou1217/ai_home/internal/runtime/terminalsession"
)

const ptyOutputLimit = p.PTYOutputLimit
const ptyChunkLimit = p.PTYChunkLimit
const ptyInputLimit = p.PTYInputLimit

// ptyPlane belongs to Supervise, not a WebSocket session. Reconnecting
// preserves the terminal and output cursor while a process restart does not.
type ptyPlane struct {
	mu           sync.Mutex
	scope        string
	rootIdentity string
	log          *journal.Journal
	service      *terminalsession.Service
	items        map[string]*remotePTY
	closed       bool
	isolated     bool
}
type remotePTY struct {
	mu              sync.Mutex
	inputMu         sync.Mutex
	id              string
	owned           *p.PTYOpenRequest
	created         time.Time
	finished        time.Time
	incomplete      bool
	confirmed       bool
	timer           *time.Timer
	output          []byte
	floor           int64
	end             int64
	exited          bool
	exitCode        int
	notify          chan struct{}
	inputSeq        uint64
	inputDigest     [32]byte
	inputFailed     bool
	closing         bool
	leaseGeneration uint64
	leaseToken      string
	leaseUntil      time.Time
}

func newPTYPlane(isolated bool) *ptyPlane {
	return &ptyPlane{items: make(map[string]*remotePTY), isolated: isolated}
}
func (t *ptyPlane) bind(ctx context.Context, stateDir, workspace, root, rootPath string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	scope := workspace + "\x00" + root + "\x00" + rootPath
	if t.closed {
		return errors.New("PTY supervisor closed")
	}
	if t.log != nil {
		if t.scope != scope {
			return errors.New("PTY workspace/root identity changed")
		}
		return nil
	}
	dir := filepath.Join(stateDir, "pty-intents")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	log, err := journal.Open(ctx, dir, workspace, root)
	if err != nil {
		return err
	}
	var starter pty.Starter = pty.NewNativeStarter()
	if t.isolated {
		starter, err = newIsolatedPTYStarter(rootPath, root, stateDir)
		if err != nil {
			_ = log.Close()
			return err
		}
	}
	t.service = terminalsession.NewService(starter, terminalsession.Options{MaxSessions: 4, MaxBufferBytes: ptyOutputLimit, ExitRetention: time.Minute})
	t.log, t.scope, t.rootIdentity = log, scope, root
	return nil
}
func (t *ptyPlane) Close() {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	if t.service != nil {
		// Preserve proof before the service removes its session objects.
		for _, item := range t.items {
			if item.owned != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				if t.closeConfirmed(ctx, item) == nil {
					_ = t.log.SealOwnedPTY(ctx, item.owned.ID, *item.owned, true)
				}
				cancel()
			}
		}
		t.service.Shutdown()
	}
	if t.log != nil {
		_ = t.log.Close()
	}
	t.mu.Unlock()
}
func (r *remotePTY) signal() { close(r.notify); r.notify = make(chan struct{}) }
func (r *remotePTY) pump(sub *terminalsession.Subscription, terminate func()) {
	defer sub.Close()
	for f := range sub.C {
		r.mu.Lock()
		if f.Type == terminalsession.FrameOutput {
			if !f.CursorValid || f.ByteOffset < r.end {
				r.incomplete = true
				r.signal()
				r.mu.Unlock()
				terminate()
				break
			}
			if f.ByteOffset > r.end {
				// A late subscriber or buffer overflow creates a real gap.
				// Keep only contiguous bytes following the gap.
				r.output = nil
				r.floor = f.ByteOffset
				r.end = f.ByteOffset
			}
			r.output = append(r.output, f.Data...)
			r.end += int64(len(f.Data))
			if len(r.output) > ptyOutputLimit {
				drop := len(r.output) - ptyOutputLimit
				r.output = append([]byte(nil), r.output[drop:]...)
				r.floor += int64(drop)
			}
		} else if f.Type == terminalsession.FrameExit {
			r.exited = true
			r.exitCode = f.ExitCode
			r.confirmed = r.confirmed || f.Reason == "exit" || f.Reason == "output_incomplete"
			r.finished = time.Now()
			if f.Reason != "exit" {
				r.incomplete = true
			}
		}
		r.signal()
		r.mu.Unlock()
	}
	r.mu.Lock()
	unexpected := !r.exited
	if unexpected {
		r.exited = true
		r.exitCode = -1
		r.finished = time.Now()
		r.incomplete = true
	}
	if r.timer != nil && r.confirmed {
		r.timer.Stop()
	}
	r.signal()
	r.mu.Unlock()
	if unexpected {
		terminate()
	}
}
func validPTYSize(rows, cols uint16) bool {
	return rows >= 1 && rows <= 200 && cols >= 2 && cols <= 500
}
func (t *ptyPlane) open(ctx context.Context, files *filesystem, approvals *approvalManager, op string, r p.PTYOpenRequest) (p.PTYOpenResult, error) {
	var out p.PTYOpenResult
	if op != p.OperationPTYOpen && op != p.OperationPTYOpenIsolated && op != p.OperationPTYOpenOwned {
		return out, p.NewProtocolError(p.CodeUnsupportedOperation, "unknown PTY open operation")
	}
	if (op == p.OperationPTYOpenIsolated || op == p.OperationPTYOpenOwned) && !t.isolated {
		return out, p.NewProtocolError(p.CodeCapabilityNotAllowed, "isolated PTY required; no downgrade")
	}
	if err := validateExec(r.RemoteExecStartRequest); err != nil {
		return out, err
	}
	if !validPTYSize(r.Rows, r.Cols) {
		return out, p.NewProtocolError(p.CodeInvalidPayload, "invalid PTY size")
	}
	approval := r.ApprovalID
	r.ApprovalID = ""
	raw, err := json.Marshal(r)
	if err != nil {
		return out, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.log == nil {
		return out, p.NewProtocolError(p.CodeConnectorDisconnected, "PTY supervisor closed")
	}
	if op == p.OperationPTYOpenOwned {
		if r.AuthorityJournal != t.log.Instance() {
			return out, p.NewProtocolError(p.CodeVersionConflict, "PTY journal identity differs")
		}
		sealed, _, err := t.log.PTYTerminated(ctx, r.ID, r)
		if err != nil {
			return out, execJournalError(err)
		}
		if sealed {
			return out, p.NewProtocolError(p.CodeRemoteExecCancelled, "PTY launch durably closed")
		}
	} else if r.AuthorityJournal != "" {
		return out, p.NewProtocolError(p.CodeInvalidPayload, "owned PTY requires versioned operation")
	}
	if item, found, err := t.log.Lookup(ctx, r.ID, op, r); err != nil {
		return out, execJournalError(err)
	} else if found {
		if item.State != journal.Committed || json.Unmarshal(item.Result, &out) != nil || t.items[out.ID] == nil {
			return p.PTYOpenResult{}, p.NewProtocolError(p.CodeStaleHandle, "PTY launch is unresolved or no longer live")
		}
		return out, nil
	}
	// Bound retained sessions and kill expired running terminals.
	for id, s := range t.items {
		s.mu.Lock()
		expired := s.confirmed && s.exited && !s.finished.IsZero() && time.Since(s.finished) > time.Minute
		s.mu.Unlock()
		if expired {
			if s.owned != nil {
				if err := t.log.SealOwnedPTY(ctx, id, *s.owned, true); err != nil {
					continue
				}
			}
			_ = t.service.Kill(s.id)
			delete(t.items, id)
		}
	}
	if len(t.items) >= 4 {
		return out, p.NewProtocolError(p.CodeMountLimit, "PTY limit reached")
	}
	cwd, err := files.commandDir(r.Cwd)
	if err != nil {
		return out, err
	}
	prefix := "RemotePTY argv: "
	if op == p.OperationPTYOpenIsolated || op == p.OperationPTYOpenOwned {
		prefix = "RemotePTY isolated argv: "
	}
	if err = approvals.Require(prefix+string(raw), r.Cwd, approval); err != nil {
		return out, err
	}
	if err = ctx.Err(); err != nil {
		return out, err
	}
	d, err := t.log.BeginWithEvidence(ctx, r.ID, op, r, map[string]string{"cwd": r.Cwd})
	if err != nil {
		return out, execJournalError(err)
	}
	if !d.Execute {
		return out, p.NewProtocolError(p.CodeRemoteExecUnresolved, "PTY launch already recorded")
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	snap, err := t.service.Create(ctx, terminalsession.Spec{Key: r.ID, Path: r.Executable, Args: r.Args, Dir: cwd, Size: pty.Size{Rows: r.Rows, Cols: r.Cols}, Persistent: true})
	if err != nil {
		_ = t.log.Finish(finish, d.Ticket, journal.Ambiguous, struct{}{})
		return out, p.NewProtocolError(p.CodeRemoteExecUnresolved, "PTY launch failed")
	}
	item := &remotePTY{id: snap.ID, created: time.Now(), notify: make(chan struct{})}
	if op == p.OperationPTYOpenOwned {
		copy := r
		item.owned = &copy
	}
	t.items[r.ID] = item
	sub, err := t.service.Subscribe(snap.ID, 256)
	if err != nil {
		killCtx, killCancel := context.WithTimeout(context.Background(), 5*time.Second)
		if t.closeConfirmed(killCtx, item) == nil {
			item.mu.Lock()
			item.exited = true
			item.exitCode = -1
			item.finished = time.Now()
			item.mu.Unlock()
		}
		killCancel()
		_ = t.log.Finish(finish, d.Ticket, journal.Ambiguous, struct{}{})
		item.mu.Lock()
		confirmed := item.confirmed
		item.mu.Unlock()
		if item.owned != nil && confirmed {
			_ = t.log.SealOwnedPTY(finish, r.ID, r, true)
		}
		return out, p.NewProtocolError(p.CodeRemoteExecUnresolved, "PTY output unavailable")
	}
	out.ID = r.ID
	out.Isolated = t.isolated
	t.items[out.ID] = item
	// Publish the timer before starting the pump. Natural exit cancels it;
	// the absolute deadline remains independent of reconnect and polling.
	item.timer = time.AfterFunc(p.JobTimeout(r.TimeoutMS), func() { t.stopPTY(item) })
	go func() { item.pump(sub, func() { t.stopPTY(item) }); t.recordOwnedExit(item) }()
	if err = t.log.Finish(finish, d.Ticket, journal.Committed, out); err != nil {
		t.stopPTY(item)
		return p.PTYOpenResult{}, execJournalError(err)
	}
	return out, nil
}
func (t *ptyPlane) find(id string) (*remotePTY, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	item := t.items[id]
	if t.closed || item == nil {
		return nil, p.NewProtocolError(p.CodeStaleHandle, "PTY no longer exists")
	}
	return item, nil
}
func (t *ptyPlane) read(ctx context.Context, r p.PTYReadRequest, leased bool) (p.PTYReadResult, error) {
	var out p.PTYReadResult
	if r.Offset < 0 || r.WaitMS < 0 || r.WaitMS > 2000 {
		return out, p.NewProtocolError(p.CodeInvalidPayload, "invalid PTY cursor")
	}
	s, err := t.find(r.ID)
	if err != nil {
		return out, err
	}
	timer := time.NewTimer(time.Duration(r.WaitMS) * time.Millisecond)
	defer timer.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return p.PTYReadResult{}, err
		}
		s.mu.Lock()
		if err := s.authorizeLeaseLocked(r.PTYRef, leased); err != nil {
			s.mu.Unlock()
			return p.PTYReadResult{}, err
		}
		if r.Offset > s.end {
			s.mu.Unlock()
			return out, p.NewProtocolError(p.CodeInvalidPayload, "PTY cursor exceeds output")
		}
		offset := r.Offset
		if offset < s.floor {
			offset = s.floor
			out.Dropped = true
		}
		end := offset + ptyChunkLimit
		if end > s.end {
			end = s.end
		}
		out.Data = append([]byte(nil), s.output[offset-s.floor:end-s.floor]...)
		out.Next = end
		out.Exited = s.exited && end == s.end
		out.ExitCode = s.exitCode
		out.Incomplete = s.incomplete
		wait := s.notify
		s.mu.Unlock()
		if len(out.Data) > 0 || out.Exited || out.Dropped || out.Incomplete || r.WaitMS == 0 {
			return out, nil
		}
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-timer.C:
			if err := ctx.Err(); err != nil {
				return p.PTYReadResult{}, err
			}
			s.mu.Lock()
			err := s.authorizeLeaseLocked(r.PTYRef, leased)
			s.mu.Unlock()
			if err != nil {
				return p.PTYReadResult{}, err
			}
			return out, nil
		case <-wait:
		}
	}
}
func (t *ptyPlane) input(ctx context.Context, r p.PTYInputRequest, leased bool) error {
	if len(r.Data) == 0 || len(r.Data) > ptyInputLimit || r.Sequence == 0 {
		return p.NewProtocolError(p.CodeInvalidPayload, "invalid PTY input")
	}
	s, err := t.find(r.ID)
	if err != nil {
		return err
	}
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	digest := sha256.Sum256(r.Data)
	s.mu.Lock()
	err = s.authorizeLeaseLocked(r.PTYRef, leased)
	closing := s.closing || s.confirmed || s.exited
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if closing {
		return p.NewProtocolError(p.CodeStaleHandle, "PTY closing")
	}
	if s.inputFailed {
		return p.NewProtocolError(p.CodeRemoteExecUnresolved, "PTY input outcome uncertain")
	}
	if r.Sequence == s.inputSeq && digest == s.inputDigest {
		return nil
	}
	if s.inputSeq == ^uint64(0) || r.Sequence != s.inputSeq+1 {
		return p.NewProtocolError(p.CodeVersionConflict, "PTY input sequence mismatch")
	}
	literal := false
	done := make(chan error, 1)
	go func() { done <- t.service.WriteInput(s.id, r.Data, &literal) }()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	select {
	case err = <-done:
	case <-ctx.Done():
		err = ctx.Err()
		t.stopPTY(s)
	case <-timer.C:
		err = context.DeadlineExceeded
		t.stopPTY(s)
	}
	if err != nil {
		s.inputFailed = true
		return p.NewProtocolError(p.CodeRemoteExecUnresolved, "PTY input outcome uncertain")
	}
	s.inputSeq, s.inputDigest = r.Sequence, digest
	return nil
}
func (t *ptyPlane) dispatch(ctx context.Context, files *filesystem, approvals *approvalManager, req p.Message) (any, error) {
	switch req.Operation {
	case p.OperationPTYInspectOwned:
		return t.ownedIdentity()
	case p.OperationPTYCancelOwned:
		var r p.PTYOpenRequest
		if err := decodePayload(req.Payload, &r); err != nil {
			return nil, err
		}
		return t.cancelOwned(ctx, r)
	case p.OperationPTYOpen, p.OperationPTYOpenOwned, p.OperationPTYOpenIsolated:
		var r p.PTYOpenRequest
		if err := decodePayload(req.Payload, &r); err != nil {
			return nil, err
		}
		return t.open(ctx, files, approvals, req.Operation, r)
	case p.OperationPTYLeaseAcquire:
		var r p.PTYLeaseAcquireRequest
		if err := decodePayload(req.Payload, &r); err != nil {
			return nil, err
		}
		return t.acquireLease(ctx, r)
	case p.OperationPTYLeaseRelease:
		var r p.PTYRef
		if err := decodePayload(req.Payload, &r); err != nil {
			return nil, err
		}
		return struct{}{}, t.releaseLease(ctx, r)
	case p.OperationPTYStatus, p.OperationPTYLeaseStatus:
		var r p.PTYRef
		if err := decodePayload(req.Payload, &r); err != nil {
			return nil, err
		}
		return t.status(ctx, r, req.Operation == p.OperationPTYLeaseStatus)
	case p.OperationPTYRead, p.OperationPTYLeaseRead:
		var r p.PTYReadRequest
		if err := decodePayload(req.Payload, &r); err != nil {
			return nil, err
		}
		return t.read(ctx, r, req.Operation == p.OperationPTYLeaseRead)
	case p.OperationPTYInput, p.OperationPTYLeaseInput:
		var r p.PTYInputRequest
		if err := decodePayload(req.Payload, &r); err != nil {
			return nil, err
		}
		return struct{}{}, t.input(ctx, r, req.Operation == p.OperationPTYLeaseInput)
	case p.OperationPTYResize, p.OperationPTYLeaseResize:
		var r p.PTYResizeRequest
		if err := decodePayload(req.Payload, &r); err != nil {
			return nil, err
		}
		if !validPTYSize(r.Rows, r.Cols) {
			return nil, p.NewProtocolError(p.CodeInvalidPayload, "invalid PTY size")
		}
		s, err := t.find(r.ID)
		if err != nil {
			return nil, err
		}
		s.inputMu.Lock()
		defer s.inputMu.Unlock()
		s.mu.Lock()
		err = s.authorizeLeaseLocked(r.PTYRef, req.Operation == p.OperationPTYLeaseResize)
		closing := s.closing || s.confirmed || s.exited
		s.mu.Unlock()
		if err != nil {
			return nil, err
		}
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		if closing {
			return nil, p.NewProtocolError(p.CodeStaleHandle, "PTY closing")
		}
		_, err = t.service.Resize(s.id, pty.Size{Rows: r.Rows, Cols: r.Cols})
		return struct{}{}, err
	case p.OperationPTYClose:
		var r p.PTYRef
		if err := decodePayload(req.Payload, &r); err != nil {
			return nil, err
		}
		s, err := t.find(r.ID)
		if err != nil {
			return nil, err
		}
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		s.mu.Lock()
		err = s.authorizeLeaseLocked(r, false)
		if err == nil {
			s.closing = true
		}
		s.mu.Unlock()
		if err != nil {
			return nil, err
		}
		if s.owned != nil {
			_, err = t.cancelOwned(ctx, *s.owned)
			return struct{}{}, err
		}
		return struct{}{}, t.closeConfirmed(ctx, s)
	default:
		return nil, p.NewProtocolError(p.CodeUnsupportedOperation, "unknown PTY operation")
	}
}

func (t *ptyPlane) stopPTY(s *remotePTY) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = t.closeConfirmed(ctx, s)
}
func (t *ptyPlane) closeConfirmed(ctx context.Context, s *remotePTY) error {
	s.mu.Lock()
	if s.confirmed {
		s.mu.Unlock()
		return nil
	}
	s.closing = true
	s.incomplete = true
	s.signal()
	s.mu.Unlock()
	budget, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := t.service.KillConfirmed(budget, s.id)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil || s.confirmed {
		s.confirmed = true
		if s.timer != nil {
			s.timer.Stop()
		}
		return nil
	}
	return p.NewProtocolError(p.CodeRemoteExecUnresolved, "PTY process termination not confirmed")
}
