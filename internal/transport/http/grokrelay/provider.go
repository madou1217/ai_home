// Package grokrelay 实现 Grok (xAI) 的 OpenAI Chat Completions 原生透传通道。
//
// 与 clinerelay 同属「多数派零覆盖」：上游就是标准 OpenAI 兼容端点
// （POST https://api.x.ai/v1/chat/completions + Bearer <key>），没有任何硬约束。
// 与 cline 的唯一差别是端点与凭据取法（grok 支持 API Key 与 OAuth 两种登录态）。
//
// 上游契约（与 Node 侧 lib/account/provider-api-base-url.js 同源）：
//
//	POST https://api.x.ai/v1/chat/completions
//	  Authorization: Bearer <XAI_API_KEY 或 OAuth access token>
//	  Content-Type: application/json
//
// 账号级 XAI_BASE_URL 可覆盖（自建/企业代理）。
package grokrelay

import (
	"encoding/json"
	"sort"
	"strings"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/transport/http/relaycore"
)

// ProviderID 是本通道服务的 Provider。
const ProviderID = "grok"

// DefaultBaseURL 是 xAI 的官方 API 端点（事实由 Provider 合同声明）。
const DefaultBaseURL = providers.GrokAPIBaseURL

// OAuthBaseURL 是 Grok OAuth 登录态使用的 CLI 代理端点。
//
// 模型目录与账单探针同源：OAuth access token 走 cli-chat-proxy.grok.com，
// 并带 `x-xai-token-auth: xai-grok-cli` 识别 CLI 客户端形态；api.x.ai 只接受 API Key。
const OAuthBaseURL = "https://cli-chat-proxy.grok.com/v1"

// ChatCompletionsPath 是上游的 chat completions 路径（标准 OpenAI 形态）。
const ChatCompletionsPath = "/chat/completions"

// Provider 是 grok 在 relaycore 上的实现 —— **零覆盖**。
//
// 它只提供端点与凭据取法；改写、请求头、错误分类全部沿用 BaseProvider 默认行为。
type Provider struct {
	relaycore.BaseProvider
}

var _ relaycore.Provider = Provider{}

// NewProvider 构造 grok 透传 Provider。
//
// accountBaseURL 为空时用 DefaultBaseURL（对应 Node 的账号级 XAI_BASE_URL 覆盖）。
func NewProvider(accountBaseURL string) Provider {
	base := strings.TrimRight(strings.TrimSpace(accountBaseURL), "/")
	if base == "" {
		base = DefaultBaseURL
	}
	return Provider{
		BaseProvider: relaycore.NewBaseProvider(ProviderID, base+ChatCompletionsPath),
	}
}

// AccessTokenFromCredential 从 grok 凭据里取鉴权令牌。
//
// grok 有两种登录态，取法不同：
//   - API Key 账号：凭据载荷里的 api_key / apiKey；
//   - OAuth 账号：原生凭据载荷里的 access_token（xAI 的 OAuth 令牌）。
//
// 两种都取不到就是确定性不适配，交还 Canonical（不猜字段）。
func AccessTokenFromCredential(credential accountapp.Credential) (string, error) {
	native, ok := credential.(*accountcore.NativeCredential)
	if !ok || native == nil {
		return "", relaycore.ErrUnsupportedCredential
	}
	token, found := accessTokenFromPayload(native.Payload())
	if !found {
		return "", relaycore.ErrUnsupportedCredential
	}
	return token, nil
}

// Resolve 必须返回外层 Provider 本身：BaseProvider.Resolve 返回内嵌值，
// 会丢失本通道的 AccessToken 覆盖（见 relaycore 基类注释与同形态的 cline）。
func (provider Provider) Resolve(input relaycore.ResolveInput) (relaycore.Provider, bool) {
	if strings.EqualFold(strings.TrimSpace(input.ProviderID), ProviderID) {
		return provider, true
	}
	return nil, false
}

// AccessToken 实现 relaycore.Provider。
func (provider Provider) AccessToken(credential accountapp.Credential) (string, error) {
	return AccessTokenFromCredential(credential)
}

// accessTokenFromPayload 从 grok 原生凭据载荷里取 access token（纯函数，便于独立测试）。
//
// 兼容三种形态：扁平 API Key（{api_key}）、顶层 OAuth profile 映射
// （{<issuer>::<uuid>: {key, ...}}）以及 auth/credentials 包裹的 OAuth 文档。
func accessTokenFromPayload(payload []byte) (string, bool) {
	token, _, found := credentialTokenAndShape(payload)
	return token, found
}

// credentialTokenAndShape 返回凭据里的访问令牌与是否为 OAuth 登录态。
//
// 形态判定顺序与 accessTokenFromPayload 保持一致：
//   - 顶层 api_key / apiKey 是 API Key 账号，走 api.x.ai；
//   - 顶层 access_token / accessToken 与 auth/credentials 容器是 OAuth 登录态，
//     走 cli-chat-proxy.grok.com。
func credentialTokenAndShape(payload []byte) (string, bool, bool) {
	fields, ok := relaycore.DecodeRawObject(payload)
	if !ok {
		return "", false, false
	}
	// 形态一：扁平 API Key。
	for _, key := range []string{"api_key", "apiKey"} {
		if token, ok := relaycore.RawString(fields[key]); ok && strings.TrimSpace(token) != "" {
			return strings.TrimSpace(token), false, true
		}
	}
	// 顶层 access token（部分 OAuth 快照会把它扁平保存）。
	for _, key := range []string{"access_token", "accessToken"} {
		if token, ok := relaycore.RawString(fields[key]); ok && strings.TrimSpace(token) != "" {
			return strings.TrimSpace(token), true, true
		}
	}
	// 形态二：OAuth 原生文档。
	//
	// grok CLI 的 auth.json 顶层直接是 profile 映射 `<issuer>::<uuid>`:
	// `{key, refresh_token, email, ...}`；也可能包在 `auth` / `credentials` 下。
	// 键名不是固定字面量，因此要**遍历**而不是按名取。
	if token, found := scanAuthRecords(fields); found {
		return token, true, true
	}
	for _, wrapper := range []string{"auth", "credentials"} {
		if record, ok := relaycore.DecodeRawObject(fields[wrapper]); ok {
			if token, found := scanAuthRecords(record); found {
				return token, true, true
			}
		}
	}
	return "", false, false
}

// scanAuthRecords 在一层记录里找鉴权令牌。
//
// 两种形状都要认：直接带字段的记录（`{access_token}`），以及 `{<name>: {key}}`
// 这种嵌套（grok 的 `auth.<issuer>::<uuid>.key`）。
func scanAuthRecords(record map[string]json.RawMessage) (string, bool) {
	// 直接字段优先（含 grok 的 `key`）。
	for _, key := range []string{"access_token", "accessToken", "api_key", "apiKey", "key"} {
		if token, ok := relaycore.RawString(record[key]); ok && strings.TrimSpace(token) != "" {
			return strings.TrimSpace(token), true
		}
	}
	// 再下探一层：auth 下可能还有 default，或每个键各是一条记录。
	if inner, ok := relaycore.DecodeRawObject(record["default"]); ok {
		for _, key := range []string{"access_token", "accessToken", "api_key", "apiKey", "key"} {
			if token, ok := relaycore.RawString(inner[key]); ok && strings.TrimSpace(token) != "" {
				return strings.TrimSpace(token), true
			}
		}
	}
	keys := make([]string, 0, len(record))
	for name := range record {
		if name == "default" {
			continue
		}
		keys = append(keys, name)
	}
	sort.Strings(keys)
	for _, name := range keys {
		nested, ok := relaycore.DecodeRawObject(record[name])
		if !ok {
			continue
		}
		for _, key := range []string{"key", "access_token", "accessToken"} {
			if token, ok := relaycore.RawString(nested[key]); ok && strings.TrimSpace(token) != "" {
				return strings.TrimSpace(token), true
			}
		}
	}
	return "", false
}

// ModelDiscoveryEndpoint 按凭据形态返回 grok 模型清单 URL。
//
//   - API Key：GET https://api.x.ai/v1/models（只认 API Key）；
//   - OAuth：  GET https://cli-chat-proxy.grok.com/v1/models（Grok CLI 身份头另行提供）。
//
// 两种登录态各有自己的上游端点；凭据形态无法识别时返回 ErrUnsupportedCredential。
func ModelDiscoveryEndpoint(credential accountapp.Credential) (string, error) {
	if credential == nil || credential.ProviderID() != ProviderID {
		return "", relaycore.ErrUnsupportedCredential
	}
	payload := credentialPayload(credential)
	if len(payload) == 0 {
		return "", relaycore.ErrUnsupportedCredential
	}
	_, oauth, found := credentialTokenAndShape(payload)
	if !found {
		return "", relaycore.ErrUnsupportedCredential
	}
	if oauth {
		return OAuthBaseURL + "/models", nil
	}
	return DefaultBaseURL + "/models", nil
}

// ModelDiscoveryHeaders 返回凭据形态要求的模型发现额外请求头。
//
// OAuth 登录态必须带 Grok CLI 身份头，缺了会被当成网页会话；API Key 无额外头。
func ModelDiscoveryHeaders(credential accountapp.Credential) map[string]string {
	if credential == nil || credential.ProviderID() != ProviderID {
		return nil
	}
	_, oauth, found := credentialTokenAndShape(credentialPayload(credential))
	if !found || !oauth {
		return nil
	}
	return map[string]string{"x-xai-token-auth": "xai-grok-cli"}
}

// credentialPayload 取凭据文档原始字节（非原生凭据返回 nil）。
func credentialPayload(credential accountapp.Credential) []byte {
	native, ok := credential.(interface{ Payload() []byte })
	if !ok || native == nil {
		return nil
	}
	return native.Payload()
}
