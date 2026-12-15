package webuirequirementsapi

import "net/http"

func (handler *Handler) handlePublication(response http.ResponseWriter, request *http.Request, id string) {
	switch request.Method {
	case http.MethodGet:
		response.Header().Set("Cache-Control", "no-store")
		publication, err := handler.Service.PlanPublication(request.Context(), id)
		if err != nil {
			writeServiceError(response, err)
			return
		}
		writeJSON(response, http.StatusOK, map[string]any{"ok": true, "publication": publication, "existing": publication.PublishedAt > 0})
	case http.MethodPost:
		var input struct {
			ExpectedRevision    int     `json:"expectedRevision"`
			ExpectedSnapshotSHA string  `json:"expectedSnapshotSha"`
			ExpectedOperationID *string `json:"expectedOperationId,omitempty"`
		}
		if !decodeJSON(response, request, handler.MaxBody, &input) {
			return
		}
		item, err := handler.Service.PublishSourcePlan(request.Context(), id, input.ExpectedRevision, input.ExpectedSnapshotSHA, input.ExpectedOperationID)
		if err != nil {
			writeServiceError(response, err)
			return
		}
		writeJSON(response, http.StatusOK, map[string]any{"ok": true, "requirement": item})
	default:
		methodNotAllowed(response, "GET, POST")
	}
}
