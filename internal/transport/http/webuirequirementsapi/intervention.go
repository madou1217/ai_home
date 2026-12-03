package webuirequirementsapi

import (
	"github.com/madou1217/ai_home/application/requirements"
	"net/http"
)

func (handler *Handler) handleIntervention(response http.ResponseWriter, request *http.Request, id string) {
	if request.Method != http.MethodPost {
		methodNotAllowed(response, "POST")
		return
	}
	input := requirements.InterventionInput{TargetStepIndex: -1}
	if !decodeJSON(response, request, handler.MaxBody, &input) {
		return
	}
	updated, err := handler.Service.AddIntervention(request.Context(), handler.Dispatcher, id, input)
	if err != nil {
		writeServiceError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"ok": true, "requirement": updated})
}
