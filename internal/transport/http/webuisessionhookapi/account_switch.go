package webuisessionhookapi

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
)

// Runtime route announcements are ephemeral bus events, not provider lifecycle
// hooks. In particular they must not rebind session ownership or reset a turn.
func (handler *Handler) handleAccountSwitch(response http.ResponseWriter, request *http.Request, body map[string]any) {
	token := anyText(body["launchToken"])
	if handler.registry == nil || len(token) != 32 {
		writeJSON(response, http.StatusConflict, map[string]any{"ok": false, "error": "launch_not_ready"})
		return
	}
	raw, _ := json.Marshal(body["accountSwitch"])
	var event sessionevents.AccountSwitch
	if json.Unmarshal(raw, &event) != nil || event.EventID == "" || len(event.EventID) > 128 ||
		len(event.From.AccountID) > 32 || len(event.To.AccountID) > 32 ||
		event.From.AccountID == "" || event.To.AccountID == "" ||
		NormalizeProviderAccountRef(event.From.AccountRef) == "" || NormalizeProviderAccountRef(event.To.AccountRef) == "" ||
		!handler.isSupportedProvider(event.From.Provider) || !handler.isSupportedProvider(event.To.Provider) {
		writeJSON(response, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_account_switch"})
		return
	}
	entries, err := handler.registry.List(request.Context())
	if err == nil {
		for _, entry := range entries {
			if entry.LaunchToken != token || !strings.EqualFold(entry.Provider, anyText(body["provider"])) {
				continue
			}
			event.At = handler.now().UnixMilli()
			published := handler.bus.PublishAccountSwitch(sessionevents.Session{
				Provider: entry.Provider, SessionID: sessionevents.AccountSwitchSession(token),
			}, event)
			if !published {
				writeJSON(response, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "title_not_ready"})
				return
			}
			writeJSON(response, http.StatusOK, map[string]any{"ok": true, "published": published})
			return
		}
	}
	writeJSON(response, http.StatusConflict, map[string]any{"ok": false, "error": "launch_not_ready"})
}
