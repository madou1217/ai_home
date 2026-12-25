package codexlocalappserver

import (
	"encoding/json"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/platform"
)

// LocalServerRecord stores the per-launch loopback endpoint, bearer token, and
// optional tmux coordinates for an AIH-managed local Codex app-server proxy.
type LocalServerRecord struct {
	URL         string `json:"url"`
	Token       string `json:"token"`
	ParentPID   int    `json:"parentPid"`
	TmuxSocket  string `json:"tmuxSocket,omitempty"`
	TmuxSession string `json:"tmuxSession,omitempty"`
	TmuxPane    string `json:"tmuxPane,omitempty"`
	CreatedAt   string `json:"createdAt"`
}

// LocalServerTokenDir returns the directory holding local app-server records.
func LocalServerTokenDir(aiHomeDir string) string {
	home := strings.TrimSpace(aiHomeDir)
	if home == "" {
		return ""
	}
	return filepath.Join(home, "run", "codex", "local-app-servers")
}

// NormalizeLocalEndpoint normalizes loopback ws/wss URLs without trailing slash.
func NormalizeLocalEndpoint(raw string) (string, bool) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil || parsed.Host == "" {
		return "", false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "ws" && scheme != "wss" {
		return "", false
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return "", false
	}
	port := parsed.Port()
	if port == "" {
		return "", false
	}
	return "ws://" + net.JoinHostPort(host, port), true
}

// LocalServerTokenPath maps a normalized loopback endpoint to its record path.
func LocalServerTokenPath(aiHomeDir, endpoint string) (string, bool) {
	dir := LocalServerTokenDir(aiHomeDir)
	normalized, ok := NormalizeLocalEndpoint(endpoint)
	if dir == "" || !ok {
		return "", false
	}
	parsed, _ := url.Parse(normalized)
	name := strings.ReplaceAll(parsed.Hostname(), ":", "_") + "_" + parsed.Port() + ".json"
	return filepath.Join(dir, name), true
}

// PublishLocalServer atomically writes a local app-server record and returns a
// cleanup callback that removes the file only if it still holds the same token.
func PublishLocalServer(aiHomeDir string, record LocalServerRecord) (func(), error) {
	path, ok := LocalServerTokenPath(aiHomeDir, record.URL)
	if !ok || strings.TrimSpace(record.Token) == "" {
		return func() {}, nil
	}
	if record.ParentPID <= 0 {
		record.ParentPID = os.Getpid()
	}
	if strings.TrimSpace(record.CreatedAt) == "" {
		record.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, payload, 0o600); err != nil {
		return nil, err
	}
	if err := os.Rename(temporary, path); err != nil {
		_ = os.Remove(temporary)
		return nil, err
	}
	token := record.Token
	return func() { RemoveLocalServerToken(path, token) }, nil
}

// RemoveLocalServerToken removes the record file only if its token matches.
func RemoveLocalServerToken(path, token string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var record LocalServerRecord
	if json.Unmarshal(raw, &record) != nil || record.Token != token {
		return
	}
	_ = os.Remove(path)
}

// ResolveLocalServerToken looks up a live local app-server token by endpoint.
func ResolveLocalServerToken(aiHomeDir, endpoint string) (string, bool) {
	path, ok := LocalServerTokenPath(aiHomeDir, endpoint)
	if !ok {
		return "", false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	var record LocalServerRecord
	if json.Unmarshal(raw, &record) != nil {
		return "", false
	}
	if record.ParentPID > 0 && !platform.ProcessAlive(record.ParentPID) {
		_ = os.Remove(path)
		return "", false
	}
	if strings.TrimSpace(record.Token) == "" {
		return "", false
	}
	return record.Token, true
}

// ListLiveLocalServers returns all local app-server records whose owning
// ParentPID is currently alive. Read-only: never deletes stale files.
func ListLiveLocalServers(aiHomeDir string) []LocalServerRecord {
	dir := LocalServerTokenDir(aiHomeDir)
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	records := make([]LocalServerRecord, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 8192 {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var record LocalServerRecord
		if json.Unmarshal(raw, &record) != nil {
			continue
		}
		if _, ok := NormalizeLocalEndpoint(record.URL); !ok || strings.TrimSpace(record.Token) == "" {
			continue
		}
		if record.ParentPID <= 0 || !platform.ProcessAlive(record.ParentPID) {
			continue
		}
		records = append(records, record)
	}
	return records
}
