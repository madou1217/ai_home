package webuichatapi

import (
	"context"
	"net/http"
	"net/url"

	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
	"github.com/madou1217/ai_home/internal/transport/http/workspaceop"
)

func (handler *Handler) handleAttachmentStorage(response http.ResponseWriter, request *http.Request, rt *chatruntime.Service) {
	if request.Method != http.MethodGet {
		writeMethodNotAllowed(response, http.MethodGet)
		return
	}
	// Only receipt controls are accepted; filesystem roots and scan limits
	// remain server-owned. Polls never start another scan.
	query, err := url.ParseQuery(request.URL.RawQuery)
	if err != nil {
		writeRouteError(response, newRouteError(http.StatusBadRequest, "attachment_inspection_query_invalid", "附件统计查询参数无效", nil))
		return
	}
	for key := range query {
		if key != "async" && key != "operationId" {
			writeRouteError(response, newRouteError(http.StatusBadRequest, "attachment_inspection_query_invalid", "附件统计只接受进度查询参数", nil))
			return
		}
	}
	handler.workspaceOperations.Read(response, request, func(ctx context.Context) (workspaceop.Result, error) {
		report, err := rt.AttachmentStorageInspection(ctx)
		if err != nil {
			return workspaceop.Result{}, chatruntime.NewErrorWithMessage("attachment_inspection_unavailable", http.StatusServiceUnavailable, "附件存储统计暂不可用", nil)
		}
		return workspaceop.Result{Data: map[string]any{"ok": true, "inspection": report}}, nil
	}, writeRuntimeError)
}
