package webuiremotetargetsapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/internal/remoteexecution"
)

const (
	Path        = "/v1/management/webui/remote-targets"
	ResolvePath = Path + "/resolve"
	DoctorPath  = Path + "/preflight"

	defaultListCandidateLimit = 200
)

var ErrInvalidDependencies = errors.New("remote target handler dependencies are invalid")

type Authorizer interface {
	Authorized(*http.Request) bool
}

type Dependencies struct {
	Authorizer Authorizer
	Source     FactsReader
}

type FactsReader interface {
	Read(context.Context) (remoteexecution.Facts, error)
}

// LivePreflightProber performs real bounded liveness checks for /preflight.
type LivePreflightProber interface {
	ProbePreflight(context.Context, remoteexecution.ExecutionTarget) []remoteexecution.PreflightStage
}

type Handler struct {
	authorizer Authorizer
	source     FactsReader
	resolver   remoteexecution.Resolver
}

func NewHandler(dependencies Dependencies) (*Handler, error) {
	if dependencies.Authorizer == nil || dependencies.Source == nil {
		return nil, ErrInvalidDependencies
	}
	return &Handler{
		authorizer: dependencies.Authorizer,
		source:     dependencies.Source,
		resolver:   remoteexecution.Resolver{},
	}, nil
}

type listResponse struct {
	OK              bool                              `json:"ok"`
	ServerID        string                            `json:"serverId"`
	Inventory       inventorySummary                  `json:"inventory"`
	Candidates      []remoteexecution.TargetCandidate `json:"candidates"`
	TotalCandidates int                               `json:"totalCandidates"`
	Limit           int                               `json:"limit"`
	Offset          int                               `json:"offset"`
	Truncated       bool                              `json:"truncated"`
	Warnings        []string                          `json:"warnings,omitempty"`
}

type inventorySummary struct {
	WorkspaceCount int                             `json:"workspaceCount"`
	RunnerCount    int                             `json:"runnerCount"`
	AccountCount   int                             `json:"accountCount"`
	ModelCount     int                             `json:"modelCount"`
	Workspaces     []remoteexecution.WorkspaceFact `json:"workspaces"`
	Runners        []remoteexecution.RunnerFact    `json:"runners"`
	Accounts       []remoteexecution.AccountFact   `json:"accounts"`
	Models         []remoteexecution.ModelFact     `json:"models"`
}

type resolveResponse struct {
	OK         bool                       `json:"ok"`
	Resolution remoteexecution.Resolution `json:"resolution"`
}

type errorResponse struct {
	OK      bool   `json:"ok"`
	Error   string `json:"error"`
	Message string `json:"message,omitempty"`
	Field   string `json:"field,omitempty"`
}

func (handler *Handler) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	if handler == nil || handler.authorizer == nil || handler.source == nil {
		writeError(response, http.StatusServiceUnavailable, "remote_targets_unavailable", "remote target service is unavailable")
		return
	}
	if !handler.authorizer.Authorized(request) {
		response.Header().Set("WWW-Authenticate", "Bearer")
		writeError(response, http.StatusUnauthorized, "unauthorized", "需要管理密钥")
		return
	}
	if request.Method != http.MethodGet {
		response.Header().Set("Allow", http.MethodGet)
		writeError(response, http.StatusMethodNotAllowed, "method_not_allowed", "仅支持 GET")
		return
	}
	isList := request.URL.Path == Path
	selector, listOpts, err := parseQuery(request.URL.Query(), isList)
	if err != nil {
		writeError(response, http.StatusBadRequest, "invalid_query", err.Error())
		return
	}
	facts, err := handler.source.Read(request.Context())
	if err != nil {
		writeError(response, http.StatusServiceUnavailable, "remote_targets_read_failed", "读取远程执行目标事实失败")
		return
	}

	switch request.URL.Path {
	case Path:
		handler.serveList(response, facts, selector, listOpts)
	case ResolvePath:
		resolution, resolveErr := handler.resolver.Resolve(facts, selector)
		if resolveErr != nil {
			writeResolutionError(response, resolveErr)
			return
		}
		writeJSON(response, http.StatusOK, resolveResponse{OK: true, Resolution: resolution})
	case DoctorPath:
		resolution, resolveErr := handler.resolver.Resolve(facts, selector)
		if resolveErr != nil {
			writeResolutionError(response, resolveErr)
			return
		}
		if prober, ok := handler.source.(LivePreflightProber); ok {
			for _, check := range prober.ProbePreflight(request.Context(), resolution.Target) {
				resolution.Preflight.AppendLiveCheck(check)
			}
		}
		resolution.Preflight.RequireLiveChecks(resolution.Target.Transport)
		writeJSON(response, http.StatusOK, resolveResponse{OK: true, Resolution: resolution})
	default:
		writeError(response, http.StatusNotFound, "not_found", "remote target route not found")
	}
}

type listQueryOptions struct {
	search            string
	limit             int
	limitSet          bool
	offset            int
	readyOnly         bool
	includeCandidates bool
	includeInventory  bool
}

func (handler *Handler) serveList(response http.ResponseWriter, facts remoteexecution.Facts, selector remoteexecution.TargetSelector, opts listQueryOptions) {
	inventory := inventorySummary{
		WorkspaceCount: len(facts.Workspaces),
		RunnerCount:    len(facts.Runners),
		AccountCount:   len(facts.Accounts),
		ModelCount:     len(facts.Models),
		Workspaces:     []remoteexecution.WorkspaceFact{},
		Runners:        []remoteexecution.RunnerFact{},
		Accounts:       []remoteexecution.AccountFact{},
		Models:         []remoteexecution.ModelFact{},
	}
	if opts.includeInventory {
		if facts.Workspaces != nil {
			inventory.Workspaces = facts.Workspaces
		}
		if facts.Runners != nil {
			inventory.Runners = facts.Runners
		}
		if facts.Accounts != nil {
			inventory.Accounts = facts.Accounts
		}
		if facts.Models != nil {
			inventory.Models = facts.Models
		}
	}

	page := remoteexecution.CandidatePage{
		Candidates: []remoteexecution.TargetCandidate{},
		Offset:     opts.offset,
	}
	if opts.includeCandidates {
		limit := defaultListCandidateLimit
		if opts.limitSet {
			limit = opts.limit
		}
		page = handler.resolver.CandidatesPage(facts, remoteexecution.CandidateOptions{
			Selector:  selector,
			Search:    opts.search,
			ReadyOnly: opts.readyOnly,
			Limit:     limit,
			Offset:    opts.offset,
		})
	}
	writeJSON(response, http.StatusOK, listResponse{
		OK:              true,
		ServerID:        facts.ServerID,
		Inventory:       inventory,
		Candidates:      page.Candidates,
		TotalCandidates: page.Total,
		Limit:           page.Limit,
		Offset:          page.Offset,
		Truncated:       page.Truncated,
	})
}

func parseQuery(values url.Values, allowListParams bool) (remoteexecution.TargetSelector, listQueryOptions, error) {
	allowed := map[string]bool{
		"serverProfileId": true, "serverId": true, "workspaceId": true, "workspaceBinding": true, "connectionId": true,
		"harness": true, "provider": true, "accountRef": true, "model": true,
	}
	if allowListParams {
		allowed["search"] = true
		allowed["limit"] = true
		allowed["offset"] = true
		allowed["readyOnly"] = true
		allowed["includeCandidates"] = true
		allowed["includeInventory"] = true
	}
	for key := range values {
		if !allowed[key] {
			return remoteexecution.TargetSelector{}, listQueryOptions{}, errors.New("unknown query parameter: " + key)
		}
		if len(values[key]) != 1 {
			return remoteexecution.TargetSelector{}, listQueryOptions{}, errors.New("query parameter must appear once: " + key)
		}
	}
	opts := listQueryOptions{
		includeCandidates: true,
		includeInventory:  true,
	}
	if allowListParams {
		opts.search = strings.TrimSpace(values.Get("search"))
		if raw := strings.TrimSpace(values.Get("limit")); raw != "" {
			parsed, err := strconv.Atoi(raw)
			if err != nil || parsed < 0 {
				return remoteexecution.TargetSelector{}, listQueryOptions{}, errors.New("invalid limit query parameter")
			}
			opts.limit = parsed
			opts.limitSet = true
		}
		if raw := strings.TrimSpace(values.Get("offset")); raw != "" {
			parsed, err := strconv.Atoi(raw)
			if err != nil || parsed < 0 {
				return remoteexecution.TargetSelector{}, listQueryOptions{}, errors.New("invalid offset query parameter")
			}
			opts.offset = parsed
		}
		if raw := strings.TrimSpace(values.Get("readyOnly")); raw != "" {
			parsed, err := parseBoolQuery(raw)
			if err != nil {
				return remoteexecution.TargetSelector{}, listQueryOptions{}, errors.New("invalid readyOnly query parameter")
			}
			opts.readyOnly = parsed
		}
		if raw := strings.TrimSpace(values.Get("includeCandidates")); raw != "" {
			parsed, err := parseBoolQuery(raw)
			if err != nil {
				return remoteexecution.TargetSelector{}, listQueryOptions{}, errors.New("invalid includeCandidates query parameter")
			}
			opts.includeCandidates = parsed
		}
		if raw := strings.TrimSpace(values.Get("includeInventory")); raw != "" {
			parsed, err := parseBoolQuery(raw)
			if err != nil {
				return remoteexecution.TargetSelector{}, listQueryOptions{}, errors.New("invalid includeInventory query parameter")
			}
			opts.includeInventory = parsed
		}
	}
	selector := remoteexecution.NormalizeSelector(remoteexecution.TargetSelector{
		ServerProfileID:  values.Get("serverProfileId"),
		ServerID:         values.Get("serverId"),
		WorkspaceID:      values.Get("workspaceId"),
		WorkspaceBinding: values.Get("workspaceBinding"),
		ConnectionID:     values.Get("connectionId"),
		Harness:          values.Get("harness"),
		Provider:         values.Get("provider"),
		AccountRef:       values.Get("accountRef"),
		Model:            values.Get("model"),
	})
	return selector, opts, nil
}

func parseBoolQuery(raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes":
		return true, nil
	case "0", "false", "no":
		return false, nil
	default:
		return false, errors.New("invalid boolean")
	}
}

func writeResolutionError(response http.ResponseWriter, err error) {
	var resolutionErr *remoteexecution.ResolutionError
	if errors.As(err, &resolutionErr) {
		status := http.StatusUnprocessableEntity
		if resolutionErr.Code == "server_identity_unavailable" || resolutionErr.Code == "invalid_workspace_fact" {
			status = http.StatusServiceUnavailable
		}
		writeErrorWithField(response, status, resolutionErr.Code, resolutionErr.Detail, resolutionErr.Field)
		return
	}
	writeError(response, http.StatusServiceUnavailable, "remote_target_resolution_failed", "远程执行目标解析失败")
}

func writeJSON(response http.ResponseWriter, status int, payload any) {
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.Header().Set("Cache-Control", "no-store")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(payload)
}

func writeError(response http.ResponseWriter, status int, code, message string) {
	writeErrorWithField(response, status, code, message, "")
}

func writeErrorWithField(response http.ResponseWriter, status int, code, message, field string) {
	writeJSON(response, status, errorResponse{OK: false, Error: code, Message: message, Field: field})
}
