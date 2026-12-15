package webuirequirementsapi

import (
	"context"
	"net/http"

	"github.com/madou1217/ai_home/application/requirements"
)

// The legacy Status() has no error channel. Do not fall back to its zero
// value on a failed standalone read, especially after a dispatch.
type schedulerStatusReader interface {
	ReadStatus(context.Context) (requirements.SchedulerSettings, requirements.SchedulerStatus, error)
}

func (handler *Handler) writeSchedulerStatus(w http.ResponseWriter, ctx context.Context, summary *requirements.DispatchSummary) {
	w.Header().Set("Cache-Control", "no-store")
	reader, ok := handler.Scheduler.(schedulerStatusReader)
	if ok {
		settings, status, err := reader.ReadStatus(ctx)
		if err == nil && !status.Unavailable {
			if summary != nil {
				writeJSON(w, http.StatusOK, map[string]any{"ok": true, "summary": summary, "status": status})
			} else {
				writeJSON(w, http.StatusOK, map[string]any{"ok": true, "settings": settings, "status": status})
			}
			return
		}
	}
	if summary != nil {
		// RunOnce already returned. A read failure cannot authorize a replay.
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "summary": summary, "statusUnavailable": true})
		return
	}
	writeError(w, http.StatusServiceUnavailable, "scheduler_status_unavailable", "调度状态暂不可用，请刷新看板核对")
}
