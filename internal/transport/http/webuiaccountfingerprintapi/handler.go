// Package webuiaccountfingerprintapi 下发各 Provider 的出站客户端指纹。
//
// 账号列表只需要一份全局策略（版本/TLS/头/会话命名），再叠加每个账号自己的
// 出口。策略由组合根注入（见 aihserver.newAccountFingerprintPolicies）：handler
// 不认识具体厂商，也不自己探测版本，避免 WebUI 成为第二份厂商事实来源。
package webuiaccountfingerprintapi

import (
	"encoding/json"
	"net/http"
)

const Path = "/v1/management/webui/account-fingerprints"

// Authorizer 校验管理密钥。
type Authorizer interface {
	Authorized(*http.Request) bool
}

// ProviderPolicy 是一个 Provider 的出站客户端指纹策略（展示用）。
//
// 字段是给人看的画像，不是发送请求的源数据：真正的 UA/TLS/头仍由各适配器在
// 请求路径上决定，这里只描述它们，供账号列表比对「同一账号换了出口/版本」。
type ProviderPolicy struct {
	Provider    string   `json:"provider"`
	Version     string   `json:"version"`
	Client      string   `json:"client"`
	TLS         string   `json:"tls"`
	TLSProfiles []string `json:"tlsProfiles,omitempty"`
	Headers     string   `json:"headers"`
	Session     string   `json:"session"`
	Hop         string   `json:"hop,omitempty"`
}

// Dependencies 是 handler 的装配输入。
type Dependencies struct {
	Authorizer Authorizer
	// Policies 返回全部 Provider 的指纹策略；nil 时接口返回空列表而不是失败。
	Policies func() []ProviderPolicy
}

type Handler struct {
	authorizer Authorizer
	policies   func() []ProviderPolicy
}

type responseView struct {
	OK        bool             `json:"ok"`
	Providers []ProviderPolicy `json:"providers"`
}

func NewHandler(dependencies Dependencies) (*Handler, error) {
	if dependencies.Authorizer == nil {
		return nil, http.ErrNotSupported
	}
	return &Handler{
		authorizer: dependencies.Authorizer,
		policies:   dependencies.Policies,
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
	providers := []ProviderPolicy{}
	if handler.policies != nil {
		providers = handler.policies()
	}
	writeJSON(response, http.StatusOK, responseView{OK: true, Providers: providers})
}

func writeJSON(response http.ResponseWriter, status int, payload any) {
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.WriteHeader(status)
	_ = json.NewEncoder(response).Encode(payload)
}
