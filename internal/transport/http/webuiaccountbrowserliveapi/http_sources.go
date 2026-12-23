package webuiaccountbrowserliveapi

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/accountbrowserview"
	"github.com/madou1217/ai_home/internal/runtime/browsercookieimport"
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
	sources := provider.Sources(r.Context())
	if proxy, ok := h.scopeResolver.(interface{ ServerProxyURL() string }); ok {
		sources.ServerProxyAvailable = strings.TrimSpace(proxy.ServerProxyURL()) != ""
	}
	writeJSON(w, http.StatusOK, struct {
		OK bool `json:"ok"`
		accountbrowserview.BrowserSources
	}{OK: true, BrowserSources: sources})
}

// serveSessions lists isolated browser profiles for the session window page.
func (h *Handler) serveSessions(w http.ResponseWriter, r *http.Request) {
	if !h.authorizeHTTP(w, r) {
		return
	}
	provider, ok := h.runtime.(interface {
		ListSessions(ctx context.Context) []accountbrowserview.BrowserSession
	})
	if !ok {
		writeError(w, http.StatusNotImplemented, "browser_sessions_unavailable")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		OK       bool                                `json:"ok"`
		Sessions []accountbrowserview.BrowserSession `json:"sessions"`
	}{OK: true, Sessions: provider.ListSessions(r.Context())})
}

// serveTabs lists pages of a running source browser. It is fetched only when
// the user opens the import picker, so it never runs on page load.
func (h *Handler) serveTabs(w http.ResponseWriter, r *http.Request) {
	if !h.authorizeHTTP(w, r) {
		return
	}
	browser, ok := normalizeBrowserChoice(r.URL.Query().Get("browser"))
	if !ok || strings.TrimSpace(browser) == "" {
		writeError(w, http.StatusBadRequest, "invalid_browser_scope")
		return
	}
	provider, ok := h.runtime.(interface {
		Tabs(ctx context.Context, browser string) ([]accountbrowserview.BrowserTab, error)
	})
	if !ok {
		writeError(w, http.StatusNotImplemented, "browser_tabs_unavailable")
		return
	}
	tabs, err := provider.Tabs(r.Context(), browser)
	if err != nil {
		switch {
		case errors.Is(err, browsercookieimport.ErrTabsPermission):
			writeError(w, http.StatusForbidden, "browser_tabs_permission_required")
		case errors.Is(err, browsercookieimport.ErrTabsUnavailable):
			writeError(w, http.StatusServiceUnavailable, "browser_tabs_unavailable")
		default:
			writeError(w, http.StatusInternalServerError, "browser_tabs_unavailable")
		}
		return
	}
	writeJSON(w, http.StatusOK, struct {
		OK   bool                            `json:"ok"`
		Tabs []accountbrowserview.BrowserTab `json:"tabs"`
	}{OK: true, Tabs: tabs})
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
