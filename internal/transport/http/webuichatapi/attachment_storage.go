package webuichatapi

import (
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
	"net/http"
)

func (handler *Handler) handleAttachmentStorage(response http.ResponseWriter, request *http.Request, rt *chatruntime.Service) {
	if request.Method != http.MethodGet {
		writeMethodNotAllowed(response, http.MethodGet)
		return
	}
	// No client-controlled filesystem roots, SQL, or mutation options.
	if request.URL.RawQuery != "" {
		writeRouteError(response, newRouteError(http.StatusBadRequest, "attachment_inspection_query_invalid", "附件统计不接受查询参数", nil))
		return
	}
	response.Header().Set("Cache-Control", "no-store")
	report, err := rt.AttachmentStorageInspection(request.Context())
	if err != nil {
		writeRouteError(response, newRouteError(http.StatusServiceUnavailable, "attachment_inspection_unavailable", "附件存储统计暂不可用", nil))
		return
	}
	writeJSONResponse(response, http.StatusOK, map[string]any{"ok": true, "inspection": report})
}
