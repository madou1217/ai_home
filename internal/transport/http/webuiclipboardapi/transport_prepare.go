package webuiclipboardapi

import (
	"net/http"

	"github.com/madou1217/ai_home/internal/runtime/clipboardruntime"
)

func (h *Handler) handleTransportPrepare(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "不支持的请求方法")
		return
	}
	if h.TransportPrepare == nil {
		writeError(w, http.StatusConflict, "clipboard_transport_unavailable", "协调传输尚未启用")
		return
	}
	var in clipboardruntime.FabricTransportPrepare
	if err := h.decodeJSON(w, r, &in); err != nil {
		h.writeDecodeError(w, err)
		return
	}
	if err := h.TransportPrepare(r.Context(), in); err != nil {
		writeError(w, http.StatusConflict, "clipboard_transport_prepare_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
