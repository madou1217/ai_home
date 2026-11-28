// Package webuinativeapi exposes the read-only `aih ss` session inventory used by
// the WebUI session cards.
package webuinativeapi

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	// GlobalSessionsPath is the read-only `aih ss` session inventory endpoint.
	GlobalSessionsPath = "/v1/management/webui/global-sessions"
)

// Authorizer validates WebUI management access.
type Authorizer interface {
	Authorized(request *http.Request) bool
}

// Dependencies configures the session inventory.
type Dependencies struct {
	Authorizer  Authorizer
	AIHomeDir   string
	HostHomeDir string
}

// Handler serves GET GlobalSessionsPath.
type Handler struct {
	authorizer  Authorizer
	aiHomeDir   string
	hostHomeDir string

	globalMu   sync.Mutex
	globalBody []byte
	globalAt   time.Time
	globalErr  error
}

// NewHandler creates the handler. Missing authorizer fails closed.
func NewHandler(deps Dependencies) (*Handler, error) {
	if deps.Authorizer == nil {
		return nil, http.ErrNotSupported
	}
	return &Handler{
		authorizer:  deps.Authorizer,
		aiHomeDir:   strings.TrimSpace(deps.AIHomeDir),
		hostHomeDir: strings.TrimSpace(deps.HostHomeDir),
	}, nil
}

// ServeHTTP serves the read-only aih ss inventory.
func (h *Handler) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	if h == nil || h.authorizer == nil {
		writeJSON(response, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "native_sessions_unavailable"})
		return
	}
	if !h.authorizer.Authorized(request) {
		response.Header().Set("WWW-Authenticate", "Bearer")
		writeJSON(response, http.StatusUnauthorized, map[string]any{"ok": false, "error": "unauthorized"})
		return
	}
	if request.Method != http.MethodGet {
		response.Header().Set("Allow", http.MethodGet)
		writeJSON(response, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method_not_allowed"})
		return
	}
	if h.aiHomeDir == "" {
		writeJSON(response, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "native_sessions_home_missing"})
		return
	}
	if request.URL != nil && request.URL.Path == GlobalSessionsPath {
		h.serveGlobalSessions(response, request)
		return
	}
	writeJSON(response, http.StatusNotFound, map[string]any{"ok": false, "error": "not_found"})
}

// serveGlobalSessions runs the read-only `aih ss --list --all --json` CLI. The
// result is cached briefly because collecting tmux/process rows is expensive.
func (h *Handler) serveGlobalSessions(response http.ResponseWriter, request *http.Request) {
	h.globalMu.Lock()
	defer h.globalMu.Unlock()
	if len(h.globalBody) > 0 && time.Since(h.globalAt) < 4*time.Second {
		response.Header().Set("Content-Type", "application/json; charset=utf-8")
		response.WriteHeader(http.StatusOK)
		_, _ = response.Write(h.globalBody)
		return
	}
	cli := resolveCLIPath()
	if cli == "" {
		writeJSON(response, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "global_sessions_cli_missing"})
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, cli, "ss", "--list", "--all", "--json", "--preview")
	cmd.Env = append(os.Environ(), "AIH_HOME_DIR="+h.aiHomeDir)
	if h.hostHomeDir != "" {
		cmd.Env = append(cmd.Env, "HOME="+h.hostHomeDir)
	}
	body, err := cmd.Output()
	if err != nil {
		h.globalErr = err
		writeJSON(response, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "global_sessions_unavailable"})
		return
	}
	h.globalBody = body
	h.globalAt = time.Now()
	h.globalErr = nil
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.WriteHeader(http.StatusOK)
	_, _ = response.Write(body)
}

// resolveCLIPath locates the Go CLI next to the running server binary.
func resolveCLIPath() string {
	executable, err := os.Executable()
	if err != nil || strings.TrimSpace(executable) == "" {
		return ""
	}
	candidate := filepath.Join(filepath.Dir(executable), "aih-go")
	if info, statErr := os.Stat(candidate); statErr == nil && info.Mode().IsRegular() {
		return candidate
	}
	return ""
}

func writeJSON(response http.ResponseWriter, status int, payload any) {
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(payload)
}
