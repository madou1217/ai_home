package remoteworkspace

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/contracts/workspaceexec"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

type RPC interface {
	Call(context.Context, string, string, any) (json.RawMessage, error)
}

// Approve is a host-side human approval callback. It is not supplied to agents,
// and must never approve automatically on behalf of an untrusted agent.
type Approve func(context.Context, p.ApprovalRequest) (bool, error)

// execOwnership is optional for historical embedding APIs; the native
// CLI attaches durable state before exposing the host to a harness.
type execOwnership interface {
	Record(p.RemoteExecStartRequest) error
	Forget(string) error
	Close() error
}
type AuthorityTerminalHost struct {
	root, workspace           string
	connectorID, rootIdentity string
	rpc                       RPC
	approve                   Approve
	mu                        sync.Mutex
	terminals                 map[string]*authorityTerminal
	pending                   map[string]p.RemoteExecStartRequest
	ownership                 execOwnership
	ownershipFailed           bool
	journalIdentity           string
	closed                    bool
}
type authorityTerminal struct {
	mu              sync.Mutex
	id              string
	launchID        string
	request         p.RemoteExecStartRequest
	stdout, stderr  int64
	output          []byte
	limit           int
	truncated, done bool
	confirmed       bool
	exit            int64
	signal          string
}

func NewAuthorityTerminalHost(root, workspace string, rpc RPC, approve Approve) (*AuthorityTerminalHost, error) {
	if !filepath.IsAbs(root) || workspace == "" || rpc == nil || approve == nil {
		return nil, errors.New("mounted root, workspace, transport and approval broker required")
	}
	return &AuthorityTerminalHost{root: filepath.Clean(root), workspace: workspace, rpc: rpc, approve: approve, terminals: make(map[string]*authorityTerminal), pending: make(map[string]p.RemoteExecStartRequest)}, nil
}
func (h *AuthorityTerminalHost) call(ctx context.Context, op string, in, out any) error {
	raw, err := h.rpc.Call(ctx, h.workspace, op, in)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// Retry only a read, interruption, or the exact same journaled launch UUID.
// Approval decisions are never retried automatically.
func (h *AuthorityTerminalHost) callRecovering(ctx context.Context, op string, in, out any) error {
	switch op {
	case p.OperationRemoteExecStart, p.OperationRemoteExecStartOwned, p.OperationRemoteExecInspect, p.OperationRemoteExecCancelOwned, p.OperationRemoteExecCancelLaunch, p.OperationWatchJob, p.OperationInterruptJob:
	default:
		return errors.New("RPC is not eligible for transparent recovery")
	}
	budget, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	delay := 200 * time.Millisecond
	for {
		err := h.call(budget, op, in, out)
		if err == nil {
			return nil
		}
		if budget.Err() != nil {
			return err
		}
		var network net.Error
		switch p.ErrorCode(err) {
		case p.CodeWorkspaceOffline, p.CodeConnectorDisconnected, p.CodeRequestTimeout:
		default:
			if !errors.As(err, &network) && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
				return err
			}
		}
		select {
		case <-budget.Done():
			return err
		case <-time.After(delay):
		}
		delay = min(delay*2, time.Second)
	}
}

func (h *AuthorityTerminalHost) prepare(spec workspaceexec.TerminalSpec) (p.RemoteExecStartRequest, error) {
	cmd := spec.Command
	// Known portable shell names only; an arbitrary host path is never mapped
	// by stripping its directory. The authority decides its own PATH resolution.
	switch cmd {
	case "/bin/sh", "/bin/bash", "/bin/zsh":
		cmd = filepath.Base(cmd)
	}
	cwd := spec.Cwd
	if cwd == "" {
		cwd = h.root
	}
	if len(spec.Env) != 0 {
		return p.RemoteExecStartRequest{}, errors.New("agent environment overrides are not forwarded to the authority")
	}
	indices := []int{}
	for i, a := range spec.Args {
		if filepath.IsAbs(a) {
			indices = append(indices, i)
		} else if strings.Contains(a, h.root+"/") || a == h.root {
			return p.RemoteExecStartRequest{}, errors.New("embedded agent-host mount path requires explicit path mapping")
		}
	}
	return PrepareAuthority(h.root, ExecSpec{Target: TargetAuthority, Cwd: cwd, Executable: cmd, Args: spec.Args, PathArgs: indices})
}
func (h *AuthorityTerminalHost) Create(ctx context.Context, spec workspaceexec.TerminalSpec) (string, error) {
	r, err := h.prepare(spec)
	if err != nil {
		return "", err
	}
	return h.startPrepared(ctx, r, spec.OutputByteLimit)
}

// Start is the explicit structured command entry for any trusted harness
// adapter. Unlike ACP Create, path argument indices must be provided.
func (h *AuthorityTerminalHost) Start(ctx context.Context, spec ExecSpec, outputByteLimit *int64) (string, error) {
	r, err := PrepareAuthority(h.root, spec)
	if err != nil {
		return "", err
	}
	return h.startPrepared(ctx, r, outputByteLimit)
}
func (h *AuthorityTerminalHost) startPrepared(ctx context.Context, r p.RemoteExecStartRequest, outputByteLimit *int64) (id string, retErr error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	h.mu.Lock()
	if h.closed || h.ownershipFailed || len(h.terminals)+len(h.pending) >= 16 {
		h.mu.Unlock()
		return "", errors.New("remote terminal host closed or full")
	}
	// Serial admission prevents concurrent terminal creations from exceeding the
	// cap and ensures close cannot race an approved launch.
	defer h.mu.Unlock()
	var out p.StartJobResult
	r.ConnectorID = h.connectorID
	r.RootIdentity = h.rootIdentity
	operation := p.OperationRemoteExecStart
	if h.ownership != nil {
		operation = p.OperationRemoteExecStartOwned
		r.AuthorityJournal = h.journalIdentity
	}
	// Own the exact request before any launch RPC. On uncertainty cancel
	// by fingerprint, not by reissuing Start to discover a job ID.
	if h.ownership != nil {
		if err := h.ownership.Record(r); err != nil {
			h.ownershipFailed = true
			return "", err
		}
	}
	h.pending[r.ID] = r
	launched := false
	defer func() {
		if !launched {
			cleanup, stop := context.WithTimeout(context.Background(), 8*time.Second)
			defer stop()
			retErr = errors.Join(retErr, h.cancelPendingLocked(cleanup, r.ID))
		}
	}()
	err := h.callRecovering(ctx, operation, r, &out)
	if p.ErrorCode(err) == p.CodeApprovalRequired && h.ownership == nil {
		delete(h.pending, r.ID)
	}
	if p.ErrorCode(err) == p.CodeApprovalRequired {
		var list p.ListApprovalsResult
		if err = h.call(ctx, p.OperationListApprovals, struct{}{}, &list); err != nil {
			return "", err
		}
		raw, _ := json.Marshal(r)
		expected := "RemoteExec argv: " + string(raw)
		var request *p.ApprovalRequest
		for _, candidate := range list.Approvals {
			if candidate.Command == expected && candidate.Cwd == r.Cwd {
				if request != nil {
					return "", errors.New("multiple matching approvals")
				}
				copy := candidate
				request = &copy
			}
		}
		if request == nil {
			return "", errors.New("exact remote command approval missing")
		}
		approved, e := h.approve(ctx, *request)
		if e != nil {
			return "", e
		}
		if err = h.call(ctx, p.OperationDecideApproval, p.DecideApprovalRequest{ID: request.ID, Approve: approved}, nil); err != nil {
			return "", err
		}
		if !approved {
			return "", p.NewProtocolError(p.CodeApprovalDenied, "authority command denied")
		}
		r.ApprovalID = request.ID
		h.pending[r.ID] = r
		err = h.callRecovering(ctx, operation, r, &out)
	}
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// Accept the exact legacy prefix only for a positively acknowledged
	// old connector launch; never use that prefix to recover uncertainty.
	expected := p.StructuredJobID(r.ID)
	if out.JobID != expected && (h.ownership != nil || out.JobID != expected[:22]) {
		return "", errors.New("remote command returned mismatched job identity")
	}
	if _, exists := h.terminals[out.JobID]; exists {
		return "", errors.New("remote command identity already owned")
	}
	limit := 256 * 1024
	if outputByteLimit != nil && *outputByteLimit > 0 && *outputByteLimit < int64(limit) {
		limit = int(*outputByteLimit)
	}
	h.terminals[out.JobID] = &authorityTerminal{id: out.JobID, launchID: r.ID, request: r, limit: limit}
	delete(h.pending, r.ID)
	launched = true
	return out.JobID, nil
}
func (h *AuthorityTerminalHost) find(id string) (*authorityTerminal, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.terminals[id]
	if t == nil {
		return nil, errors.New("unknown authority terminal")
	}
	return t, nil
}

// JobFrame preserves stdout/stderr as bytes and carries source-side loss
// information, not truncation of ACP's separate bounded history.
type JobFrame struct {
	Stdout   []byte
	Stderr   []byte
	Dropped  bool
	Done     bool
	ExitCode int64
	Signal   string
}

func (h *AuthorityTerminalHost) pollFrame(ctx context.Context, t *authorityTerminal, wait int) (JobFrame, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return JobFrame{Done: true, ExitCode: t.exit, Signal: t.signal}, nil
	}
	var r p.WatchJobResult
	if err := h.callRecovering(ctx, p.OperationWatchJob, p.WatchJobRequest{JobID: t.id, StdoutOffset: t.stdout, StderrOffset: t.stderr, WaitMS: wait}, &r); err != nil {
		return JobFrame{}, err
	}
	a, err := base64.StdEncoding.DecodeString(r.Stdout)
	if err != nil {
		return JobFrame{}, err
	}
	b, err := base64.StdEncoding.DecodeString(r.Stderr)
	if err != nil {
		return JobFrame{}, err
	}
	if r.JobID != t.id || r.StdoutOffset < t.stdout || r.StderrOffset < t.stderr || len(a) > 128*1024 || len(b) > 128*1024 {
		return JobFrame{}, errors.New("remote job cursor invalid")
	}
	switch r.State {
	case p.JobRunning, p.JobExited, p.JobFailed, p.JobTimedOut, p.JobInterrupted, p.JobLost:
	default:
		return JobFrame{}, errors.New("unknown remote job state")
	}
	da, db := r.StdoutOffset-t.stdout, r.StderrOffset-t.stderr
	if da < int64(len(a)) || db < int64(len(b)) {
		return JobFrame{}, errors.New("remote job output cursor regressed")
	}
	if da != int64(len(a)) || db != int64(len(b)) {
		if !r.Dropped {
			return JobFrame{}, errors.New("remote job output cursor mismatch")
		}
		t.truncated = true
	}
	t.stdout, t.stderr = r.StdoutOffset, r.StderrOffset
	t.output = append(t.output, a...)
	t.output = append(t.output, b...)
	if len(t.output) > t.limit {
		t.output = append([]byte(nil), t.output[len(t.output)-t.limit:]...)
		t.truncated = true
	}
	t.truncated = t.truncated || r.Truncated || r.Dropped
	if r.State != p.JobRunning && len(a) < 128*1024 && len(b) < 128*1024 {
		t.done = true
		t.confirmed = r.State != p.JobLost && r.EndedAt > 0
		t.exit = int64(r.ExitCode)
		if r.State != p.JobExited {
			t.signal = r.State
		}
	}
	return JobFrame{Stdout: a, Stderr: b, Dropped: r.Dropped || r.Truncated, Done: t.done, ExitCode: t.exit, Signal: t.signal}, nil
}
func (h *AuthorityTerminalHost) poll(ctx context.Context, t *authorityTerminal, wait int) error {
	_, err := h.pollFrame(ctx, t, wait)
	return err
}

// Stream is for a single exclusive output consumer per job. Do not mix\n// Stream and Output/Wait polling for the same job; they share byte cursors.
func (h *AuthorityTerminalHost) Stream(ctx context.Context, id string, emit func(JobFrame) error) error {
	t, err := h.find(id)
	if err != nil {
		return err
	}
	if emit == nil {
		return errors.New("remote output sink required")
	}
	for {
		if err = ctx.Err(); err != nil {
			return err
		}
		f, e := h.pollFrame(ctx, t, 1000)
		if e != nil {
			return e
		}
		if len(f.Stdout) > 0 || len(f.Stderr) > 0 || f.Dropped || f.Done {
			if err = emit(f); err != nil {
				return err
			}
		}
		if f.Done {
			return nil
		}
	}
}
func (h *AuthorityTerminalHost) Output(ctx context.Context, id string) (workspaceexec.TerminalOutput, error) {
	t, err := h.find(id)
	if err != nil {
		return workspaceexec.TerminalOutput{}, err
	}
	if err = h.poll(ctx, t, 0); err != nil {
		return workspaceexec.TerminalOutput{}, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	out := workspaceexec.TerminalOutput{Output: string(t.output), Truncated: t.truncated, Signal: t.signal}
	if t.done {
		code := t.exit
		out.ExitCode = &code
	}
	return out, nil
}
func (h *AuthorityTerminalHost) Wait(ctx context.Context, id string) (workspaceexec.TerminalExit, error) {
	t, err := h.find(id)
	if err != nil {
		return workspaceexec.TerminalExit{}, err
	}
	for {
		if err = ctx.Err(); err != nil {
			return workspaceexec.TerminalExit{}, err
		}
		if err = h.poll(ctx, t, 1000); err != nil {
			return workspaceexec.TerminalExit{}, err
		}
		t.mu.Lock()
		if t.done {
			code, signal := t.exit, t.signal
			t.mu.Unlock()
			return workspaceexec.TerminalExit{ExitCode: &code, Signal: signal}, nil
		}
		t.mu.Unlock()
	}
}
func (h *AuthorityTerminalHost) Kill(ctx context.Context, id string) error {
	t, err := h.find(id)
	if err != nil {
		return err
	}
	if t.request.AuthorityJournal != "" {
		result, err := h.cancelLaunch(ctx, t.request)
		if err != nil {
			return err
		}
		if result.State != p.RemoteExecTerminationConfirmed {
			return p.NewProtocolError(p.CodeRemoteExecUnresolved, "acknowledged job termination not confirmed")
		}
		return nil
	}
	var result p.InterruptJobResult
	if err := h.callRecovering(ctx, p.OperationInterruptJob, p.InterruptJobRequest{JobID: id}, &result); err != nil {
		return err
	}
	if result.JobID != id {
		return errors.New("remote interruption identity mismatch")
	}
	switch result.State {
	case p.JobExited, p.JobFailed, p.JobTimedOut, p.JobInterrupted:
		return nil
	default:
		return p.NewProtocolError(p.CodeRemoteExecUnresolved, "remote job termination not confirmed")
	}
}
func (h *AuthorityTerminalHost) Release(ctx context.Context, id string) error {
	t, err := h.find(id)
	if err != nil {
		return err
	}
	t.mu.Lock()
	done := t.done && t.confirmed
	t.mu.Unlock()
	if !done || t.request.AuthorityJournal != "" {
		if err = h.Kill(ctx, id); err != nil {
			return err
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ownership != nil {
		if err = h.ownership.Forget(t.launchID); err != nil {
			h.ownershipFailed = true
			return err
		}
	}
	delete(h.terminals, id)
	return nil
}

// cancelPendingLocked never forgets an uncertain launch unless the
// authority has durably fenced the launch or confirmed termination.
func (h *AuthorityTerminalHost) cancelPendingLocked(ctx context.Context, id string) error {
	r, ok := h.pending[id]
	if !ok {
		return nil
	}
	if _, err := h.cancelLaunch(ctx, r); err != nil {
		return err
	}
	if h.ownership != nil {
		if err := h.ownership.Forget(id); err != nil {
			h.ownershipFailed = true
			return err
		}
	}
	delete(h.pending, id)
	return nil
}
func (h *AuthorityTerminalHost) cancelLaunch(ctx context.Context, r p.RemoteExecStartRequest) (p.RemoteExecCancelResult, error) {
	r.ApprovalID = ""
	op := p.OperationRemoteExecCancelLaunch
	if r.AuthorityJournal != "" {
		op = p.OperationRemoteExecCancelOwned
	}
	var result p.RemoteExecCancelResult
	if err := h.callRecovering(ctx, op, r, &result); err != nil {
		return result, err
	}
	if result.ID != r.ID || (result.State != p.RemoteExecLaunchCancelled && result.State != p.RemoteExecTerminationConfirmed) {
		return result, p.NewProtocolError(p.CodeRemoteExecUnresolved, "remote launch cancellation proof invalid")
	}
	return result, nil
}
func (h *AuthorityTerminalHost) Close(ctx context.Context) error {
	h.mu.Lock()
	h.closed = true
	var err error
	for id := range h.pending {
		err = errors.Join(err, h.cancelPendingLocked(ctx, id))
	}
	ids := make([]string, 0, len(h.terminals))
	for id := range h.terminals {
		ids = append(ids, id)
	}
	h.mu.Unlock()
	for _, id := range ids {
		if e := h.Release(ctx, id); e != nil {
			err = errors.Join(err, fmt.Errorf("release authority terminal: %w", e))
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ownership != nil {
		err = errors.Join(err, h.ownership.Close())
		h.ownership = nil
	}
	return err
}

var _ workspaceexec.TerminalHost = (*AuthorityTerminalHost)(nil)

// Compatibility for the original AGY/Mac integration and historical probes.
// New harnesses use AuthorityTerminalHost; the workspace is the destination.
type MacTerminalHost = AuthorityTerminalHost

func NewMacTerminalHost(root, workspace string, rpc RPC, approve Approve) (*MacTerminalHost, error) {
	return NewAuthorityTerminalHost(root, workspace, rpc, approve)
}
