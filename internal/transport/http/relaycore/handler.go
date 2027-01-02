package relaycore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/madou1217/ai_home/application/accountrouting"
	"io"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/accountcredentials"
	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/application/admission"
	"github.com/madou1217/ai_home/application/clientkeystats"
	"github.com/madou1217/ai_home/application/effortbinding"
	"github.com/madou1217/ai_home/application/gatewaytraffic"
	"github.com/madou1217/ai_home/application/inferencegateway"
	"github.com/madou1217/ai_home/application/upstreamretry"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	coreclientkeys "github.com/madou1217/ai_home/core/clientkeys"
	"github.com/madou1217/ai_home/core/inference"
	"github.com/madou1217/ai_home/core/requestid"
	"github.com/madou1217/ai_home/internal/adapters/attemptfailure"
	sharedfailure "github.com/madou1217/ai_home/internal/adapters/upstreamfailure"
	gatewaycontract "github.com/madou1217/ai_home/internal/contracts/claudegateway"
	"github.com/madou1217/ai_home/internal/runtime/serverlog"
	"github.com/madou1217/ai_home/internal/transport/http/inferenceapi"
	"github.com/madou1217/ai_home/internal/transport/http/relayegress"
)

const (
	// MaxRequestBodyBytes 是透传通道的正文上限。
	//
	// 它必须与下游推理入口（inferenceapi.MaxRequestBodyBytes）相等：桥按上限+1
	// 预读，一旦超限就把已读前缀截断后委派，桥上限更小会让下游把截断正文当成
	// malformed JSON 报 408，而不是明确的 413。
	MaxRequestBodyBytes int64 = inferenceapi.MaxRequestBodyBytes
	// maxRelayAttempts 与 Canonical 编排的上游尝试上限保持一致：账号池很大时不设上限
	// 会让单个请求长时间打转，客户端只观察到超时。
	maxRelayAttempts = 4
	// DegradationHeader 把「本次改写丢了什么信息」告诉客户端（与 Node 侧同名同语义）。
	//
	// 日志里有注解不等于客户端知道；这个头是客户端侧唯一能看见有损的地方。
	DegradationHeader = "x-aih-degradations"
)

// AliasResolver 在账号征召前把 relay 请求模型改写成别名目标。
type AliasResolver interface {
	ResolveRelayModel(ctx context.Context, model string) (string, bool)
}

// ModelPrefixResolver 在别名未命中时把 `provider/model` 还原成裸模型，
// 并声明应钉死的 Provider。完整 id 优先、歧义与显式 Provider 冲突由实现负责。
type ModelPrefixResolver interface {
	ResolveModelPrefix(ctx context.Context, model string) (bare string, provider string, ok bool)
}

// AccountSource 按模型产出候选账号（透传同样需要多账号故障转移）。
type AccountSource interface {
	Accounts(ctx context.Context, modelID runtimecore.ModelID) (AccountCursor, error)
}

// AccountCursor 按调度顺序逐个产出账号，耗尽时返回 false。
type AccountCursor interface {
	Next(ctx context.Context) (accountcore.AccountRef, bool, error)
}

// CredentialResolver 延迟读取并刷新目标账号凭据。
type CredentialResolver interface {
	ResolveObservedCredentialBinding(
		ctx context.Context,
		accountRef accountcore.AccountRef,
	) (accountapp.CredentialBinding, accountcredentials.CredentialObservation, error)
	inferencegateway.CredentialObservationVerifier
}

// HTTPClient 与 AccountEgress 来自共享端口：与 Native Relay 使用同一套
// 「按账号取上游客户端」的语义，宿主实现只写一次。
type HTTPClient = relayegress.HTTPClient

type AccountEgress = relayegress.AccountEgress

// QuotaBucketSource 返回该 (账号, 模型) 本次消费的额度档位；空表示不区分档位。
//
// 透传通道自己不做额度语义：档位必须与选号/诊断同源，这里只问一次再带给记账。
type QuotaBucketSource interface {
	QuotaBucket(
		ctx context.Context,
		providerID string,
		accountRef accountcore.AccountRef,
		modelID runtimecore.ModelID,
	) (string, error)
}

// Dependencies 集中声明透传通道的账号、凭据、传输与运行态端口。
//
// Provider 是唯一必需的业务依赖：它提供差异面（端点、凭据取法、改写、头、失败分类）。
type Dependencies struct {
	EffortPolicies accountrouting.RelayEffortPolicySource
	// EffortBindings 可选：客户端 effort → 目标账号/档位分层绑定读取端口（nil 不启用持久化绑定）。
	EffortBindings effortbinding.Reader
	// EffortLadders 可选：模型推理档位阶梯，供绑定目标核验能力与解析线上 wire 档位。
	EffortLadders EffortLadderReader
	// Provider 是本通道服务的 Provider 差异面（必需）。
	Provider Provider
	// Path 是本通道挂载的客户端入口路径（必需，如 "/v1/chat/completions"）。
	Path string
	// Aliases 可选：在账号征召前解析 relay 别名目标。
	Aliases AliasResolver
	// ModelPrefixes 可选：别名未命中时解析 Provider 显式声明的模型命名空间前缀。
	ModelPrefixes ModelPrefixResolver
	// Accounts 按调度顺序提供账号；为空表示只服务钉选调用方。
	Accounts AccountSource
	// Fallback 承接透传服务不了的请求，通常是 Canonical 推理入口。
	Fallback http.Handler
	// Credentials 读取目标账号凭据。
	Credentials CredentialResolver
	// Client 发起上游请求。
	Client HTTPClient
	// AccountEgress 可选：按账号出口绑定切换本次上游请求的客户端。
	// 为空表示沿用 Client（未接账号出口的既有装配）。
	AccountEgress AccountEgress
	// Attempts 记录运行态（成功与失败都要记，否则 Go 承接的请求在仪表盘上会消失）。
	Attempts inferencegateway.AttemptRecorder
	// Upstream429Retries 集中负责上游真实 HTTP 429 的有界可取消等待重试（可选）。
	Upstream429Retries *upstreamretry.Controller
	// Clock 提供时间（可注入，便于测试）。
	Clock func() time.Time
	// MaxRequestBodyBytes 覆盖请求体上限；为空时用包默认。
	MaxRequestBodyBytes int64
	// UnavailableMessage 是「本通道不可用」时的客户端文案；为空时用默认。
	UnavailableMessage string
	// Buckets 提供本次消费的额度档位；为空表示不归因档位。
	Buckets QuotaBucketSource
	// Usage 记录真实 token 用量；为空时该通道不产生用量事实。
	//
	// 为什么必须单独注入：成功记账在首个字节交付前完成（账号健康不能等整条流），
	// 而用量只能等流结束才知道——两件事的时机不同，不能塞进同一个调用。
	Usage UsageRecorder
}

// Handler 编排账号选择、请求改写、上游透传与响应回写。
//
// 这些步骤对所有同协议透传通道完全一致，因此只有一份实现；Provider 只提供差异面。
type Handler struct {
	effortPolicies       accountrouting.RelayEffortPolicySource
	effortBindings       effortbinding.Reader
	effortLadders        EffortLadderReader
	accountEffortLadders accountEffortLadderReader
	provider             Provider
	path                 string
	aliases              AliasResolver
	modelPrefixes        ModelPrefixResolver
	accounts             AccountSource
	fallback             http.Handler
	credentials          CredentialResolver
	client               HTTPClient
	accountEgress        AccountEgress
	attempts             *inferencegateway.ObservedAttemptRecorder
	upstream429Retries   *upstreamretry.Controller
	clock                func() time.Time
	maxRequestBodyBytes  int64
	unavailableMessage   string
	usage                UsageRecorder
	buckets              QuotaBucketSource
}

// NewHandler 创建默认失败关闭的透传通道。
func NewHandler(dependencies Dependencies) (*Handler, error) {
	if dependencies.Provider == nil ||
		strings.TrimSpace(dependencies.Path) == "" ||
		dependencies.Credentials == nil ||
		dependencies.Client == nil ||
		dependencies.Attempts == nil ||
		dependencies.Clock == nil {
		return nil, ErrInvalidDependencies
	}
	attempts, err := inferencegateway.NewObservedAttemptRecorder(
		dependencies.Attempts,
		dependencies.Credentials,
	)
	if err != nil {
		return nil, ErrInvalidDependencies
	}
	limit := dependencies.MaxRequestBodyBytes
	if limit <= 0 {
		limit = MaxRequestBodyBytes
	}
	message := strings.TrimSpace(dependencies.UnavailableMessage)
	if message == "" {
		message = "透传通道当前不可用"
	}
	accountLadders, _ := dependencies.EffortLadders.(accountEffortLadderReader)
	return &Handler{
		effortPolicies:       dependencies.EffortPolicies,
		effortBindings:       dependencies.EffortBindings,
		effortLadders:        dependencies.EffortLadders,
		accountEffortLadders: accountLadders,
		provider:             dependencies.Provider,
		path:                 strings.TrimSpace(dependencies.Path),
		aliases:              dependencies.Aliases,
		modelPrefixes:        dependencies.ModelPrefixes,
		accounts:             dependencies.Accounts,
		fallback:             dependencies.Fallback,
		credentials:          dependencies.Credentials,
		client:               dependencies.Client,
		accountEgress:        dependencies.AccountEgress,
		attempts:             attempts,
		upstream429Retries:   dependencies.Upstream429Retries,
		clock:                dependencies.Clock,
		maxRequestBodyBytes:  limit,
		unavailableMessage:   message,
		usage:                dependencies.Usage,
		buckets:              dependencies.Buckets,
	}, nil
}

// attemptOutcome 描述一次上游尝试对编排的影响。
type attemptOutcome struct {
	// response 是尚未写给客户端的上游响应，可能为空（未触网或凭据不可用）。
	response *http.Response
	// route 是本次尝试的账号模型元组，用于运行态记账。
	route runtimecore.ModelRoute
	// observation 是本次尝试读取凭据时看到的低敏持久化观察。
	observation accountcredentials.CredentialObservation
	// rewritten 是本次尝试真正发出去的请求体改写结论（用于降级头与日志）。
	rewritten RewriteResult
	// provider 是本次尝试实际使用的 Provider（用于服务归属响应头）。
	provider string
	// providerImpl 是本次尝试解析出的 Provider 变体；响应阶段用它取可选扩展点。
	providerImpl Provider
	// credentialUnfit 表示账号凭据无法由透传承载（非原生凭据）。
	credentialUnfit bool
	// retryAccount 表示该失败可以换账号重试。
	retryAccount bool
	// failureKind retains the account/model failure for cross-channel fallback.
	failureKind runtimecore.FailureKind
	// abortedReason 仅在自动 429 重试派发前门禁中止时非空（不触网，供调用方保留原 429）。
	abortedReason upstreamretry.AbortReason
	// failure 描述没有上游响应时该如何回复客户端。
	failure relayFailure
}

// relayFailure 是没有上游响应可交付时的网关自有错误。
type relayFailure struct {
	status  int
	code    string
	message string
	// header 是必须随错误一起交付的响应头（Provider 的呈现，例如 Retry-After）。
	header http.Header
}

// closeResponse 释放该结果持有的上游连接。
func (outcome attemptOutcome) closeResponse() {
	closeUpstreamResponse(outcome.response)
}

// ServeHTTP 在触网前完成 HTTP 合同检查与账号来源解析。
//
// 与 Canonical 的关系：任何「本通道表达不了」的请求都交回 Canonical，而不是在这里拒绝
// ——跨协议/非本 Provider 模型的请求本来就该由它承载，透传只承诺处理官方端点这一种形态。
func (handler *Handler) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	request = request.WithContext(clientkeystats.WithRemoteSession(request.Context(), request.Header.Get(clientkeystats.RemoteSessionHeader)))
	if handler == nil ||
		handler.provider == nil ||
		handler.credentials == nil ||
		handler.client == nil ||
		handler.attempts == nil ||
		handler.clock == nil {
		writeRelayError(response, http.StatusServiceUnavailable, "relay_unavailable", handler.unavailableMessageText())
		return
	}
	if !handler.contractSatisfied(request) {
		handler.delegate(response, request, nil)
		return
	}
	request = request.WithContext(inferenceapi.ContextWithAgentRun(request.Context(), request.Header))
	// 正文先读全：既要改写，也可能在交还时原样重放（不能只读一次）。
	body, readErr := io.ReadAll(io.LimitReader(request.Body, handler.maxRequestBodyBytes+1))
	request.Body = io.NopCloser(bytes.NewReader(body))
	request.ContentLength = int64(len(body))
	if readErr != nil || int64(len(body)) > handler.maxRequestBodyBytes {
		handler.delegate(response, request, body)
		return
	}
	modelID, stream, ok := readRelayRequest(body)
	if !ok {
		handler.delegate(response, request, body)
		return
	}
	requestedModel := modelID.String()
	gatewaytraffic.From(request.Context()).Requested(requestedModel, "")
	aliasMatched := false
	if handler.aliases != nil {
		if target, matched := handler.aliases.ResolveRelayModel(request.Context(), modelID.String()); matched && target != "" {
			rewritten, rewrittenOK := RewriteRawModel(body, target)
			targetID, idErr := runtimecore.NewModelID(target)
			if !rewrittenOK || idErr != nil {
				handler.delegate(response, request, body)
				return
			}
			body = rewritten
			modelID = targetID
			request.Body = io.NopCloser(bytes.NewReader(body))
			request.ContentLength = int64(len(body))
			aliasMatched = true
		}
	}
	// 别名是用户显式配的名字，拥有最高解释权；只有未命中别名时才解析
	// Provider 显式声明的命名空间前缀（与 Node 前门同一顺序）。解析后把
	// Provider 钉进上下文，账号来源链只询问该 Provider，避免裸 id 漂到别家池子。
	if !aliasMatched && handler.modelPrefixes != nil {
		explicitProvider := inferenceapi.ProviderHint(request)
		bare, provider, matched := handler.modelPrefixes.ResolveModelPrefix(request.Context(), modelID.String())
		// 客户端显式选了别的 Provider 时不替它改主意：前缀冲突按原样进入
		// 后续路由并如实失败，而不是悄悄改派到前缀声明的 Provider。
		compatible := explicitProvider == "" ||
			strings.EqualFold(explicitProvider, "auto") ||
			strings.EqualFold(explicitProvider, provider)
		if matched && bare != "" && provider != "" && compatible {
			rewritten, rewrittenOK := RewriteRawModel(body, bare)
			bareID, idErr := runtimecore.NewModelID(bare)
			if rewrittenOK && idErr == nil {
				body = rewritten
				modelID = bareID
				request.Body = io.NopCloser(bytes.NewReader(body))
				request.ContentLength = int64(len(body))
				request = request.WithContext(WithProviderPin(request.Context(), provider))
			}
		}
	}
	if limits, restricted := clientKeyLimits(request.Context()); restricted {
		if !limits.AllowsModel(requestedModel) && !limits.AllowsModel(modelID.String()) {
			writeRelayError(
				response,
				http.StatusForbidden,
				"model_not_allowed",
				"This API key is not allowed to use the requested model",
			)
			return
		}
	}
	source := handler.resolveAccountSource(request)
	if source == nil {
		handler.delegate(response, request, body)
		return
	}
	request = request.WithContext(accountrouting.WithRelayPayloadEffort(request.Context(), body))
	cursor, err := source.Accounts(request.Context(), modelID)
	if err != nil || cursor == nil {
		// 该模型没有可透传的账号（例如它只由别的 Provider 提供）：交回 Canonical 选路。
		handler.delegate(response, request, body)
		return
	}

	reqCtx, reqState := upstreamretry.EnsureRequestState(request.Context())
	pinned := isRelayRequestPinned(request)
	tracker := &relay429Tracker{
		pinned:     pinned,
		reqState:   reqState,
		controller: handler.upstream429Retries,
	}
	request = request.WithContext(withRelay429Tracker(reqCtx, tracker))

	var bindingCursor *bindingAccountCursor
	if bindingTiers, bindingActive := handler.bindingTiersForRequest(request); bindingActive {
		bindingCursor = newBindingAccountCursor(handler, source, modelID, bindingTiers, pinnedAccountHeaderValue(request))
		cursor = bindingCursor
	}
	bindingActive := bindingCursor != nil

	// 尝试循环：只要客户端还没收到任何字节，可重试失败就换号重发；耗尽时交付最后一次
	// 真实上游响应，绝不把真实 429/5xx 洗成网关自有错误（那会让客户端按「网关故障」
	// 立即重试，与限流要求的退避语义相反）。
	outcome := attemptOutcome{}
	attempted := false
	for range maxRelayAttempts {
		accountRef, found, nextErr := cursor.Next(request.Context())
		if nextErr != nil || !found {
			break
		}
		attemptRequest := request
		attemptBody := body
		if bindingCursor != nil {
			targetEffort := bindingCursor.TargetEffort()
			wireEffort := bindingCursor.WireEffort()
			if targetEffort == "" || wireEffort == "" {
				continue
			}
			rewrittenBody, rewriteErr := rewriteRelayBodyEffort(body, wireEffort)
			if rewriteErr != nil {
				continue
			}
			attemptBody = rewrittenBody
			attemptRequest = request.WithContext(accountrouting.WithRelayEffort(request.Context(), targetEffort))
		}
		if handler.effortPolicies != nil && !handler.effortPolicies.RelayEffortAllowed(accountRef, modelID, accountrouting.RelayEffort(attemptRequest.Context())) {
			continue
		}
		attempted = true
		next, retry := handler.attemptRelay(attemptRequest, accountRef, modelID, attemptBody, stream)
		outcome.closeResponse()
		outcome = next
		if !retry {
			break
		}
	}
	if tracker.HasCandidates() && (outcome.response == nil || outcome.response.StatusCode < 200 || outcome.response.StatusCode >= 300) {
		var cancelled bool
		outcome, cancelled = handler.runRelay429RetryLoop(
			request,
			source,
			modelID,
			body,
			stream,
			pinned,
			tracker,
			reqState,
			outcome,
		)
		if cancelled {
			outcome.closeResponse()
			return
		}
	}
	_, hasProviderPin := ProviderPin(request.Context())
	providerHint := inferenceapi.ProviderHint(request)
	providerExplicit := providerHint != "" && !strings.EqualFold(providerHint, "auto")
	if outcome.failureKind == runtimecore.FailureModelUnsupported &&
		!pinned && !hasProviderPin && !providerExplicit && !bindingActive && handler.fallback != nil {
		// No relay account is entitled to serve the requested model. Canonical
		// routing can still have a legal Codex/Claude/static-API route for it;
		// explicit account/provider choices remain in the restored request.
		serverlog.Emit("relay_model_fallback", map[string]any{
			"requestId": requestid.FromContext(request.Context()),
			"provider":  outcome.provider,
			"model":     modelID.String(),
		})
		outcome.closeResponse()
		handler.delegate(response, request, body)
		return
	}
	if outcome.response == nil {
		if !attempted {
			if bindingActive {
				writeRelayError(response, http.StatusServiceUnavailable, "effort_binding_unavailable", "没有满足当前 effort 绑定连线的可用目标账号（绑定分层已耗尽）")
				return
			}
			handler.delegate(response, request, body)
			return
		}
		failure := outcome.failure
		if failure.status == 0 {
			failure = relayFailure{
				status:  http.StatusServiceUnavailable,
				code:    "relay_account_unavailable",
				message: handler.unavailableMessageText(),
			}
		}
		if outcome.retryAccount {
			// 内部换号标记只能由当前 Server 生成，不能信任上游同名 Header。
			response.Header().Set(gatewaycontract.RetryAccountHeader, gatewaycontract.RetryAccountValue)
		}
		// 请求级失败落按天日志：账号级的分类事实由 failureprovenance 记录，
		// 这里补上最终交付给客户端的 status/code 与归属，便于复盘单次请求。
		accountRef := ""
		if outcome.route.IsValid() {
			accountRef = outcome.route.AccountRef().String()
		}
		serverlog.Emit("relay_failure", map[string]any{
			"requestId": requestid.FromContext(request.Context()),
			"source":    "relay",
			"provider":  outcome.provider,
			"model":     modelID.String(),
			"account":   accountRef,
			"status":    failure.status,
			"code":      failure.code,
		})
		writeRelayFailureWith429Headers(response, failure, reqState, handler.clock())
		return
	}
	if handler.upstream429Retries != nil && outcome.response.StatusCode == http.StatusTooManyRequests {
		retries, _ := reqState.Summary()
		outcomeLabel := "exhausted"
		if retries == 0 {
			outcomeLabel = "aborted"
		}
		handler.upstream429Retries.ReportOutcome(reqState, "family_relay:"+outcome.provider, outcome.provider, outcome.route.AccountRef().String(), outcomeLabel, upstreamretry.AbortNone)
	}
	handler.writeResponse(response, request, outcome, stream)
}

// clientKeyLimits 返回当前请求携带的 Key 白名单；未配置时 restricted=false。
func clientKeyLimits(ctx context.Context) (coreclientkeys.Limits, bool) {
	limits, ok := coreclientkeys.LimitsFromContext(ctx)
	if !ok || !limits.Restricted() {
		return coreclientkeys.Limits{}, false
	}
	return limits, true
}

func (handler *Handler) unavailableMessageText() string {
	if handler == nil || strings.TrimSpace(handler.unavailableMessage) == "" {
		return "透传通道当前不可用"
	}
	return handler.unavailableMessage
}

// servesProvider 判断本通道是否服务该账号所属的 Provider。
//
// 传 accountRef 是因为解析可能依赖账号级信息（kimi 的设备指纹以账号引用为派生输入）。
func (handler *Handler) servesProvider(providerID string, accountRef string) bool {
	if handler == nil || handler.provider == nil {
		return false
	}
	_, ok := handler.provider.Resolve(ResolveInput{ProviderID: providerID, AccountRef: accountRef})
	return ok
}

// readRelayRequest 读取模型与客户端是否要流式；返回 false 表示交回 Canonical。
func readRelayRequest(body []byte) (runtimecore.ModelID, bool, bool) {
	fields, ok := DecodeRawObject(body)
	if !ok {
		return "", false, false
	}
	model, ok := RawString(fields["model"])
	if !ok {
		return "", false, false
	}
	modelID, err := runtimecore.NewModelID(strings.TrimSpace(model))
	if err != nil {
		return "", false, false
	}
	stream := false
	if raw, ok := fields["stream"]; ok {
		if value, ok := RawBool(raw); ok {
			stream = value
		}
	}
	return modelID, stream, true
}

// contractSatisfied 静默判断请求能否走透传（不写响应）。
//
// 不满足时交回 Canonical 而不是报错：调用方可能压根没打算用透传。
func (handler *Handler) contractSatisfied(request *http.Request) bool {
	if request == nil || request.URL == nil || request.URL.Path != handler.path {
		return false
	}
	if request.Method != http.MethodPost {
		return false
	}
	if request.Body == nil || request.ContentLength <= 0 || request.ContentLength > handler.maxRequestBodyBytes {
		return false
	}
	mediaType := strings.TrimSpace(request.Header.Get("Content-Type"))
	return mediaType == "" || strings.HasPrefix(mediaType, "application/json")
}

// delegate 把请求交给 Canonical 入口，并恢复可能已被读走的正文。
func (handler *Handler) delegate(response http.ResponseWriter, request *http.Request, body []byte) {
	if handler.fallback == nil {
		writeRelayError(response, http.StatusServiceUnavailable, "relay_unavailable", handler.unavailableMessageText())
		return
	}
	if body != nil {
		request.Body = io.NopCloser(bytes.NewReader(body))
		request.ContentLength = int64(len(body))
	}
	// 前缀解析已经钉死 Provider 时，交还 Canonical 必须保留这个钉选：
	// 否则裸模型会重新进入全局池，静默漂到别家 Provider——那正是
	// `provider/model` 写法要防止的事（与 Node 前门 withExplicitProvider 同义）。
	if pin, ok := ProviderPin(request.Context()); ok {
		request.Header.Set(inferenceapi.ProviderHeader, pin)
	}
	handler.fallback.ServeHTTP(response, request)
}

// WriteRelayError 写网关自有错误（OpenAI 错误体形态，与客户端协议一致）。
//
// 导出是因为具体 Provider 包要复用它写出「本通道不可用」这类网关自有错误。
func WriteRelayError(response http.ResponseWriter, status int, code string, message string) {
	writeRelayError(response, status, code, message)
}

// writeRelayError 写网关自有错误（OpenAI 错误体形态，与客户端协议一致）。
func writeRelayError(response http.ResponseWriter, status int, code string, message string) {
	payload, err := json.Marshal(map[string]any{
		"error": map[string]string{"type": code, "code": code, "message": message},
	})
	if err != nil {
		payload = []byte(`{"error":{"type":"relay_error","message":"relay error"}}`)
	}
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	response.WriteHeader(status)
	_, _ = response.Write(payload)
}

// writeRelayFailureWith429Headers 交付网关自有错误，先复制 Provider 响应头再叠加 429 重试/剩余 Retry-After 头。
func writeRelayFailureWith429Headers(
	response http.ResponseWriter,
	failure relayFailure,
	reqState *upstreamretry.RequestState,
	now time.Time,
) {
	for name, values := range failure.header {
		response.Header().Del(name)
		for _, value := range values {
			response.Header().Add(name, value)
		}
	}
	applyRelay429ResponseHeaders(response.Header(), reqState, failure.status == http.StatusTooManyRequests, now)
	writeRelayError(response, failure.status, failure.code, failure.message)
}

// nonStreamPayload 把上游 2xx 正文整理成非流式客户端要的 JSON。
//
// 从前这里无条件按 SSE 解析：纯 JSON 正文里没有 data: 行，聚合器于是产出
// model="unknown"、content 为空、无 usage 的 chat.completion——把「模型其实回答了」
// 洗成空响应（真机：zcode + glm-5.3-flash，账本记到 1083/4 而响应里没有 usage）。
//
// 现在的分派：
//   - 事件流 → 按协议聚合（OpenAI chunk 或 Anthropic 事件）；
//   - 完整 JSON → Anthropic Message 转换成 OpenAI 形态（客户端在这个入口上期待它），
//     其余原样交付——同协议 chat.completion 已经是最终形态，重建只会丢字段。
func nonStreamPayload(
	header http.Header,
	payload []byte,
	options AggregateOptions,
) []byte {
	if !isSSEPayload(header, payload) {
		if converted, ok := aggregateAnthropicMessage(payload, options); ok {
			return converted.Payload
		}
		return payload
	}
	return AggregateSSE(payload, options).Payload
}

// writeAggregatedPayload 交付非流式 JSON 正文（聚合结果或上游原样正文）。
//
// 抽成一处是为了让两条路径共用同一套交付头：非流式响应与 Canonical 同口径，
// 推理结果一律不可缓存；Content-Length 必须重算，否则上游那份（可能是压缩后的长度）
// 会让客户端读不满。
func writeAggregatedPayload(response http.ResponseWriter, status int, payload []byte) {
	response.Header().Del("Content-Length")
	response.Header().Set("Content-Type", "application/json; charset=utf-8")
	if response.Header().Get("Cache-Control") == "" {
		response.Header().Set("Cache-Control", "no-store")
	}
	response.WriteHeader(status)
	_, _ = response.Write(payload)
}

// classifyBusinessFailure 在记账前嗅探「2xx 但业务失败」的响应。
//
// 两种协议形态分开处理：JSON 错误体可以整段读；SSE 只能读首个事件，且必须回放。
func classifyBusinessFailure(
	provider Provider,
	response *http.Response,
) (sharedfailure.Classification, bool) {
	if response == nil || response.Body == nil {
		return sharedfailure.Classification{}, false
	}
	switch {
	case isJSONContentType(response.Header):
		classifier, ok := provider.(BusinessFailureClassifier)
		if !ok {
			return sharedfailure.Classification{}, false
		}
		original := response.Body
		prefix, readErr := io.ReadAll(io.LimitReader(original, sharedfailure.MaxErrorPayloadBytes+1))
		response.Body = &replayReadCloser{
			Reader: io.MultiReader(bytes.NewReader(prefix), original),
			Closer: original,
		}
		if readErr != nil {
			return sharedfailure.Classification{}, false
		}
		return classifier.ClassifyBusinessFailure(response.StatusCode, response.Header, prefix)
	case isEventStreamContentType(response.Header):
		classifier, ok := provider.(StreamBusinessFailureClassifier)
		if !ok {
			return sharedfailure.Classification{}, false
		}
		original := response.Body
		consumed, event, truncated, peekErr := peekFirstSSEEvent(
			original,
			sharedfailure.MaxErrorPayloadBytes,
		)
		response.Body = &replayReadCloser{
			Reader: io.MultiReader(bytes.NewReader(consumed), original),
			Closer: original,
		}
		if truncated || peekErr != nil || len(event) == 0 {
			return sharedfailure.Classification{}, false
		}
		return classifier.ClassifyStreamBusinessFailure(response.StatusCode, response.Header, event)
	default:
		return sharedfailure.Classification{}, false
	}
}

// businessFailureOutcome 记账并构造交付形态：状态码/错误码/响应头都可由 Provider 定制。
func (handler *Handler) businessFailureOutcome(
	ctx context.Context,
	provider Provider,
	route runtimecore.ModelRoute,
	observation accountcredentials.CredentialObservation,
	classification sharedfailure.Classification,
) (attemptOutcome, bool) {
	retry := handler.recordClassification(ctx, route, observation, classification)
	if tracker := relay429TrackerFromContext(ctx); tracker != nil {
		tracker.reqState.ClearExplicitRetryAfter()
	}
	presentation := businessFailurePresentation(provider, classification)
	return attemptOutcome{
		route:        route,
		provider:     provider.ID(),
		retryAccount: retry,
		failureKind:  classification.Kind(),
		failure: relayFailure{
			status:  presentation.StatusCode,
			code:    presentation.Code,
			message: presentation.Message,
			header:  presentation.Header,
		},
	}, retry
}

// closeUpstreamResponse 关闭上游响应体（允许 nil）。
func closeUpstreamResponse(response *http.Response) {
	if response == nil || response.Body == nil {
		return
	}
	_ = response.Body.Close()
}

// errNoRelayAccount 表示当前请求没有可透传的账号。
var errNoRelayAccount = errors.New("没有可用于透传的账号")

// resolveAccountSource 决定本次请求的账号来源。
//
// 钉选（x-account-ref）只能使用该账号：调度器会按模型另挑账号，把钉到别的 Provider
// 的请求静默改派。非法钉选交回 Canonical，由它按协议返回 400。
func (handler *Handler) resolveAccountSource(request *http.Request) AccountSource {
	values := request.Header.Values(inferenceapi.AccountRefHeader)
	if len(values) == 0 {
		return handler.accounts
	}
	if len(values) != 1 {
		return nil
	}
	accountRef, err := accountcore.ParseAccountRef(strings.TrimSpace(values[0]))
	if err != nil {
		return nil
	}
	return pinnedAccountSource{handler: handler, accountRef: accountRef}
}

// pinnedAccountSource 只在钉选账号本身属于本通道的 Provider 时透传；否则报告无可用账号，
// 让调用方交回 Canonical（Canonical 同样按钉选只用该账号）。
type pinnedAccountSource struct {
	handler    *Handler
	accountRef accountcore.AccountRef
}

func (source pinnedAccountSource) Accounts(
	ctx context.Context,
	_ runtimecore.ModelID,
) (AccountCursor, error) {
	if source.handler == nil || source.handler.credentials == nil || !source.accountRef.IsValid() {
		return nil, errNoRelayAccount
	}
	binding, _, err := source.handler.credentials.ResolveObservedCredentialBinding(ctx, source.accountRef)
	if err != nil || !binding.IsValid() || !source.handler.servesProvider(binding.ProviderID(), source.accountRef.String()) {
		return nil, errNoRelayAccount
	}
	return &singleAccountCursor{accountRef: source.accountRef}, nil
}

// ReacquireFor429Retry 严格保持钉选目标，并委托底层账号来源链通过 Recruiter 重跑完整准入门禁。
func (source pinnedAccountSource) ReacquireFor429Retry(
	ctx context.Context,
	providerID string,
	modelID runtimecore.ModelID,
	target accountcore.AccountRef,
	receipt runtimecore.CooldownReceipt,
	originObservation accountcredentials.CredentialObservation,
) (accountcore.AccountRef, bool, bool, error) {
	if source.handler == nil || !source.accountRef.IsValid() || target != source.accountRef {
		return "", false, false, nil
	}
	if reacquirer, ok := source.handler.accounts.(RateLimitReacquirer); ok {
		return reacquirer.ReacquireFor429Retry(ctx, providerID, modelID, target, receipt, originObservation)
	}
	return "", false, false, nil
}

// singleAccountCursor 只产出一个账号，之后即耗尽。
type singleAccountCursor struct {
	accountRef accountcore.AccountRef
	consumed   bool
}

func (cursor *singleAccountCursor) Next(_ context.Context) (accountcore.AccountRef, bool, error) {
	if cursor == nil || cursor.consumed {
		return "", false, nil
	}
	cursor.consumed = true
	return cursor.accountRef, true, nil
}

// attemptRelay 用指定账号执行一次上游透传尝试。
//
// 关键约束：本函数**不向客户端写任何字节**——轮转只有在客户端尚未收到任何输出时才安全。
func (handler *Handler) attemptRelay(
	request *http.Request,
	accountRef accountcore.AccountRef,
	modelID runtimecore.ModelID,
	body []byte,
	stream bool,
) (attemptOutcome, bool) {
	if handler.effortPolicies != nil && !handler.effortPolicies.RelayEffortAllowed(accountRef, modelID, accountrouting.RelayEffort(request.Context())) {
		return attemptOutcome{retryAccount: true, failure: relayFailure{status: http.StatusServiceUnavailable, code: "relay_effort_not_allowed", message: "账号不允许此推理档位"}}, true
	}
	route, err := runtimecore.NewModelRoute(accountRef, modelID.String())
	if err != nil {
		return attemptOutcome{failure: relayFailure{
			status:  http.StatusBadGateway,
			code:    "relay_state_unavailable",
			message: "透传运行态不可用",
		}}, false
	}
	binding, observation, err := handler.credentials.ResolveObservedCredentialBinding(
		request.Context(),
		accountRef,
	)
	if err != nil ||
		!binding.IsValid() ||
		binding.AccountRef() != accountRef ||
		!observation.IsValid() ||
		observation.AccountRef() != accountRef ||
		!handler.servesProvider(binding.ProviderID(), accountRef.String()) {
		// 凭据读取失败属该账号自身问题，换号可能成功。
		return attemptOutcome{
			route:        route,
			retryAccount: true,
			failure: relayFailure{
				status:  http.StatusServiceUnavailable,
				code:    "relay_account_unavailable",
				message: "透传账号当前不可用",
			},
		}, true
	}
	provider, ok := handler.provider.Resolve(ResolveInput{
		ProviderID: binding.ProviderID(),
		AccountRef: accountRef.String(),
		ModelID:    modelID,
		Credential: binding.Credential(),
	})
	if !ok {
		// 账号属于本通道不服务的 Provider：交回 Canonical。
		return attemptOutcome{
			route:           route,
			credentialUnfit: true,
			failure: relayFailure{
				status:  http.StatusUnprocessableEntity,
				code:    "unsupported_relay_credential",
				message: "透传账号必须使用原生登录态",
			},
		}, false
	}
	token, err := provider.AccessToken(binding.Credential())
	if err != nil {
		// 凭据不适配是账号的确定性属性：交回 Canonical（它尊重账号自带差异），**不换号**
		// ——因凭据不适配就跳到下一个，会让透传系统性偏向某类账号，公平轮转失效。
		return attemptOutcome{
			route:           route,
			credentialUnfit: true,
			failure: relayFailure{
				status:  http.StatusUnprocessableEntity,
				code:    "unsupported_relay_credential",
				message: "透传账号必须使用原生登录态",
			},
		}, false
	}
	rewritten, err := provider.RewriteRequest(body)
	if err != nil {
		kind := PreparationInvalidRequest
		if classifier, ok := provider.(PreparationFailureClassifier); ok {
			kind = classifier.ClassifyPreparationFailure(err)
		}
		return handler.preparationFailureOutcome(request.Context(), provider, route, observation, kind)
	}
	endpoint, ok := provider.Endpoint()
	if !ok {
		return attemptOutcome{
			route:           route,
			credentialUnfit: true,
			failure: relayFailure{
				status:  http.StatusUnprocessableEntity,
				code:    "unsupported_relay_credential",
				message: "透传账号必须使用原生登录态",
			},
		}, false
	}
	upstream, err := http.NewRequestWithContext(
		request.Context(),
		http.MethodPost,
		endpoint,
		bytes.NewReader(rewritten.Body),
	)
	if err != nil {
		return handler.preparationFailureOutcome(
			request.Context(), provider, route, observation, PreparationRuntimeUnavailable,
		)
	}
	provider.DecorateUpstream(upstream, token)
	// 自动 429 重试派发前终检：在可能阻塞的凭据解析/刷新、请求改写之后、触网 client.Do 之前
	// 复核自冷却豁免的原始凭据代次与实时有效 429 策略/not-before/取消状态。
	if guard, active := relay429DispatchGuardFromContext(request.Context()); active {
		if guard.enforcedWaiver {
			current, checkErr := handler.attempts.IsCurrentCredentialObservation(request.Context(), guard.originObservation)
			if checkErr != nil || !current || !sameRelayCredentialObservation(observation, guard.originObservation) {
				return attemptOutcome{
					route:         route,
					abortedReason: upstreamretry.AbortReacquireUnavailable,
					failure: relayFailure{
						status:  http.StatusServiceUnavailable,
						code:    "relay_account_unavailable",
						message: "透传账号当前不可用",
					},
				}, false
			}
		}
		if handler.upstream429Retries != nil {
			if canDispatch, abortReason := handler.upstream429Retries.CanDispatchAfterWait(request.Context(), guard.evidence); !canDispatch {
				return attemptOutcome{
					route:         route,
					abortedReason: abortReason,
					failure: relayFailure{
						status:  http.StatusServiceUnavailable,
						code:    "relay_account_unavailable",
						message: "透传账号当前不可用",
					},
				}, false
			}
		}
	}
	// 账号出口必须在触网前生效：绑定存在时用账号专属客户端，
	// 解析失败或客户端缺失都失败关闭，不能回落到默认网络。
	client := handler.client
	if handler.accountEgress != nil {
		egressClient, bound, egressErr := handler.accountEgress.ClientForAccount(
			request.Context(),
			string(binding.ProviderID()),
			accountRef.String(),
		)
		if egressErr != nil || (bound && egressClient == nil) {
			return attemptOutcome{
				route: route,
				failure: relayFailure{
					status:  http.StatusBadGateway,
					code:    "account_egress_unavailable",
					message: "透传账号出口不可用",
				},
			}, false
		}
		if bound {
			client = egressClient
		}
	}

	lease, admitErr := admission.Acquire(request.Context(), admission.Request{
		Provider:   string(binding.ProviderID()),
		AccountRef: accountRef.String(),
		Model:      modelID.String(),
	})
	if admitErr != nil {
		rejection, _ := admission.AsRejection(admitErr)
		ownAccount := rejection.IsOwnAccountSaturated()
		// 准入拒绝统一是 429 + Retry-After（own-account 仍会继续换号尝试；
		// 若整轮耗尽，客户端拿到的是可重试的 429，而不是永久性 503）。
		status := http.StatusTooManyRequests
		// 准入拒绝是 429 契约的一部分：Retry-After 必须与错误一起交付，
		// 否则客户端只能盲目立即重试。
		var failureHeader http.Header
		if rejection != nil {
			failureHeader = http.Header{
				"Retry-After": []string{strconv.Itoa(rejection.RetryAfterSeconds())},
			}
		}
		return attemptOutcome{
			route:        route,
			retryAccount: ownAccount,
			failure: relayFailure{
				status:  status,
				code:    admission.CodeAccountTemporarilyUnavailable,
				message: "透传通道当前并发已满，请稍后重试",
				header:  failureHeader,
			},
		}, ownAccount
	}
	released := false
	releaseLease := func() {
		if !released {
			released = true
			lease.Release()
		}
	}
	// 成功响应要把名额交给响应体：流式/非流式的真实上游调用直到 body 关闭才算结束，
	// 提前在 attemptRelay 返回时释放会让并发上限对长连接失效。非成功路径（含
	// transport 失败、上游错误、business failure）在此统一释放。
	handedOff := false
	defer func() {
		if !handedOff {
			releaseLease()
		}
	}()

	var (
		upstreamResponse *http.Response
		err              error
	)
	if executor, ok := provider.(UpstreamExecutor); ok {
		upstreamResponse, err = executor.ExecuteUpstream(upstream)
	} else {
		upstreamResponse, err = client.Do(upstream)
	}
	if err != nil || upstreamResponse == nil || upstreamResponse.Body == nil {
		closeUpstreamResponse(upstreamResponse)
		retry := err != nil && handler.recordTransportFailure(request.Context(), route, observation, err)
		return attemptOutcome{
			route:        route,
			retryAccount: retry,
			failure: relayFailure{
				status:  http.StatusBadGateway,
				code:    "relay_upstream_unavailable",
				message: "上游暂时不可用",
			},
		}, retry
	}
	if upstreamResponse.StatusCode >= http.StatusOK &&
		upstreamResponse.StatusCode < http.StatusMultipleChoices {
		// 200 + 业务失败（zcode 的 code 1005、qoder 的排队信封等）：必须在记录成功
		// **之前**判定，否则账号会被记成健康、客户端却收到错误。
		//
		// JSON 读整段、SSE 只读首个事件：后者不能等流结束，否则「首 token 延迟」会变成
		// 「整段延迟」；两种路径读走的字节都会原样回放给下游 transformer。
		if classification, failed := classifyBusinessFailure(provider, upstreamResponse); failed {
			closeUpstreamResponse(upstreamResponse)
			return handler.businessFailureOutcome(
				request.Context(),
				provider,
				route,
				observation,
				classification,
			)
		}
		// 成功也要记账：否则运行态与仪表盘看不到这个账号在工作。
		handler.recordSuccess(request.Context(), route, observation)
		upstreamResponse.Body = &releaseBody{ReadCloser: upstreamResponse.Body, release: releaseLease}
		handedOff = true
		return attemptOutcome{
			response:     upstreamResponse,
			route:        route,
			observation:  observation,
			rewritten:    rewritten,
			provider:     provider.ID(),
			providerImpl: provider,
		}, false
	}
	failure := handler.recordHTTPFailure(request.Context(), provider, route, observation, upstreamResponse)
	if failure.edgeRejected {
		// 与账号无关的边缘拒绝：交付网关自己的 502，不透传上游拦截页（与 Node 同语义）。
		closeUpstreamResponse(upstreamResponse)
		return attemptOutcome{
			route:    route,
			provider: provider.ID(),
			failure: relayFailure{
				status:  http.StatusBadGateway,
				code:    "upstream_edge_rejected",
				message: "上游站点边缘拒绝了本次请求（与账号无关）",
			},
		}, false
	}
	// 「状态码不像成功、但其实是排队/容量」的失败（qoder 的 403 + 10605）由 Provider
	// 决定交付形态：原样透传 403 会让客户端按「网关拒绝」处理，而真实含义是稍后重试。
	if failure.classified {
		if presented, handled := presentHTTPStatusFailure(provider, upstreamResponse.StatusCode, failure.classification); handled {
			closeUpstreamResponse(upstreamResponse)
			return attemptOutcome{
				route:        route,
				provider:     provider.ID(),
				retryAccount: failure.retry,
				failureKind:  failure.classification.Kind(),
				failure: relayFailure{
					status:  presented.StatusCode,
					code:    presented.Code,
					message: presented.Message,
					header:  presented.Header,
				},
			}, failure.retry
		}
	}
	return attemptOutcome{
		response:     upstreamResponse,
		route:        route,
		observation:  observation,
		rewritten:    rewritten,
		provider:     provider.ID(),
		retryAccount: failure.retry,
		failureKind:  failure.classification.Kind(),
	}, failure.retry
}

// releaseBody 在上游响应体关闭时归还并发名额，保证流式/非流式都恰好释放一次。
type releaseBody struct {
	io.ReadCloser
	release func()
}

func (body *releaseBody) Close() error {
	err := body.ReadCloser.Close()
	if body.release != nil {
		body.release()
		body.release = nil
	}
	return err
}

// writeResponse 把上游响应交付给客户端。
//
// 客户端要非流式而上游只给流时在这里聚合；流式按**上游协议**分派：OpenAI 兼容上游
// 逐字节透传并逐事件刷新（reasoning_content / function_call / extra_fields 等富字段
// 因此原样保留），Anthropic 事件流交给 stream_anthropic.go 做事件级转换。
func (handler *Handler) writeResponse(
	response http.ResponseWriter,
	request *http.Request,
	outcome attemptOutcome,
	stream bool,
) {
	upstreamResponse := outcome.response
	// A provider transformer consumes an envelope or binary stream, not OpenAI SSE.
	// Close the final reader, whether or not the transformer accepted the response.
	defer func() { _ = upstreamResponse.Body.Close() }()
	copyResponseHeaders(response.Header(), upstreamResponse.Header)
	if outcome.retryAccount {
		response.Header().Set(gatewaycontract.RetryAccountHeader, gatewaycontract.RetryAccountValue)
	}
	// 与 Node 宿主及 Canonical 推理路径一致：声明实际服务的账号（覆盖上游同名 Header）。
	response.Header().Set(inferenceapi.ServedAccountRefHeader, outcome.route.AccountRef().String())
	response.Header().Set(inferenceapi.ServedProviderHeader, outcome.provider)
	if reqState, ok := upstreamretry.RequestStateFromContext(request.Context()); ok {
		applyRelay429ResponseHeaders(
			response.Header(),
			reqState,
			upstreamResponse.StatusCode == http.StatusTooManyRequests,
			handler.clock(),
		)
	}
	// 有损改写必须让客户端看得见：日志里有注解，但客户端不读日志。
	if len(outcome.rewritten.Degradations) > 0 {
		response.Header().Set(DegradationHeader, strings.Join(outcome.rewritten.Degradations, ","))
	}
	// Provider 可选接管响应（例如 qoder 的 SSE 信封、kiro 的二进制 event-stream）。
	//
	// 必须先于默认聚合：默认聚合把上游当 SSE 解析，遇到非 SSE 协议（kiro）会产出
	// 空的 chat.completion（model="unknown"），把真实响应洗成「模型没说话」。
	//
	// 交接后错误不能再被吞掉：非流式在写 header 之前失败时，客户端会收到 200 + 空 body，
	// 看起来像「成功但没回答」；流式已写出 header 时，至少要补一帧 OpenAI 兼容的 error，
	// 否则上游的额度/限流原因只存在于被丢弃的 error 里。
	if transformer, ok := outcome.providerImpl.(ResponseTransformer); ok {
		meter := handler.usageMeter(request.Context(), outcome.provider, outcome.route)
		tracker := &trackingResponseWriter{ResponseWriter: response, usage: meter.scanner}
		if handled, err := transformer.TransformResponse(tracker, upstreamResponse, stream); handled {
			if err != nil {
				gatewaytraffic.From(request.Context()).Failed("relay_transform_failed")
				writeTransformerError(response, tracker, err, stream)
			}
			meter.settle()
			return
		}
	}
	upstreamResponse.Body = handler.trackUsage(request.Context(), outcome.provider, outcome.route, upstreamResponse.Body)
	// 只有「客户端要非流式」且「上游是成功响应」才聚合。
	//
	// 上游错误响应绝不能进聚合器：那是一段 JSON 错误正文，按 SSE 解析会产出空的
	// chat.completion —— 等于把真实的 403/429 洗成「模型没说话」，客户端既看不到原因
	// 也拿不到可重试信号。错误响应与流式客户端一律逐字节交付上游原文。
	if !stream &&
		upstreamResponse.StatusCode >= http.StatusOK &&
		upstreamResponse.StatusCode < http.StatusMultipleChoices {
		payload, err := io.ReadAll(io.LimitReader(upstreamResponse.Body, handler.maxRequestBodyBytes+1))
		if err != nil {
			writeRelayError(response, http.StatusBadGateway, "relay_upstream_unavailable", "上游响应读取失败")
			return
		}
		payload = nonStreamPayload(
			upstreamResponse.Header,
			payload,
			AggregateOptions{
				Clock: handler.clock,
				// 本次尝试的模型就是客户端请求的模型：上游漏声明 model 时的兜底来源。
				RequestedModel: outcome.route.ModelID().String(),
			},
		)
		if len(payload) == 0 {
			writeRelayError(response, http.StatusBadGateway, "relay_upstream_unavailable", "上游响应为空")
			return
		}
		writeAggregatedPayload(response, upstreamResponse.StatusCode, payload)
		return
	}
	success := upstreamResponse.StatusCode >= http.StatusOK &&
		upstreamResponse.StatusCode < http.StatusMultipleChoices
	if success {
		response.Header().Set("Cache-Control", "no-cache")
		response.Header().Set("X-Accel-Buffering", "no")
		response.Header().Set("X-Content-Type-Options", "nosniff")
	}
	response.WriteHeader(upstreamResponse.StatusCode)
	if success {
		// 流式成功响应按**上游协议**分派：Anthropic 事件流必须逐事件转成 OpenAI
		// chunk（否则客户端收到 event: message_start，完全解析不了），OpenAI 兼容
		// 上游保持逐字节透传。错误响应不走这里——它是另一套形态，原样交付才能让
		// 客户端看到真实的 403/429 原因。
		writeUpstreamStream(response, upstreamResponse.Body, AggregateOptions{
			Clock:          handler.clock,
			RequestedModel: outcome.route.ModelID().String(),
		})
		return
	}
	_ = copyStreaming(response, upstreamResponse.Body)
}

// trackUsage 给响应体挂上用量旁路解析；没有用量端口时原样返回。
//
// 抽成独立方法是为了能直接单测「有没有真的挂上」——挂不上等于账本永远为空，
// 而这不会产生任何错误，只会在统计页表现为「Go 承接的请求没有用量」。
func (handler *Handler) trackUsage(
	ctx context.Context,
	provider string,
	route runtimecore.ModelRoute,
	body io.ReadCloser,
) io.ReadCloser {
	exchange := gatewaytraffic.From(ctx)
	if (handler.usage == nil && exchange == nil) || body == nil {
		return body
	}
	return &usageTee{source: body, usageMeter: handler.usageMeter(ctx, provider, route)}
}

func (handler *Handler) usageMeter(ctx context.Context, provider string, route runtimecore.ModelRoute) *usageMeter {
	exchange := gatewaytraffic.From(ctx)
	tee := newUsageMeter(func(usage inference.Usage) {
		if handler.usage != nil {
			handler.recordUsage(ctx, provider, route, usage)
		}
	})
	if exchange != nil {
		tee.failure = exchange.Failed
	}
	return tee
}

// recordUsage 结算一条透传请求的 token 用量。
//
// 失败只影响统计，不影响客户端已经收到的响应，因此写库错误在这里吞掉。
func (handler *Handler) recordUsage(
	ctx context.Context,
	provider string,
	route runtimecore.ModelRoute,
	usage inference.Usage,
) {
	if handler.usage == nil || !usage.IsValid() {
		return
	}
	// 档位与选号/诊断同源：问一次策略再带给记账，失败不影响用量事实。
	if handler.buckets != nil {
		if bucket, err := handler.buckets.QuotaBucket(
			ctx, provider, route.AccountRef(), route.ModelID(),
		); err == nil {
			ctx = inferencegateway.ContextWithQuotaBucket(ctx, bucket)
		}
	}
	// 流结束时请求可能已经取消；用量是事实，不能因为客户端断开就丢掉。
	_ = handler.usage.RecordAttemptUsage(context.WithoutCancel(ctx), route, usage)
}

// recordSuccess 记录一次成功尝试（成功也要记，否则运行态看不到账号在工作）。
func (handler *Handler) recordSuccess(
	ctx context.Context,
	route runtimecore.ModelRoute,
	observation accountcredentials.CredentialObservation,
) bool {
	success, err := inferencegateway.NewAttemptSuccess(handler.clock())
	if err != nil {
		return false
	}
	recorded, err := handler.attempts.RecordSuccess(ctx, route, observation, success)
	return err == nil && recorded
}

// recordTransportFailure 记录传输层失败（未拿到上游响应）。
func (handler *Handler) recordTransportFailure(
	ctx context.Context,
	route runtimecore.ModelRoute,
	observation accountcredentials.CredentialObservation,
	transportErr error,
) bool {
	classification, err := sharedfailure.ClassifyTransportError(transportErr)
	if err != nil {
		return false
	}
	return handler.recordClassification(ctx, route, observation, classification)
}

// recordHTTPFailure 记录上游 HTTP 失败，并返回「是否值得换号重试」与「是否为站点
// 边缘拒绝（与账号无关，调用方应合成网关 502 而不是透传拦截页）」。
//
// 观察器必须看到原始正文：按上限预读一次，再用 MultiReader 把同样的字节交付给调用方。
// isJSONContentType 只对 JSON 响应做业务失败嗅探（SSE 成功流不能提前读）。
func isJSONContentType(header http.Header) bool {
	if header == nil {
		return false
	}
	return strings.Contains(strings.ToLower(header.Get("Content-Type")), "json")
}

func isEventStreamContentType(header http.Header) bool {
	if header == nil {
		return false
	}
	return strings.Contains(strings.ToLower(header.Get("Content-Type")), "text/event-stream")
}

// httpFailureObservation 是一次非 2xx 上游失败的记账结论。
//
// classification 必须一并返回：Provider 可能把它交付成另一种状态码（排队 → 429），
// 只回一个「要不要换号」的布尔会把这条证据丢掉。
type httpFailureObservation struct {
	classification sharedfailure.Classification
	// classified 为 false 表示没有可用失败证据（分类不可用或正文读取失败）。
	classified bool
	// retry 表示这次失败值得换账号重试。
	retry bool
	// edgeRejected 表示站点边缘拒绝（与账号无关）。
	edgeRejected bool
}

func (handler *Handler) recordHTTPFailure(
	ctx context.Context,
	provider Provider,
	route runtimecore.ModelRoute,
	observation accountcredentials.CredentialObservation,
	response *http.Response,
) httpFailureObservation {
	if response == nil || response.Body == nil {
		return httpFailureObservation{}
	}
	originalBody := response.Body
	prefix, readErr := io.ReadAll(io.LimitReader(originalBody, sharedfailure.MaxErrorPayloadBytes+1))
	if readErr != nil {
		return httpFailureObservation{}
	}
	response.Body = &replayReadCloser{
		Reader: io.MultiReader(bytes.NewReader(prefix), originalBody),
		Closer: originalBody,
	}
	observedAt := handler.clock()
	classification, err := provider.ClassifyFailure(
		response.StatusCode,
		response.Header,
		prefix,
		observedAt,
	)
	if err != nil {
		// 没有失败证据（例如 2xx）或分类不可用：不换号，按上游原样交付。
		if tracker := relay429TrackerFromContext(ctx); tracker != nil {
			tracker.reqState.ClearExplicitRetryAfter()
		}
		return httpFailureObservation{}
	}
	// 分类与交付保持原策略；边缘拒绝只否决刷新证据，不能借 401 刷凭据。
	if _, edge := sharedfailure.ObserveEdgeRejection(response.StatusCode, response.Header, prefix); !edge {
		classification, err = classification.WithObservedHTTPStatus(response.StatusCode)
		if err != nil {
			if tracker := relay429TrackerFromContext(ctx); tracker != nil {
				tracker.reqState.ClearExplicitRetryAfter()
			}
			return httpFailureObservation{}
		}
	}
	classification = sharedfailure.AttachExplicitRetryAfter(classification, response.Header, observedAt)
	failure := httpFailureObservation{classification: classification, classified: true}
	// 站点边缘拒绝（WAF 拦截页 / 网关请求格式拒绝）与账号无关：分类是 NoStateChange，
	// 记账只留一次可观察的失败结果（不阻塞、不冷却、不换号），交付由调用方合成 502。
	failure.edgeRejected = classification.Kind() == runtimecore.FailureUpstreamEdgeRejected
	var receipt runtimecore.CooldownReceipt
	failure.retry, receipt = handler.recordClassificationWithReceipt(ctx, route, observation, classification)
	if tracker := relay429TrackerFromContext(ctx); tracker != nil {
		if attemptFail, failErr := attemptfailure.New(classification); failErr == nil {
			tracker.Record(ctx, provider.ID(), route, observation, attemptFail, receipt)
		} else {
			tracker.reqState.ClearExplicitRetryAfter()
		}
	}
	return failure
}

// recordClassification 写入运行态并给出换号建议。
func (handler *Handler) recordClassification(
	ctx context.Context,
	route runtimecore.ModelRoute,
	observation accountcredentials.CredentialObservation,
	classification sharedfailure.Classification,
) bool {
	retry, _ := handler.recordClassificationWithReceipt(ctx, route, observation, classification)
	return retry
}

func (handler *Handler) recordClassificationWithReceipt(
	ctx context.Context,
	route runtimecore.ModelRoute,
	observation accountcredentials.CredentialObservation,
	classification sharedfailure.Classification,
) (bool, runtimecore.CooldownReceipt) {
	failure, err := attemptfailure.New(classification)
	if err != nil {
		return false, runtimecore.CooldownReceipt{}
	}
	_, receipt, err := handler.attempts.RecordFailureWithReceipt(ctx, route, observation, failure)
	if err != nil {
		return false, runtimecore.CooldownReceipt{}
	}
	return retryableKind(classification.Kind()), receipt
}

// retryableKind 判断该失败是否值得换账号重试。
//
// 显式列出而不是从策略反推：只重试账号或单次上游通道相关的明确失败；凭据失效、
// 额度耗尽、账单/工作区停用与模型权限拒绝只排除当前账号/模型，不能把它们和所有
// 账号都无法修复的请求形状错误混为一谈。
func retryableKind(kind runtimecore.FailureKind) bool {
	switch kind {
	case runtimecore.FailureRateLimited,
		runtimecore.FailureModelOverloaded,
		runtimecore.FailureUpstreamUnavailable,
		runtimecore.FailureRequestTimeout,
		runtimecore.FailureCredentialRejected,
		runtimecore.FailureStaticCredentialRejected,
		runtimecore.FailureReauthenticationRequired,
		runtimecore.FailureQuotaExhausted,
		runtimecore.FailureBillingBlocked,
		runtimecore.FailureWorkspaceDeactivated,
		runtimecore.FailurePermissionDenied,
		runtimecore.FailureModelUnsupported,
		runtimecore.FailureRegionUnsupported:
		return true
	default:
		return false
	}
}

// copyResponseHeaders 复制上游响应头，去掉逐跳与长度字段（长度由本端决定）。
func copyResponseHeaders(destination, source http.Header) {
	for name, values := range source {
		canonical := textproto.CanonicalMIMEHeaderKey(name)
		if hopByHopResponseHeaders[canonical] {
			continue
		}
		for _, value := range values {
			destination.Add(canonical, value)
		}
	}
}

// trackingResponseWriter 记录是否已经向客户端写过 header/正文。
//
// 供应商接管响应后出错时，这个状态决定还能不能改状态码：已写 header 就只能补 SSE 错误帧。
type trackingResponseWriter struct {
	http.ResponseWriter
	usage       *usageScanner
	wroteHeader bool
	wroteBody   bool
}

func (writer *trackingResponseWriter) WriteHeader(statusCode int) {
	writer.wroteHeader = true
	writer.ResponseWriter.WriteHeader(statusCode)
}

func (writer *trackingResponseWriter) Write(payload []byte) (int, error) {
	writer.wroteHeader = true
	if len(payload) > 0 {
		writer.wroteBody = true
		if writer.usage != nil {
			if len(payload) > usageScanLimit && strings.HasPrefix(writer.Header().Get("Content-Type"), "application/json") && json.Valid(payload) {
				// A transformer can write one complete, large aggregated JSON response.
				// Observe it before the rolling SSE window would discard the beginning.
				writer.usage.observeAggregate(payload)
			} else {
				_, _ = writer.usage.Write(payload)
			}
		}
	}
	return writer.ResponseWriter.Write(payload)
}

func (writer *trackingResponseWriter) Flush() {
	if flusher, ok := writer.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// transformerError 是 Provider 可以实现的错误契约：把上游状态码与错误码带给网关。
type transformerError interface {
	UpstreamStatusCode() int
	UpstreamErrorCode() string
}

// writeTransformerError 把接管响应的失败映射成客户端可理解的错误。
//
// 未写 header：按上游语义给 429/502 + JSON 错误体。
// 已写 header：流式补一帧 error + [DONE]，非流式只能结束（正文已经发出，无法回滚）。
func writeTransformerError(
	response http.ResponseWriter,
	tracker *trackingResponseWriter,
	err error,
	stream bool,
) {
	status := http.StatusBadGateway
	code := "relay_upstream_error"
	message := "上游返回错误"
	if typed, ok := err.(transformerError); ok {
		switch typed.UpstreamStatusCode() {
		case http.StatusTooManyRequests:
			status = http.StatusTooManyRequests
		case http.StatusUnauthorized, http.StatusForbidden:
			status = http.StatusBadGateway
		}
		if value := strings.TrimSpace(typed.UpstreamErrorCode()); value != "" {
			code = value
		}
		message = err.Error()
	}
	if !tracker.wroteHeader {
		writeRelayError(response, status, code, message)
		return
	}
	if !stream {
		return
	}
	// 流已经开了：只能补错误帧，保证客户端拿到明确失败而不是无声截断。
	payload, marshalErr := json.Marshal(map[string]any{
		"error": map[string]any{"code": code, "message": message},
	})
	if marshalErr != nil {
		return
	}
	_, _ = response.Write([]byte("data: " + string(payload) + "\n\n"))
	_, _ = response.Write([]byte("data: [DONE]\n\n"))
	if flusher, ok := response.(http.Flusher); ok {
		flusher.Flush()
	}
}

// copyStreaming 逐块回写并刷新，保证 SSE 事件按到达顺序即时可见。
func copyStreaming(destination http.ResponseWriter, source io.Reader) error {
	buffer := make([]byte, 32*1024)
	for {
		read, readErr := source.Read(buffer)
		if read > 0 {
			if _, writeErr := destination.Write(buffer[:read]); writeErr != nil {
				return writeErr
			}
			if flusher, ok := destination.(http.Flusher); ok {
				flusher.Flush()
			}
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}

// hopByHopResponseHeaders 是不得跨网关转发的响应头。
var hopByHopResponseHeaders = map[string]bool{
	"Connection":          true,
	"Keep-Alive":          true,
	"Proxy-Authenticate":  true,
	"Proxy-Authorization": true,
	"Proxy-Connection":    true,
	"Te":                  true,
	"Trailer":             true,
	"Transfer-Encoding":   true,
	"Upgrade":             true,
	"Content-Length":      true,
}

// replayReadCloser 让预读过的正文可以再被完整读取。
type replayReadCloser struct {
	io.Reader
	io.Closer
}
