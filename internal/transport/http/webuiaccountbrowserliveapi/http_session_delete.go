package webuiaccountbrowserliveapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/madou1217/ai_home/internal/runtime/accountbrowserview"
)

type sessionDeleteRequest struct {
	Kind string `json:"kind"`
	ID   string `json:"id,omitempty"`
}

// serveSessionDelete releases one listed session: it stops the browser through
// the runtime's lifecycle and removes that session's private profile. The card
// list only carries kind/id; no client-supplied path is accepted.
func (h *Handler) serveSessionDelete(w http.ResponseWriter, r *http.Request) {
	if !h.authorizeHTTP(w, r) {
		return
	}
	var body sessionDeleteRequest
	raw, err := readCommandBody(w, r)
	if err != nil || decodeStrictSingleJSON(raw, &body) != nil {
		writeError(w, http.StatusBadRequest, "invalid_browser_scope")
		return
	}
	switch body.Kind {
	case "task", "job", "account":
	default:
		writeError(w, http.StatusBadRequest, "invalid_browser_scope")
		return
	}
	provider, ok := h.runtime.(interface {
		DeleteSession(ctx context.Context, kind, id string) error
	})
	if !ok {
		writeError(w, http.StatusNotImplemented, "browser_sessions_unavailable")
		return
	}
	if err := provider.DeleteSession(r.Context(), body.Kind, body.ID); err != nil {
		switch {
		case errors.Is(err, accountbrowserview.ErrSessionNotFound):
			writeError(w, http.StatusNotFound, "browser_session_not_found")
		case errors.Is(err, accountbrowserview.ErrSessionBusy):
			writeError(w, http.StatusConflict, "browser_session_busy")
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			writeError(w, http.StatusRequestTimeout, "browser_session_delete_timeout")
		default:
			writeError(w, http.StatusInternalServerError, "browser_session_delete_failed")
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
