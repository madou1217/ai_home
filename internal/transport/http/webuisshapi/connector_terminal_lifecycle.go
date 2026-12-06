package webuisshapi

import (
	"context"
	"errors"

	"github.com/madou1217/ai_home/internal/runtime/remotesessions"
)

// A browser tab retains its key across page loads and Server restarts. Look up
// the selection that owns it, then re-read its current state under the same
// lock used to launch and stop the provider.
func (handler *ConnectorAgentTerminalHandler) withConnectorTerminal(ctx context.Context, key string, visit func(remotesessions.Session) (string, error)) (string, error) {
	if handler.sessions == nil || handler.grants == nil || handler.launcher == nil || handler.liveCapabilities == nil || handler.stopTerminal == nil {
		return "", errors.New("connector terminal lifecycle unavailable")
	}
	records, err := handler.sessions.List(ctx)
	if err != nil {
		return "", err
	}
	for _, record := range records {
		if record.SessionKey != key {
			continue
		}
		digest := connectorTerminalDigest(record.WorkspaceID, record.ConnectorID, record.Agent, record.Account, record.Model)
		lock := &handler.launchLocks[int(digest[0])%len(handler.launchLocks)]
		lock.Lock()
		defer lock.Unlock()
		session, found, err := handler.sessions.Find(ctx, record.ID)
		if err != nil || !found || session.SessionKey != key {
			return "", err
		}
		return visit(session)
	}
	return "", nil
}

// RestoreConnectorTerminal returns the original provider's terminal ID, or an
// empty ID when the saved tab has ended. It never starts a provider or shell.
func (handler *ConnectorAgentTerminalHandler) RestoreConnectorTerminal(ctx context.Context, key, muxID string) (string, error) {
	return handler.withConnectorTerminal(ctx, key, func(session remotesessions.Session) (string, error) {
		if session.Status == remotesessions.StatusStopped {
			// Older WebUI tabs could leave a plain shell under a stopped key.
			return "", handler.stopTerminal(session.TermID, key)
		}
		workspace, found, err := handler.workspaces.Find(ctx, session.WorkspaceID)
		if err != nil {
			return "", err
		}
		capabilities, online := handler.liveCapabilities(session.WorkspaceID)
		if !found || workspace.Revoked() || workspace.ConnectorID != session.ConnectorID || !online {
			return "", handler.retireConnectorSession(ctx, session)
		}
		valid, err := handler.connectorGrantValid(ctx, session, connectorCapabilityDigest(capabilities))
		if err != nil {
			return "", err
		}
		if !valid {
			return "", handler.retireConnectorSession(ctx, session)
		}
		result, err := handler.attachRecordedConnector(ctx, session, muxID, 0, 0)
		return result.TermID, err
	})
}

// CloseConnectorTerminal ends the selected provider and retires its ledger and
// tool grant, including when the browser only retained the key.
func (handler *ConnectorAgentTerminalHandler) CloseConnectorTerminal(ctx context.Context, key string) error {
	_, err := handler.withConnectorTerminal(ctx, key, func(session remotesessions.Session) (string, error) {
		return "", handler.retireConnectorSession(ctx, session)
	})
	return err
}
