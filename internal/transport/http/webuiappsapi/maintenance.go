package webuiappsapi

import (
	"context"
	"net/http"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/appsessions"
)

// cleanup triggers the store refresh, which stops guards and proxy entries of
// instances that already exited, and reports the resulting counts.
func (handler *Handler) cleanup(ctx context.Context) commandResult {
	instances, err := appsessions.New(handler.aiHomeDir).List(ctx)
	if err != nil {
		return commandResult{http.StatusInternalServerError, map[string]any{"ok": false, "error": "cleanup_failed", "message": err.Error()}}
	}
	active, history := appsessions.SplitActive(instances)
	guardsActive := 0
	for _, instance := range active {
		if instance.GuardPID > 0 {
			guardsActive++
		}
	}
	return commandResult{http.StatusOK, map[string]any{
		"ok":               true,
		"activeInstances":  len(active),
		"historyInstances": len(history),
		"guardsActive":     guardsActive,
		"checkedAtMs":      time.Now().UnixMilli(),
	}}
}

func (handler *Handler) kill(ctx context.Context, ids []string) commandResult {
	results, err := appsessions.New(handler.aiHomeDir).Kill(ctx, ids)
	if err != nil {
		return commandResult{http.StatusInternalServerError, map[string]any{"ok": false, "error": "kill_failed", "message": err.Error()}}
	}
	return commandResult{http.StatusOK, map[string]any{"ok": true, "results": results}}
}

func (handler *Handler) clearHistory(ctx context.Context, ids []string) commandResult {
	removed, err := appsessions.New(handler.aiHomeDir).RemoveHistory(ctx, ids)
	if err != nil {
		return commandResult{http.StatusInternalServerError, map[string]any{"ok": false, "error": "clear_history_failed", "message": err.Error()}}
	}
	return commandResult{http.StatusOK, map[string]any{"ok": true, "removed": removed}}
}
