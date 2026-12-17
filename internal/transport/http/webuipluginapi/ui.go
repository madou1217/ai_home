package webuipluginapi

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"

	"github.com/madou1217/ai_home/internal/runtime/pluginhost"
)

const UIPath = Path + "/ui"

// Called after the normal management authorizer. The credential itself is
// never passed to the plugin, returned in a descriptor or retained in a handle.
func (h *Handler) handleUI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	if r.Header.Get("Origin") == "null" || r.Header.Get("Content-Type") == "" {
		writePluginErrorJSON(w, http.StatusForbidden, "plugin_ui_origin_invalid", "请从设备的插件管理页面打开")
		return
	}
	var body pluginhost.UIRequest
	if err := decodeOptionalJSONBody(w, r, &body, smallBodyBytes); err != nil {
		writeDecodeError(w, err)
		return
	}
	scope, _ := json.Marshal([]string{r.Host, r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("X-Management-Key"), r.Header.Get("X-AIH-Server-ID"), r.Header.Get("Origin"), r.Header.Get("X-Aih-Plugin-Caller-Scope")})
	result, err := h.hostService.HandleUI(r.Context(), sha256.Sum256(scope), body)
	if err != nil {
		writePluginDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
