package proxyleaseapi

import (
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// InspectPath accepts a lease ID in a bounded body so it is not included in the
// request URL. ServeHTTP applies the existing management authorizer first.
const InspectPath = LeasesPath + "/inspect"

func (h *Handler) inspect(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
	invalid := func() {
		write(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_proxy_lease_id"})
	}
	// Consume exactly one field. DisallowUnknownFields alone would still
	// accept duplicate IDs, which is ambiguous for an exact-lease observation.
	open, err := decoder.Token()
	if err != nil || open != json.Delim('{') || !decoder.More() {
		invalid()
		return
	}
	key, err := decoder.Token()
	var id string
	if err != nil || key != "id" || decoder.Decode(&id) != nil || len(id) != 48 || id != strings.ToLower(id) || decoder.More() {
		invalid()
		return
	}
	close, err := decoder.Token()
	if err != nil || close != json.Delim('}') {
		invalid()
		return
	}
	if _, err := hex.DecodeString(id); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		invalid()
		return
	}
	snapshot, err := h.Runtime.Inspect(id)
	if err != nil {
		write(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "proxy_runtime_unavailable"})
		return
	}
	// This is a pure metadata snapshot, not proof of underlying socket closure.
	write(w, http.StatusOK, map[string]any{"ok": true, "lease": snapshot})
}
