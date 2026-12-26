package remotedesktop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ReconnectIntent is the durable part of a controller's connect intent.
//
// It deliberately stores no credentials or routes: on resume the host registry
// re-resolves fresh management routes for HostID, so a rotated SSH tunnel or a
// changed address is picked up instead of replaying stale endpoints.
type ReconnectIntent struct {
	Armed       bool   `json:"armed"`
	HostID      string `json:"hostId"`
	Mode        string `json:"mode,omitempty"`
	UpdatedAtMs int64  `json:"updatedAtMs"`
}

func reconnectIntentPath(homeDir string) string {
	return filepath.Join(homeDir, "run", "remote-desktop", "reconnect-intent.json")
}

// LoadReconnectIntent reads the persisted controller intent. Missing or corrupt
// state is reported as "no intent" so startup never fails on it.
func LoadReconnectIntent(homeDir string) (ReconnectIntent, bool) {
	var intent ReconnectIntent
	raw, err := os.ReadFile(reconnectIntentPath(homeDir))
	if err != nil {
		return intent, false
	}
	if json.Unmarshal(raw, &intent) != nil || !intent.Armed || strings.TrimSpace(intent.HostID) == "" {
		return ReconnectIntent{}, false
	}
	return intent, true
}

func saveReconnectIntent(homeDir string, intent ReconnectIntent) {
	path := reconnectIntentPath(homeDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	intent.UpdatedAtMs = time.Now().UnixMilli()
	raw, err := json.Marshal(intent)
	if err != nil {
		return
	}
	temporary := path + ".tmp"
	if os.WriteFile(temporary, raw, 0o644) != nil {
		return
	}
	_ = os.Rename(temporary, path)
}

func clearReconnectIntent(homeDir string) {
	_ = os.Remove(reconnectIntentPath(homeDir))
}
