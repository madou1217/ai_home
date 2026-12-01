package responses

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	codexauth "github.com/madou1217/ai_home/core/accounts/codex"
	"github.com/madou1217/ai_home/internal/adapters/codex/accountscope"
	"github.com/madou1217/ai_home/internal/adapters/codex/codexidentity"
)

const NativeHopHeader = "X-Aih-Codex-Relay-Hop"

// MaxNativeRelayHops 是一次推理允许经过的**网关**跳数上限（与 Node 侧
// lib/server/codex-relay-hop.js 的 MAX_CODEX_RELAY_HOPS 逐字一致）。
//
// 该头记录「本请求已被几台 aih 网关转发过」：客户端直连本网关时没有它（0 跳），
// 网关把请求转给对端网关时写 1。历史上这里把「头存在」直接当成自环并 508，于是
// 「本机 aih → 远程 server 上的 aih」这种**跨机中转**永远打不通 —— 对端一律回
// `Gateway proxy loop detected`，WebUI 会话表现为
// `stream disconnected before completion`。要防的是 A→B→A 的无限环，不是一跳中转。
// 与跨机中转的 hop 上限设计一致：只有超过上限才判环。
const MaxNativeRelayHops = 1

// NativeRelayHop 解析请求已走过的网关跳数；缺失/非法一律按 0（未中转）。
func NativeRelayHop(header http.Header) int {
	raw := strings.TrimSpace(header.Get(NativeHopHeader))
	if raw == "" {
		return 0
	}
	hop, err := strconv.Atoi(raw)
	if err != nil || hop < 0 {
		return 0
	}
	return hop
}

func accountNamespace(ctx context.Context, credential accountapp.Credential) string {
	ref := accountscope.From(ctx)
	if ref == "" && credential != nil {
		if source, ok := credential.(interface{ AccountRef() accountcore.AccountRef }); ok {
			candidate := source.AccountRef()
			if candidate.IsValid() {
				ref = candidate.String()
			}
		}
	}
	if ref == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(ref))
	return hex.EncodeToString(sum[:8])
}

func namespacedUUID(value string, namespace string) string {
	sum := sha256.Sum256([]byte(namespace + "|" + value))
	b := sum[:16]
	b[6] = (b[6] & 0x0f) | 0x50
	b[8] = (b[8] & 0x3f) | 0x80
	return hex.EncodeToString(b[0:4]) + "-" +
		hex.EncodeToString(b[4:6]) + "-" +
		hex.EncodeToString(b[6:8]) + "-" +
		hex.EncodeToString(b[8:10]) + "-" +
		hex.EncodeToString(b[10:16])
}

func namespacePromptCacheKey(payload []byte, namespace string) []byte {
	if namespace == "" || !bytes.Contains(payload, []byte("\"prompt_cache_key\"")) {
		return payload
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(payload, &object) != nil {
		return payload
	}
	raw, ok := object["prompt_cache_key"]
	if !ok {
		return payload
	}
	var key string
	if json.Unmarshal(raw, &key) != nil || strings.TrimSpace(key) == "" {
		return payload
	}
	encoded, err := json.Marshal(key + "-" + namespace)
	if err != nil {
		return payload
	}
	object["prompt_cache_key"] = encoded
	rewritten, err := json.Marshal(object)
	if err != nil {
		return payload
	}
	return rewritten
}

func (adapter *Adapter) RoundTripNative(ctx context.Context, credential accountapp.Credential, payload []byte, header http.Header, localAuthority string) (*http.Response, error) {
	auth, err := projectAuth(credential)
	if err != nil || adapter == nil || adapter.client == nil {
		return nil, ErrInvalidInvocation
	}
	endpoint, err := responsesEndpoint(auth.baseURL)
	if err != nil {
		return nil, err
	}
	// 账号级会话命名：同一客户端会话换号后不再复用上游 Session/Thread/缓存键，
	// 避免同一会话标识跨账号出现。拿不到账号引用时保持原值。
	namespace := accountNamespace(ctx, credential)
	payload = namespacePromptCacheKey(payload, namespace)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil || request.URL.User != nil || (request.URL.Scheme != "https" && request.URL.Scheme != "http") || strings.EqualFold(request.URL.Host, localAuthority) {
		return nil, ErrInvalidInvocation
	}
	auth.clientVersion = adapter.versions.Current()
	if err := applyAuthenticationHeaders(request, auth); err != nil {
		return nil, err
	}
	// 版本与客户端身份统一由网关自报（version resolver 的 latest），不再跟随
	// 入站客户端的 Version/UA，避免同一上游账号池出现多套可读指纹。
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "text/event-stream")
	// 只转发官方 Codex 客户端会发送的低敏关联头；X-Aih-*、X-Account-Ref 等
	// 网关内部头一律不进入官方上游。Content-Encoding 也不转发：body 已解码。
	for _, name := range []string{
		"OpenAI-Beta", "Session-Id", "Thread-Id", "X-Client-Request-Id",
		"X-Codex-Routing-Hint", "Traceparent", "Tracestate",
		"X-Codex-Turn-Metadata", "X-Codex-Beta-Features", "X-Codex-Window-Id",
		"X-OpenAI-Internal-Codex-Responses-Lite",
	} {
		if value, ok := codexidentity.SingleSafeHeader(header, name); ok {
			request.Header.Set(name, value)
		}
	}
	for _, name := range []string{"Session-Id", "Thread-Id", "X-Client-Request-Id"} {
		if value := request.Header.Get(name); value != "" && namespace != "" {
			request.Header.Set(name, namespacedUUID(value, namespace))
		}
	}
	// 中继 hop 头只用于另一台 aih 的环检测；官方 OAuth 上游不带。
	if auth.kind == codexauth.AuthKindAPIKey {
		request.Header.Set(NativeHopHeader, strconv.Itoa(NativeRelayHop(header)+1))
	}
	return adapter.client.Do(request)
}
