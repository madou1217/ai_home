package remoteworkspace

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/madou1217/ai_home/internal/adapters/agy/acpclient"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

type RPC interface {
	Call(context.Context, string, string, any) (json.RawMessage, error)
}

// Approve is a host-side human approval callback. It is not supplied to AGY,
// and must never approve automatically on behalf of an untrusted agent.
type Approve func(context.Context, p.ApprovalRequest) (bool, error)

type MacTerminalHost struct {
	root, workspace string
	rpc             RPC
	approve         Approve
	mu              sync.Mutex
	terminals       map[string]*macTerminal
	closed          bool
}
type macTerminal struct {
	mu              sync.Mutex
	id              string
	stdout, stderr  int64
	output          []byte
	limit           int
	truncated, done bool
	exit            int64
	signal          string
}

func NewMacTerminalHost(root, workspace string, rpc RPC, approve Approve) (*MacTerminalHost, error) {
	if !filepath.IsAbs(root) || workspace == "" || rpc == nil || approve == nil {
		return nil, errors.New("mounted root, workspace, transport and approval broker required")
	}
	return &MacTerminalHost{root: filepath.Clean(root), workspace: workspace, rpc: rpc, approve: approve, terminals: make(map[string]*macTerminal)}, nil
}
func (h *MacTerminalHost) call(ctx context.Context, op string, in, out any) error {
	raw, err := h.rpc.Call(ctx, h.workspace, op, in)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}
func (h *MacTerminalHost) prepare(spec acpclient.TerminalSpec) (p.RemoteExecStartRequest, error) {
	cmd := spec.Command
	// Known portable shell names only; an arbitrary host path is never mapped
	// by stripping its directory. Mac decides its own PATH resolution.
	switch cmd {
	case "/bin/sh", "/bin/bash", "/bin/zsh":
		cmd = filepath.Base(cmd)
	}
	cwd := spec.Cwd
	if cwd == "" {
		cwd = h.root
	}
	if len(spec.Env) != 0 {
		return p.RemoteExecStartRequest{}, errors.New("agent environment overrides are not forwarded to Mac")
	}
	indices := []int{}
	for i, a := range spec.Args {
		if filepath.IsAbs(a) {
			indices = append(indices, i)
		} else if strings.Contains(a, h.root+"/") || a == h.root {
			return p.RemoteExecStartRequest{}, errors.New("embedded AWS mount path requires explicit path mapping")
		}
	}
	return PrepareMac(h.root, ExecSpec{Target: TargetMac, Cwd: cwd, Executable: cmd, Args: spec.Args, PathArgs: indices})
}
func (h *MacTerminalHost) Create(ctx context.Context, spec acpclient.TerminalSpec) (string, error) {
	r, err := h.prepare(spec)
	if err != nil {
		return "", err
	}
	h.mu.Lock()
	if h.closed || len(h.terminals) >= 16 {
		h.mu.Unlock()
		return "", errors.New("remote terminal host closed or full")
	}
	// Serial admission prevents concurrent terminal creations from exceeding the
	// cap and ensures close cannot race an approved launch.
	defer h.mu.Unlock()
	var out p.StartJobResult
	err = h.call(ctx, p.OperationRemoteExecStart, r, &out)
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
			return "", p.NewProtocolError(p.CodeApprovalDenied, "Mac command denied")
		}
		r.ApprovalID = request.ID
		err = h.call(ctx, p.OperationRemoteExecStart, r, &out)
	}
	if err != nil {
		return "", err
	}
	if out.JobID == "" {
		return "", errors.New("remote command returned no job identity")
	}
	limit := 256 * 1024
	if spec.OutputByteLimit != nil && *spec.OutputByteLimit > 0 && *spec.OutputByteLimit < int64(limit) {
		limit = int(*spec.OutputByteLimit)
	}
	h.terminals[out.JobID] = &macTerminal{id: out.JobID, limit: limit}
	return out.JobID, nil
}
func (h *MacTerminalHost) find(id string) (*macTerminal, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.terminals[id]
	if t == nil {
		return nil, errors.New("unknown Mac terminal")
	}
	return t, nil
}
func (h *MacTerminalHost) poll(ctx context.Context, t *macTerminal, wait int) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return nil
	}
	var r p.WatchJobResult
	if err := h.call(ctx, p.OperationWatchJob, p.WatchJobRequest{JobID: t.id, StdoutOffset: t.stdout, StderrOffset: t.stderr, WaitMS: wait}, &r); err != nil {
		return err
	}
	a, err := base64.StdEncoding.DecodeString(r.Stdout)
	if err != nil {
		return err
	}
	b, err := base64.StdEncoding.DecodeString(r.Stderr)
	if err != nil {
		return err
	}
	if r.JobID != t.id || r.StdoutOffset < t.stdout || r.StderrOffset < t.stderr {
		return errors.New("remote job cursor regressed")
	}
	if int64(len(a)) != r.StdoutOffset-t.stdout || int64(len(b)) != r.StderrOffset-t.stderr {
		if !r.Dropped {
			return errors.New("remote job output cursor mismatch")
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
		t.exit = int64(r.ExitCode)
		if r.State != p.JobExited {
			t.signal = r.State
		}
	}
	return nil
}
func (h *MacTerminalHost) Output(ctx context.Context, id string) (acpclient.TerminalOutput, error) {
	t, err := h.find(id)
	if err != nil {
		return acpclient.TerminalOutput{}, err
	}
	if err = h.poll(ctx, t, 0); err != nil {
		return acpclient.TerminalOutput{}, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	out := acpclient.TerminalOutput{Output: string(t.output), Truncated: t.truncated, Signal: t.signal}
	if t.done {
		code := t.exit
		out.ExitCode = &code
	}
	return out, nil
}
func (h *MacTerminalHost) Wait(ctx context.Context, id string) (acpclient.TerminalExit, error) {
	t, err := h.find(id)
	if err != nil {
		return acpclient.TerminalExit{}, err
	}
	for {
		if err = ctx.Err(); err != nil {
			return acpclient.TerminalExit{}, err
		}
		if err = h.poll(ctx, t, 1000); err != nil {
			return acpclient.TerminalExit{}, err
		}
		t.mu.Lock()
		if t.done {
			code, signal := t.exit, t.signal
			t.mu.Unlock()
			return acpclient.TerminalExit{ExitCode: &code, Signal: signal}, nil
		}
		t.mu.Unlock()
	}
}
func (h *MacTerminalHost) Kill(ctx context.Context, id string) error {
	if _, err := h.find(id); err != nil {
		return err
	}
	return h.call(ctx, p.OperationInterruptJob, p.InterruptJobRequest{JobID: id}, nil)
}
func (h *MacTerminalHost) Release(ctx context.Context, id string) error {
	t, err := h.find(id)
	if err != nil {
		return err
	}
	t.mu.Lock()
	done := t.done
	t.mu.Unlock()
	if !done {
		if err = h.Kill(ctx, id); err != nil {
			return err
		}
	}
	h.mu.Lock()
	delete(h.terminals, id)
	h.mu.Unlock()
	return nil
}
func (h *MacTerminalHost) Close(ctx context.Context) error {
	h.mu.Lock()
	h.closed = true
	ids := make([]string, 0, len(h.terminals))
	for id := range h.terminals {
		ids = append(ids, id)
	}
	h.mu.Unlock()
	var err error
	for _, id := range ids {
		if e := h.Release(ctx, id); e != nil {
			err = errors.Join(err, fmt.Errorf("release Mac terminal: %w", e))
		}
	}
	return err
}

var _ acpclient.TerminalHost = (*MacTerminalHost)(nil)
