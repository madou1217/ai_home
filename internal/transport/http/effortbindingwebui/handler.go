// Package effortbindingwebui 提供 effort bindings 的可视化连线 CRUD 与模拟预览管理接口。
//
//	GET    /v1/management/webui/effort-bindings
//	POST   /v1/management/webui/effort-bindings
//	PUT    /v1/management/webui/effort-bindings/{id}
//	DELETE /v1/management/webui/effort-bindings/{id}
//	POST   /v1/management/webui/effort-bindings/{id}/toggle
//	POST   /v1/management/webui/effort-bindings/{id}/enabled
//	POST   /v1/management/webui/effort-bindings/replace
//	GET    /v1/management/webui/effort-bindings/meta
//	POST   /v1/management/webui/effort-bindings/preview
package effortbindingwebui

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/madou1217/ai_home/application/effortbinding"
	"github.com/madou1217/ai_home/core/inference"
)

// Path 是管理面前缀；浏览器侧 /v0/webui/effort-bindings 由 webuipublicalias 映射到同一 handler。
const Path = "/v1/management/webui/effort-bindings"

const maxBodyBytes = 256 * 1024

var ErrInvalidDependencies = errors.New("effort bindings 管理接口依赖无效")

type Authorizer interface {
	Authorized(request *http.Request) bool
}

// Service 是写用例窄端口（由 application/effortbinding.Service 实现）。
type Service interface {
	List() []effortbinding.Rule
	Generation() int64
	Create(ctx context.Context, input effortbinding.RuleInput) (effortbinding.Rule, int64, error)
	Update(ctx context.Context, id string, input effortbinding.UpdateInput) (effortbinding.Rule, int64, error)
	SetEnabled(ctx context.Context, id string, enabled bool) (effortbinding.Rule, int64, error)
	Delete(ctx context.Context, id string) (int64, error)
	ReplaceSource(ctx context.Context, source inference.ReasoningEffort, inputs []effortbinding.RuleInput) ([]effortbinding.Rule, int64, error)
}

// AccountOption 是目标账号下拉候选的低敏展示信息。
type AccountOption struct {
	AccountRef   string `json:"accountRef"`
	Provider     string `json:"provider"`
	CLIAccountID string `json:"cliAccountId,omitempty"`
	Label        string `json:"label"`
	Email        string `json:"email,omitempty"`
	Enabled      bool   `json:"enabled"`
}

// CatalogMeta 提供连线右侧目标候选（账号、Provider、模型）。
type CatalogMeta struct {
	Providers         []string
	TargetsByProvider map[string][]string
	Accounts          []AccountOption
}

// Dependencies 汇总管理接口依赖；重目录/阶梯查询全部通过注入函数隔离。
type Dependencies struct {
	Authorizer Authorizer
	Service    Service
	// CatalogMeta 返回当前可选目标账号、Provider 与可路由模型。
	CatalogMeta func(ctx context.Context) (CatalogMeta, error)
	// LookupEfforts 查询 (账号, Provider, 模型) 的有效推理档位阶梯与已知标记。
	LookupEfforts func(accountRef string, providerID string, modelID string) ([]string, bool)
	// AdmissionAllowed 查询账号级 Relay Effort 准入名单（与运行时门禁同源）。
	AdmissionAllowed func(accountRef string, modelID string, effort string) bool
}

type Handler struct {
	authorizer       Authorizer
	service          Service
	catalogMeta      func(ctx context.Context) (CatalogMeta, error)
	lookupEfforts    func(accountRef string, providerID string, modelID string) ([]string, bool)
	admissionAllowed func(accountRef string, modelID string, effort string) bool
}

func NewHandler(dependencies Dependencies) (*Handler, error) {
	if dependencies.Authorizer == nil || dependencies.Service == nil {
		return nil, ErrInvalidDependencies
	}
	return &Handler{
		authorizer:       dependencies.Authorizer,
		service:          dependencies.Service,
		catalogMeta:      dependencies.CatalogMeta,
		lookupEfforts:    dependencies.LookupEfforts,
		admissionAllowed: dependencies.AdmissionAllowed,
	}, nil
}

type rulePayload struct {
	ID             *string `json:"id"`
	Source         *string `json:"source"`
	TargetEffort   *string `json:"targetEffort"`
	Target         *string `json:"target"`
	TargetProvider *string `json:"targetProvider"`
	Provider       *string `json:"provider"`
	AccountRef     *string `json:"accountRef"`
	Account        *string `json:"account"`
	Priority       *int32  `json:"priority"`
	Enabled        *bool   `json:"enabled"`
	Note           *string `json:"note"`
}

func (payload rulePayload) resolvedTargetEffort() string {
	if payload.TargetEffort != nil {
		return strings.TrimSpace(*payload.TargetEffort)
	}
	return valueOr(payload.Target, "")
}

func (payload rulePayload) resolvedTargetProvider() string {
	if payload.TargetProvider != nil {
		return strings.TrimSpace(*payload.TargetProvider)
	}
	return valueOr(payload.Provider, effortbinding.TargetProviderAuto)
}

func (payload rulePayload) resolvedAccountRef() string {
	if payload.AccountRef != nil {
		return strings.TrimSpace(*payload.AccountRef)
	}
	return valueOr(payload.Account, "")
}

func (payload rulePayload) createInputWithDefaultSource(defaultSource string) (effortbinding.RuleInput, error) {
	source := strings.TrimSpace(defaultSource)
	if payload.Source != nil && strings.TrimSpace(*payload.Source) != "" {
		source = strings.TrimSpace(*payload.Source)
	}
	target := payload.resolvedTargetEffort()
	if source == "" || target == "" {
		return effortbinding.RuleInput{}, errors.New("source 与 targetEffort 必填")
	}
	enabled := true
	if payload.Enabled != nil {
		enabled = *payload.Enabled
	}
	return effortbinding.RuleInput{
		Source:         source,
		TargetEffort:   target,
		TargetProvider: payload.resolvedTargetProvider(),
		AccountRef:     payload.resolvedAccountRef(),
		Priority:       int32Or(payload.Priority, 0),
		Enabled:        &enabled,
		Note:           valueOr(payload.Note, ""),
	}, nil
}

func (payload rulePayload) createInput() (effortbinding.RuleInput, error) {
	return payload.createInputWithDefaultSource("")
}

func (payload rulePayload) updateInput() effortbinding.UpdateInput {
	out := effortbinding.UpdateInput{
		Source:   payload.Source,
		Priority: payload.Priority,
		Enabled:  payload.Enabled,
		Note:     payload.Note,
	}
	if payload.TargetEffort != nil || payload.Target != nil {
		t := payload.resolvedTargetEffort()
		out.TargetEffort = &t
	}
	if payload.TargetProvider != nil || payload.Provider != nil {
		p := payload.resolvedTargetProvider()
		out.TargetProvider = &p
	}
	if payload.AccountRef != nil || payload.Account != nil {
		a := payload.resolvedAccountRef()
		out.AccountRef = &a
	}
	return out
}

type replacePayload struct {
	Source string        `json:"source"`
	Rules  []rulePayload `json:"rules"`
}

func (handler *Handler) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	if handler == nil || handler.authorizer == nil || handler.service == nil {
		writeError(response, http.StatusServiceUnavailable, "effort_bindings_unavailable", "effort 绑定服务不可用")
		return
	}
	if !handler.authorizer.Authorized(request) {
		response.Header().Set("WWW-Authenticate", "Bearer")
		writeError(response, http.StatusUnauthorized, "unauthorized", "需要管理密钥")
		return
	}
	if request.URL == nil {
		writeError(response, http.StatusBadRequest, "invalid_request", "请求路径无效")
		return
	}
	rest := strings.Trim(strings.TrimPrefix(request.URL.Path, Path), "/")
	parts := []string{}
	if rest != "" {
		parts = strings.Split(rest, "/")
	}
	switch {
	case len(parts) == 0 && request.Method == http.MethodGet:
		handler.list(response)
	case len(parts) == 0 && request.Method == http.MethodPost:
		handler.create(response, request)
	case len(parts) == 1 && parts[0] == "replace" && request.Method == http.MethodPost:
		handler.replaceSource(response, request)
	case len(parts) == 1 && parts[0] == "meta" && request.Method == http.MethodGet:
		handler.meta(response, request)
	case len(parts) == 1 && parts[0] == "preview" && request.Method == http.MethodPost:
		handler.preview(response, request)
	case len(parts) == 1 && request.Method == http.MethodPut:
		handler.update(response, request, parts[0])
	case len(parts) == 1 && request.Method == http.MethodDelete:
		handler.remove(response, request, parts[0])
	case len(parts) == 2 && parts[1] == "toggle" && request.Method == http.MethodPost:
		handler.toggle(response, request, parts[0])
	case len(parts) == 2 && parts[1] == "enabled" && request.Method == http.MethodPost:
		handler.setEnabled(response, request, parts[0])
	default:
		response.Header().Set("Allow", "GET, POST, PUT, DELETE")
		writeError(response, http.StatusMethodNotAllowed, "method_not_allowed", "不支持的 effort 绑定操作")
	}
}

func (handler *Handler) list(response http.ResponseWriter) {
	writeJSON(response, http.StatusOK, map[string]any{
		"ok":         true,
		"rules":      nonNilRules(handler.service.List()),
		"generation": handler.service.Generation(),
		"efforts":    canonicalEffortStrings(),
	})
}

func (handler *Handler) create(response http.ResponseWriter, request *http.Request) {
	var payload rulePayload
	if !decodeBody(response, request, &payload) {
		return
	}
	input, err := payload.createInput()
	if err != nil {
		writeServiceError(response, err)
		return
	}
	record, generation, err := handler.service.Create(request.Context(), input)
	if err != nil {
		writeServiceError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"ok": true, "rule": record, "generation": generation})
}

func (handler *Handler) update(response http.ResponseWriter, request *http.Request, id string) {
	var payload rulePayload
	if !decodeBody(response, request, &payload) {
		return
	}
	record, generation, err := handler.service.Update(request.Context(), id, payload.updateInput())
	if err != nil {
		writeServiceError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"ok": true, "rule": record, "generation": generation})
}

func (handler *Handler) remove(response http.ResponseWriter, request *http.Request, id string) {
	generation, err := handler.service.Delete(request.Context(), id)
	if err != nil {
		writeServiceError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"ok": true, "generation": generation})
}

func (handler *Handler) toggle(response http.ResponseWriter, request *http.Request, id string) {
	for _, rule := range handler.service.List() {
		if rule.ID == id {
			record, generation, err := handler.service.SetEnabled(request.Context(), id, !rule.Enabled)
			if err != nil {
				writeServiceError(response, err)
				return
			}
			writeJSON(response, http.StatusOK, map[string]any{"ok": true, "rule": record, "generation": generation})
			return
		}
	}
	writeServiceError(response, effortbinding.ErrRuleNotFound)
}

func (handler *Handler) setEnabled(response http.ResponseWriter, request *http.Request, id string) {
	var payload struct {
		Enabled *bool `json:"enabled"`
	}
	if !decodeBody(response, request, &payload) {
		return
	}
	if payload.Enabled == nil {
		writeError(response, http.StatusBadRequest, "invalid_rule", "缺少 enabled")
		return
	}
	record, generation, err := handler.service.SetEnabled(request.Context(), id, *payload.Enabled)
	if err != nil {
		writeServiceError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"ok": true, "rule": record, "generation": generation})
}

func (handler *Handler) replaceSource(response http.ResponseWriter, request *http.Request) {
	var payload replacePayload
	if !decodeBody(response, request, &payload) {
		return
	}
	source := inference.ReasoningEffort(strings.ToLower(strings.TrimSpace(payload.Source)))
	if !source.IsValid() {
		writeServiceError(response, effortbinding.ErrInvalidSource)
		return
	}
	inputs := make([]effortbinding.RuleInput, 0, len(payload.Rules))
	for _, item := range payload.Rules {
		input, err := item.createInputWithDefaultSource(string(source))
		if err != nil {
			writeServiceError(response, err)
			return
		}
		inputs = append(inputs, input)
	}
	saved, generation, err := handler.service.ReplaceSource(request.Context(), source, inputs)
	if err != nil {
		writeServiceError(response, err)
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{
		"ok":          true,
		"rules":       nonNilRules(handler.service.List()),
		"sourceRules": saved,
		"generation":  generation,
	})
}

func canonicalEffortStrings() []string {
	order := inference.CanonicalEffortOrder()
	out := make([]string, 0, len(order))
	for _, effort := range order {
		out = append(out, string(effort))
	}
	return out
}

func nonNilRules(rules []effortbinding.Rule) []effortbinding.Rule {
	if rules == nil {
		return []effortbinding.Rule{}
	}
	return rules
}

func valueOr(value *string, fallback string) string {
	if value == nil {
		return fallback
	}
	return *value
}

func int32Or(value *int32, fallback int32) int32 {
	if value == nil {
		return fallback
	}
	return *value
}

func decodeBody(response http.ResponseWriter, request *http.Request, target any) bool {
	if request.Body == nil {
		writeError(response, http.StatusBadRequest, "invalid_json", "请求体不能为空")
		return false
	}
	defer request.Body.Close()
	if err := json.NewDecoder(io.LimitReader(request.Body, maxBodyBytes)).Decode(target); err != nil {
		writeError(response, http.StatusBadRequest, "invalid_json", "请求 JSON 格式无效")
		return false
	}
	return true
}

func writeError(response http.ResponseWriter, status int, code, message string) {
	writeJSON(response, status, map[string]any{
		"ok":      false,
		"error":   code,
		"code":    code,
		"message": message,
	})
}

func writeServiceError(response http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, effortbinding.ErrRuleNotFound):
		writeError(response, http.StatusNotFound, "rule_not_found", err.Error())
	case errors.Is(err, effortbinding.ErrInvalidSource):
		writeError(response, http.StatusBadRequest, "invalid_source", err.Error())
	case errors.Is(err, effortbinding.ErrInvalidTargetEffort):
		writeError(response, http.StatusBadRequest, "invalid_target_effort", err.Error())
	case errors.Is(err, effortbinding.ErrInvalidTargetProvider):
		writeError(response, http.StatusBadRequest, "invalid_target_provider", err.Error())
	case errors.Is(err, effortbinding.ErrInvalidAccountRef):
		writeError(response, http.StatusBadRequest, "invalid_account_ref", err.Error())
	case errors.Is(err, effortbinding.ErrInvalidSpec):
		writeError(response, http.StatusBadRequest, "invalid_spec", err.Error())
	case errors.Is(err, effortbinding.ErrDuplicateRule):
		writeError(response, http.StatusBadRequest, "duplicate_rule", err.Error())
	case errors.Is(err, effortbinding.ErrConflictingRule):
		writeError(response, http.StatusBadRequest, "conflicting_rule", err.Error())
	case errors.Is(err, effortbinding.ErrTooManyRules):
		writeError(response, http.StatusBadRequest, "too_many_rules", err.Error())
	default:
		writeError(response, http.StatusBadRequest, "invalid_rule", err.Error())
	}
}

func writeJSON(response http.ResponseWriter, status int, payload any) {
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.Header().Set("Cache-Control", "no-store")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(payload)
}
