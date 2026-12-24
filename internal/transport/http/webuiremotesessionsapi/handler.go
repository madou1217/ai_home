// Package webuiremotesessionsapi exposes the canonical remote execution list
// and stop action to the WebUI.
package webuiremotesessionsapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/madou1217/ai_home/core/clientkeys"
	"github.com/madou1217/ai_home/internal/runtime/remotesessions"
)

const (
	Path       = "/v1/management/webui/remote-execution/sessions"
	DetailPath = Path + "/{sessionId}"
	StopPath   = Path + "/{sessionId}/stop"
)

type Authorizer interface {
	Authorized(*http.Request) bool
}

type Dependencies struct {
	Authorizer Authorizer
	Store      *remotesessions.Store
	// TerminalStatus returns running/exited for a terminal id, or "" when the
	// terminal service no longer knows it.
	TerminalStatus       func(termID string) string
	StopTerminal         func(termID string) error
	StopConnectorSession func(context.Context, remotesessions.Session) error
	// Usage returns the session-scoped token totals when the stats store
	// supports them.
	Usage func(ctx context.Context, sessionID string) (clientkeys.RemoteSessionUsage, bool, error)
	// UsageBatch returns token totals for the list view in one query.
	UsageBatch func(ctx context.Context, sessionIDs []string) (map[string]clientkeys.RemoteSessionUsage, error)
}

type Handler struct {
	authorizer           Authorizer
	store                *remotesessions.Store
	terminalStatus       func(termID string) string
	stopTerminal         func(termID string) error
	stopConnectorSession func(context.Context, remotesessions.Session) error
	usage                func(ctx context.Context, sessionID string) (clientkeys.RemoteSessionUsage, bool, error)
	usageBatch           func(ctx context.Context, sessionIDs []string) (map[string]clientkeys.RemoteSessionUsage, error)
}

func NewHandler(dependencies Dependencies) (*Handler, error) {
	if dependencies.Authorizer == nil || dependencies.Store == nil {
		return nil, remotesessions.ErrInvalidDependencies
	}
	return &Handler{
		authorizer: dependencies.Authorizer, store: dependencies.Store,
		terminalStatus: dependencies.TerminalStatus, stopTerminal: dependencies.StopTerminal, stopConnectorSession: dependencies.StopConnectorSession,
		usage: dependencies.Usage, usageBatch: dependencies.UsageBatch,
	}, nil
}

// sessionView 是列表投影：会话字段保持扁平，用量按需附加。
type sessionView struct {
	remotesessions.Session
	Usage *clientkeys.RemoteSessionUsage `json:"usage,omitempty"`
}

func (handler *Handler) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	if !handler.authorizer.Authorized(request) {
		writeJSON(response, http.StatusUnauthorized, map[string]any{"ok": false, "error": "unauthorized"})
		return
	}
	switch {
	case request.Method == http.MethodGet && request.URL.Path == Path:
		handler.list(response, request)
	case request.Method == http.MethodGet && strings.HasSuffix(request.URL.Path, "/") == false && strings.HasPrefix(request.URL.Path, Path+"/"):
		handler.detail(response, request)
	case request.Method == http.MethodPost && strings.HasSuffix(request.URL.Path, "/stop"):
		handler.stop(response, request)
	default:
		writeJSON(response, http.StatusNotFound, map[string]any{"ok": false, "error": "not_found"})
	}
}

func (handler *Handler) list(response http.ResponseWriter, request *http.Request) {
	records, err := handler.store.List(request.Context())
	if err != nil {
		writeJSON(response, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "session_store_unavailable"})
		return
	}
	views := make([]sessionView, 0, len(records))
	for _, record := range records {
		if record.Status == remotesessions.StatusRunning && record.TermID != "" && handler.terminalStatus != nil {
			switch handler.terminalStatus(record.TermID) {
			case "running":
			case "unavailable":
				record.Status = remotesessions.StatusUnknown
			case "", "exited":
				// The terminal service no longer knows this terminal: the session
				// exited (or the Server restarted) and must not stay "running"/"unknown"
				// forever with a misleading stop button.
				record.Status = remotesessions.StatusExited
				_ = handler.store.MarkExited(request.Context(), record.ID)
			default:
				record.Status = remotesessions.StatusUnknown
			}
		}
		views = append(views, sessionView{Session: record})
	}
	if handler.usageBatch != nil && len(views) > 0 {
		ids := make([]string, 0, len(views))
		for _, view := range views {
			ids = append(ids, view.Session.ID)
		}
		if usages, err := handler.usageBatch(request.Context(), ids); err == nil {
			for index := range views {
				if usage, found := usages[views[index].Session.ID]; found {
					views[index].Usage = &usage
				}
			}
		}
	}
	writeJSON(response, http.StatusOK, map[string]any{"ok": true, "count": len(views), "sessions": views})
}

func (handler *Handler) detail(response http.ResponseWriter, request *http.Request) {
	sessionID := strings.TrimSpace(request.PathValue("sessionId"))
	if sessionID == "" {
		writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "session_id_required"})
		return
	}
	record, found, err := handler.store.Find(request.Context(), sessionID)
	if err != nil {
		writeJSON(response, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "session_store_unavailable"})
		return
	}
	if !found {
		writeJSON(response, http.StatusNotFound, map[string]any{"ok": false, "error": "session_not_found"})
		return
	}
	payload := map[string]any{"ok": true, "session": record}
	if handler.usage != nil {
		if usage, found, err := handler.usage(request.Context(), record.ID); err == nil && found {
			payload["usage"] = usage
		}
	}
	writeJSON(response, http.StatusOK, payload)
}

func (handler *Handler) stop(response http.ResponseWriter, request *http.Request) {
	sessionID := strings.TrimSpace(request.PathValue("sessionId"))
	if sessionID == "" {
		writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "session_id_required"})
		return
	}
	record, found, err := handler.store.Find(request.Context(), sessionID)
	if err != nil {
		writeJSON(response, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "session_store_unavailable"})
		return
	}
	if !found {
		writeJSON(response, http.StatusNotFound, map[string]any{"ok": false, "error": "session_not_found"})
		return
	}
	if record.CapabilityDigest != "" && handler.stopConnectorSession != nil {
		if err := handler.stopConnectorSession(request.Context(), record); err != nil {
			writeJSON(response, http.StatusConflict, map[string]any{"ok": false, "error": "terminal_stop_failed"})
			return
		}
	} else if record.TermID != "" && handler.stopTerminal != nil {
		if err := handler.stopTerminal(record.TermID); err != nil {
			writeJSON(response, http.StatusConflict, map[string]any{"ok": false, "error": "terminal_stop_failed"})
			return
		}
	}
	updated, err := handler.store.Close(request.Context(), sessionID)
	if err != nil {
		writeJSON(response, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "session_store_unavailable"})
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"ok": true, "session": updated})
}

func writeJSON(response http.ResponseWriter, status int, payload any) {
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.Header().Set("Cache-Control", "no-store")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(payload)
}
