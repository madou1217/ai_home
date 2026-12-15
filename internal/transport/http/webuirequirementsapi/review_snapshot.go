package webuirequirementsapi

import "net/http"

func (handler *Handler) handleReviewSnapshot(response http.ResponseWriter, request *http.Request, id string) {
	if request.Method != http.MethodPost {
		methodNotAllowed(response, "POST")
		return
	}
	var input struct {
		Message           string `json:"message"`
		ExpectedRevision  int    `json:"expectedRevision"`
		ExpectedUpdatedAt *int64 `json:"expectedUpdatedAt,omitempty"`
	}
	if !decodeJSON(response, request, handler.MaxBody, &input) {
		return
	}
	item, err := handler.Service.PrepareReviewSnapshotAt(request.Context(), id, input.ExpectedRevision, input.Message, input.ExpectedUpdatedAt)
	if err != nil {
		writeServiceError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"ok": true, "requirement": item})
}
