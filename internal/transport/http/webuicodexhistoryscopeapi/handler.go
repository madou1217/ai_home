// Package webuicodexhistoryscopeapi exposes the Codex /resume account scope:
// per-account overrides and the global default (codexhistoryscope).
package webuicodexhistoryscopeapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/codexhistoryscope"
)

const (
	// AccountPath is the management prefix for account resources.
	AccountPath = "/v1/management/webui/accounts"
	// AccountRouteSuffix is appended after /{provider}/{accountRef}.
	AccountRouteSuffix = "/codex-history-scope"
	// GlobalPath serves the global default.
	GlobalPath = "/v1/management/webui/codex/history-scope"
)

// ErrInvalidDependencies indicates missing ports during wiring.
var ErrInvalidDependencies = errors.New("Codex 会话范围接口依赖无效")

// Authorizer validates management bearer auth.
type Authorizer interface {
	Authorized(request *http.Request) bool
}

// Store persists scopes and resolves account ownership.
type Store interface {
	SetAccount(ctx context.Context, accountRef string, mode codexhistoryscope.Mode) error
	SetGlobal(ctx context.Context, mode codexhistoryscope.Mode) error
	Resolve(ctx context.Context, accountRef string, launch codexhistoryscope.Mode) (codexhistoryscope.Resolution, error)
	LookupProvider(ctx context.Context, accountRef string) (string, bool, error)
}

// Handler serves the account and global endpoints.
type Handler struct {
	authorizer Authorizer
	store      Store
}

// NewHandler constructs a fail-closed handler.
func NewHandler(authorizer Authorizer, store Store) (*Handler, error) {
	if authorizer == nil || store == nil {
		return nil, ErrInvalidDependencies
	}
	return &Handler{authorizer: authorizer, store: store}, nil
}

type requestBody struct {
	// Mode is shared/isolated/inherit; empty clears this level.
	Mode string `json:"mode"`
}

type response struct {
	OK         bool                         `json:"ok"`
	AccountRef string                       `json:"accountRef,omitempty"`
	Resolution codexhistoryscope.Resolution `json:"resolution"`
}

// ServeAccount handles GET/POST .../accounts/{provider}/{accountRef}/codex-history-scope.
func (handler *Handler) ServeAccount(writer http.ResponseWriter, request *http.Request) {
	if !handler.admit(writer, request) {
		return
	}
	provider := strings.ToLower(strings.TrimSpace(request.PathValue("provider")))
	accountRef := strings.TrimSpace(request.PathValue("accountRef"))
	if provider != "codex" || accountRef == "" {
		writeError(writer, http.StatusBadRequest, "invalid_account_ref", "仅支持 Codex 账号")
		return
	}
	stored, found, err := handler.store.LookupProvider(request.Context(), accountRef)
	if err != nil {
		writeError(writer, http.StatusInternalServerError, "lookup_account_failed", "")
		return
	}
	if !found || !strings.EqualFold(strings.TrimSpace(stored), provider) {
		writeError(writer, http.StatusNotFound, "account_not_found", "账号不存在")
		return
	}
	if request.Method == http.MethodPost {
		mode, ok := decodeMode(writer, request)
		if !ok {
			return
		}
		if err := handler.store.SetAccount(request.Context(), accountRef, mode); err != nil {
			writeError(writer, http.StatusInternalServerError, "save_history_scope_failed", "")
			return
		}
	}
	handler.respond(writer, request, accountRef)
}

// ServeGlobal handles GET/POST /v1/management/webui/codex/history-scope.
func (handler *Handler) ServeGlobal(writer http.ResponseWriter, request *http.Request) {
	if !handler.admit(writer, request) {
		return
	}
	if request.Method == http.MethodPost {
		mode, ok := decodeMode(writer, request)
		if !ok {
			return
		}
		if err := handler.store.SetGlobal(request.Context(), mode); err != nil {
			writeError(writer, http.StatusInternalServerError, "save_history_scope_failed", "")
			return
		}
	}
	handler.respond(writer, request, "")
}

func (handler *Handler) admit(writer http.ResponseWriter, request *http.Request) bool {
	if handler == nil || handler.authorizer == nil || handler.store == nil {
		writeError(writer, http.StatusServiceUnavailable, "history_scope_unavailable", "")
		return false
	}
	if !handler.authorizer.Authorized(request) {
		writer.Header().Set("WWW-Authenticate", "Bearer")
		writeError(writer, http.StatusUnauthorized, "unauthorized", "需要管理密钥")
		return false
	}
	if request.Method != http.MethodGet && request.Method != http.MethodPost {
		writer.Header().Set("Allow", http.MethodGet+", "+http.MethodPost)
		writeError(writer, http.StatusMethodNotAllowed, "method_not_allowed", "仅支持 GET/POST")
		return false
	}
	return true
}

func decodeMode(writer http.ResponseWriter, request *http.Request) (codexhistoryscope.Mode, bool) {
	var body requestBody
	if err := json.NewDecoder(http.MaxBytesReader(writer, request.Body, 4*1024)).Decode(&body); err != nil {
		writeError(writer, http.StatusBadRequest, "invalid_body", "")
		return codexhistoryscope.ModeUnset, false
	}
	mode, err := codexhistoryscope.ParseMode(body.Mode)
	if err != nil {
		writeError(writer, http.StatusBadRequest, "invalid_history_scope", "mode 只能是 shared / isolated / inherit 或空")
		return codexhistoryscope.ModeUnset, false
	}
	return mode, true
}

func (handler *Handler) respond(writer http.ResponseWriter, request *http.Request, accountRef string) {
	resolution, err := handler.store.Resolve(request.Context(), accountRef, codexhistoryscope.ModeUnset)
	if err != nil {
		writeError(writer, http.StatusInternalServerError, "read_history_scope_failed", "")
		return
	}
	writeJSON(writer, http.StatusOK, response{OK: true, AccountRef: accountRef, Resolution: resolution})
}

func writeJSON(writer http.ResponseWriter, status int, payload any) {
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(payload)
}

func writeError(writer http.ResponseWriter, status int, code, message string) {
	writeJSON(writer, status, map[string]any{"ok": false, "error": code, "message": message})
}
