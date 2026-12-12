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
	var in clipboardruntime.FabricPrepareRequest
	if err := h.decodeJSON(w, r, &in); err != nil {
		h.writeDecodeError(w, err)
		return
	}
	async := r.URL.Query().Get("async") == "1"
	if in.Continuation != "" && (!async || in.FabricTransportPrepare != (clipboardruntime.FabricTransportPrepare{})) {
		writeError(w, http.StatusBadRequest, "invalid_continuation", "继续准入时不能重新提交传输参数")
		return
	}
	next, err := h.TransportPrepare(r.Context(), in, async)
	if err != nil {
		writeError(w, http.StatusConflict, "clipboard_transport_prepare_failed", err.Error())
		return
	}
	if next != "" {
		writeJSON(w, http.StatusAccepted, clipboardruntime.FabricPrepareReply{Continuation: next})
		return
	}
	writeJSON(w, http.StatusOK, clipboardruntime.FabricPrepareReply{OK: true})
}
