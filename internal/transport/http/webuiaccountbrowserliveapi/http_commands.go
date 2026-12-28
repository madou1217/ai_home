package webuiaccountbrowserliveapi

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/accountbrowserview"
)

func (h *Handler) authorizeHTTP(w http.ResponseWriter, r *http.Request) bool {
	if !h.authorizer.Authorized(r) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return false
	}
	return true
}

func readCommandBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxClientMessageBytes)
	defer r.Body.Close()
	return io.ReadAll(r.Body)
}

func (h *Handler) serveHTTPCommand(w http.ResponseWriter, r *http.Request) {
	if !h.authorizeHTTP(w, r) {
		return
	}
	token := r.Header.Get(controllerHeader)
	if len(token) != 64 || strings.ContainsAny(token, "\r\n\x00") {
		writeError(w, http.StatusForbidden, "browser_control_lease_invalid")
		return
	}
	h.streamMu.Lock()
	session := h.streams[token]
	h.streamMu.Unlock()
	if session == nil || subtle.ConstantTimeCompare([]byte(token), []byte(session.token)) != 1 || session.ctx.Err() != nil {
		writeError(w, http.StatusGone, "browser_control_lease_expired")
		return
	}
	raw, err := readCommandBody(w, r)
	var command accountbrowserview.Command
	if err != nil || decodeStrictSingleJSON(raw, &command) != nil || !validateCommand(command) {
		writeError(w, http.StatusBadRequest, "invalid_browser_command")
		return
	}
	status, code := session.enqueue(command)
	if code != "" {
		writeError(w, status, code)
		return
	}
	writeJSON(w, status, map[string]bool{"ok": true})
}

// Only state/queue work holds the session lock. A slow HTTP acknowledgement
// must never prevent cancellation, runtime completion or another controller.
func (session *httpSession) enqueue(command accountbrowserview.Command) (int, string) {
	session.commandMu.Lock()
	defer session.commandMu.Unlock()
	if session.ctx.Err() != nil || session.ended {
		return http.StatusGone, "browser_control_lease_expired"
	}
	if command.Type == "close" {
		session.cancel()
		return http.StatusAccepted, ""
	}
	if !session.started && command.Type != "start" {
		return http.StatusConflict, "browser_start_required"
	}
	if session.started && command.Type == "start" {
		return http.StatusConflict, "browser_already_started"
	}
	select {
	case <-session.ctx.Done():
		return http.StatusGone, "browser_control_lease_expired"
	case session.commands <- command:
		if command.Type == "start" {
			session.started = true
			session.startTimer.Stop()
		}
		return http.StatusAccepted, ""
	default:
		// Queue pressure is transient; reject this command without cancelling
		// the session so an open browser window is not killed by input bursts.
		return http.StatusTooManyRequests, "browser_control_backpressure"
	}
}

type TaskScopeResolver interface {
	ResolveTask(context.Context, string) (Scope, error)
}

func validInstanceID(id string) bool {
	if len(id) < 4 || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' && r != '_' {
			return false
		}
	}
	return true
}

func normalizeBrowserChoice(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", true
	case "edge", "microsoft edge", "msedge":
		return "edge", true
	case "chrome", "google chrome", "google-chrome":
		return "chrome", true
	default:
		return "", false
	}
}

func validImportProfile(id string) bool {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 64 || id == "." || id == ".." {
		return false
	}
	for _, r := range id {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != ' ' && r != '-' && r != '_' {
			return false
		}
	}
	return true
}

func normalizeImportDomain(raw string) (string, bool) {
	value := strings.ToLower(strings.TrimSpace(raw))
	if value == "" {
		return "", true
	}
	value = strings.TrimPrefix(value, ".")
	if len(value) > 253 || !strings.Contains(value, ".") {
		return "", false
	}
	for _, r := range value {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '.' && r != '-' {
			return "", false
		}
	}
	return value, true
}

func resolveScope(ctx context.Context, resolver ScopeResolver, request ScopeRequest) (Scope, error) {
	request.Scope = strings.TrimSpace(request.Scope)
	request.Provider = strings.TrimSpace(request.Provider)
	request.AccountRef = strings.TrimSpace(request.AccountRef)
	request.AuthJob = strings.TrimSpace(request.AuthJob)
	request.Instance = strings.TrimSpace(request.Instance)
	if request.Instance != "" && !validInstanceID(request.Instance) {
		return Scope{}, ErrInvalidScope
	}
	if request.Scope == "" {
		request.Scope = ScopeTask
	}
	browser, ok := normalizeBrowserChoice(request.Browser)
	if !ok {
		return Scope{}, ErrInvalidScope
	}
	if request.Width != 0 || request.Height != 0 {
		if request.Width < 320 || request.Width > 2560 || request.Height < 240 || request.Height > 1600 {
			return Scope{}, ErrInvalidScope
		}
	}
	var importOptions *ImportOptions
	importBrowser := strings.TrimSpace(request.ImportBrowser)
	importProfile := strings.TrimSpace(request.ImportProfile)
	if importBrowser != "" || importProfile != "" {
		normalized, valid := normalizeBrowserChoice(importBrowser)
		if !valid || normalized == "" || !validImportProfile(importProfile) {
			return Scope{}, ErrInvalidScope
		}
		domain, domainOK := normalizeImportDomain(request.ImportDomain)
		if !domainOK {
			return Scope{}, ErrInvalidScope
		}
		importOptions = &ImportOptions{Browser: normalized, Profile: importProfile, Domain: domain}
	}
	var scope Scope
	switch request.Scope {
	case ScopeTask:
		if request.Provider != "" || request.AccountRef != "" {
			return Scope{}, ErrInvalidScope
		}
		scope = Scope{Kind: ScopeTask}
		if taskResolver, ok := resolver.(TaskScopeResolver); ok {
			resolved, err := taskResolver.ResolveTask(ctx, request.Instance)
			if err != nil {
				return Scope{}, err
			}
			if resolved.TombstoneDir == "" {
				return Scope{}, ErrScopeUnavailable
			}
			scope = resolved
		}
		if request.UseProxy {
			// An explicit "route through this Server" request must never
			// degrade to a direct connection.
			scope.ProxyRequired = true
			if proxy, ok := resolver.(interface{ ServerProxyURL() string }); ok {
				scope.ProxyURL = proxy.ServerProxyURL()
			}
		}
	case ScopeJob:
		if request.Instance != "" {
			return Scope{}, ErrInvalidScope
		}
		if request.AuthJob == "" || request.Provider != "" || request.AccountRef != "" || resolver == nil {
			return Scope{}, ErrInvalidScope
		}
		resolved, err := resolver.Resolve(ctx, request)
		if err != nil {
			return Scope{}, err
		}
		if resolved.Kind != ScopeJob || strings.TrimSpace(resolved.DataDir) == "" {
			return Scope{}, ErrScopeUnavailable
		}
		scope = resolved
	case ScopeAccount:
		if request.Instance != "" {
			return Scope{}, ErrInvalidScope
		}
		if request.Provider == "" || request.AccountRef == "" || resolver == nil {
			return Scope{}, ErrAccountScopeRequired
		}
		resolved, err := resolver.Resolve(ctx, request)
		if err != nil {
			return Scope{}, err
		}
		if resolved.Kind != ScopeAccount || strings.TrimSpace(resolved.DataDir) == "" {
			return Scope{}, ErrScopeUnavailable
		}
		scope = resolved
	default:
		return Scope{}, ErrInvalidScope
	}
	scope.Browser = browser
	scope.Import = importOptions
	scope.Width = request.Width
	scope.Height = request.Height
	return scope, nil
}

func writeScopeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidScope):
		writeError(w, http.StatusBadRequest, "invalid_browser_scope")
	case errors.Is(err, ErrAccountScopeRequired):
		writeError(w, http.StatusBadRequest, "browser_account_scope_required")
	case errors.Is(err, ErrProxyUnavailable):
		writeError(w, http.StatusServiceUnavailable, "browser_proxy_unavailable")
	case errors.Is(err, ErrScopeUnavailable):
		writeError(w, http.StatusServiceUnavailable, "browser_account_scope_unavailable")
	default:
		writeError(w, http.StatusNotFound, "browser_account_not_found")
	}
}
