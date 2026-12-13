// Package webuinativeapi exposes the read-only `aih ss` session inventory used by
// the WebUI session cards.
package webuinativeapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/transport/http/readview"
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

	globalSessions readview.View[[]byte]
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

var errCLIMissing = errors.New("global_sessions_cli_missing")

// Both WebUI routes join the same bounded CLI read. A polling client may leave
// before it completes; neither the scan nor a slow response holds a reader lock.
func (h *Handler) serveGlobalSessions(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Cache-Control", "no-store")
	ctx, cancel := readview.WaitBudget(request)
	defer cancel()
	body, err := h.globalSessions.Get(ctx, 4*time.Second, 20*time.Second, h.loadGlobalSessions)
	if request.Context().Err() != nil {
		return
	}
	if ctx.Err() != nil {
		readview.Pending(response)
		return
	}
	if err != nil {
		code := "global_sessions_unavailable"
		if errors.Is(err, errCLIMissing) {
			code = errCLIMissing.Error()
		}
		writeJSON(response, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": code})
		return
	}
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.WriteHeader(http.StatusOK)
	_, _ = response.Write(body)
}

func (h *Handler) loadGlobalSessions(ctx context.Context) ([]byte, error) {
	cli := resolveCLIPath()
	if cli == "" {
		return nil, errCLIMissing
	}
	cmd := exec.CommandContext(ctx, cli, "ss", "--list", "--all", "--json", "--preview")
	cmd.Env = append(os.Environ(), "AIH_HOME_DIR="+h.aiHomeDir)
	if h.hostHomeDir != "" {
		cmd.Env = append(cmd.Env, "HOME="+h.hostHomeDir)
	}
	body, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var result struct {
		OK       bool       `json:"ok"`
		Sessions []struct{} `json:"sessions"`
	}
	if json.Unmarshal(body, &result) != nil || !result.OK || result.Sessions == nil {
		return nil, errors.New("invalid session inventory")
	}
	return body, nil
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
