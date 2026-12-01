package workspaceconnector

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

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
	// Older persisted ownership records predate explicit connector/root
	// fields. They remain cancellable by their journal identity, but every
	// newly admitted launch carries and validates both identities.
	if r.ConnectorID != "" {
		if err := e.validateAuthorityScope(r); err != nil {
			return out, err
		}
	}
	seal, sealed, err := e.log.ExecTermination(ctx, r.ID, r)
	if err != nil {
		return out, execJournalError(err)
	}
	if sealed {
		return p.RemoteExecCancelResult{ID: r.ID, State: seal.State}, nil
	}
	item, found, err := e.log.Lookup(ctx, r.ID, p.OperationRemoteExecStart, r)
	if err != nil {
		return out, execJournalError(err)
	}
	rejected := p.RemoteExecCancelResult{ID: r.ID, State: p.RemoteExecLaunchCancelled}
	if !found {
		// An orphan spool is not evidence of a never-admitted launch.
		// Refuse to fence it as absent when journal/spool identity diverge.
		jobID := p.StructuredJobID(r.ID)
		e.jobs.admissionMu.Lock()
		defer e.jobs.admissionMu.Unlock()
		for _, name := range []string{filepath.Join(e.jobs.stateDir, jobID), stagedJobDir(e.jobs.stateDir, jobID)} {
			if _, err = os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
				return out, p.NewProtocolError(p.CodeRemoteExecUnresolved, "launch absence not confirmed")
			}
		}
		if _, err = os.Lstat(reservedJobDir(e.jobs.stateDir, jobID)); !errors.Is(err, os.ErrNotExist) {
			if err != nil || e.jobs.validateEmptyReservation(jobID) != nil {
				return out, p.NewProtocolError(p.CodeRemoteExecUnresolved, "pre-intent reservation is inconsistent")
			}
		}
		seal, err := e.log.SealExecTermination(ctx, r.ID, r, false)
		if err != nil {
			return out, execJournalError(err)
		}
		return p.RemoteExecCancelResult{ID: r.ID, State: seal.State}, nil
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
	var evidence struct{ JobID, SpoolAdmission string }
	if json.Unmarshal(item.Evidence, &evidence) != nil || evidence.JobID != p.StructuredJobID(r.ID) {
		return out, p.NewProtocolError(p.CodeRemoteExecUnresolved, "launch spool identity is not provable")
	}
	// Only a positive private staging witness from the new admission
	// contract can prove a journaled launch never reached the runner.
	if (evidence.SpoolAdmission == stagedSpoolAdmission || evidence.SpoolAdmission == reservedSpoolAdmission) && (item.State == journal.Intent || item.State == journal.Ambiguous) {
		e.jobs.admissionMu.Lock()
		neverPublished, proofErr := e.jobs.jobStageNeverPublished(evidence.JobID, evidence.SpoolAdmission)
		e.jobs.admissionMu.Unlock()
		if proofErr == nil && neverPublished {
			finish, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer stop()
			seal, sealErr := e.log.SealExecTermination(finish, r.ID, r, true)
			if sealErr != nil {
				return out, execJournalError(sealErr)
			}
			return p.RemoteExecCancelResult{ID: r.ID, State: seal.State}, nil
		}
	}
	meta, dir, err := e.jobs.load(evidence.JobID)
	if err != nil || meta.LaunchID != r.ID || meta.Executable != r.Executable || !slices.Equal(meta.Args, r.Args) || meta.TimeoutMS != r.TimeoutMS {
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
		// Finish the exact termination proof even if the RPC caller
		// disconnected after the runner confirmed exit.
		finish, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		seal, err := e.log.SealExecTermination(finish, r.ID, r, true)
		if err != nil {
			return out, execJournalError(err)
		}
		return p.RemoteExecCancelResult{ID: r.ID, State: seal.State}, nil
	default:
		return out, p.NewProtocolError(p.CodeRemoteExecUnresolved, "launch termination unconfirmed")
	}
}
