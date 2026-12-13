// Package webuinativeapi exposes the read-only `aih ss` session inventory used by
// the WebUI session cards.
package webuinativeapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/transport/http/readview"
)

const (
	// GlobalSessionsPath is the read-only `aih ss` session inventory endpoint.
	GlobalSessionsPath = "/v1/management/webui/global-sessions"
)

// Authorizer validates WebUI management access.
type Authorizer interface {
	Authorized(request *http.Request) bool
}

// Dependencies configures the session inventory.
type Dependencies struct {
	Authorizer   Authorizer
	AIHomeDir    string
	ReadSessions func(context.Context) ([]byte, error)
}

// Handler serves GET GlobalSessionsPath.
type Handler struct {
	authorizer   Authorizer
	aiHomeDir    string
	readSessions func(context.Context) ([]byte, error)

	globalSessions readview.View[[]byte]
}

// NewHandler creates the handler. Missing authorizer fails closed.
func NewHandler(deps Dependencies) (*Handler, error) {
	if deps.Authorizer == nil || deps.ReadSessions == nil {
		return nil, http.ErrNotSupported
	}
	return &Handler{
		authorizer:   deps.Authorizer,
		aiHomeDir:    strings.TrimSpace(deps.AIHomeDir),
		readSessions: deps.ReadSessions,
	}, nil
}

// ServeHTTP serves the read-only aih ss inventory.
func (h *Handler) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	if h == nil || h.authorizer == nil {
		writeJSON(response, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "native_sessions_unavailable"})
		return
	}
	if !h.authorizer.Authorized(request) {
		response.Header().Set("WWW-Authenticate", "Bearer")
		writeJSON(response, http.StatusUnauthorized, map[string]any{"ok": false, "error": "unauthorized"})
		return
	}
	if request.Method != http.MethodGet {
		response.Header().Set("Allow", http.MethodGet)
		writeJSON(response, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
		return
	}
	if h.aiHomeDir == "" {
		writeJSON(response, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "native_sessions_home_missing"})
		return
	}
	if request.URL != nil && request.URL.Path == GlobalSessionsPath {
		h.serveGlobalSessions(response, request)
		return
	}
	writeJSON(response, http.StatusNotFound, map[string]any{"ok": false, "error": "not_found"})
}

// Both WebUI routes join the same bounded host read. A polling client may leave
// before it completes; neither the scan nor a slow response holds a reader lock.
func (h *Handler) serveGlobalSessions(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Cache-Control", "no-store")
	// A background tab can throttle a 35 ms poll to a full second. Give a
	// fresh inventory more time to finish on the first GET, keeping 70 ms
	// of the 300 ms budget for transport and response handling.
	ctx, cancel := readview.WaitUpTo(request, 230*time.Millisecond)
	defer cancel()
	body, err := h.globalSessions.Get(ctx, 4*time.Second, 20*time.Second, h.readSessions)
	if request.Context().Err() != nil {
		return
	}
	if ctx.Err() != nil {
		// The next GET joins this same scan. Let the browser rejoin once
		// without a throttled background timer; never replay a mutation.
		readview.PendingAfter(response, 0)
		return
	}
	if err != nil {
		writeJSON(response, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "global_sessions_unavailable"})
		return
	}
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.WriteHeader(http.StatusOK)
	_, _ = response.Write(body)
}

func writeJSON(response http.ResponseWriter, status int, payload any) {
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(payload)
}
