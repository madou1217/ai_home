package webuiaccountbrowserliveapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/madou1217/ai_home/internal/runtime/accountbrowserview"
	"github.com/madou1217/ai_home/internal/runtime/browserfingerprint"
)

type fingerprintProvider interface {
	Fingerprint(ctx context.Context, profileDir, browser string) (browserfingerprint.Fingerprint, error)
	ResetFingerprint(ctx context.Context, profileDir string) error
}

func profileDirForScope(scope Scope) string {
	if scope.DataDir != "" {
		return scope.DataDir
	}
	return scope.TombstoneDir
}

// serveFingerprint returns the stable fingerprint of a profile. Reading it may
// create the seed on first use; it never launches a browser.
func (h *Handler) serveFingerprint(w http.ResponseWriter, r *http.Request) {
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
	provider, ok := h.runtime.(fingerprintProvider)
	if !ok {
		writeError(w, http.StatusNotImplemented, "browser_fingerprint_unavailable")
		return
	}
	fingerprint, err := provider.Fingerprint(r.Context(), profileDirForScope(scope), scope.Browser)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "browser_fingerprint_unavailable")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		OK          bool                           `json:"ok"`
		Fingerprint browserfingerprint.Fingerprint `json:"fingerprint"`
	}{OK: true, Fingerprint: fingerprint})
}

// serveFingerprintReset clears the seed. It refuses while the profile is live.
func (h *Handler) serveFingerprintReset(w http.ResponseWriter, r *http.Request) {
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
	provider, ok := h.runtime.(fingerprintProvider)
	if !ok {
		writeError(w, http.StatusNotImplemented, "browser_fingerprint_unavailable")
		return
	}
	if err := provider.ResetFingerprint(r.Context(), profileDirForScope(scope)); err != nil {
		if errors.Is(err, accountbrowserview.ErrBusy) {
			writeError(w, http.StatusConflict, "browser_fingerprint_busy")
			return
		}
		writeError(w, http.StatusServiceUnavailable, "browser_fingerprint_unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
