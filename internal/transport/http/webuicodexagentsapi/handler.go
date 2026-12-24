// Package webuicodexagentsapi 提供 Codex Agents（AIH Server 网关与 OAuth 直连）
// 全局通用配置与账号级独立覆盖配置的可视化 WebUI HTTP 接口。
package webuicodexagentsapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/application/modelalias"
	"github.com/madou1217/ai_home/application/modelmetadata"
	"github.com/madou1217/ai_home/internal/runtime/codexagents"
)

const (
	// GlobalPath 是 Toolkit -> Codex 高级设置 -> Agents 的全局配置入口。
	GlobalPath = "/v1/management/webui/codex/agents"
	// AccountPath 是账号级管理前缀。
	AccountPath = "/v1/management/webui/accounts"
	// AccountRouteSuffix 追加在 /{provider}/{accountRef} 之后。
	AccountRouteSuffix = "/codex-agents"

	maxBodyBytes = 256 * 1024
)

// ErrInvalidDependencies 表示路由装配缺少必需依赖。
var ErrInvalidDependencies = errors.New("Codex Agents 接口依赖无效")

// Authorizer 校验管理面鉴权（/v0 公开别名已由上层网关中间件处理或共享同一鉴权器）。
type Authorizer interface {
	Authorized(request *http.Request) bool
}

// RoutableModelReader 读取当前网关实时可用且启用账号支持的模型承载元组。
type RoutableModelReader interface {
	ListRoutableModelCarriers(ctx context.Context) ([]accountapp.RoutableModel, error)
}

// Dependencies 声明构造 Handler 所需的端口。
type Dependencies struct {
	Authorizer Authorizer
	Store      *codexagents.Store
	Ladders    modelmetadata.ReasoningLadderReader
	Aliases    modelalias.DisplayReader
	Models     RoutableModelReader
}

// Handler 处理 Codex Agents 的全局与账号级 GET/POST 请求。
type Handler struct {
	authorizer Authorizer
	store      *codexagents.Store
	ladders    modelmetadata.ReasoningLadderReader
	aliases    modelalias.DisplayReader
	models     RoutableModelReader
}

// NewHandler 创建失败关闭的 HTTP Handler。
func NewHandler(deps Dependencies) (*Handler, error) {
	if deps.Authorizer == nil || deps.Store == nil {
		return nil, ErrInvalidDependencies
	}
	return &Handler{
		authorizer: deps.Authorizer,
		store:      deps.Store,
		ladders:    deps.Ladders,
		aliases:    deps.Aliases,
		models:     deps.Models,
	}, nil
}

type resolutionPair struct {
	AIHServer codexagents.Resolution `json:"aih_server"`
	OAuth     codexagents.Resolution `json:"oauth"`
}

type previewPair struct {
	AIHServer codexagents.PreviewOutput `json:"aih_server"`
	OAuth     codexagents.PreviewOutput `json:"oauth"`
}

type presetsPayload struct {
	AIHServer      codexagents.Profile    `json:"aih_server"`
	OAuth          codexagents.Profile    `json:"oauth"`
	HarnessDefault codexagents.ProfilePair `json:"harnessDefault"`
	Roles          []codexagents.RoleMeta `json:"roles"`
}

// AccountSummary 用于 Toolkit Codex Agents 面板中的账号覆盖总览表。
type AccountSummary struct {
	AccountRef    string                              `json:"accountRef"`
	DisplayName   string                              `json:"displayName"`
	Email         string                              `json:"email,omitempty"`
	AuthKind      string                              `json:"authKind"`
	Enabled       bool                                `json:"enabled"`
	OverrideMode  codexagents.AccountOverrideMode     `json:"overrideMode"`
	EnabledCounts map[codexagents.DriveMode]int       `json:"enabledCounts"`
	EnabledRoles  map[codexagents.DriveMode][]codexagents.RoleID `json:"enabledRoles"`
	UpdatedAt     int64                               `json:"updatedAt"`
}

type globalResponse struct {
	OK               bool                     `json:"ok"`
	Config           codexagents.GlobalConfig `json:"config"`
	Resolution       resolutionPair           `json:"resolution"`
	Catalog          ModelCatalog             `json:"catalog"`
	Presets          presetsPayload           `json:"presets"`
	Preview          previewPair              `json:"preview"`
	AccountSummaries []AccountSummary         `json:"accountSummaries"`
}

type accountResponse struct {
	OK         bool                        `json:"ok"`
	AccountRef string                      `json:"accountRef"`
	Account    codexagents.AccountIdentity `json:"account"`
	Config     codexagents.AccountConfig   `json:"config"`
	Global     codexagents.GlobalConfig    `json:"global"`
	Resolution resolutionPair              `json:"resolution"`
	Catalog    ModelCatalog                `json:"catalog"`
	Presets    presetsPayload              `json:"presets"`
	Preview    previewPair                 `json:"preview"`
}

// ServeGlobal 处理 GET/POST /v1/management/webui/codex/agents。
func (h *Handler) ServeGlobal(w http.ResponseWriter, r *http.Request) {
	if !h.admit(w, r) {
		return
	}
	if r.Method == http.MethodPost {
		var body codexagents.GlobalConfig
		if !decodeJSONBody(w, r, &body) {
			return
		}
		catalog := buildModelCatalog(r.Context(), h.store.AIHomeDir(), "", h.ladders, h.aliases, h.models)
		_, issues, err := h.store.SaveGlobal(r.Context(), body, codexagents.ValidateOptions{
			EmbeddedEffortModels: catalog.EmbeddedEffortMap(),
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "save_codex_agents_failed", err.Error(), nil)
			return
		}
		if len(issues) > 0 {
			writeError(w, http.StatusBadRequest, "invalid_codex_agents_config", issues[0].Message, issues)
			return
		}
	}
	h.respondGlobal(w, r)
}

// ServeAccount 处理 GET/POST .../accounts/{provider}/{accountRef}/codex-agents。
func (h *Handler) ServeAccount(w http.ResponseWriter, r *http.Request) {
	if !h.admit(w, r) {
		return
	}
	provider := strings.ToLower(strings.TrimSpace(r.PathValue("provider")))
	accountRef := strings.TrimSpace(r.PathValue("accountRef"))
	if provider != "codex" || accountRef == "" {
		writeError(w, http.StatusBadRequest, "invalid_account_ref", "仅支持 Codex 账号", nil)
		return
	}
	identity, found, err := h.store.LookupAccount(r.Context(), accountRef)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "lookup_account_failed", err.Error(), nil)
		return
	}
	if !found || !strings.EqualFold(strings.TrimSpace(identity.ProviderID), "codex") {
		writeError(w, http.StatusNotFound, "account_not_found", "Codex 账号不存在", nil)
		return
	}
	if r.Method == http.MethodPost {
		var body codexagents.AccountConfig
		if !decodeJSONBody(w, r, &body) {
			return
		}
		catalog := buildModelCatalog(r.Context(), h.store.AIHomeDir(), accountRef, h.ladders, h.aliases, h.models)
		_, issues, saveErr := h.store.SaveAccount(r.Context(), accountRef, body, codexagents.ValidateOptions{
			AllowCustomOAuthModels: identity.AuthKind == "api_key",
			EmbeddedEffortModels:   catalog.EmbeddedEffortMap(),
		})
		if saveErr != nil {
			writeError(w, http.StatusInternalServerError, "save_codex_agents_failed", saveErr.Error(), nil)
			return
		}
		if len(issues) > 0 {
			writeError(w, http.StatusBadRequest, "invalid_codex_agents_config", issues[0].Message, issues)
			return
		}
	}
	h.respondAccount(w, r, identity)
}

func (h *Handler) respondGlobal(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cfg, err := h.store.Global(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "read_codex_agents_failed", err.Error(), nil)
		return
	}
	accounts, err := h.store.ListCodexAccounts(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "read_codex_accounts_failed", err.Error(), nil)
		return
	}
	overrides, err := h.store.ListAccountOverrides(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "read_codex_overrides_failed", err.Error(), nil)
		return
	}
	summaries := buildAccountSummaries(cfg, accounts, overrides)
	resAIH := codexagents.Resolve(cfg, nil, codexagents.DriveModeAIHServer, "")
	resOAuth := codexagents.Resolve(cfg, nil, codexagents.DriveModeOAuth, "")
	catalog := buildModelCatalog(ctx, h.store.AIHomeDir(), "", h.ladders, h.aliases, h.models)

	writeJSON(w, http.StatusOK, globalResponse{
		OK:               true,
		Config:           cfg,
		Resolution:       resolutionPair{AIHServer: resAIH, OAuth: resOAuth},
		Catalog:          catalog,
		Presets:          buildPresetsPayload(),
		Preview:          buildPreviewPair(h.store.AIHomeDir(), resAIH, resOAuth, catalog.EmbeddedEffortMap()),
		AccountSummaries: summaries,
	})
}

func (h *Handler) respondAccount(w http.ResponseWriter, r *http.Request, identity codexagents.AccountIdentity) {
	ctx := r.Context()
	globalCfg, err := h.store.Global(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "read_codex_agents_failed", err.Error(), nil)
		return
	}
	stored, found, err := h.store.Account(ctx, identity.AccountRef)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "read_codex_agents_failed", err.Error(), nil)
		return
	}
	accountCfg := codexagents.DefaultAccountConfig(globalCfg)
	if found && stored != nil {
		accountCfg = *stored
	}
	var overridePtr *codexagents.AccountConfig
	if found {
		overridePtr = &accountCfg
	}
	resAIH := codexagents.Resolve(globalCfg, overridePtr, codexagents.DriveModeAIHServer, identity.AccountRef)
	resOAuth := codexagents.Resolve(globalCfg, overridePtr, codexagents.DriveModeOAuth, identity.AccountRef)
	catalog := buildModelCatalog(ctx, h.store.AIHomeDir(), identity.AccountRef, h.ladders, h.aliases, h.models)

	writeJSON(w, http.StatusOK, accountResponse{
		OK:         true,
		AccountRef: identity.AccountRef,
		Account:    identity,
		Config:     accountCfg,
		Global:     globalCfg,
		Resolution: resolutionPair{AIHServer: resAIH, OAuth: resOAuth},
		Catalog:    catalog,
		Presets:    buildPresetsPayload(),
		Preview:    buildPreviewPair(h.store.AIHomeDir(), resAIH, resOAuth, catalog.EmbeddedEffortMap()),
	})
}

func buildPresetsPayload() presetsPayload {
	return presetsPayload{
		AIHServer: codexagents.RecommendedProfile(codexagents.DriveModeAIHServer),
		OAuth:     codexagents.RecommendedProfile(codexagents.DriveModeOAuth),
		HarnessDefault: codexagents.ProfilePair{
			AIHServer: codexagents.HarnessDefaultProfile(codexagents.DriveModeAIHServer),
			OAuth:     codexagents.HarnessDefaultProfile(codexagents.DriveModeOAuth),
		},
		Roles: codexagents.RoleCatalog(),
	}
}

func buildPreviewPair(aiHomeDir string, resAIH, resOAuth codexagents.Resolution, embedded map[string]string) previewPair {
	return previewPair{
		AIHServer: codexagents.RenderPreview(
			resAIH.Effective,
			codexagents.DriveModeAIHServer,
			codexagents.RoleDirectory(aiHomeDir, resAIH),
			embedded,
		),
		OAuth: codexagents.RenderPreview(
			resOAuth.Effective,
			codexagents.DriveModeOAuth,
			codexagents.RoleDirectory(aiHomeDir, resOAuth),
			embedded,
		),
	}
}

func buildAccountSummaries(
	globalCfg codexagents.GlobalConfig,
	accounts []codexagents.AccountIdentity,
	overrides map[string]codexagents.AccountConfig,
) []AccountSummary {
	out := make([]AccountSummary, 0, len(accounts))
	for _, acc := range accounts {
		var overridePtr *codexagents.AccountConfig
		mode := codexagents.OverrideInherit
		var updatedAt int64
		if existing, ok := overrides[acc.AccountRef]; ok {
			copyCfg := existing
			overridePtr = &copyCfg
			mode = copyCfg.Mode
			updatedAt = copyCfg.UpdatedAt
		}
		resAIH := codexagents.Resolve(globalCfg, overridePtr, codexagents.DriveModeAIHServer, acc.AccountRef)
		resOAuth := codexagents.Resolve(globalCfg, overridePtr, codexagents.DriveModeOAuth, acc.AccountRef)
		aihRoles := resAIH.EnabledRoles
		if aihRoles == nil {
			aihRoles = []codexagents.RoleID{}
		}
		oauthRoles := resOAuth.EnabledRoles
		if oauthRoles == nil {
			oauthRoles = []codexagents.RoleID{}
		}
		out = append(out, AccountSummary{
			AccountRef:   acc.AccountRef,
			DisplayName:  acc.DisplayName,
			Email:        acc.Email,
			AuthKind:     acc.AuthKind,
			Enabled:      acc.Enabled,
			OverrideMode: mode,
			EnabledCounts: map[codexagents.DriveMode]int{
				codexagents.DriveModeAIHServer: len(aihRoles),
				codexagents.DriveModeOAuth:     len(oauthRoles),
			},
			EnabledRoles: map[codexagents.DriveMode][]codexagents.RoleID{
				codexagents.DriveModeAIHServer: aihRoles,
				codexagents.DriveModeOAuth:     oauthRoles,
			},
			UpdatedAt: updatedAt,
		})
	}
	return out
}

func (h *Handler) admit(w http.ResponseWriter, r *http.Request) bool {
	if h == nil || h.authorizer == nil || h.store == nil {
		writeError(w, http.StatusServiceUnavailable, "codex_agents_unavailable", "Codex Agents 服务不可用", nil)
		return false
	}
	if !h.authorizer.Authorized(r) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, "unauthorized", "需要管理密钥", nil)
		return false
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodGet+", "+http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "仅支持 GET/POST", nil)
		return false
	}
	return true
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dest any) bool {
	limited := http.MaxBytesReader(w, r.Body, maxBodyBytes)
	raw, err := io.ReadAll(limited)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "读取请求体失败", nil)
		return false
	}
	if err := json.Unmarshal(raw, dest); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "请求 JSON 格式无效", nil)
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, code, message string, issues []codexagents.ValidationIssue) {
	payload := map[string]any{
		"ok":      false,
		"error":   code,
		"message": message,
	}
	if len(issues) > 0 {
		payload["validationErrors"] = issues
	}
	writeJSON(w, status, payload)
}
