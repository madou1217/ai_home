package inferencegateway

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/accountcredentials"
	accountapp "github.com/madou1217/ai_home/application/accounts"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	"github.com/madou1217/ai_home/core/failureprovenance"
	"github.com/madou1217/ai_home/core/inference"
)

var (
	// ErrInvalidInvocation 表示请求、路由、账号和凭据身份不一致。
	ErrInvalidInvocation = errors.New("上游推理调用无效")
	// ErrInvalidAttemptFailure 表示公开失败和运行态分类不完整。
	ErrInvalidAttemptFailure = errors.New("上游推理失败无效")
	// ErrInvalidAttemptSuccess 表示成功发生时间无法稳定参与运行态时序判断。
	ErrInvalidAttemptSuccess = errors.New("上游推理成功无效")
	// ErrInvalidAttemptResult 表示上游没有返回明确成功或失败结果。
	ErrInvalidAttemptResult = errors.New("上游推理结果无效")
	// ErrInvalidUpstreamAdapter 表示上游 Adapter 缺失或协议无效。
	ErrInvalidUpstreamAdapter = errors.New("上游协议 Adapter 无效")
	// ErrDuplicateUpstreamProtocol 表示同一上游协议被重复注册。
	ErrDuplicateUpstreamProtocol = errors.New("上游协议重复注册")
	// ErrUpstreamProtocolNotRegistered 表示路由协议没有执行 Adapter。
	ErrUpstreamProtocolNotRegistered = errors.New("上游协议尚未注册")
)

// AttemptSuccess 是不含响应正文的成功发生事实。
type AttemptSuccess struct {
	happenedAt time.Time
	// quotaBucket 是调度策略为本次尝试选定的额度档位；空表示不区分档位。
	quotaBucket string
	// usage 是本次尝试最后一个累计 token 快照；上游未返回 usage 时 hasUsage 为 false。
	usage    inference.Usage
	hasUsage bool
}

// NewAttemptSuccess 创建 UTC 毫秒精度的成功事件。
func NewAttemptSuccess(happenedAt time.Time) (AttemptSuccess, error) {
	if happenedAt.IsZero() ||
		happenedAt.Year() < 1970 ||
		happenedAt.Year() > 9999 {
		return AttemptSuccess{}, ErrInvalidAttemptSuccess
	}
	return AttemptSuccess{
		happenedAt: time.UnixMilli(happenedAt.UnixMilli()).UTC(),
	}, nil
}

// WithQuotaBucket 返回附带额度档位的成功事件；空档位被忽略。
func (success AttemptSuccess) WithQuotaBucket(bucket string) AttemptSuccess {
	trimmed := strings.TrimSpace(bucket)
	if trimmed == "" || len(trimmed) > 64 {
		return success
	}
	success.quotaBucket = trimmed
	return success
}

// QuotaBucket 返回本次消费的额度档位，供用量记账归因。
func (success AttemptSuccess) QuotaBucket() string {
	return success.quotaBucket
}

// HappenedAt 返回成功终态被观察到的 UTC 毫秒时间。
func (success AttemptSuccess) HappenedAt() time.Time {
	return success.happenedAt
}

// WithUsage 返回附带本次尝试累计 token 快照的成功事件；无效快照被忽略。
func (success AttemptSuccess) WithUsage(usage inference.Usage) AttemptSuccess {
	if !usage.IsValid() {
		return success
	}
	success.usage = usage
	success.hasUsage = true
	return success
}

// Usage 返回本次尝试的累计 token 快照（账号页 Token 用量），没有时第二个返回值为 false。
func (success AttemptSuccess) Usage() (inference.Usage, bool) {
	return success.usage, success.hasUsage
}

// IsValid 重新检查跨边界传递后的成功时间不变量。
func (success AttemptSuccess) IsValid() bool {
	return !success.happenedAt.IsZero() &&
		success.happenedAt.Location() == time.UTC &&
		success.happenedAt.Year() >= 1970 &&
		success.happenedAt.Year() <= 9999 &&
		time.UnixMilli(success.happenedAt.UnixMilli()).UTC().Equal(
			success.happenedAt,
		)
}

// Invocation 是交给单一上游 Adapter 的身份绑定调用。
type Invocation struct {
	checkCapacityRefusal bool
	capacityRetry        bool
	request              inference.Request
	route                Route
	account              accountapp.RoutingAccount
	credential           accountapp.Credential
	observation          accountcredentials.CredentialObservation
	quotaBucket          string
}

// QuotaBucket 返回调度策略为本次调用选定的额度档位。
func (invocation Invocation) QuotaBucket() string {
	return invocation.quotaBucket
}

// newInvocation 复核账号、凭据和路由属于同一个 Provider 身份。
func newInvocation(
	request inference.Request,
	route Route,
	account accountapp.RoutingAccount,
	binding accountapp.CredentialBinding,
	observation accountcredentials.CredentialObservation,
	quotaBucket string,
) (Invocation, error) {
	if !route.IsValid() ||
		account.ProviderID() != string(route.ProviderID()) ||
		!binding.IsValid() ||
		binding.AccountRef() != account.Ref() ||
		binding.ProviderID() != account.ProviderID() ||
		!observation.IsValid() ||
		observation.AccountRef() != account.Ref() ||
		observation.ProviderID() != account.ProviderID() {
		return Invocation{}, ErrInvalidInvocation
	}
	return Invocation{
		request:     request,
		route:       route,
		account:     account,
		credential:  binding.Credential(),
		observation: observation,
		quotaBucket: strings.TrimSpace(quotaBucket),
	}, nil
}

// Request 返回不可变 Canonical Request。
func (invocation Invocation) Request() inference.Request {
	return invocation.request
}

// Route 返回显式上游路由。
func (invocation Invocation) Route() Route {
	return invocation.route
}

// Account 返回不含凭据的紧凑账号投影。
func (invocation Invocation) Account() accountapp.RoutingAccount {
	return invocation.account
}

// Credential 返回已刷新且身份复核完成的领域凭据。
func (invocation Invocation) Credential() accountapp.Credential {
	return invocation.credential
}

// CredentialObservation 返回本次上游调用读取凭据时的低敏持久化观察。
func (invocation Invocation) CredentialObservation() accountcredentials.CredentialObservation {
	return invocation.observation
}

// AttemptFailure 同时保存客户端安全失败和运行态稳定分类。
type AttemptFailure struct {
	responseFailure                        inference.ResponseFailure
	responseMetadata                       inference.ResponseMetadata
	observedHTTPStatus                     int
	runtimeKind                            runtimecore.FailureKind
	retryAfter                             time.Duration
	hasExplicitRetryAfter                  bool
	explicitRetryAfter                     time.Duration
	explicitRetryAt                        time.Time
	explicitRetryAfterOverflow             bool
	explicitRetryAfterRaw                  string
	blockDirective                         runtimecore.BlockDirective
	provenance                             failureprovenance.Provenance
	providerMessage                        string
	deferAccountFailureUntilRequestOutcome bool
}

// AttemptFailureInput 集中声明公开失败、运行态分类与硬阻塞证据。
type AttemptFailureInput struct {
	// ResponseFailure 是交给客户端 Renderer 的低敏失败。
	ResponseFailure inference.ResponseFailure
	// ResponseMetadata is the observed terminal snapshot, not error classification.
	ResponseMetadata inference.ResponseMetadata
	// RuntimeKind 是账号运行态识别的稳定失败类型。
	RuntimeKind runtimecore.FailureKind
	// ObservedHTTPStatus 只接受真实 HTTP 响应证据，0 表示未知。
	ObservedHTTPStatus int
	// RetryAfter 只允许用于有限时间自动恢复的模型 cooldown。
	RetryAfter time.Duration
	// HasExplicitRetryAfter 区分上游真实 HTTP Retry-After 头与运行态猜测冷却。
	HasExplicitRetryAfter bool
	// ExplicitRetryAfter 保存未裁剪的上游 Retry-After 时长。
	ExplicitRetryAfter time.Duration
	// ExplicitRetryAt 保存按观察时刻换算的精确 not-before UTC 时间戳。
	ExplicitRetryAt time.Time
	// ExplicitRetryAfterOverflow 标记真实 Retry-After 为超出 duration 范围的合法数字。
	ExplicitRetryAfterOverflow bool
	// ExplicitRetryAfterRaw 保存溢出场景下已校验的原始纯数字 Retry-After 字符串。
	ExplicitRetryAfterRaw string
	// BlockDirective 只允许用于 credential、quota 或 policy 硬阻塞。
	BlockDirective runtimecore.BlockDirective
	// Provenance 记录这次分类命中的规则层与信号；零值表示未提供。
	Provenance failureprovenance.Provenance
	// ProviderMessage 仅供内部诊断；不能直接写日志或交给客户端。
	ProviderMessage string
	// DeferAccountFailureUntilRequestOutcome 表示当前失败可能属于请求或共享资源，
	// Coordinator 必须等待同一请求的其他账号证据后再决定是否写账号运行态。
	DeferAccountFailureUntilRequestOutcome bool
}

// NewAttemptFailure 将客户端安全失败与仅供诊断的 Provider 文案分开保存。
func NewAttemptFailure(
	input AttemptFailureInput,
) (AttemptFailure, error) {
	policy, err := runtimecore.PolicyFor(input.RuntimeKind)
	if err != nil ||
		!input.ResponseFailure.IsValid() ||
		input.ObservedHTTPStatus != 0 && (input.ObservedHTTPStatus < 200 || input.ObservedHTTPStatus > 599) ||
		input.RetryAfter < 0 ||
		input.RetryAfter > runtimecore.MaxCooldownHint ||
		input.RetryAfter%time.Millisecond != 0 ||
		input.RetryAfter > 0 && !policy.EntersCooldown() ||
		input.ExplicitRetryAfter < 0 ||
		input.DeferAccountFailureUntilRequestOutcome &&
			(!input.ResponseFailure.Retryable() ||
				policy.Action() == runtimecore.ActionNoStateChange ||
				policy.BlocksRouting()) ||
		!validAttemptBlockDirective(
			policy,
			input.RuntimeKind,
			input.BlockDirective,
		) {
		return AttemptFailure{}, ErrInvalidAttemptFailure
	}
	return AttemptFailure{
		responseFailure:                        input.ResponseFailure,
		responseMetadata:                       input.ResponseMetadata,
		runtimeKind:                            input.RuntimeKind,
		observedHTTPStatus:                     input.ObservedHTTPStatus,
		retryAfter:                             input.RetryAfter,
		hasExplicitRetryAfter:                  input.HasExplicitRetryAfter,
		explicitRetryAfter:                     input.ExplicitRetryAfter,
		explicitRetryAt:                        input.ExplicitRetryAt,
		explicitRetryAfterOverflow:             input.ExplicitRetryAfterOverflow,
		explicitRetryAfterRaw:                  input.ExplicitRetryAfterRaw,
		blockDirective:                         input.BlockDirective,
		provenance:                             input.Provenance,
		providerMessage:                        input.ProviderMessage,
		deferAccountFailureUntilRequestOutcome: input.DeferAccountFailureUntilRequestOutcome,
	}, nil
}

// ResponseFailure 返回可交给客户端 Renderer 的低敏失败。
func (failure AttemptFailure) ResponseFailure() inference.ResponseFailure {
	return failure.responseFailure
}

// RuntimeKind 返回账号运行态识别的失败类型。
func (failure AttemptFailure) RuntimeKind() runtimecore.FailureKind {
	return failure.runtimeKind
}

// ObservedHTTPStatus 返回真实 HTTP 状态及其是否已知，不改变客户端响应。
func (failure AttemptFailure) ObservedHTTPStatus() (int, bool) {
	return failure.observedHTTPStatus, failure.observedHTTPStatus != 0
}

// ProviderMessage 返回上游诊断文案；可能含请求回显，禁止原样输出。
func (failure AttemptFailure) ProviderMessage() string {
	return failure.providerMessage
}

// RetryAfter 返回不超过领域上限的有限恢复提示。
func (failure AttemptFailure) RetryAfter() time.Duration {
	return failure.retryAfter
}

// ExplicitRetryAfter 返回来自上游真实 HTTP Retry-After 头的未裁剪时长与 not-before 时间戳。
func (failure AttemptFailure) ExplicitRetryAfter() (time.Duration, time.Time, bool) {
	return failure.explicitRetryAfter, failure.explicitRetryAt, failure.hasExplicitRetryAfter
}

// ExplicitRetryAfterOverflow 报告真实 Retry-After 是否为合法但超出 duration 范围的数字。
func (failure AttemptFailure) ExplicitRetryAfterOverflow() (string, bool) {
	return failure.explicitRetryAfterRaw, failure.explicitRetryAfterOverflow
}

// BlockDirective 返回硬阻塞作用域和解除信号；非阻塞失败返回零值。
func (failure AttemptFailure) BlockDirective() runtimecore.BlockDirective {
	return failure.blockDirective
}

// Provenance 返回这次分类命中的规则层与信号；零值表示未记录。
func (failure AttemptFailure) Provenance() failureprovenance.Provenance {
	return failure.provenance
}

// DefersAccountFailureUntilRequestOutcome 判断账号状态是否需要请求内的兄弟账号证据。
func (failure AttemptFailure) DefersAccountFailureUntilRequestOutcome() bool {
	return failure.deferAccountFailureUntilRequestOutcome
}

// IsValid 重新检查跨 Adapter 传递后的失败不变量。
func (failure AttemptFailure) IsValid() bool {
	restored, err := NewAttemptFailure(
		AttemptFailureInput{
			ResponseFailure:                        failure.responseFailure,
			ResponseMetadata:                       failure.responseMetadata,
			RuntimeKind:                            failure.runtimeKind,
			ObservedHTTPStatus:                     failure.observedHTTPStatus,
			RetryAfter:                             failure.retryAfter,
			HasExplicitRetryAfter:                  failure.hasExplicitRetryAfter,
			ExplicitRetryAfter:                     failure.explicitRetryAfter,
			ExplicitRetryAt:                        failure.explicitRetryAt,
			ExplicitRetryAfterOverflow:             failure.explicitRetryAfterOverflow,
			ExplicitRetryAfterRaw:                  failure.explicitRetryAfterRaw,
			BlockDirective:                         failure.blockDirective,
			Provenance:                             failure.provenance,
			ProviderMessage:                        failure.providerMessage,
			DeferAccountFailureUntilRequestOutcome: failure.deferAccountFailureUntilRequestOutcome,
		},
	)
	return err == nil && restored == failure
}

// forStaticSecret 把静态密钥上的凭据拒收改记为账号级静态密钥阻塞。
//
// 公开给客户端的失败保持不变（仍是凭据被拒），只改变账号运行态的处置：静态密钥
// 没有 Refresh Token 可自动刷新，但上游明确拒绝密钥后也不能按冷却时间反复重试；
// 只有密钥更新或账号刷新/模型探测成功才能解除阻塞。
func (failure AttemptFailure) forStaticSecret() AttemptFailure {
	if failure.runtimeKind != runtimecore.FailureCredentialRejected {
		return failure
	}
	directive, err := runtimecore.DefaultBlockDirective(runtimecore.FailureStaticCredentialRejected)
	if err != nil {
		return failure
	}
	converted, err := NewAttemptFailure(AttemptFailureInput{
		ResponseFailure:    failure.responseFailure,
		ResponseMetadata:   failure.responseMetadata,
		RuntimeKind:        runtimecore.FailureStaticCredentialRejected,
		ObservedHTTPStatus: failure.observedHTTPStatus,
		BlockDirective:     directive,
		Provenance:         failure.provenance,
		ProviderMessage:    failure.providerMessage,
	})
	if err != nil {
		return failure
	}
	return converted
}

// validAttemptBlockDirective 验证硬阻塞必须带指令，其他失败必须保持零值。
func validAttemptBlockDirective(
	policy runtimecore.FailurePolicy,
	kind runtimecore.FailureKind,
	directive runtimecore.BlockDirective,
) bool {
	if policy.BlocksRouting() {
		return directive.IsValidFor(kind)
	}
	return directive.IsZero()
}

// retriesAnotherAccount 判断失败是否只影响当前账号或账号模型元组。
func (failure AttemptFailure) retriesAnotherAccount() bool {
	policy, err := runtimecore.PolicyFor(failure.runtimeKind)
	return err == nil &&
		failure.responseFailure.Retryable() &&
		policy.Action() != runtimecore.ActionNoStateChange
}

// attemptResultKind 是单次上游调用的内部终态标识。
type attemptResultKind uint8

const (
	// attemptCompleted 表示 Adapter 收到并解码了成功完成事件。
	attemptCompleted attemptResultKind = iota + 1
	// attemptFailed 表示 Adapter 返回了结构化低敏失败。
	attemptFailed
)

// AttemptResult 保存一次上游调用的成功或失败终态。
type AttemptResult struct {
	kind             attemptResultKind
	failure          AttemptFailure
	capacityRejected bool
}

// CompletedAttempt 创建成功上游结果。
func CompletedAttempt() AttemptResult {
	return AttemptResult{kind: attemptCompleted}
}

// FailedAttempt 创建结构化失败上游结果。
func FailedAttempt(failure AttemptFailure) AttemptResult {
	return AttemptResult{
		kind:    attemptFailed,
		failure: failure,
	}
}

// RejectedBeforeOutput 标记协议明确拒绝且没有任何输出或计费快照的容量错误。
// 这只是上游证据；能否等待并重新征召仍由 Coordinator 决定。
func (result AttemptResult) RejectedBeforeOutput() AttemptResult {
	result.capacityRejected = result.Failed() && result.failure.RuntimeKind() == runtimecore.FailureModelOverloaded
	return result
}

// Completed 判断 Adapter 是否明确完成。
func (result AttemptResult) Completed() bool {
	return result.kind == attemptCompleted
}

// Failed 判断 Adapter 是否返回结构化失败。
func (result AttemptResult) Failed() bool {
	return result.kind == attemptFailed
}

// Failure 返回失败结果；成功时返回零值。
func (result AttemptResult) Failure() AttemptFailure {
	return result.failure
}

// IsValid 判断结果只有一个终态且失败值完整。
func (result AttemptResult) IsValid() bool {
	if result.Completed() {
		return !result.failure.IsValid()
	}
	return result.Failed() && result.failure.IsValid()
}

// UpstreamAdapter 编码请求、执行传输并解码 Canonical Event。
type UpstreamAdapter interface {
	ProtocolID() inference.ProtocolID
	// SupportsCredential 判断该线协议能否直接承载领域凭据。
	SupportsCredential(credential accountapp.Credential) bool
	Execute(
		ctx context.Context,
		invocation Invocation,
		emit EventSink,
	) (AttemptResult, error)
}

// RequestPreflighter 在跨协议派发前做纯本地 encode 预检。
//
// 预检必须无网络、无凭据副作用、无账号状态变更；失败返回
// ErrRequestNotRepresentable 时调用方应跳过该候选并继续其它路由。
type RequestPreflighter interface {
	Preflight(ctx context.Context, invocation Invocation) error
}

// UpstreamRegistry 保存按真实线协议注册的不可变 Adapter 集合。
type UpstreamRegistry struct {
	adapters map[inference.ProtocolID]UpstreamAdapter
}

// NewUpstreamRegistry 创建拒绝无效项和重复协议的 Registry。
func NewUpstreamRegistry(
	adapters ...UpstreamAdapter,
) (*UpstreamRegistry, error) {
	if len(adapters) == 0 {
		return nil, ErrInvalidUpstreamAdapter
	}
	registered := make(
		map[inference.ProtocolID]UpstreamAdapter,
		len(adapters),
	)
	for _, adapter := range adapters {
		if adapter == nil || !adapter.ProtocolID().IsValid() {
			return nil, ErrInvalidUpstreamAdapter
		}
		protocolID := adapter.ProtocolID()
		if _, found := registered[protocolID]; found {
			return nil, ErrDuplicateUpstreamProtocol
		}
		registered[protocolID] = adapter
	}
	return &UpstreamRegistry{adapters: registered}, nil
}

// Resolve 精确返回路由协议 Adapter，不做相邻协议回退。
func (registry *UpstreamRegistry) Resolve(
	protocolID inference.ProtocolID,
) (UpstreamAdapter, error) {
	if registry == nil || !protocolID.IsValid() {
		return nil, ErrUpstreamProtocolNotRegistered
	}
	adapter, found := registry.adapters[protocolID]
	if !found {
		return nil, ErrUpstreamProtocolNotRegistered
	}
	return adapter, nil
}

// AttemptRecorder 在终态提交客户端前按完整 BlockDirective 更新账号运行态边界。
type AttemptRecorder interface {
	RecordSuccess(
		ctx context.Context,
		route runtimecore.ModelRoute,
		success AttemptSuccess,
	) error
	RecordFailure(
		ctx context.Context,
		route runtimecore.ModelRoute,
		failure AttemptFailure,
	) error
}

// CredentialObservationVerifier 在运行态写入前复核请求凭据是否仍是当前快照。
// 实现可以访问持久化存储；校验只发生在上游终态，不进入账号征召热路径。
type CredentialObservationVerifier interface {
	IsCurrentCredentialObservation(
		ctx context.Context,
		observation accountcredentials.CredentialObservation,
	) (bool, error)
}
