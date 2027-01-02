// Package opencoderelay implements OpenCode's official OpenAI-compatible API
// relay. It accepts native API keys and OpenCode Console OAuth accounts; the
// latter are served through the v2 inference endpoint with the official CLI's
// auto fingerprint (client version, TLS ClientHello, x-opencode-* headers and
// free-tier request shape).
package opencoderelay

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/adapters/opencode/clientidentity"
	"github.com/madou1217/ai_home/internal/transport/http/relaycore"
)

const (
	ProviderID          = "opencode"
	GoBaseURL           = accountcore.OpenCodeGoHTTPBaseURL
	ZenBaseURL          = accountcore.OpenCodeZenHTTPBaseURL
	InferenceBaseURL    = "https://opencode.ai/inference/openai/v1"
	ChatCompletionsPath = "/chat/completions"
)

// Options carries composition-root facts for one opencode relay provider.
type Options struct {
	// Version overrides the auto-detected official CLI version (tests/snapshots).
	Version string
	// TokenResolver may return a fresher access token for an OAuth credential
	// from the official CLI's shared credential DB (same upstream account only).
	TokenResolver func(credential accountapp.Credential) (string, bool)
}

// Provider is the account/model-aware OpenCode relay variant.
type Provider struct {
	relaycore.BaseProvider
	modelPrefix   string
	oauth         bool
	free          bool
	accountRef    string
	version       string
	tokenResolver func(credential accountapp.Credential) (string, bool)
}

var _ relaycore.Provider = Provider{}

// NewProvider creates the default OpenCode Go endpoint variant.
func NewProvider() Provider {
	return Provider{BaseProvider: relaycore.NewBaseProvider(ProviderID, GoBaseURL+ChatCompletionsPath)}
}

// NewProviderWithOptions creates a provider with auto-fingerprint options.
func NewProviderWithOptions(options Options) Provider {
	provider := NewProvider()
	provider.version = strings.TrimSpace(options.Version)
	provider.tokenResolver = options.TokenResolver
	return provider
}

func (provider Provider) Resolve(input relaycore.ResolveInput) (relaycore.Provider, bool) {
	if !strings.EqualFold(strings.TrimSpace(input.ProviderID), ProviderID) {
		return nil, false
	}
	resolved := provider
	model := strings.ToLower(strings.TrimSpace(input.ModelID.String()))
	resolved.free = isFreeModel(model)
	if native, ok := input.Credential.(*accountcore.NativeCredential); ok {
		resolved.oauth = opencodeOAuthProfile(native).present
	}
	resolved.accountRef = strings.TrimSpace(input.AccountRef)
	if strings.HasPrefix(model, "opencode/") || strings.HasPrefix(model, "zen/") {
		resolved.modelPrefix = "opencode/"
		endpoint := ZenBaseURL + ChatCompletionsPath
		if resolved.oauth {
			// 登录态走 v2 inference 端点；免费层与 OAuth 账号的官方 CLI
			// 都使用该入口，旧 /zen/v1 路径只作为兼容代理。
			endpoint = InferenceBaseURL + ChatCompletionsPath
		}
		resolved.BaseProvider = relaycore.NewBaseProvider(ProviderID, endpoint)
	} else {
		resolved.modelPrefix = "opencode-go/"
		endpoint := GoBaseURL + ChatCompletionsPath
		if resolved.oauth {
			endpoint = InferenceBaseURL + ChatCompletionsPath
		}
		resolved.BaseProvider = relaycore.NewBaseProvider(ProviderID, endpoint)
	}
	if resolved.version == "" {
		resolved.version = clientidentity.Detect()
	}
	return resolved, true
}

func (provider Provider) AccessToken(credential accountapp.Credential) (string, error) {
	native, ok := credential.(*accountcore.NativeCredential)
	if !ok || native == nil {
		return "", relaycore.ErrUnsupportedCredential
	}
	if key, supported := accountcore.OpenCodeHTTPAPIKey(native, provider.modelPrefix == "opencode/"); supported {
		return key, nil
	}
	if provider.oauth || provider.modelPrefix == "opencode/" {
		profile := opencodeOAuthProfile(native)
		if profile.present {
			if provider.tokenResolver != nil {
				if token, found := provider.tokenResolver(credential); found && strings.TrimSpace(token) != "" {
					return strings.TrimSpace(token), nil
				}
			}
			if strings.TrimSpace(profile.access) != "" {
				return strings.TrimSpace(profile.access), nil
			}
		}
	}
	return "", relaycore.ErrUnsupportedCredential
}

// RewriteRequest removes the provider namespace before sending to OpenCode and
// applies the free-tier request fingerprint shape for -free models.
func (provider Provider) RewriteRequest(body []byte) (relaycore.RewriteResult, error) {
	fields, ok := relaycore.DecodeRawObject(body)
	if !ok {
		return relaycore.RewriteResult{}, relaycore.ErrInvalidRequestBody
	}
	model, ok := relaycore.RawString(fields["model"])
	if !ok || strings.TrimSpace(model) == "" {
		return relaycore.RewriteResult{}, relaycore.ErrInvalidRequestBody
	}
	rewrittenModel := stripModelPrefix(model)
	modelJSON, err := json.Marshal(rewrittenModel)
	if err != nil {
		return relaycore.RewriteResult{}, err
	}
	fields["model"] = modelJSON
	if provider.free || isFreeModel(strings.ToLower(strings.TrimSpace(rewrittenModel))) {
		if err := applyFreeTierBodyFingerprint(fields, provider.accountRef); err != nil {
			return relaycore.RewriteResult{}, err
		}
	}
	rewritten, err := json.Marshal(fields)
	if err != nil {
		return relaycore.RewriteResult{}, err
	}
	return relaycore.RewriteResult{Body: rewritten}, nil
}

// DecorateUpstream adds the official OpenCode CLI identity headers.
func (provider Provider) DecorateUpstream(request *http.Request, accessToken string) {
	provider.BaseProvider.DecorateUpstream(request, accessToken)
	decorateOpenCodeHeaders(request, provider.accountRef, provider.version, time.Now())
}

func stripModelPrefix(model string) string {
	value := strings.TrimSpace(model)
	lower := strings.ToLower(value)
	for _, prefix := range []string{"opencode-go/", "opencode/", "zen/", "go/"} {
		if strings.HasPrefix(lower, prefix) {
			return value[len(prefix):]
		}
	}
	return value
}

func isFreeModel(model string) bool {
	normalized := strings.ToLower(strings.TrimSpace(model))
	normalized = stripModelPrefix(normalized)
	return strings.HasSuffix(normalized, "-free")
}

type oauthProfile struct {
	present   bool
	access    string
	refresh   string
	accountID string
	orgID     string
	server    string
	expires   int64
}

func opencodeOAuthProfile(native *accountcore.NativeCredential) oauthProfile {
	if native == nil || native.ProviderID() != ProviderID {
		return oauthProfile{}
	}
	var document struct {
		Auth map[string]json.RawMessage `json:"auth"`
	}
	if json.Unmarshal(native.Payload(), &document) != nil || document.Auth == nil {
		return oauthProfile{}
	}
	raw, ok := document.Auth["opencode"]
	if !ok {
		return oauthProfile{}
	}
	var record struct {
		Type     string `json:"type"`
		Access   string `json:"access"`
		Refresh  string `json:"refresh"`
		Expires  int64  `json:"expires"`
		Metadata struct {
			AccountID string `json:"accountID"`
			OrgID     string `json:"orgID"`
			Server    string `json:"server"`
		} `json:"metadata"`
	}
	if json.Unmarshal(raw, &record) != nil || !strings.EqualFold(strings.TrimSpace(record.Type), "oauth") {
		return oauthProfile{}
	}
	return oauthProfile{
		present:   true,
		access:    strings.TrimSpace(record.Access),
		refresh:   strings.TrimSpace(record.Refresh),
		accountID: strings.TrimSpace(record.Metadata.AccountID),
		orgID:     strings.TrimSpace(record.Metadata.OrgID),
		server:    strings.TrimSpace(record.Metadata.Server),
		expires:   record.Expires,
	}
}

// SupportsCredential is shared by model discovery and keeps the API-key-only
// contract (OAuth tokens return a reduced model catalog and must not be used
// for discovery).
func SupportsCredential(credential accountapp.Credential) bool {
	native, ok := credential.(*accountcore.NativeCredential)
	if !ok {
		return false
	}
	_, supported := accountcore.OpenCodeHTTPAPIKey(native, false)
	return supported
}

// SupportsRelayCredential reports whether the relay can forward this credential:
// native API keys or OpenCode Console OAuth login.
func SupportsRelayCredential(credential accountapp.Credential) bool {
	if SupportsCredential(credential) {
		return true
	}
	native, ok := credential.(*accountcore.NativeCredential)
	if !ok || native == nil {
		return false
	}
	profile := opencodeOAuthProfile(native)
	return profile.present && (profile.access != "" || profile.refresh != "")
}

// AccessTokenFromCredential exposes the same conservative extraction used by
// discovery.
func AccessTokenFromCredential(credential accountapp.Credential) (string, error) {
	return NewProvider().AccessToken(credential)
}
