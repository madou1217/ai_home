package tmuxstatus

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/regularnativefile"
)

// Cache is the per-tmux-session snapshot shared by the left and right #() jobs
// plus longer-lived TTL facts (account id, usage, native title).
type Cache struct {
	RenderedAtMs int64  `json:"rendered_at_ms"`
	ConfigKey    string `json:"config_key"`
	Left         string `json:"left"`
	Right        string `json:"right"`

	AccountAtMs     int64  `json:"account_at_ms"`
	AccountRef      string `json:"account_ref"`
	CLIID           string `json:"cli_id"`
	AccountProvider string `json:"account_provider"`

	UsageAtMs   int64    `json:"usage_at_ms"`
	UsageLabel  string   `json:"usage_label"`
	UsageRemain *float64 `json:"usage_remain"`
	UsagePlan   string   `json:"usage_plan"`

	NativeTitleID        string `json:"native_title_id"`
	NativeTitle          string `json:"native_title"`
	NativeTitleAtMs      int64  `json:"native_title_at_ms"`
	HarnessPID           int    `json:"harness_pid,omitempty"`
	HarnessPanePID       int    `json:"harness_pane_pid,omitempty"`
	HarnessURL           string `json:"harness_url,omitempty"`
	HarnessPidFileSessID string `json:"harness_pid_file_sess_id,omitempty"`
	HarnessTreeAtMs      int64  `json:"harness_tree_at_ms,omitempty"`

	SubagentsKey   string `json:"subagents_key,omitempty"`
	SubagentsAtMs  int64  `json:"subagents_at_ms,omitempty"`
	SubagentsCount int    `json:"subagents_count,omitempty"`
}

// CachePath maps a (socket, session) pair to a bounded cache file under run/.
func CachePath(aiHomeDir, socket, session string) string {
	home := strings.TrimSpace(aiHomeDir)
	if home == "" || socket == "" || session == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(socket + "\x00" + session))
	return filepath.Join(home, "run", "tmux-status", hex.EncodeToString(sum[:12])+".json")
}

// ReadCache loads a session cache document; missing/corrupt files return false.
func ReadCache(aiHomeDir, socket, session string) (Cache, bool) {
	path := CachePath(aiHomeDir, socket, session)
	if path == "" {
		return Cache{}, false
	}
	raw, err := regularnativefile.ReadLimited(path, 64<<10)
	if err != nil {
		return Cache{}, false
	}
	var c Cache
	if json.Unmarshal(raw, &c) != nil {
		return Cache{}, false
	}
	return c, true
}

// WriteCache persists the snapshot atomically with 0600 permissions.
func WriteCache(aiHomeDir, socket, session string, c Cache) error {
	path := CachePath(aiHomeDir, socket, session)
	if path == "" {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	payload, err := json.Marshal(c)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".status-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err == nil {
		_, err = tmp.Write(payload)
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmpName, path)
}

// RemoveCache deletes a session's cache file on pane exit (best effort).
func RemoveCache(aiHomeDir, socket, session string) {
	if path := CachePath(aiHomeDir, socket, session); path != "" {
		_ = os.Remove(path)
	}
}
