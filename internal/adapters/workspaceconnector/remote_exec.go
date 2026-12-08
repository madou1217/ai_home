package workspaceconnector

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

type remoteExecPlane struct {
	connectorID  string
	rootIdentity string
	mu           sync.Mutex
	log          *journal.Journal
	jobs         *jobManager
	approvals    *approvalManager
	closed       bool
	retiring     bool
}

func newRemoteExecPlane(ctx context.Context, privateDir, workspace, connectorID, rootIdentity string, jobs *jobManager, approvals *approvalManager) (*remoteExecPlane, error) {
	if strings.TrimSpace(connectorID) == "" || rootIdentity == "" {
		return nil, errors.New("connector and root identity required for remote execution")
	}
	dir := filepath.Join(privateDir, "exec-intents")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	log, err := journal.Open(ctx, dir, workspace, rootIdentity)
	if err != nil {
		return nil, err
	}
	return &remoteExecPlane{connectorID: connectorID, rootIdentity: rootIdentity, log: log, jobs: jobs, approvals: approvals}, nil
}

// quiesce stops new launches without releasing journal ownership. Retirement
// can still inspect/cancel jobs while the old mount remains available.
func (e *remoteExecPlane) quiesce() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.retiring = true
}

func (e *remoteExecPlane) Close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.closed {
		e.closed = true
		_ = e.log.Close()
	}
}
func validateExec(r p.RemoteExecStartRequest) error {
	id, err := uuid.Parse(r.ID)
	if err != nil || id == uuid.Nil || id.String() != r.ID || r.Executable == "" || r.Executable == "." || r.Executable == ".." || strings.ContainsAny(r.Executable, "/\\\x00") || len(r.Executable) > 256 || len(r.Args) > 256 || r.Cwd == "" || len(r.Cwd) > 4096 || len(r.ConnectorID) > 256 || len(r.RootIdentity) > 256 || ((r.ConnectorID == "") != (r.RootIdentity == "")) {
		return p.NewProtocolError(p.CodeInvalidPayload, "invalid structured command")
	}
	size := len(r.Executable)
	for _, arg := range r.Args {
		if strings.ContainsRune(arg, 0) {
			return p.NewProtocolError(p.CodeInvalidPayload, "invalid argv")
		}
		size += len(arg)
	}
	if size > maxCommandBytes || r.TimeoutMS < 0 || int64(r.TimeoutMS) > p.MaxJobTimeout.Milliseconds() {
		return p.NewProtocolError(p.CodeInvalidPayload, "command exceeds limits")
	}
	return nil
}
func execJournalError(err error) error {
	switch {
	case errors.Is(err, journal.ErrIdentityConflict):
		return p.NewProtocolError(p.CodeVersionConflict, "remote execution ID payload mismatch")
	case errors.Is(err, journal.ErrUnresolved):
		return p.NewProtocolError(p.CodeRemoteExecUnresolved, "previous command launch outcome is unresolved")
	default:
		return p.NewProtocolError(p.CodeInternal, "remote execution journal unavailable")
	}
}
func replayExec(item journal.Outcome) (p.StartJobResult, error) {
	var out p.StartJobResult
	if item.State == journal.Rejected {
		var cancelled p.RemoteExecCancelResult
		if json.Unmarshal(item.Result, &cancelled) == nil && cancelled.ID == item.ID && cancelled.State == p.RemoteExecLaunchCancelled {
			return out, p.NewProtocolError(p.CodeRemoteExecCancelled, "command launch was durably cancelled")
		}
	}
	if item.State != journal.Committed {
		return out, p.NewProtocolError(p.CodeRemoteExecUnresolved, "command launch outcome is unresolved")
	}
	if err := json.Unmarshal(item.Result, &out); err != nil || !validJobID(out.JobID) {
		return p.StartJobResult{}, p.NewProtocolError(p.CodeRemoteExecUnresolved, "command launch record unavailable")
	}
	return out, nil
}
func (e *remoteExecPlane) Start(ctx context.Context, r p.RemoteExecStartRequest) (p.StartJobResult, error) {
	var out p.StartJobResult
	if err := validateExec(r); err != nil {
		return out, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.retiring {
		return out, p.NewProtocolError(p.CodeConnectorDisconnected, "remote execution closed to new launches")
	}
	if r.AuthorityJournal != "" && r.AuthorityJournal != e.log.Instance() {
		return out, p.NewProtocolError(p.CodeVersionConflict, "execution authority journal identity differs")
	}
	if r.AuthorityJournal != "" && r.ConnectorID == "" {
		return out, p.NewProtocolError(p.CodeInvalidPayload, "owned execution requires connector and root identity")
	}
	if err := e.validateAuthorityScope(r); err != nil {
		return out, err
	}
	approval := r.ApprovalID
	r.ApprovalID = ""
	// The approval binds every field, including request ID and timeout.
	raw, err := json.Marshal(r)
	if err != nil {
		return out, err
	}
	if _, sealed, err := e.log.ExecTermination(ctx, r.ID, r); err != nil {
		return out, execJournalError(err)
	} else if sealed {
		return out, p.NewProtocolError(p.CodeRemoteExecCancelled, "command launch is durably closed")
	}
	if item, found, err := e.log.Lookup(ctx, r.ID, p.OperationRemoteExecStart, r); err != nil {
		return out, execJournalError(err)
	} else if found {
		return replayExec(item)
	}
	cwd, err := e.jobs.files.commandDir(r.Cwd)
	if err != nil {
		return out, err
	}
	// Ordinary capacity and storage admission failures are not
	// ambiguous launches. Share the legacy job admission lock through
	// journal admission and spawn, before consuming one-use approval.
	e.jobs.admissionMu.Lock()
	defer e.jobs.admissionMu.Unlock()
	if e.jobs.running() >= maxRunningJobs {
		return out, p.NewProtocolError(p.CodeJobLimit, "too many running or unresolved jobs")
	}
	if err = os.MkdirAll(e.jobs.stateDir, 0700); err != nil {
		return out, p.NewProtocolError(p.CodeInternal, "job state directory unavailable")
	}
	if err = journal.ValidatePrivateDirectory(e.jobs.stateDir); err != nil {
		return out, p.NewProtocolError(p.CodePermissionDenied, "private job state required")
	}
	if err = syncOwnedJobDir(e.jobs.stateDir); err != nil {
		return out, p.NewProtocolError(p.CodeInternal, "job state durability unavailable")
	}
	jobID := p.StructuredJobID(r.ID)
	if _, err = os.Lstat(filepath.Join(e.jobs.stateDir, jobID)); err == nil {
		return out, p.NewProtocolError(p.CodeRemoteExecUnresolved, "existing job spool without matching launch record")
	} else if !errors.Is(err, os.ErrNotExist) {
		return out, p.NewProtocolError(p.CodeInternal, "job spool identity unavailable")
	}
	// Mapping and executable resolution do not dispatch a guest command.
	// Complete these before consuming approval or recording a launch intent,
	// so an ordinary preflight rejection cannot occupy an unresolved slot.
	meta := jobMeta{ID: jobID, LaunchID: r.ID, Executable: r.Executable, Args: r.Args, Cwd: cwd, TimeoutMS: r.TimeoutMS, CreatedAt: time.Now().UnixMilli()}
	if e.jobs.isolationIdentity != "" {
		meta.IsolationRoot = e.jobs.files.sandbox.root
		meta.IsolationIdentity = e.jobs.isolationIdentity
	}
	if runtime.GOOS == "linux" && meta.Backend == "" {
		if err = preflightLinuxRunnerCgroup(); err != nil {
			return out, p.NewProtocolError(p.CodeCapabilityNotAllowed, "Linux native execution requires a delegated cgroup-v2 subtree with cgroup.kill")
		}
	}
	if e.jobs.wsl != nil {
		if err = e.jobs.prepareWSLMeta(ctx, &meta, cwd); err != nil {
			return out, p.NewProtocolError(p.CodeCapabilityNotAllowed, "WSL execution preflight rejected the command")
		}
	}
	if err = e.approvals.RequireStructured("RemoteExec argv: "+string(raw), r.Executable, r.Args, r.Cwd, approval); err != nil {
		return out, err
	}
	if err = ctx.Err(); err != nil {
		return out, err
	}
	// The reservation is durable BEFORE the intent. If Begin commits but
	// its response is lost, recovery still has positive no-publication evidence.
	stage, err := e.jobs.reserveStructuredSpool(jobID)
	if err != nil {
		return out, p.NewProtocolError(p.CodeRemoteExecUnresolved, "private job reservation not confirmed")
	}
	d, err := e.log.BeginWithEvidence(ctx, r.ID, p.OperationRemoteExecStart, r, map[string]string{"jobId": jobID, "cwd": r.Cwd, "spoolAdmission": reservedSpoolAdmission})
	if err != nil {
		return out, execJournalError(err)
	}
	if !d.Execute {
		return replayExec(d.Outcome)
	}
	out, err = e.jobs.startStructuredLocked(meta, stage)
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err != nil {
		// A spawn error can occur after the child starts. Never retry, even
		// if the spool directory or process cannot currently be observed.
		_ = e.log.Finish(finishCtx, d.Ticket, journal.Ambiguous, map[string]string{"jobId": jobID})
		return p.StartJobResult{}, p.NewProtocolError(p.CodeRemoteExecUnresolved, "command launch could not be confirmed")
	}
	if err = e.log.Finish(finishCtx, d.Ticket, journal.Committed, out); err != nil {
		return p.StartJobResult{}, execJournalError(err)
	}
	return out, nil
}

// startStructuredLocked requires admissionMu and a successful preflight.
func (manager *jobManager) startStructuredLocked(meta jobMeta, stage string) (p.StartJobResult, error) {
	var out p.StartJobResult
	id, cwd := meta.ID, meta.Cwd
	if !validJobID(id) {
		return out, errors.New("invalid job id")
	}
	dir, err := manager.publishPreparedJobSpool(meta, stage)
	if err != nil {
		return out, err
	}
	if err := manager.spawn(dir); err != nil {
		return out, err
	}
	return p.StartJobResult{JobID: id, State: p.JobRunning, Cwd: displayPath(manager.files.sandbox.root, cwd), StartedAt: meta.CreatedAt}, nil
}

func (e *remoteExecPlane) Identity() (p.RemoteExecIdentity, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return p.RemoteExecIdentity{}, p.NewProtocolError(p.CodeConnectorDisconnected, "remote execution closed")
	}
	return p.RemoteExecIdentity{ConnectorID: e.connectorID, Journal: e.log.Instance(), RootIdentity: e.rootIdentity}, nil
}
func (e *remoteExecPlane) validateAuthorityScope(r p.RemoteExecStartRequest) error {
	if r.ConnectorID == "" && r.RootIdentity == "" {
		return nil // compatibility for the explicit legacy unowned operation
	}
	if r.ConnectorID != e.connectorID || r.RootIdentity != e.rootIdentity {
		return p.NewProtocolError(p.CodeStaleHandle, "remote execution authority identity differs")
	}
	return nil
}
