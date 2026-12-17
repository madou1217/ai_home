// Package claudenativerelay 透传官方 Claude Runtime 已证明的 Messages 请求。
//
// 该入站适配器不解析或重编码正文，只替换数据库凭据并过滤逐跳 Header。
package claudenativerelay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/madou1217/ai_home/application/accountrouting"
	"github.com/madou1217/ai_home/internal/transport/http/inferenceapi"
	"github.com/madou1217/ai_home/internal/transport/http/relayegress"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/accountcredentials"
	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/application/clientkeystats"
	"github.com/madou1217/ai_home/application/gatewaytraffic"
	"github.com/madou1217/ai_home/application/inferencegateway"
	"github.com/madou1217/ai_home/application/upstreamretry"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	claudeauth "github.com/madou1217/ai_home/core/accounts/claude"
	"github.com/madou1217/ai_home/internal/adapters/attemptfailure"
	"github.com/madou1217/ai_home/internal/adapters/claude/transportpolicy"
	claudefailure "github.com/madou1217/ai_home/internal/adapters/claude/upstreamfailure"
	"github.com/madou1217/ai_home/internal/adapters/clientversion"
	sharedfailure "github.com/madou1217/ai_home/internal/adapters/upstreamfailure"
	"github.com/madou1217/ai_home/internal/adapters/upstreamfailure/configured"
	gatewaycontract "github.com/madou1217/ai_home/internal/contracts/claudegateway"
)

const (
	// Path 与官方 Claude SDK 的 Messages 请求路径保持一致。
	Path = "/v1/messages"
	// MaxRequestBodyBytes 给原生 JSON 请求设置明确的内存外传上限。
	MaxRequestBodyBytes int64 = 16 * 1024 * 1024
	// officialMessagesEndpoint 是订阅 OAuth 唯一允许的真实目标。
	officialMessagesEndpoint = claudeauth.DefaultAPIBaseURL + Path
	// oauthBeta 是 Relay 根据数据库官方 OAuth 凭据补充的稳定认证 beta。
	oauthBeta = "oauth-2025-04-20"
	// nativeBetaQuery 是当前官方 Claude Code/SDK 的原生 Messages 查询合同。
	nativeBetaQuery = "beta=true"
	// maxRelayAttempts 与 Canonical 编排的上游尝试上限保持一致。
	//
	// 账号池很大时不设上限会让单个请求长时间打转，客户端只观察到超时。
	maxRelayAttempts = 4
)

var (
	// ErrInvalidDependencies 表示 Handler 缺少任一必需外部端口或时钟。
	ErrInvalidDependencies = errors.New("Claude Native Relay 依赖无效")
	// ErrUnsupportedCredential 表示目标账号不是官方 Claude OAuth。
	ErrUnsupportedCredential = errors.New("Claude Native Relay 凭据不受支持")
)

// Authorizer 从本地可信租约中解析唯一 AccountRef。
type Authorizer interface {
	Authorize(
		request *http.Request,
	) (accountcore.AccountRef, runtimecore.ModelID, bool)
}

// CredentialResolver 延迟读取并刷新目标账号凭据。
type CredentialResolver interface {
	ResolveObservedCredentialBinding(
		ctx context.Context,
		accountRef accountcore.AccountRef,
	) (
		accountapp.CredentialBinding,
		accountcredentials.CredentialObservation,
		error,
	)
	inferencegateway.CredentialObservationVerifier
}

// HTTPClient 与 AccountEgress 来自共享端口：relaycore 与 Native Relay
// 使用同一套「按账号取上游客户端」的语义，宿主实现只写一次。
type HTTPClient = relayegress.HTTPClient

type AccountEgress = relayegress.AccountEgress

// Dependencies 集中声明 Native Relay 的鉴权、凭据、传输和运行态端口。
type Dependencies struct {
	EffortPolicies accountrouting.RelayEffortPolicySource
	Authorizer     Authorizer
	// Accounts 在没有租约时按调度顺序提供账号；为空表示只服务租约调用方。
	Accounts AccountSource
	// Fallback 承接透传服务不了的请求，通常是 Canonical 推理入口。
	//
	// 没有它就必须在此拒绝，而跨协议请求（Messages 客户端 + 非 claude 模型）
	// 本就该由 Canonical 承载——透传只会说 Anthropic 一种线协议。
	Fallback    http.Handler
	Credentials CredentialResolver
	Client      HTTPClient
	// AccountEgress 可选：按账号出口绑定切换本次上游请求的客户端。
	// 为空表示沿用 Client（未接账号出口的既有装配）。
	AccountEgress      AccountEgress
	Attempts           inferencegateway.AttemptRecorder
	ModelRefreshes     inferencegateway.ModelRefreshScheduler
	Upstream429Retries *upstreamretry.Controller
	Clock              func() time.Time
	// Rules 可选：账号自定义上游错误规则求值端口。为 nil 表示 Go 未承接该能力，
	// 分类完全由内置观察器决定（与不接入规则时逐字节一致）。
	Rules configured.Rules
	// StreamDisconnects 接收流中途断开的低敏诊断；可为空，见 stream_disconnect.go。
	StreamDisconnects func(StreamDisconnect)
	// Upstream 把凭据投影成原生 Messages 上游（官方 OAuth 或厂商兼容端点）。
	// 为空时使用默认链，保持既有装配可用。
	Upstream transportpolicy.MessagesUpstream
	// ClientVersions 提供跨协议补齐官方身份时自报的 Claude Code 版本。
	//
	// 为空时不下发版本头：写死版本会随官方 CLI 升级而过时，反而暴露成非官方客户端。
	ClientVersions clientversion.Source
}

// Handler 编排可信账号绑定、原始请求透传和响应流回写。
type Handler struct {
	effortPolicies     accountrouting.RelayEffortPolicySource
	authorizer         Authorizer
	accounts           AccountSource
	fallback           http.Handler
	credentials        CredentialResolver
	client             HTTPClient
	accountEgress      AccountEgress
	attempts           *inferencegateway.ObservedAttemptRecorder
	modelRefreshes     inferencegateway.ModelRefreshScheduler
	upstream429Retries *upstreamretry.Controller
	clock              func() time.Time
	rules              configured.Rules
	disconnects        func(StreamDisconnect)
	upstream           transportpolicy.MessagesUpstream
	// clientVersions 提供补齐官方身份时自报的版本；为空表示不下发版本头。
	clientVersions clientversion.Source
}

// NewHandler 创建默认失败关闭的 Claude Native Relay。
func NewHandler(dependencies Dependencies) (*Handler, error) {
	if dependencies.Authorizer == nil ||
		dependencies.Credentials == nil ||
		dependencies.Client == nil ||
		dependencies.Attempts == nil ||
		dependencies.ModelRefreshes == nil ||
		dependencies.Clock == nil {
		return nil, ErrInvalidDependencies
	}
	upstream := dependencies.Upstream
	if upstream == nil {
		upstream = transportpolicy.NewDefaultMessagesUpstream()
	}
	attempts, err := inferencegateway.NewObservedAttemptRecorder(
		dependencies.Attempts,
		dependencies.Credentials,
	)
	if err != nil {
		return nil, ErrInvalidDependencies
	}
	return &Handler{
		effortPolicies:     dependencies.EffortPolicies,
		authorizer:         dependencies.Authorizer,
		accounts:           dependencies.Accounts,
		fallback:           dependencies.Fallback,
		credentials:        dependencies.Credentials,
		client:             dependencies.Client,
		accountEgress:      dependencies.AccountEgress,
		attempts:           attempts,
		modelRefreshes:     dependencies.ModelRefreshes,
		upstream429Retries: dependencies.Upstream429Retries,
		clock:              dependencies.Clock,
		rules:              dependencies.Rules,
		disconnects:        dependencies.StreamDisconnects,
		upstream:           upstream,
		clientVersions:     dependencies.ClientVersions,
	}, nil
}

// ServeHTTP 在触网前完成租约鉴权、HTTP 合同和凭据类型校验。
func (handler *Handler) ServeHTTP(
	response http.ResponseWriter,
	request *http.Request,
) {
	// Carry the remote execution session id through the whole attempt so usage
	// recorded on success/failure can be attributed to that session.
	request = request.WithContext(clientkeystats.WithRemoteSession(
		request.Context(), request.Header.Get(clientkeystats.RemoteSessionHeader),
	))
	if handler == nil ||
		handler.authorizer == nil ||
		handler.credentials == nil ||
		handler.client == nil ||
		handler.attempts == nil ||
		handler.modelRefreshes == nil ||
		handler.clock == nil {
		writeRelayError(
			response,
			http.StatusServiceUnavailable,
			"relay_unavailable",
			"Claude Native Relay 当前不可用",
		)
		return
	}
	source, leased := handler.resolveAccountSource(request)
	if source == nil {
		// 既无租约也无调度来源：保持既有契约，明确要求 Relay Token。
		writeRelayError(
			response,
			http.StatusUnauthorized,
			"unauthorized",
			"需要有效的 Claude Relay Token",
		)
		return
	}
	// 无租约调用方走的是「能透传就透传」，不满足合同时交回 Canonical，而不是
	// 拒绝——跨协议请求（Messages 客户端 + 非 claude 模型）本就该由 Canonical
	// 承载，透传只会说 Anthropic 一种线协议。
	if leased {
		if !validRelayRequest(response, request) {
			return
		}
	} else if !relayContractSatisfied(request) {
		handler.delegate(response, request, nil)
		return
	}
	body, modelID, stream, err := readNativeRequest(request)
	if err != nil {
		if !leased {
			handler.delegate(response, request, body)
			return
		}
		writeRelayError(
			response,
			http.StatusBadRequest,
			"invalid_relay_request",
			"Claude Relay 请求无效",
		)
		return
	}
	// Canonical 回退必须使用客户端原文；透传所需的 Claude Code
	// 身份只属于 Native OAuth 线协议，不能污染其它 Provider。
	gatewaytraffic.From(request.Context()).Requested(modelID.String(), "")
	canonicalBody := body
	// gateway.attempt 由 Canonical Coordinator 执行；字节透传路径没有该中间件时，
	// 把请求交给 Canonical 执行同一代插件，而不是让插件静默不执行。
	// 此时还没打开账号游标、没有联系上游，交给 Canonical 不产生重复副作用。
	if inferenceapi.RequiresAttemptMiddleware(request.Context()) {
		handler.delegate(response, request, canonicalBody)
		return
	}
	// 订阅额度按 Claude Code 客户端判定，缺身份的请求会被上游按限流拒绝。
	//
	// 但补齐只对**非原生客户端**做：真实 Claude Code 自带身份，对其正文做任何
	// 序列化往返都会改变字段顺序与数值表示，把「透传」偷换成「重建」——那正是
	// Relay 存在的意义所在。
	if !hasNativeClaudeHeaders(request.Header) {
		body = ensureOfficialIdentityBody(body)
	}
	request = request.WithContext(accountrouting.WithRelayPayloadEffort(request.Context(), canonicalBody))
	cursor, err := source.Accounts(request.Context(), modelID)
	if err != nil || cursor == nil {
		if !leased {
			// 该模型没有可透传的 claude 账号，交回 Canonical 按跨协议处理。
			handler.delegate(response, request, canonicalBody)
			return
		}
		writeRelayError(
			response,
			http.StatusServiceUnavailable,
			"relay_account_unavailable",
			"Claude Relay 账号当前不可用",
		)
		return
	}

	reqCtx, reqState := upstreamretry.EnsureRequestState(request.Context())
	pinned := isClaudeRequestPinned(request, leased)
	tracker := &claudeRelay429Tracker{
		pinned:     pinned,
		reqState:   reqState,
		controller: handler.upstream429Retries,
	}
	request = request.WithContext(withClaudeRelay429Tracker(reqCtx, tracker))

	// 尝试循环：只要客户端还没收到任何字节，可重试失败就换号重发。
	//
	// 每次只保留最新一次结果，被取代的上游连接立即关闭；耗尽时把最后一次真实
	// 上游响应原样交付，绝不合成网关自有错误——把真实 429/529 洗成 502 会让
	// 客户端按「网关故障」立即重试，与限流要求的退避语义相反。
	outcome := attemptOutcome{}
	attempted := false
	for range maxRelayAttempts {
		accountRef, found, nextErr := cursor.Next(request.Context())
		if nextErr != nil || !found {
			break
		}
		if handler.effortPolicies != nil && !handler.effortPolicies.RelayEffortAllowed(accountRef, modelID, accountrouting.RelayEffort(request.Context())) {
			continue
		}
		attempted = true
		next, retry := handler.attemptRelay(request, accountRef, modelID, body)
		outcome.closeResponse()
		outcome = next
		if !retry {
			break
		}
	}
	if tracker.HasCandidates() && (outcome.response == nil || outcome.response.StatusCode < 200 || outcome.response.StatusCode >= 300) {
		var cancelled bool
		outcome, cancelled = handler.runClaude429RetryLoop(
			request,
			source,
			modelID,
			body,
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
	if outcome.response == nil {
		if !leased && !attempted {
			// 调度器可能返回一个空游标（例如模型只由 Codex
			// 提供）；这不是 Relay 失败，应该交回 Canonical 选路。
			handler.delegate(response, request, canonicalBody)
			return
		}
		if !leased && outcome.credentialUnfit {
			// 该账号不是官方端点上的订阅 OAuth，透传承载不了；连同账号选择
			// 一起交回 Canonical，避免重新征召打乱公平轮转。
			handler.delegatePinned(
				response,
				request,
				canonicalBody,
				outcome.route.AccountRef(),
			)
			return
		}
		failure := outcome.failure
		if !failure.hasFailure() {
			failure = relayFailure{
				status:  http.StatusServiceUnavailable,
				code:    "relay_account_unavailable",
				message: "Claude Relay 账号当前不可用",
			}
		}
		if attempted && outcome.retryAccount {
			response.Header().Set(
				gatewaycontract.RetryAccountHeader,
				gatewaycontract.RetryAccountValue,
			)
		}
		writeRelayError(response, failure.status, failure.code, failure.message)
		return
	}
	upstreamResponse := outcome.response
	route := outcome.route
	observation := outcome.observation
	defer upstreamResponse.Body.Close()
	retryAccount := outcome.retryAccount

	// Native SSE 会跨越 Host 的绝对写超时。这里不设一次性延长，而是把整条透传流
	// 交给「空闲刷新 + 总时长兜底」策略：只要上游持续产出事件就保持连接（见 G3）。
	deadline := inferenceapi.NewStreamDeadline(response)
	deadline.Refresh()
	copyResponseHeaders(response.Header(), upstreamResponse.Header)
	if shouldObserveNativeStream(upstreamResponse.Header, stream) {
		// Native SSE 字节保持透传，但代理控制属于网关出站边界：必须允许逐事件
		// 交付，不能继承上游缺失或含糊的缓存策略。
		response.Header().Set("Cache-Control", "no-cache")
		response.Header().Set("X-Accel-Buffering", "no")
		response.Header().Set("X-Content-Type-Options", "nosniff")
	} else if response.Header().Get("Cache-Control") == "" {
		// 非流式模型输出不得被中间代理缓存；上游已声明时尊重上游。
		response.Header().Set("Cache-Control", "no-store")
	}
	if retryAccount {
		// 内部换号标记只能由当前 Server 分类生成，不能信任上游同名 Header。
		response.Header().Set(
			gatewaycontract.RetryAccountHeader,
			gatewaycontract.RetryAccountValue,
		)
	}
	// 与 Node 宿主及 Canonical 推理路径一致：声明实际服务的账号（覆盖上游同名 Header）。
	response.Header().Set(inferenceapi.ServedAccountRefHeader, route.AccountRef().String())
	response.Header().Set(inferenceapi.ServedProviderHeader, "claude")
	applyClaude429ResponseHeaders(
		response.Header(),
		reqState,
		upstreamResponse.StatusCode == http.StatusTooManyRequests,
		handler.clock(),
	)
	if handler.upstream429Retries != nil && upstreamResponse.StatusCode == http.StatusTooManyRequests {
		retries, _ := reqState.Summary()
		outcomeLabel := "exhausted"
		if retries == 0 {
			outcomeLabel = "aborted"
		}
		outcomeProviderID := strings.TrimSpace(observation.ProviderID())
		if outcomeProviderID == "" {
			outcomeProviderID = claudeauth.ProviderID
		}
		handler.upstream429Retries.ReportOutcome(reqState, "claude_native_relay", outcomeProviderID, route.AccountRef().String(), outcomeLabel, upstreamretry.AbortNone)
	}
	response.WriteHeader(upstreamResponse.StatusCode)
	var copyStartedAt time.Time
	if handler.disconnects != nil {
		// 只有需要诊断时才读时钟，不改变运行态记账使用的时钟序列。
		copyStartedAt = handler.clock()
	}
	copyResult := responseCopyResult{}
	streamObservation := nativeStreamObservation{}
	if shouldObserveNativeStream(upstreamResponse.Header, stream) &&
		upstreamResponse.StatusCode >= http.StatusOK &&
		upstreamResponse.StatusCode < http.StatusMultipleChoices {
		copyResult, streamObservation = copyAndObserveNativeStream(
			response,
			upstreamResponse.Body,
			upstreamResponse.Header,
			handler.clock,
			deadline,
			handler.rules,
			string(route.AccountRef()),
		)
	} else {
		// 非流式 JSON 响应：旁路保留有界前缀，只为读取顶层 usage，不影响透传。
		capture := &boundedCapture{limit: nonStreamUsageCaptureLimit}
		copyResult = copyResponseBody(
			response,
			io.TeeReader(upstreamResponse.Body, capture),
			deadline,
		)
		if !capture.truncated {
			streamObservation.usage.observe(capture.buffer.Bytes())
		}
	}
	handler.reportDisconnect(route, copyStartedAt, copyResult, streamObservation)
	if upstreamResponse.StatusCode < http.StatusOK ||
		upstreamResponse.StatusCode >= http.StatusMultipleChoices {
		return
	}
	if streamObservation.failed {
		gatewaytraffic.From(request.Context()).Failed(streamObservation.failure.ResponseFailure().Code())
		handler.recordFailure(
			request.Context(),
			route,
			observation,
			streamObservation.failure,
		)
		return
	}
	// Claude Code 读到最终答案后可能立即断开下游连接。上游已经完整结束（观察到
	// message_stop）时，用量仍属于本次尝试，不能因为下游取消而丢掉归属。
	if copyResult.downstreamErr != nil && !streamObservation.completed {
		return
	}
	if copyResult.upstreamErr != nil && !streamObservation.completed {
		gatewaytraffic.From(request.Context()).Failed("upstream_stream_interrupted")
		handler.recordIncompleteStreamFailure(
			request.Context(),
			route,
			observation,
			copyResult.upstreamErr,
		)
		return
	}
	happenedAt := handler.clock()
	if streamObservation.completed && !streamObservation.completedAt.IsZero() {
		happenedAt = streamObservation.completedAt
	}
	success, err := inferencegateway.NewAttemptSuccess(happenedAt)
	if usage, ok := streamObservation.usage.canonical(); ok && err == nil {
		success = success.WithUsage(usage)
	}
	if err == nil {
		_, _ = handler.attempts.RecordSuccess(
			context.WithoutCancel(request.Context()),
			route,
			observation,
			success,
		)
	}
}

// readNativeRequest 有界保存原始 JSON，并只解析顶层真实模型用于租约复核。
func readNativeRequest(
	request *http.Request,
) ([]byte, runtimecore.ModelID, bool, error) {
	if request == nil || request.Body == nil {
		return nil, "", false, ErrUnsupportedCredential
	}
	body, err := io.ReadAll(io.LimitReader(
		request.Body,
		MaxRequestBodyBytes+1,
	))
	_ = request.Body.Close()
	if err != nil || len(body) == 0 || int64(len(body)) > MaxRequestBodyBytes {
		return nil, "", false, ErrUnsupportedCredential
	}
	var envelope struct {
		Model  string `json:"model"`
		Stream bool   `json:"stream"`
	}
	// 解析失败时仍返回原始正文：调用方可能要把请求交回 Canonical，
	// 丢掉正文会让下游读到空请求体，错误从「模型无效」变成「请求为空」。
	if json.Unmarshal(body, &envelope) != nil {
		return body, "", false, ErrUnsupportedCredential
	}
	modelID, err := runtimecore.NewModelID(envelope.Model)
	if err != nil {
		return body, "", false, err
	}
	return body, modelID, envelope.Stream, nil
}

// recordHTTPFailure 保留原始错误正文，同时记录精确账号模型运行态。
//
// 第二个返回值表示「站点边缘拒绝」（WAF 拦截页 / 网关请求格式拒绝，与账号无关）：
// 调用方应合成网关 502 而不是透传拦截页，也不换号（换号只会拿到同一张拦截页）。
func (handler *Handler) recordHTTPFailure(
	ctx context.Context,
	route runtimecore.ModelRoute,
	credentialObservation accountcredentials.CredentialObservation,
	response *http.Response,
) (retry bool, edgeRejected bool) {
	if ctx == nil || response == nil || response.Body == nil {
		return false, false
	}
	originalBody := response.Body
	// 账号自定义规则与内置观察器必须看到同一份原始正文：按观察器的同一上限预读
	// 一次，再把它同时交给分类器和调用方（MultiReader 保证交付字节不变）。
	prefix, readErr := io.ReadAll(io.LimitReader(originalBody, sharedfailure.MaxErrorPayloadBytes+1))
	if readErr != nil {
		return false, false
	}
	observation := *response
	observation.Body = io.NopCloser(bytes.NewReader(prefix))
	response.Body = &replayReadCloser{
		Reader: io.MultiReader(bytes.NewReader(prefix), originalBody),
		Closer: originalBody,
	}
	observedAt := handler.clock()
	classification, err := configured.ClassifyHTTPWithRules(
		handler.rules,
		string(route.AccountRef()),
		response.StatusCode,
		response.Header,
		prefix,
		observedAt,
		func() (sharedfailure.Classification, error) {
			return claudefailure.ObserveHTTP(&observation, observedAt)
		},
	)
	if err != nil {
		if tracker := claudeRelay429TrackerFromContext(ctx); tracker != nil {
			tracker.reqState.ClearExplicitRetryAfter()
		}
		return false, false
	}
	// 站点边缘拒绝（WAF 拦截页 / 网关请求格式拒绝）与账号无关：分类是 NoStateChange，
	// 记账只留一次可观察的失败结果（不阻塞、不冷却、不换号），交付由调用方合成 502。
	edgeRejected = classification.Kind() == runtimecore.FailureUpstreamEdgeRejected
	failure, err := attemptfailure.New(classification)
	if err != nil {
		if tracker := claudeRelay429TrackerFromContext(ctx); tracker != nil {
			tracker.reqState.ClearExplicitRetryAfter()
		}
		return false, false
	}
	var receipt runtimecore.CooldownReceipt
	retry, receipt = handler.recordFailureWithReceipt(ctx, route, credentialObservation, failure)
	if tracker := claudeRelay429TrackerFromContext(ctx); tracker != nil {
		tracker.Record(ctx, route, credentialObservation, failure, receipt)
	}
	return retry, edgeRejected
}

// recordTransportFailure 使用稳定 Go 错误身份记录尚未收到响应的失败。
func (handler *Handler) recordTransportFailure(
	ctx context.Context,
	route runtimecore.ModelRoute,
	observation accountcredentials.CredentialObservation,
	err error,
) bool {
	failure, classifyErr := attemptfailure.NewTransport(err)
	if classifyErr != nil {
		return false
	}
	return handler.recordFailure(ctx, route, observation, failure)
}

// recordIncompleteStreamFailure 记录上游在完成事件前断开的流。
func (handler *Handler) recordIncompleteStreamFailure(
	ctx context.Context,
	route runtimecore.ModelRoute,
	observation accountcredentials.CredentialObservation,
	err error,
) {
	failure, classifyErr := attemptfailure.NewIncompleteStream(err)
	if classifyErr == nil {
		handler.recordFailure(ctx, route, observation, failure)
	}
}

// reportDisconnect 在流未完成而任一侧断开时通知诊断观察器。
func (handler *Handler) reportDisconnect(
	route runtimecore.ModelRoute,
	startedAt time.Time,
	result responseCopyResult,
	observation nativeStreamObservation,
) {
	if handler.disconnects == nil || observation.completed {
		return
	}
	event := StreamDisconnect{
		Model:      route.ModelID().String(),
		AccountRef: route.AccountRef().String(),
		Elapsed:    handler.clock().Sub(startedAt),
	}
	switch {
	case result.downstreamErr != nil:
		event.Side = StreamDisconnectClient
		event.Error = disconnectErrorText(result.downstreamErr)
	case result.upstreamErr != nil:
		event.Side = StreamDisconnectUpstream
		event.Error = disconnectErrorText(result.upstreamErr)
	default:
		return
	}
	handler.disconnects(event)
}

// recordFailure 统一提交运行态，并在模型不支持时旁路刷新模型目录。
func (handler *Handler) recordFailure(
	ctx context.Context,
	route runtimecore.ModelRoute,
	observation accountcredentials.CredentialObservation,
	failure inferencegateway.AttemptFailure,
) bool {
	retry, _ := handler.recordFailureWithReceipt(ctx, route, observation, failure)
	return retry
}

func (handler *Handler) recordFailureWithReceipt(
	ctx context.Context,
	route runtimecore.ModelRoute,
	observation accountcredentials.CredentialObservation,
	failure inferencegateway.AttemptFailure,
) (bool, runtimecore.CooldownReceipt) {
	if !failure.IsValid() || handler.attempts == nil {
		return false, runtimecore.CooldownReceipt{}
	}
	recorded, receipt, err := handler.attempts.RecordFailureWithReceipt(
		ctx,
		route,
		observation,
		failure,
	)
	if err != nil {
		return false, runtimecore.CooldownReceipt{}
	}
	if recorded && failure.RuntimeKind() == runtimecore.FailureModelUnsupported {
		_ = handler.modelRefreshes.ScheduleModelRefresh(
			ctx,
			route.AccountRef(),
			claudeauth.ProviderID,
		)
	}
	// 凭据已变化或暂时无法验证时只跳过状态写（receipt 为零值，fail-closed）；真实上游失败是否换号不变。
	return failure.ResponseFailure().Retryable(), receipt
}

// replayReadCloser 先回放 Observer 已读取的前缀，再继续读取原始响应。
type replayReadCloser struct {
	io.Reader
	io.Closer
}

// validRelayRequest 校验不会改变原始正文的 HTTP 外层合同。
func validRelayRequest(
	response http.ResponseWriter,
	request *http.Request,
) bool {
	if request == nil || request.URL == nil || request.URL.Path != Path {
		writeRelayError(
			response,
			http.StatusNotFound,
			"route_not_found",
			"Claude Relay 路由不存在",
		)
		return false
	}
	if request.Method != http.MethodPost {
		response.Header().Set("Allow", http.MethodPost)
		writeRelayError(
			response,
			http.StatusMethodNotAllowed,
			"method_not_allowed",
			"Claude Relay 只接受 POST",
		)
		return false
	}
	if request.URL.ForceQuery ||
		request.URL.RawQuery != "" &&
			request.URL.RawQuery != nativeBetaQuery {
		writeRelayError(
			response,
			http.StatusBadRequest,
			"unexpected_query",
			"Claude Relay 不接受查询参数",
		)
		return false
	}
	mediaType, _, err := mime.ParseMediaType(
		request.Header.Get("Content-Type"),
	)
	if err != nil || mediaType != "application/json" {
		writeRelayError(
			response,
			http.StatusUnsupportedMediaType,
			"unsupported_media_type",
			"Claude Relay 只接受 application/json",
		)
		return false
	}
	if !hasNativeClaudeHeaders(request.Header) {
		writeRelayError(
			response,
			http.StatusBadRequest,
			"invalid_native_client_headers",
			"Claude Relay 缺少原生客户端标识",
		)
		return false
	}
	if request.Body == nil || request.ContentLength <= 0 {
		writeRelayError(
			response,
			http.StatusLengthRequired,
			"content_length_required",
			"Claude Relay 需要明确的 Content-Length",
		)
		return false
	}
	if request.ContentLength > MaxRequestBodyBytes {
		writeRelayError(
			response,
			http.StatusRequestEntityTooLarge,
			"request_too_large",
			"Claude Relay 请求体超过上限",
		)
		return false
	}
	return true
}

// hasNativeClaudeHeaders 验证稳定外层标识，不尝试生成或替代 attestation。
func hasNativeClaudeHeaders(header http.Header) bool {
	sessionID := header.Get("X-Claude-Code-Session-Id")
	return header.Get("x-app") == "cli" &&
		strings.HasPrefix(header.Get("User-Agent"), "claude-cli/") &&
		header.Get("anthropic-version") != "" &&
		header.Get("anthropic-beta") != "" &&
		validNativeSessionID(sessionID)
}

// validNativeSessionID 拒绝空白和控制字符，但不绑定官方未来的 ID 格式。
func validNativeSessionID(sessionID string) bool {
	return sessionID != "" &&
		len(sessionID) <= 128 &&
		strings.TrimSpace(sessionID) == sessionID &&
		!strings.ContainsAny(sessionID, " \t\r\n")
}

// containsHeaderToken 在多个逗号分隔 Header 中查找精确 beta。
func containsHeaderToken(values []string, expected string) bool {
	for _, value := range values {
		for token := range strings.SplitSeq(value, ",") {
			if strings.TrimSpace(token) == expected {
				return true
			}
		}
	}
	return false
}

// buildUpstreamRequest 保留原始 Body 和安全 Header，只替换为投影后的上游认证。
func buildUpstreamRequest(
	incoming *http.Request,
	target transportpolicy.MessagesTarget,
) (*http.Request, error) {
	if incoming == nil ||
		incoming.Body == nil ||
		!target.IsValid() {
		return nil, ErrUnsupportedCredential
	}
	upstream, err := http.NewRequestWithContext(
		incoming.Context(),
		http.MethodPost,
		target.Endpoint,
		incoming.Body,
	)
	if err != nil {
		return nil, fmt.Errorf("创建 Claude Relay 上游请求失败: %w", err)
	}
	// 只会到达这里的非空查询已由入站合同限定为 beta=true。
	upstream.URL.RawQuery = incoming.URL.RawQuery
	upstream.ContentLength = incoming.ContentLength
	copyRequestHeaders(upstream.Header, incoming.Header)
	upstream.Header.Set(target.HeaderName, target.HeaderValue)
	if target.OAuthBeta {
		ensureOAuthBeta(upstream.Header)
	}
	// 上游一律返回未压缩字节：流观察器必须读明文 SSE 才能分类失败/完成。透传客户端
	// 的 gzip/br 协商时，观察器面对压缩字节会误判 malformed（并给正常账号记失败），
	// 旧实现还会因此截断下游，Claude Code 报 ZlibError。压缩对 SSE 收益也很小。
	upstream.Header.Set("Accept-Encoding", "identity")
	return upstream, nil
}

// ensureOAuthBeta 只补充数据库凭据已经证明的 OAuth 认证能力，不改写原生
// Runtime 提供的其他 beta 或正文 attestation。
func ensureOAuthBeta(header http.Header) {
	if containsHeaderToken(header.Values("anthropic-beta"), oauthBeta) {
		return
	}
	header.Add("anthropic-beta", oauthBeta)
}

// closeUpstreamResponse 关闭错误路径中非空的上游响应。
func closeUpstreamResponse(response *http.Response) {
	if response != nil && response.Body != nil {
		_ = response.Body.Close()
	}
}
