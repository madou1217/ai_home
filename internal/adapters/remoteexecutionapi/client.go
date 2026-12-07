// Package remoteexecutionapi is the outbound adapter for the read-only remote
// execution target management contract.
package remoteexecutionapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/remoteexecution"
)

const maxResponseBytes = 32 * 1024 * 1024

var (
	ErrInvalidConfig   = errors.New("remote execution API configuration is invalid")
	ErrInvalidResponse = errors.New("remote execution API response is invalid")
)

// HTTPClient is the minimal transport port used by the adapter.
type HTTPClient interface {
	Do(*http.Request) (*http.Response, error)
}

// Config contains only the remote endpoint and its management credential.
// The credential is intentionally not included in String or Error values.
type Config struct {
	BaseURL       string
	ManagementKey string
}

// Client reads remote target candidates and resolved preflight reports.
type Client struct {
	httpClient    HTTPClient
	baseURL       string
	managementKey string
}

// RemoteError is a bounded, machine-readable remote failure.
type RemoteError struct {
	StatusCode int
	Code       string
	Message    string
	Field      string
}

func (err RemoteError) Error() string {
	code := strings.TrimSpace(err.Code)
	if code == "" {
		code = "remote_target_request_failed"
	}
	message := strings.TrimSpace(err.Message)
	if message == "" {
		message = "remote target request failed"
	}
	if err.StatusCode > 0 {
		return fmt.Sprintf("remote target API returned %d %s: %s", err.StatusCode, code, message)
	}
	return fmt.Sprintf("%s: %s", code, message)
}

// TargetSelector is re-exported for callers that only need the adapter.
type TargetSelector = remoteexecution.TargetSelector

// ListOptions configures server-side filtering and pagination on ListWithOptions.
type ListOptions struct {
	Search            string
	Limit             *int
	Offset            int
	ReadyOnly         bool
	IncludeCandidates *bool
	IncludeInventory  *bool
}

// ListResponse is the stable list response shared by CLI and completion.
type ListResponse struct {
	OK              bool                              `json:"ok"`
	ServerID        string                            `json:"serverId"`
	Inventory       InventorySummary                  `json:"inventory"`
	Candidates      []remoteexecution.TargetCandidate `json:"candidates"`
	TotalCandidates int                               `json:"totalCandidates"`
	Limit           int                               `json:"limit"`
	Offset          int                               `json:"offset"`
	Truncated       bool                              `json:"truncated"`
	Warnings        []string                          `json:"warnings,omitempty"`
}

// InventorySummary keeps an empty candidate list diagnosable without exposing
// credentials or raw account records.
type InventorySummary struct {
	WorkspaceCount int                             `json:"workspaceCount"`
	RunnerCount    int                             `json:"runnerCount"`
	AccountCount   int                             `json:"accountCount"`
	ModelCount     int                             `json:"modelCount"`
	Workspaces     []remoteexecution.WorkspaceFact `json:"workspaces"`
	Runners        []remoteexecution.RunnerFact    `json:"runners"`
	Accounts       []remoteexecution.AccountFact   `json:"accounts"`
	Models         []remoteexecution.ModelFact     `json:"models"`
}

// ResolutionResponse is the stable resolve/preflight response.
type ResolutionResponse struct {
	OK         bool                       `json:"ok"`
	Resolution remoteexecution.Resolution `json:"resolution"`
}

// ErrorResponse is used when the server cannot resolve a target.
type ErrorResponse struct {
	OK      bool   `json:"ok"`
	Error   string `json:"error"`
	Message string `json:"message,omitempty"`
	Field   string `json:"field,omitempty"`
}

// New creates a client with a validated HTTP(S) endpoint and non-empty key.
func New(httpClient HTTPClient, config Config) (*Client, error) {
	return NewWithHTTPClient(httpClient, config)
}

// NewWithHTTPClient creates a client backed by an explicit HTTPClient (such as a
// Fabric-routed transport) while enforcing TLS/loopback endpoint validation and
// no-redirect isolation.
func NewWithHTTPClient(httpClient HTTPClient, config Config) (*Client, error) {
	if err := network.ValidateEndpoint(config.BaseURL); err != nil {
		return nil, err
	}
	baseURL, err := normalizeBaseURL(config.BaseURL)
	key := strings.TrimSpace(config.ManagementKey)
	if httpClient == nil || err != nil || key == "" || strings.ContainsAny(key, "\r\n\x00") {
		return nil, ErrInvalidConfig
	}
	if standard, ok := httpClient.(*http.Client); ok {
		if standard == nil {
			return nil, ErrInvalidConfig
		}
		isolated := *standard
		isolated.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		httpClient = &isolated
	}
	return &Client{httpClient: httpClient, baseURL: baseURL, managementKey: key}, nil
}

// List returns safe target candidates. It never attempts local discovery.
func (client *Client) List(ctx context.Context, selector TargetSelector) (ListResponse, error) {
	return client.ListWithOptions(ctx, selector, ListOptions{})
}

// ListWithOptions returns paginated/filtered target candidates using server-side query options.
// Against older servers that reject pagination query parameters with 400 invalid_query,
// it transparently falls back to an unpaginated fetch and applies local slicing.
func (client *Client) ListWithOptions(ctx context.Context, selector TargetSelector, options ListOptions) (ListResponse, error) {
	var response ListResponse
	err := client.getJSON(ctx, "/v1/management/webui/remote-targets", selector, &options, &response)
	if !hasListOptions(options) || !isLegacyUnknownQueryParamError(err) {
		return response, err
	}
	// Servers with pagination but without search default to their first page.
	// Fetch the complete filtered directory before applying a local search.
	unlimited := 0
	err = client.getJSON(ctx, "/v1/management/webui/remote-targets", selector, &ListOptions{Limit: &unlimited}, &response)
	if isLegacyUnknownQueryParamError(err) {
		err = client.getJSON(ctx, "/v1/management/webui/remote-targets", selector, nil, &response)
	}
	if err != nil {
		return ListResponse{}, err
	}
	if response.Truncated {
		return ListResponse{}, ErrInvalidResponse
	}
	return applyClientSideListOptions(response, options), nil
}

func hasListOptions(options ListOptions) bool {
	return options.Search != "" || options.Limit != nil || options.Offset > 0 || options.ReadyOnly || options.IncludeCandidates != nil || options.IncludeInventory != nil
}

func isLegacyUnknownQueryParamError(err error) bool {
	var remoteErr RemoteError
	if !errors.As(err, &remoteErr) {
		return false
	}
	return remoteErr.StatusCode == http.StatusBadRequest &&
		strings.EqualFold(strings.TrimSpace(remoteErr.Code), "invalid_query") &&
		strings.Contains(strings.ToLower(remoteErr.Message), "unknown query parameter")
}

func applyClientSideListOptions(resp ListResponse, options ListOptions) ListResponse {
	if options.IncludeInventory != nil && !*options.IncludeInventory {
		resp.Inventory.Workspaces = []remoteexecution.WorkspaceFact{}
		resp.Inventory.Runners = []remoteexecution.RunnerFact{}
		resp.Inventory.Accounts = []remoteexecution.AccountFact{}
		resp.Inventory.Models = []remoteexecution.ModelFact{}
	}
	if options.IncludeCandidates != nil && !*options.IncludeCandidates {
		resp.Candidates = []remoteexecution.TargetCandidate{}
		resp.TotalCandidates = 0
		resp.Limit = 0
		resp.Offset = options.Offset
		resp.Truncated = false
		return resp
	}
	candidates := resp.Candidates
	search := strings.Fields(strings.ToLower(options.Search))
	if options.ReadyOnly || len(search) > 0 {
		filtered := make([]remoteexecution.TargetCandidate, 0, len(candidates))
		for _, c := range candidates {
			if (!options.ReadyOnly || c.Preflight.Ready) && c.MatchesSearch(search) {
				filtered = append(filtered, c)
			}
		}
		candidates = filtered
	}
	total := len(candidates)
	resp.TotalCandidates = total
	offset := options.Offset
	if offset < 0 {
		offset = 0
	}
	sliced := candidates[min(offset, total):]
	limit := 0
	if options.Limit != nil && *options.Limit > 0 {
		limit = *options.Limit
		if len(sliced) > limit {
			sliced = sliced[:limit]
		}
	}
	resp.Candidates = sliced
	resp.Offset = offset
	resp.Limit = limit
	resp.Truncated = offset+len(sliced) < total
	return resp
}

// Resolve resolves one explicit or unambiguous target.
func (client *Client) Resolve(ctx context.Context, selector TargetSelector) (ResolutionResponse, error) {
	var response ResolutionResponse
	err := client.getJSON(ctx, "/v1/management/webui/remote-targets/resolve", selector, nil, &response)
	return response, err
}

// Preflight returns the same resolved target plus its observable stage report.
func (client *Client) Preflight(ctx context.Context, selector TargetSelector) (ResolutionResponse, error) {
	var response ResolutionResponse
	err := client.getJSON(ctx, "/v1/management/webui/remote-targets/preflight", selector, nil, &response)
	if err == nil {
		response.Resolution.Preflight.RequireLiveChecks(response.Resolution.Target.Transport)
	}
	return response, err
}

func (client *Client) getJSON(ctx context.Context, path string, selector TargetSelector, listOptions *ListOptions, destination any) error {
	if client == nil || client.httpClient == nil || strings.TrimSpace(client.baseURL) == "" || strings.TrimSpace(client.managementKey) == "" {
		return ErrInvalidConfig
	}
	if ctx == nil {
		return ErrInvalidResponse
	}
	requestURL, err := client.requestURL(path, selector, listOptions)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return fmt.Errorf("create remote target request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+client.managementKey)
	response, err := client.httpClient.Do(request)
	if err != nil {
		return fmt.Errorf("execute remote target request: %w", err)
	}
	if response == nil || response.Body == nil {
		return ErrInvalidResponse
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("read remote target response: %w", err)
	}
	if len(body) > maxResponseBytes {
		return ErrInvalidResponse
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return decodeRemoteError(response.StatusCode, body)
	}
	if err := json.Unmarshal(body, destination); err != nil {
		return errors.Join(ErrInvalidResponse, err)
	}
	return nil
}

func (client *Client) requestURL(path string, selector TargetSelector, listOptions *ListOptions) (string, error) {
	parsed, err := url.Parse(client.baseURL + path)
	if err != nil {
		return "", fmt.Errorf("build remote target URL: %w", err)
	}
	query := parsed.Query()
	setQuery(query, "serverProfileId", selector.ServerProfileID)
	setQuery(query, "serverId", selector.ServerID)
	setQuery(query, "workspaceId", selector.WorkspaceID)
	setQuery(query, "workspaceBinding", selector.WorkspaceBinding)
	setQuery(query, "connectionId", selector.ConnectionID)
	setQuery(query, "harness", selector.Harness)
	setQuery(query, "provider", selector.Provider)
	setQuery(query, "accountRef", selector.AccountRef)
	setQuery(query, "model", selector.Model)
	if listOptions != nil {
		setQuery(query, "search", listOptions.Search)
		if listOptions.Limit != nil {
			query.Set("limit", strconv.Itoa(*listOptions.Limit))
		}
		if listOptions.Offset > 0 {
			query.Set("offset", strconv.Itoa(listOptions.Offset))
		}
		if listOptions.ReadyOnly {
			query.Set("readyOnly", "1")
		}
		if listOptions.IncludeCandidates != nil {
			query.Set("includeCandidates", strconv.FormatBool(*listOptions.IncludeCandidates))
		}
		if listOptions.IncludeInventory != nil {
			query.Set("includeInventory", strconv.FormatBool(*listOptions.IncludeInventory))
		}
	}
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

func setQuery(query url.Values, key, value string) {
	if value = strings.TrimSpace(value); value != "" {
		query.Set(key, value)
	}
}

func decodeRemoteError(statusCode int, body []byte) error {
	var envelope struct {
		OK      bool            `json:"ok"`
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
		Field   string          `json:"field"`
	}
	if json.Unmarshal(body, &envelope) != nil {
		return RemoteError{StatusCode: statusCode, Code: "remote_target_request_failed", Message: "remote target server returned an invalid error response"}
	}
	code := ""
	message := boundedText(envelope.Message, 1024)
	field := boundedText(envelope.Field, 128)
	var flatCode string
	if json.Unmarshal(envelope.Error, &flatCode) == nil {
		code = boundedText(flatCode, 128)
	} else {
		var nested struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		if json.Unmarshal(envelope.Error, &nested) == nil {
			code = boundedText(nested.Code, 128)
			if message == "" {
				message = boundedText(nested.Message, 1024)
			}
		}
	}
	if code == "" {
		code = "remote_target_request_failed"
	}
	if message == "" {
		message = "remote target server returned an error"
	}
	return RemoteError{StatusCode: statusCode, Code: code, Message: message, Field: field}
}

func normalizeBaseURL(value string) (string, error) {
	value = strings.TrimRight(strings.TrimSpace(value), "/")
	if value == "" || strings.ContainsAny(value, "\r\n\x00") {
		return "", ErrInvalidConfig
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", ErrInvalidConfig
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return strings.TrimRight(parsed.String(), "/"), nil
}

func boundedText(value string, max int) string {
	value = strings.TrimSpace(value)
	if len(value) > max {
		return value[:max]
	}
	return value
}
