package accountactivity

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/madou1217/ai_home/core/providers"
	agyegress "github.com/madou1217/ai_home/internal/adapters/agy/egress"
)

// AccountOperation is a declared, prevalidated request target. The plugin sends
// an operation ID, never a caller-selected URL, identity or authorization header.
type AccountOperation struct {
	ID       string `json:"id"`
	Method   string `json:"method"`
	URL      string `json:"url"`
	ReadOnly bool   `json:"readOnly"`
}

type AccountHTTPResult struct {
	Status int            `json:"status"`
	OK     bool           `json:"ok"`
	JSON   map[string]any `json:"json,omitempty"`
	Error  string         `json:"error,omitempty"`
}

type AccountRequester interface {
	Request(context.Context, ExecutionRequest, AccountOperation, json.RawMessage) (AccountHTTPResult, error)
}

// ProviderAccountAuth prepares provider-owned authentication. Business routes,
// response interpretation and operation definitions are not part of this port.
type ProviderAccountAuth func(context.Context, ExecutionRequest, AccountRecord) (map[string]string, error)

type AccountRequestBroker struct {
	home, hostHome   string
	resolver         *agyegress.Resolver
	auth             map[string]ProviderAccountAuth
	clientForAccount func(context.Context, string, string) (HTTPDoer, error)
}

type AccountRequestOptions struct {
	AIHomeDir            string
	HostHomeDir          string
	EgressResolver       *agyegress.Resolver
	HTTPClientForAccount func(context.Context, string, string) (HTTPDoer, error)
}

func NewAccountRequestBroker(home, hostHome string, resolver *agyegress.Resolver) *AccountRequestBroker {
	return NewAccountRequestBrokerWithOptions(AccountRequestOptions{AIHomeDir: home, HostHomeDir: hostHome, EgressResolver: resolver})
}

func NewAccountRequestBrokerWithOptions(options AccountRequestOptions) *AccountRequestBroker {
	home, hostHome, resolver := options.AIHomeDir, options.HostHomeDir, options.EgressResolver
	b := &AccountRequestBroker{clientForAccount: options.HTTPClientForAccount, home: home, hostHome: hostHome, resolver: resolver, auth: map[string]ProviderAccountAuth{}}
	for _, provider := range []string{"codebuddycn", "workbuddycn", "codebuddy", "workbuddy"} {
		b.auth[provider] = func(ctx context.Context, req ExecutionRequest, record AccountRecord) (map[string]string, error) {
			cred := ReadCodebuddySharedCredential(home, hostHome, req.Provider, req.AccountRef, record, time.Now().UnixMilli(), nil)
			if cred == nil || cred.AccessToken == "" {
				return nil, errors.New("account_auth_unavailable")
			}
			return buildCodebuddyAccountHeaders(cred, record), nil
		}
	}
	return b
}

func (b *AccountRequestBroker) Request(ctx context.Context, req ExecutionRequest, op AccountOperation, body json.RawMessage) (AccountHTTPResult, error) {
	if b == nil || b.auth[req.Provider] == nil {
		return AccountHTTPResult{}, errors.New("account_request_provider_unsupported")
	}
	record, found, err := LoadAccountRecord(ctx, b.home, req.Provider, req.AccountRef)
	if err != nil || !found {
		return AccountHTTPResult{}, errors.New("account_not_found")
	}
	headers, err := b.auth[req.Provider](ctx, req, record)
	if err != nil {
		return AccountHTTPResult{}, err
	}
	endpoint, parseErr := url.Parse(op.URL)
	if parseErr != nil || endpoint.Scheme != "https" || endpoint.User != nil || endpoint.Fragment != "" || endpoint.Host == "" {
		return AccountHTTPResult{}, errors.New("account_request_target_denied")
	}
	// Binding is checked again here, independent of plugin manifest validation.
	if !AccountRequestOriginAllowed(req.Provider, endpoint.Scheme+"://"+endpoint.Host) {
		return AccountHTTPResult{}, errors.New("account_request_target_denied")
	}
	if req.DryRun && !op.ReadOnly {
		return AccountHTTPResult{}, errors.New("account_request_probe_write_denied")
	}
	if len(body) > 16*1024 || (len(body) > 0 && !json.Valid(body)) {
		return AccountHTTPResult{}, errors.New("account_request_body_invalid")
	}
	if (op.Method == http.MethodGet || op.Method == http.MethodHead) && len(body) > 0 && string(body) != "null" {
		return AccountHTTPResult{}, errors.New("account_request_body_invalid")
	}
	if string(body) == "null" {
		body = nil
	}
	client, reason := ResolveClaimHTTPClient(ctx, b.home, b.resolver, b.clientForAccount, req.Provider, req.AccountRef, 15*time.Second)
	if reason != "" {
		return AccountHTTPResult{}, errors.New("account_egress_unavailable")
	}
	httpClient, ok := client.(*http.Client)
	if !ok {
		return AccountHTTPResult{}, errors.New("account_request_client_invalid")
	}
	safeClient := *httpClient
	safeClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	defer safeClient.CloseIdleConnections()
	response := FetchClaimJSON(ctx, &safeClient, op.Method, endpoint.String(), headers, body, 15*time.Second)
	result := AccountHTTPResult{Status: response.Status, OK: response.OK, JSON: response.JSON}
	if response.Error != "" {
		result.Error = "account_request_failed"
	}
	raw, err := json.Marshal(result)
	if err != nil || len(raw) > 32*1024 {
		return AccountHTTPResult{}, errors.New("account_response_too_large")
	}
	return result, nil
}

// AccountRequestOrigins returns the official origins a provider's account may be
// called at. CodeBuddy family providers use their identity/issuer domains, which
// cover both the desktop API host and the CN web products.
func AccountRequestOrigins(provider string) []string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "codebuddycn", "workbuddycn", "codebuddy", "workbuddy":
		return providers.CodeBuddyAccountOrigins(provider)
	default:
		return nil
	}
}

// AccountRequestOriginAllowed 判断 origin 是否在 Provider 的官方账号请求域内。
func AccountRequestOriginAllowed(provider, origin string) bool {
	trimmed := strings.TrimSuffix(strings.TrimSpace(origin), "/")
	for _, allowed := range AccountRequestOrigins(provider) {
		if allowed == trimmed {
			return true
		}
	}
	return false
}
