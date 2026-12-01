package workspaceconnector

import (
	"context"
	"errors"
	"time"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

func (t *ptyPlane) ownedIdentity() (p.RemoteExecIdentity, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.log == nil || !t.isolated {
		return p.RemoteExecIdentity{}, p.NewProtocolError(p.CodeCapabilityNotAllowed, "isolated owned PTY unavailable")
	}
	return p.RemoteExecIdentity{ConnectorID: t.connectorID, Journal: t.log.Instance(), RootIdentity: t.rootIdentity}, nil
}
func (t *ptyPlane) cancelOwned(ctx context.Context, r p.PTYOpenRequest) (p.RemoteExecCancelResult, error) {
	var out p.RemoteExecCancelResult
	if err := validateExec(r.RemoteExecStartRequest); err != nil {
		return out, err
	}
	if !validPTYSize(r.Rows, r.Cols) {
		return out, p.NewProtocolError(p.CodeInvalidPayload, "invalid PTY size")
	}
	r.ApprovalID = ""
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.log == nil || !t.isolated {
		return out, p.NewProtocolError(p.CodeConnectorDisconnected, "isolated PTY authority unavailable")
	}
	if r.AuthorityJournal != t.log.Instance() {
		return out, p.NewProtocolError(p.CodeVersionConflict, "PTY journal identity differs")
	}
	// Persisted pre-binding requests may be cancelled by journal identity;
	// every new launch carries connector and root identities.
	if r.ConnectorID != "" && (r.ConnectorID != t.connectorID || r.RootIdentity != t.rootIdentity) {
		return out, p.NewProtocolError(p.CodeStaleHandle, "PTY authority identity differs")
	}
	sealed, launched, err := t.log.PTYTerminated(ctx, r.ID, r)
	if err != nil {
		return out, execJournalError(err)
	}
	if sealed {
		state := p.RemoteExecLaunchCancelled
		if launched {
			state = p.RemoteExecTerminationConfirmed
		}
		return p.RemoteExecCancelResult{ID: r.ID, State: state}, nil
	}
	_, found, err := t.log.Lookup(ctx, r.ID, ownedPTYJournalOperation, r)
	if err != nil {
		return out, execJournalError(err)
	}
	if !found {
		if err = t.log.SealOwnedPTY(ctx, r.ID, r, false); err != nil {
			return out, execJournalError(err)
		}
		return p.RemoteExecCancelResult{ID: r.ID, State: p.RemoteExecLaunchCancelled}, nil
	}
	item := t.items[r.ID]
	if item == nil || item.owned == nil {
		if pending, ok := t.wslPending[r.ID]; ok && t.wsl {
			if t.wslStarter == nil {
				return out, p.NewProtocolError(p.CodeRemoteExecUnresolved, "WSL PTY pending launch has no cancellation authority")
			}
			if err = t.wslStarter.CancelID(ctx, pending.spec.Identity); err != nil {
				if errors.Is(err, errWSLPTYStateAbsent) {
					finish, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
					defer stop()
					if sealErr := t.log.SealOwnedPTYByID(finish, r.ID, false); sealErr != nil {
						return out, execJournalError(sealErr)
					}
					delete(t.wslPending, r.ID)
					return p.RemoteExecCancelResult{ID: r.ID, State: p.RemoteExecLaunchCancelled}, nil
				}
				return out, p.NewProtocolError(p.CodeRemoteExecUnresolved, "WSL PTY launch termination remains unconfirmed")
			}
			finish, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer stop()
			if err = t.log.SealOwnedPTY(finish, r.ID, r, true); err != nil {
				return out, execJournalError(err)
			}
			delete(t.wslPending, r.ID)
			return p.RemoteExecCancelResult{ID: r.ID, State: p.RemoteExecTerminationConfirmed}, nil
		}
		return out, p.NewProtocolError(p.CodeRemoteExecUnresolved, "PTY launch exists but termination proof unavailable")
	}
	if err = t.closeConfirmed(ctx, item); err != nil {
		return out, err
	}
	// Termination has been observed; commit proof despite caller timeout.
	finish, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	if err = t.log.SealOwnedPTY(finish, r.ID, r, true); err != nil {
		return out, execJournalError(err)
	}
	// No further input is admitted. Keep bounded output until normal expiry.
	item.mu.Lock()
	if item.finished.IsZero() {
		item.finished = time.Now()
	}
	item.mu.Unlock()
	return p.RemoteExecCancelResult{ID: r.ID, State: p.RemoteExecTerminationConfirmed}, nil
}

// recordOwnedExit persists natural or timer-triggered termination before
// any retention-based pruning. Failure retains the live object and must
// not be inferred to mean a durable seal exists.
func (t *ptyPlane) recordOwnedExit(item *remotePTY) {
	if item.owned == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.log == nil || t.items[item.owned.ID] != item {
		return
	}
	item.mu.Lock()
	confirmed := item.confirmed
	item.mu.Unlock()
	if !confirmed {
		return
	}
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	_ = t.log.SealOwnedPTY(ctx, item.owned.ID, *item.owned, true)
}
