package webuiaccountbrowserliveapi

import (
	"context"
	"net/http"

	"github.com/madou1217/ai_home/internal/runtime/accountbrowserview"
)

// serveSources lists signed runtimes and readable cookie profiles. It is a
// read-only inventory: no browser is launched and no cookie value is returned.
func (h *Handler) serveSources(w http.ResponseWriter, r *http.Request) {
	if !h.authorizeHTTP(w, r) {
		return
	}
	provider, ok := h.runtime.(interface {
		Sources(ctx context.Context) accountbrowserview.BrowserSources
	})
	if !ok {
		writeError(w, http.StatusNotImplemented, "browser_sources_unavailable")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		OK bool `json:"ok"`
		accountbrowserview.BrowserSources
	}{OK: true, BrowserSources: provider.Sources(r.Context())})
}

// serveResume returns the tombstone hint for a scope. It never starts a
// browser; a missing tombstone is a normal, empty answer.
func (h *Handler) serveResume(w http.ResponseWriter, r *http.Request) {
	if !h.authorizeHTTP(w, r) {
		return
	}
	var body ScopeRequest
	raw, err := readCommandBody(w, r)
	if err != nil || decodeStrictSingleJSON(raw, &body) != nil {
		writeError(w, http.StatusBadRequest, "invalid_browser_scope")
		return
	}
	scope, err := resolveScope(r.Context(), h.scopeResolver, body)
	if err != nil {
		writeScopeError(w, err)
		return
	}
	response := struct {
		OK          bool   `json:"ok"`
		Available   bool   `json:"available"`
		URL         string `json:"url,omitempty"`
		UpdatedAtMs int64  `json:"updatedAtMs,omitempty"`
		Browser     string `json:"browser,omitempty"`
	}{OK: true}
	if reader, ok := h.runtime.(interface {
		Resume(dir string) (accountbrowserview.Tombstone, bool)
	}); ok && scope.TombstoneDir != "" {
		if tombstone, found := reader.Resume(scope.TombstoneDir); found {
			response.Available = true
			response.URL = tombstone.LastURL
			response.UpdatedAtMs = tombstone.UpdatedAtMs
			response.Browser = tombstone.Browser
		}
	}
	writeJSON(w, http.StatusOK, response)
}
