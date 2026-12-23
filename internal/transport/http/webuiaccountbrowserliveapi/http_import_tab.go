package webuiaccountbrowserliveapi

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/accountbrowserview"
)

type tabImportRequest struct {
	ScopeRequest
	Browser string `json:"browser"`
	Domain  string `json:"domain"`
	URL     string `json:"url"`
}

// serveImportTab reads the selected browser's profiles through the user's
// Terminal and injects the matching site cookies into the running surface.
func (h *Handler) serveImportTab(w http.ResponseWriter, r *http.Request) {
	if !h.authorizeHTTP(w, r) {
		return
	}
	var request tabImportRequest
	raw, err := readCommandBody(w, r)
	if err != nil || decodeStrictSingleJSON(raw, &request) != nil {
		writeError(w, http.StatusBadRequest, "invalid_browser_scope")
		return
	}
	scope, err := resolveScope(r.Context(), h.scopeResolver, request.ScopeRequest)
	if err != nil {
		writeScopeError(w, err)
		return
	}
	browser, ok := normalizeBrowserChoice(request.Browser)
	if !ok || strings.TrimSpace(browser) == "" {
		writeError(w, http.StatusBadRequest, "invalid_browser_scope")
		return
	}
	domain, ok := normalizeImportDomain(request.Domain)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_browser_scope")
		return
	}
	if request.URL != "" && accountbrowserview.ValidateNavigateTarget(request.URL) != nil {
		writeError(w, http.StatusBadRequest, "invalid_browser_url")
		return
	}
	provider, ok := h.runtime.(interface {
		ImportTabCookies(ctx context.Context, profileDir, browserID, domain, openURL string) (int, int, error)
	})
	if !ok {
		writeError(w, http.StatusNotImplemented, "browser_import_unavailable")
		return
	}
	imported, skipped, err := provider.ImportTabCookies(
		r.Context(), profileDirForScope(scope), browser, domain, request.URL,
	)
	if err != nil {
		if errors.Is(err, accountbrowserview.ErrImportBusy) {
			writeError(w, http.StatusConflict, "browser_import_busy")
			return
		}
		code := accountbrowserview.PublicImportErrorCode(err)
		if code == "" {
			code = "browser_import_failed"
		}
		writeError(w, http.StatusUnprocessableEntity, code)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"imported": imported,
		"skipped":  skipped,
	})
}
