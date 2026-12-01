// Package responseswebsocket 连接 Codex Responses WebSocket 上游。
//
// 该适配器只负责凭据投影、官方握手头、端点安全和压缩协商，不处理客户端
// Upgrade、账号选择或业务终态。
package responseswebsocket

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/coder/websocket"
	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/application/codexcontext"
	codexauth "github.com/madou1217/ai_home/core/accounts/codex"
	"github.com/madou1217/ai_home/internal/adapters/clientversion"
	"github.com/madou1217/ai_home/internal/adapters/codex/accountscope"
	"github.com/madou1217/ai_home/internal/adapters/codex/codexidentity"
)

const (
	// BetaHeaderValue 来自当前官方 Codex Responses WS v2 握手合同。
	BetaHeaderValue = "responses_websockets=2026-02-06"
	// HopHeader 记录本请求已被几台 aih 网关转发过（防 A→B→A 无限环）。
	HopHeader = "X-AIH-Codex-Responses-WebSocket-Hop"
	// MaxRelayHops 是允许经过的网关跳数上限。一跳中转（本机网关 → 远程 server
	// 网关）是正常拓扑：历史上这里把「头存在」直接当成自环并 508，于是把远程 server
	// 当上游时 WebSocket 永远打不通，WebUI 会话表现为
	// `stream disconnected before completion`。与 HTTP 侧同口径
	// （internal/adapters/codex/responses/native.go 的 MaxNativeRelayHops）以及
	// lib/server/codex-relay-hop.js 的 MAX_CODEX_RELAY_HOPS 保持一致。
	MaxRelayHops  = 1
	responsesPath = "responses"
)

// RelayHop 解析请求已走过的网关跳数；缺失/非法一律按 0（未中转）。
func RelayHop(header http.Header) int {
	raw := strings.TrimSpace(header.Get(HopHeader))
	if raw == "" {
		return 0
	}
	hop, err := strconv.Atoi(raw)
	if err != nil || hop < 0 {
		return 0
	}
	return hop
}

var (
	// ErrInvalidDependencies 表示 Dialer 缺少拒绝重定向的 HTTP Client。
	ErrInvalidDependencies = errors.New("Codex Responses WebSocket Dialer 依赖无效")
	// ErrUnsupportedCredential 表示凭据不是 Codex OAuth 或 API Key。
	ErrUnsupportedCredential = errors.New("Codex Responses WebSocket 凭据不受支持")
	// ErrInvalidEndpoint 表示账号端点不能形成安全 WebSocket URL。
	ErrInvalidEndpoint = errors.New("Codex Responses WebSocket 上游端点无效")
	// ErrSelfLoop 表示自定义端点会重新进入当前 Gateway。
	ErrSelfLoop = errors.New("Codex Responses WebSocket 检测到代理自循环")
)

// Connection 是代理帧所需的最小 WebSocket 连接端口。
type Connection interface {
	Read(ctx context.Context) (websocket.MessageType, []byte, error)
	Write(ctx context.Context, messageType websocket.MessageType, payload []byte) error
	SetReadLimit(limit int64)
	Close(code websocket.StatusCode, reason string) error
	CloseNow() error
}

// Dialer 使用独立 HTTP Client 建立上游 WebSocket，连接期不设置总请求超时。
//
// journal 由同一进程的所有上游连接共享：账号池换号或重连后，客户端带着上一次
// 响应的 previous_response_id 续接时，仍能展开成完整上下文再转发。
type Dialer struct {
	client   *http.Client
	versions clientversion.Source
	journal  *responseJournal
}

// NewDialer 创建默认失败关闭的 Codex Responses WebSocket Dialer。
func NewDialer(client *http.Client) (*Dialer, error) {
	return NewDialerWithClientVersion(client, clientversion.Static(""))
}

// NewDialerWithClientVersion 创建兜底身份按版本来源自报的 Dialer。
func NewDialerWithClientVersion(client *http.Client, versions clientversion.Source) (*Dialer, error) {
	if client == nil || versions == nil {
		return nil, ErrInvalidDependencies
	}
	return &Dialer{client: client, versions: versions, journal: newResponseJournal()}, nil
}

// SetResponseContextStore 注入可选的持久层：进程重启后仍能按 response ID
// 展开续接，并保留响应→账号归属。
func (dialer *Dialer) SetResponseContextStore(store codexcontext.Store) {
	if dialer == nil || dialer.journal == nil {
		return
	}
	dialer.journal.mu.Lock()
	dialer.journal.store = store
	dialer.journal.mu.Unlock()
}

// SupportsCredential 声明当前 WS 适配器可承载的 Codex 凭据集合。
func (dialer *Dialer) SupportsCredential(
	credential accountapp.Credential,
) bool {
	if dialer == nil || dialer.client == nil || credential == nil {
		return false
	}
	_, _, err := projectCredential(credential)
	return err == nil
}

// Connect 使用数据库凭据和客户端低敏会话头建立上游连接。
func (dialer *Dialer) Connect(
	ctx context.Context,
	credential accountapp.Credential,
	clientHeader http.Header,
	localAuthority string,
) (Connection, *http.Response, error) {
	if dialer == nil || dialer.client == nil || ctx == nil {
		return nil, nil, ErrInvalidDependencies
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	endpoint, authHeader, err := projectCredential(credential)
	if err != nil {
		return nil, nil, err
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Host == "" {
		return nil, nil, ErrInvalidEndpoint
	}
	if localAuthority != "" && strings.EqualFold(
		parsed.Host,
		localAuthority,
	) {
		return nil, nil, ErrSelfLoop
	}
	_, relay := credential.(*codexauth.APIKeyAuth)
	namespace := accountscope.From(ctx)
	header := projectHandshakeHeaders(clientHeader, dialer.versions.Current(), relay, namespace)
	for name, values := range authHeader {
		header[name] = append([]string(nil), values...)
	}
	options := &websocket.DialOptions{
		HTTPClient:      dialer.client,
		HTTPHeader:      header,
		CompressionMode: websocket.CompressionContextTakeover,
	}
	connection, response, err := websocket.Dial(ctx, endpoint, options)
	// 仅握手路由缺失时尝试同源别名一次；复用原 ctx 的剩余预算和账号认证。
	// Host 缓存的首帧尚未发往上游；401/403/超时和业务错误不重试。
	if err != nil && response != nil &&
		response.StatusCode == http.StatusNotFound && ctx.Err() == nil {
		parsed.Path += "/ws"
		connection, response, err = websocket.Dial(ctx, parsed.String(), options)
	}
	if err != nil {
		return nil, response, err
	}
	// 所有账号池连接都经过这一层：官方 OAuth 账号同样按账号隔离持久化，
	// 换号后续接不能依赖上游存储。API-key 与 OAuth 的展开语义完全一致。
	return &statelessConnection{Connection: connection, journal: dialer.journal}, response, nil
}

// projectCredential 返回不含查询参数的 WS 端点和只存在于内存中的认证头。
func projectCredential(
	credential accountapp.Credential,
) (string, http.Header, error) {
	header := make(http.Header)
	switch auth := credential.(type) {
	case *codexauth.OAuthAuth:
		if auth == nil || auth.AccessToken() == "" {
			return "", nil, ErrUnsupportedCredential
		}
		header.Set("Authorization", "Bearer "+auth.AccessToken())
		if accountID := auth.UpstreamAccountID(); accountID != "" {
			header.Set("ChatGPT-Account-ID", accountID)
		}
		if auth.IsFedRAMP() {
			header.Set("X-OpenAI-Fedramp", "true")
		}
		// OAuth 账号没有账号级上游：端点由进程级兜底推导（https→wss 并追加
		// 一次 responses），缺省时回落到官方 chatgpt.com 前缀。
		endpoint, err := websocketEndpoint(codexauth.EffectiveDefaultOAuthBaseURL())
		if err != nil {
			return "", nil, err
		}
		return endpoint, header, nil
	case *codexauth.APIKeyAuth:
		if auth == nil || auth.APIKey() == "" || auth.BaseURL() == "" {
			return "", nil, ErrUnsupportedCredential
		}
		endpoint, err := websocketEndpoint(auth.BaseURL())
		if err != nil {
			return "", nil, err
		}
		header.Set("Authorization", "Bearer "+auth.APIKey())
		return endpoint, header, nil
	default:
		return "", nil, ErrUnsupportedCredential
	}
}

// websocketEndpoint 在账号级 Base URL 后追加一次 responses 并转换协议。
func websocketEndpoint(baseURL string) (string, error) {
	parsed, err := url.Parse(baseURL)
	if err != nil ||
		parsed.Host == "" ||
		parsed.RawQuery != "" ||
		parsed.Fragment != "" {
		return "", ErrInvalidEndpoint
	}
	switch parsed.Scheme {
	case "https":
		parsed.Scheme = "wss"
	case "http":
		parsed.Scheme = "ws"
	default:
		return "", ErrInvalidEndpoint
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/") + "/" + responsesPath
	parsed.RawPath = ""
	return parsed.String(), nil
}

// projectHandshakeHeaders 只转发官方 Codex 客户端会发送的低敏关联头；认证由
// Server 覆盖。版本/UA/Originator 统一用网关的最新版本，不再跟随入站客户端，
// 避免同一账号池出现多套可读指纹。
//
// relay 为 true 时才写 hop 头（另一台 aih 的环检测）；官方 OAuth 上游不带。
func projectHandshakeHeaders(source http.Header, fallbackVersion string, relay bool, namespace string) http.Header {
	destination := make(http.Header)
	destination.Set("OpenAI-Beta", BetaHeaderValue)
	for _, name := range []string{
		"x-client-request-id", "session-id", "thread-id",
		"x-codex-routing-hint", "traceparent", "tracestate",
		"x-codex-turn-metadata", "x-codex-beta-features", "x-codex-window-id",
		"x-openai-internal-codex-responses-lite",
	} {
		values := source.Values(name)
		if len(values) != 1 || values[0] == "" {
			continue
		}
		value := values[0]
		switch name {
		case "x-client-request-id", "session-id", "thread-id":
			if namespace != "" {
				value = accountscope.NamespacedUUID(value, namespace)
			}
		}
		destination.Set(name, value)
	}
	// 版本只能来自真实观测；拿不到就不下发身份头，绝不自报写死的版本。
	if version := strings.TrimSpace(fallbackVersion); version != "" {
		destination.Set("Originator", codexidentity.Originator)
		destination.Set("User-Agent", codexidentity.UserAgent(version))
		destination.Set("Version", version)
	}
	if relay {
		// 递增而不是写死 1：对端据此判断这条链还能不能再往下转（见 MaxRelayHops）。
		destination.Set(HopHeader, strconv.Itoa(RelayHop(source)+1))
	}
	return destination
}
