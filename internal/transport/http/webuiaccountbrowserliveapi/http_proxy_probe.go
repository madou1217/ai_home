package webuiaccountbrowserliveapi

import (
	"net/http"
	"strings"
)

type proxyProbeRequest struct {
	Selector string `json:"selector"`
}

// serveProxyProbe checks one exit without launching a browser. The probe runs
// through the selected local entry; if the entry cannot start it reports the
// exit as unavailable instead of silently using the host's direct route.
func (h *Handler) serveProxyProbe(w http.ResponseWriter, r *http.Request) {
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
	provider, ok := h.scopeResolver.(ProxyProbe)
	if !ok {
		writeError(w, http.StatusNotImplemented, "browser_proxy_probe_unavailable")
		return
	}
	result, err := provider.ProbeProxy(r.Context(), selector)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "browser_proxy_probe_failed")
		return
	}
	result.OK = true
	writeJSON(w, http.StatusOK, struct {
		OK    bool             `json:"ok"`
		Probe ProxyProbeResult `json:"probe"`
	}{OK: true, Probe: result})
}
