package webuirequirementsapi

import (
	"github.com/madou1217/ai_home/application/requirements"
	"net/http"
	"strings"
)

func (h *Handler) stageCatalog(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, "GET")
		return
	}
	c, e := h.Service.StageCatalog(r.Context(), r.URL.Query().Get("provider"), r.URL.Query().Get("accountRef"))
	if e != nil {
		writeServiceError(w, e)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		OK bool `json:"ok"`
		requirements.StageCatalog
	}{true, c})
}
func (h *Handler) stageRuns(w http.ResponseWriter, r *http.Request, path string) {
	parts := strings.Split(path, "/")
	if len(parts) == 2 && parts[1] == "stage-runs" {
		if r.Method != http.MethodGet {
			methodNotAllowed(w, "GET")
			return
		}
		runs, e := h.Service.StageRuns(r.Context(), parts[0])
		if e != nil {
			writeServiceError(w, e)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "runs": runs})
		return
	}
	if len(parts) != 4 || parts[1] != "stage-runs" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "POST")
		return
	}
	var in requirements.StageControlInput
	if !decodeJSON(w, r, h.MaxBody, &in) {
		return
	}
	item, run, e := h.Service.ControlStage(r.Context(), parts[0], parts[2], parts[3], in)
	if e != nil {
		writeServiceError(w, e)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "requirement": item, "run": run})
}
