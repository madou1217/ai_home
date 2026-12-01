// Package webuiaccountfingerprintapi 下发各 OAuth Provider 的出站客户端指纹。
//
// 账号列表只需要一份全局策略（版本/TLS/头/会话命名），再叠加每个账号自己的
// 出口。版本来自进程内的 clientversion 解析器，不在前端写死。
package webuiaccountfingerprintapi

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/codex/accounttls"
)

const Path = "/v1/management/webui/account-fingerprints"

// Authorizer 校验管理密钥。
type Authorizer interface {
	Authorized(*http.Request) bool
}

type Dependencies struct {
	Authorizer    Authorizer
	CodexVersion  func() string
	ClaudeVersion func() string
}

type Handler struct {
	authorizer Authorizer
	codex      func() string
	claude     func() string
}

type providerView struct {
	Provider    string   `json:"provider"`
	Version     string   `json:"version"`
	Client      string   `json:"client"`
	TLS         string   `json:"tls"`
	TLSProfiles []string `json:"tlsProfiles,omitempty"`
	Headers     string   `json:"headers"`
	Session     string   `json:"session"`
	Hop         string   `json:"hop,omitempty"`
}

type responseView struct {
	OK        bool           `json:"ok"`
	Providers []providerView `json:"providers"`
}

func NewHandler(dependencies Dependencies) (*Handler, error) {
	if dependencies.Authorizer == nil {
		return nil, http.ErrNotSupported
	}
	return &Handler{
		authorizer: dependencies.Authorizer,
		codex:      dependencies.CodexVersion,
		claude:     dependencies.ClaudeVersion,
	}, nil
}

func (handler *Handler) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	if handler == nil || request.Method != http.MethodGet {
		writeJSON(response, http.StatusMethodNotAllowed, responseView{OK: false})
		return
	}
	if !handler.authorizer.Authorized(request) {
		writeJSON(response, http.StatusUnauthorized, responseView{OK: false})
		return
	}
	providers := make([]providerView, 0, 2)
	providers = append(providers, providerView{
		Provider:    "codex",
		Version:     current(handler.codex),
		Client:      codexClient(current(handler.codex)),
		TLS:         "go-tls/account-profile",
		TLSProfiles: accounttls.Names,
		Headers:     "official-codex-latest",
		Session:     "account-scoped",
		Hop:         "api-key-relay-only",
	})
	providers = append(providers, providerView{
		Provider: "claude",
		Version:  current(handler.claude),
		Client:   claudeClient(current(handler.claude)),
		TLS:      "go-stdlib-http2",
		Headers:  "official-claude-code",
		Session:  "client-session",
	})
	writeJSON(response, http.StatusOK, responseView{OK: true, Providers: providers})
}

func current(version func() string) string {
	if version == nil {
		return ""
	}
	return strings.TrimSpace(version())
}

func codexClient(version string) string {
	if version == "" {
		return ""
	}
	return "codex_cli_rs/" + version
}

func claudeClient(version string) string {
	if version == "" {
		return ""
	}
	return "claude-cli/" + version + " (external, sdk-cli)"
}

func writeJSON(response http.ResponseWriter, status int, payload any) {
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(payload)
}
