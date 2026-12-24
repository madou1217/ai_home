package webuiaccountbrowserliveapi

import (
	"net/http"
	"strings"
)

// serveProxyWarm starts an exit entry for the page's stored selector, so the
// first precheck does not pay the entry/lease startup. Failures stay silent:
// this is a background optimization, not a user-visible operation.
func (h *Handler) serveProxyWarm(w http.ResponseWriter, r *http.Request) {
	if !h.authorizeHTTP(w, r) {
		return
	}
	var body proxyProbeRequest
	raw, err := readCommandBody(w, r)
	if err != nil || decodeStrictSingleJSON(raw, &body) != nil {
		writeError(w, http.StatusBadRequest, "invalid_proxy_selector")
		return
	}
	selector := strings.TrimSpace(body.Selector)
	if selector == "" || len(selector) > 200 {
		writeError(w, http.StatusBadRequest, "invalid_proxy_selector")
		return
	}
	provider, ok := h.scopeResolver.(ProxyWarmer)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "warmed": false})
		return
	}
	if err := provider.WarmProxy(r.Context(), selector); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "warmed": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "warmed": true})
}
