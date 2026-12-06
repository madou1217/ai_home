package webuiterminalapi

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/remotesessions"
)

type ConnectorTerminalLifecycle interface {
	RestoreConnectorTerminal(context.Context, string, string) (string, error)
	CloseConnectorTerminal(context.Context, string) error
}

// SetConnectorTerminalLifecycle wires the owner of managed provider sessions
// during Server composition, before any terminal requests are served.
func (handler *Handler) SetConnectorTerminalLifecycle(lifecycle ConnectorTerminalLifecycle) {
	handler.connectors = lifecycle
}

func isConnectorTerminalKey(key string) bool {
	return strings.HasPrefix(key, remotesessions.ConnectorTerminalKeyPrefix)
}

func (handler *Handler) attachConnector(response http.ResponseWriter, request *http.Request, key, muxID string) {
	if handler.connectors == nil {
		writeTerminalError(response, http.StatusNotFound, errTerminalNotFound)
		return
	}
	id, err := handler.connectors.RestoreConnectorTerminal(request.Context(), key, muxID)
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "connector_terminal_unavailable", "无法核对工作区终端。")
		return
	}
	if id == "" {
		writeTerminalError(response, http.StatusNotFound, errTerminalNotFound)
		return
	}
	snapshot, err := handler.sessions.Attach(id)
	if err != nil || snapshot.Key != key {
		writeTerminalError(response, http.StatusNotFound, errTerminalNotFound)
		return
	}
	shell := handler.shellForSnapshot(snapshot)
	handler.writeOpenResult(response, &openResult{
		snapshot: snapshot, shell: shell, muxID: handler.muxIDFor(id), durable: snapshot.Durable, reused: true,
	}, nil, statusForAttach)
}

// A surviving tmux from an older Server may contain a plain shell created by
// the former tab fallback. Both providers have the session-specific MCP context
// in their original pane command. Only its presence is returned.
func (store *tmuxStore) hasConnectorContext(key string) (bool, error) {
	id := key[strings.LastIndexByte(key, ':')+1:]
	result := store.runTmux(tmuxSocketForKey(key), []string{"display-message", "-p", "-t", "web:0.0", "#{pane_start_command}"}, nil)
	if result.err == nil && result.status == 0 {
		return strings.Contains(result.output, "connector-tools-"+id+".json"), nil
	}
	if result.err == nil && looksLikeMissingSession(result.output) {
		return false, nil
	}
	return false, errors.New("cannot verify connector terminal")
}

func (handler *Handler) checkDurableConnector(key string) *terminalError {
	store, ok := handler.durable.(interface{ hasConnectorContext(string) (bool, error) })
	if !ok {
		return errPersistentTerminalUnavailable
	}
	match, err := store.hasConnectorContext(key)
	if err != nil {
		return errPersistentTerminalUnavailable
	}
	if !match {
		return errTerminalNotFound
	}
	return nil
}
