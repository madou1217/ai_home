package webuiterminalapi

import (
	"errors"

	"github.com/madou1217/ai_home/internal/runtime/terminalsession"
)

// SessionSnapshots exposes read-only terminal state to the remote execution
// ledger. Output is never included.
func (handler *Handler) SessionSnapshots() []terminalsession.Snapshot {
	if handler == nil || handler.sessions == nil {
		return nil
	}
	return handler.sessions.List()
}

// KillSession terminates one terminal by id or session key.
func (handler *Handler) KillSession(ref string) error {
	if handler == nil || handler.sessions == nil {
		return terminalsession.ErrSessionNotFound
	}
	return handler.sessions.Kill(ref)
}

// CloseManagedSession retires a managed terminal by its recorded id and key,
// including the dedicated tmux session when it survives a server restart.
func (handler *Handler) CloseManagedSession(id, key string) error {
	if handler == nil || handler.sessions == nil {
		return terminalsession.ErrSessionNotFound
	}
	snapshot := handler.findSnapshot(id)
	if snapshot != nil && snapshot.Key != key {
		return terminalsession.ErrSessionNotFound
	}
	if current, err := handler.sessions.Attach(key); err == nil {
		snapshot = &current
	} else if snapshot == nil {
		snapshot = handler.findSnapshotByKey(key)
	}
	if snapshot == nil {
		probe := handler.durable.Probe(key)
		if probe.State == DurableAlive {
			return handler.durable.Close(key)
		}
		if probe.State == DurableUnavailable && !probe.MissingBinary {
			return errors.New("cannot verify managed terminal state")
		}
		return nil
	}
	var durableErr error
	if snapshot.Durable {
		durableErr = handler.durable.Close(key)
	}
	killErr := handler.sessions.Kill(snapshot.ID)
	if errors.Is(killErr, terminalsession.ErrSessionNotFound) {
		killErr = nil
	}
	return errors.Join(durableErr, killErr)
}
