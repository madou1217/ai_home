package workspaceconnector

import (
	"context"
	"encoding/json"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// CancelLaunch serializes against Start using the same fingerprint. If
// no launch has been admitted, persist a rejection tombstone BEFORE
// confirming cancellation, so a delayed/retried Start cannot execute.
func (e *remoteExecPlane) CancelLaunch(ctx context.Context, r p.RemoteExecStartRequest) (p.RemoteExecCancelResult, error) {
	var out p.RemoteExecCancelResult
	if err := validateExec(r); err != nil {
		return out, err
	}
	r.ApprovalID = ""
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return out, p.NewProtocolError(p.CodeConnectorDisconnected, "remote execution closed")
	}
	if r.AuthorityJournal != "" && r.AuthorityJournal != e.log.Instance() {
		return out, p.NewProtocolError(p.CodeVersionConflict, "execution authority journal identity differs")
	}
	item, found, err := e.log.Lookup(ctx, r.ID, p.OperationRemoteExecStart, r)
	if err != nil {
		return out, execJournalError(err)
	}
	rejected := p.RemoteExecCancelResult{ID: r.ID, State: p.RemoteExecLaunchCancelled}
	if !found {
		d, err := e.log.BeginWithEvidence(ctx, r.ID, p.OperationRemoteExecStart, r, map[string]string{"cancelBeforeLaunch": "true"})
		if err != nil {
			return out, execJournalError(err)
		}
		if d.Execute {
			if err = e.log.Finish(ctx, d.Ticket, journal.Rejected, rejected); err != nil {
				return out, execJournalError(err)
			}
			return rejected, nil
		}
		item = d.Outcome
	}
	if item.State == journal.Rejected {
		var previous p.RemoteExecCancelResult
		if json.Unmarshal(item.Result, &previous) == nil && previous == rejected {
			return rejected, nil
		}
		return out, p.NewProtocolError(p.CodeRemoteExecUnresolved, "unrecognized rejected launch")
	}
	// Never signal a guessed PID or a prefix-matched historical spool.
	// New spools carry the entire launch identity, even if commit failed.
	var evidence struct{ JobID string }
	if json.Unmarshal(item.Evidence, &evidence) != nil || evidence.JobID != p.StructuredJobID(r.ID) {
		return out, p.NewProtocolError(p.CodeRemoteExecUnresolved, "launch spool identity is not provable")
	}
	meta, dir, err := e.jobs.load(evidence.JobID)
	if err != nil || meta.LaunchID != r.ID || meta.Executable == "" {
		return out, p.NewProtocolError(p.CodeRemoteExecUnresolved, "launch spool not confirmed")
	}
	result, err := e.jobs.interruptStructured(meta, dir)
	if err != nil {
		return out, err
	}
	if result.JobID != evidence.JobID {
		return out, p.NewProtocolError(p.CodeRemoteExecUnresolved, "launch cancellation identity differs")
	}
	switch result.State {
	case p.JobExited, p.JobFailed, p.JobTimedOut, p.JobInterrupted:
		return p.RemoteExecCancelResult{ID: r.ID, State: p.RemoteExecTerminationConfirmed}, nil
	default:
		return out, p.NewProtocolError(p.CodeRemoteExecUnresolved, "launch termination unconfirmed")
	}
}
