package webuirequirementsapi

import (
	"net/http"
	"strings"
)

func (h *Handler) stageRuns(w http.ResponseWriter, r *http.Request, path string) {
	parts := strings.Split(path, "/")
	if len(parts) == 3 && parts[0] != "" && parts[1] == "stage-runs" && parts[2] == "evidence" {
		if r.Method != http.MethodGet {
			methodNotAllowed(w, "GET")
			return
		}
		revision, err := h.Service.InspectStageEvidence(r.Context(), parts[0])
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "executionRevision": revision, "stageIdentitiesVerified": true})
		return
	}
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
	if len(parts) != 4 || parts[1] != "stage-runs" || parts[0] == "" || parts[2] == "" || strings.TrimSpace(parts[0]) != parts[0] {
		http.NotFound(w, r)
		return
	}
	switch parts[3] {
	case "tool-evidence":
		if r.Method != http.MethodGet {
			methodNotAllowed(w, "GET")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		evidence, err := h.Service.InspectHistoricalTools(r.Context(), parts[0], parts[2])
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "evidence": evidence})
	case "pause", "cancel", "resume", "retry-review", "replan", "inspect-failure":
		h.stageControl(w, r, path, parts[0], parts[2], parts[3])
	default:
		http.NotFound(w, r)
	}
}
