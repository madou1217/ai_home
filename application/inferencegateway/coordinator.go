package inferencegateway

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/madou1217/ai_home/application/accountcredentials"
	"github.com/madou1217/ai_home/application/accountrouting"
	"github.com/madou1217/ai_home/application/admission"
	"github.com/madou1217/ai_home/application/clientkeystats"
	"github.com/madou1217/ai_home/application/effortalign"
	"github.com/madou1217/ai_home/application/effortbinding"
	"github.com/madou1217/ai_home/application/gatewaytraffic"
	"github.com/madou1217/ai_home/application/upstreamretry"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/inference"
	"github.com/madou1217/ai_home/core/providers"
)

// ErrAccountEgressUnavailable 表示账号绑定了出口但当前没有可用代理。
var ErrAccountEgressUnavailable = errors.New("account_egress_unavailable")

const (
	// DefaultUpstreamAttemptLimit 限制单个路由候选最多调用的不同上游账号数。
	// 与 Node serve 的 maxAttempts 默认值一致。
	DefaultUpstreamAttemptLimit = 3
	// MaxUpstreamAttemptLimit 是进程配置允许的上限；Node 侧上限为 16。
	MaxUpstreamAttemptLimit = 16
)

var configuredUpstreamAttemptLimit atomic.Int64

// ConfigureUpstreamAttemptLimit 设置本进程的默认上游账号尝试上限。
//
// 0 表示使用领域默认；显式值必须在 [1, 16]。调用发生在服务启动前。
func ConfigureUpstreamAttemptLimit(limit int) error {
	if limit < 0 || limit > MaxUpstreamAttemptLimit {
		return ErrInvalidUpstreamAttemptLimit
	}
	configuredUpstreamAttemptLimit.Store(int64(limit))
	return nil
}

// ConfiguredUpstreamAttemptLimit 返回本进程当前生效的上游账号尝试上限。
//
// 其它推理入口（例如聊天轮次执行）必须读同一份值，避免出现「协调器 3 次、
// 聊天 4 次」这类同一进程内两套上限。
func ConfiguredUpstreamAttemptLimit() int {
	return effectiveUpstreamAttemptLimit()
}

func effectiveUpstreamAttemptLimit() int {
	if value := int(configuredUpstreamAttemptLimit.Load()); value > 0 {
		return value
	}
	return DefaultUpstreamAttemptLimit
}

var (
	// ErrInvalidCoordinatorDependencies 表示执行器缺少一个必要端口。
	ErrInvalidCoordinatorDependencies = errors.New("Canonical 执行器依赖无效")
	// ErrInvalidExecuteRequest 表示上下文、请求或输出端口无效。
	ErrInvalidExecuteRequest = errors.New("Canonical 执行请求无效")
	// ErrInvalidUpstreamAttemptLimit 表示进程级上游尝试上限越界。
	ErrInvalidUpstreamAttemptLimit = errors.New("上游尝试上限必须在 0 到 16 之间")
	// ErrNoRoutableAccount 表示有界扫描内没有可调用账号。
	ErrNoRoutableAccount = errors.New("没有可执行 Canonical 请求的账号")
	// ErrInvalidUpstreamEventStream 表示 Adapter 事件序号或终态违反合同。
	ErrInvalidUpstreamEventStream = errors.New("上游 Canonical 事件流无效")
	// ErrRequestNotRepresentable 表示目标 Provider 协议无法无损表达该请求（客户端可修正的请求错误，
	// 不是服务不可用）。各适配器的「不支持该请求」错误都包装它，入站层据此返回 400。
	ErrRequestNotRepresentable = errors.New("请求无法由目标 Provider 协议无损表达")
)

// AccountRecruiter 是 Coordinator 使用的请求级账号征召端口。
type AccountRecruiter interface {
	Begin(
		ctx context.Context,
		request accountrouting.Request,
		transport accountrouting.CredentialTransportPolicy,
	) (*accountrouting.RecruitmentSession, error)
}

// ModelRefreshScheduler 接收精确账号和 Provider 的异步模型刷新信号。
//
// 实现只能完成有界入队，不能在当前推理请求内访问凭据或远端目录。
type ModelRefreshScheduler interface {
	ScheduleModelRefresh(
		ctx context.Context,
		accountRef accountcore.AccountRef,
		providerID string,
	) error
}

// Dependencies 声明 Canonical Coordinator 的最小组合边界。
type Dependencies struct {
	// Catalog 只用于构造经过校验的账号征召请求。
	Catalog *providers.Catalog
	// Routes 负责模型别名、Provider、协议和能力选择。
	Routes RouteResolver
	// Recruiter 负责运行态资格和凭据可用化。
	Recruiter AccountRecruiter
	// Upstreams 按真实上游协议选择 Adapter。
	Upstreams *UpstreamRegistry
	// Attempts 在终态对客户端可见前记录成功或失败。
	Attempts AttemptRecorder
	// CredentialObservations 在终态真正写运行态前复核凭据读取代次。
	CredentialObservations CredentialObservationVerifier
	// Clock 在上游终态出现时生成可比较的 UTC 毫秒发生时间。
	Clock func() time.Time
	// ModelRefreshes 只在账号明确不支持目标模型时异步修正目录。
	ModelRefreshes ModelRefreshScheduler
	// UpstreamAttemptLimit 是单个路由候选允许调用的不同上游账号数。
	UpstreamAttemptLimit int
	// PoolRetries 只允许在 AGY 整池无提示模糊失败且零输出时执行一次第二轮。
	PoolRetries *RequestPoolRetryPolicy
	// Upstream429Retries 集中负责上游真实 HTTP 429 的有界可取消等待重试（可选）。
	Upstream429Retries *upstreamretry.Controller
	// RequestRewriter 在派发前按已解析的 Provider 改写请求。
	//
	// 目前唯一的实现是 vision guard：目标模型看不见图片时把图片换成可借视文本。
	// 它必须是幂等且纯函数的；为 nil 时不做任何改写。
	RequestRewriter RequestRewriter
	// AccountEgress 为每个被选中的账号解析网关侧出口（可选）。
	AccountEgress AccountEgressResolver
	// AccountHints 解析会话级模型改写携带的一次性账号（可选）。
	AccountHints AccountHintResolver
	// EffortBindings 可选：持久化 effort 绑定规则读取端口；为 nil 时不启用持久化绑定。
	EffortBindings effortbinding.Reader
	// EffortLadders 可选：目标模型推理档位阶梯，供绑定目标做能力核验与线上值解析。
	EffortLadders EffortLadderReader
	// EffortPolicies 可选：账号级 Relay Effort 准入门禁（与 Recruiter 同一实现）。
	EffortPolicies accountrouting.RelayEffortPolicySource
}

// RequestRewriter 在派发前按目标 Provider 改写 Canonical 请求。
//
// 实现必须满足两条合同：
//   - 未命中时**原样返回**入参请求，不得顺手做其它变换；
//   - 对同一 (请求, Provider) 幂等，因为它会在路由候选之间被重复调用。
type RequestRewriter interface {
	Rewrite(request inference.Request, providerID inference.ProviderID) inference.Request
}

// Coordinator 组合路由、账号征召、上游执行和状态提交。
type Coordinator struct {
	catalog              *providers.Catalog
	routes               RouteResolver
	recruiter            AccountRecruiter
	upstreams            *UpstreamRegistry
	attempts             *ObservedAttemptRecorder
	modelRefreshes       ModelRefreshScheduler
	clock                func() time.Time
	upstreamAttemptLimit int
	poolRetries          *RequestPoolRetryPolicy
	upstream429Retries   *upstreamretry.Controller
	requestRewriter      RequestRewriter
	accountEgress        AccountEgressResolver
	accountHints         AccountHintResolver
	effortBindings       effortbinding.Reader
	effortLadders        EffortLadderReader
	effortPolicies       accountrouting.RelayEffortPolicySource
	routeCursor          atomic.Uint64
}

// routeExecution 描述单个候选是否已经终止请求或留下可延迟提交的失败。
type routeExecution struct {
	terminal       bool
	pendingFailure *attemptStream
	poolExhausted  bool
	onlyDeferred   bool
	sawRawHTTP429  bool
	// concurrencyExhausted 表示本路由的候选全部因并发上限被跳过（可稍后重试）。
	concurrencyExhausted bool
	// admissionRejection 保留最后一次真实准入拒绝，供整轮汇合时给出精确原因与
	// Retry-After，而不是被压平成配置里的默认退避秒数。
	admissionRejection *admission.Rejection
	egressUnavailable  bool
	egressProvider     string
	egressAccountRef   string
	egressModel        string
}

// requestPoolRetryPermit 把账号池第二轮限制在一次外部 Execute 调用内。
// Coordinator 顺序执行 route，因此无需跨请求锁或进程级状态。
type requestPoolRetryPermit struct {
	used   bool
	parent context.Context
	ctx    context.Context
	cancel context.CancelFunc
}

func (permit *requestPoolRetryPermit) claim() bool {
	if permit == nil || permit.used {
		return false
	}
	permit.used = true
	return true
}

func (permit *requestPoolRetryPermit) routeContext(
	parent context.Context,
	policy *RequestPoolRetryPolicy,
	route Route,
) context.Context {
	if permit == nil || policy == nil || route.ProviderID() != inference.ProviderAgy {
		return parent
	}
	if permit.ctx == nil {
		permit.ctx, permit.cancel = policy.withBudget(parent)
	}
	return permit.ctx
}

func (permit *requestPoolRetryPermit) close() {
	if permit != nil && permit.cancel != nil {
		permit.cancel()
	}
}

// exhaustedInternalBudget 只识别 AGY 请求内第二轮自己的截止时间。
// 父请求已经取消或超时时必须保留原错误，不能误降级成下一条 route。
func (permit *requestPoolRetryPermit) exhaustedInternalBudget(err error) bool {
	return permit != nil &&
		errors.Is(err, context.DeadlineExceeded) &&
		permit.parent != nil &&
		permit.parent.Err() == nil
}

// 编译期确认 Coordinator 完整实现稳定 Executor 端口。
var _ Executor = (*Coordinator)(nil)

// NewCoordinator 创建不缓存凭据的 Canonical 执行器。
func NewCoordinator(
	dependencies Dependencies,
) (*Coordinator, error) {
	attemptLimit := dependencies.UpstreamAttemptLimit
	if attemptLimit == 0 {
		attemptLimit = effectiveUpstreamAttemptLimit()
	}
	if dependencies.Catalog == nil ||
		dependencies.Routes == nil ||
		dependencies.Recruiter == nil ||
		dependencies.Upstreams == nil ||
		dependencies.Attempts == nil ||
		dependencies.CredentialObservations == nil ||
		dependencies.Clock == nil ||
		dependencies.ModelRefreshes == nil ||
		attemptLimit < 1 ||
		attemptLimit > MaxUpstreamAttemptLimit {
		return nil, ErrInvalidCoordinatorDependencies
	}
	attempts, err := NewObservedAttemptRecorder(
		dependencies.Attempts,
		dependencies.CredentialObservations,
	)
	if err != nil {
		return nil, ErrInvalidCoordinatorDependencies
	}
	return &Coordinator{
		catalog:              dependencies.Catalog,
		routes:               dependencies.Routes,
		recruiter:            dependencies.Recruiter,
		upstreams:            dependencies.Upstreams,
		attempts:             attempts,
		modelRefreshes:       dependencies.ModelRefreshes,
		clock:                dependencies.Clock,
		upstreamAttemptLimit: attemptLimit,
		poolRetries:          dependencies.PoolRetries,
		upstream429Retries:   dependencies.Upstream429Retries,
		requestRewriter:      dependencies.RequestRewriter,
		accountEgress:        dependencies.AccountEgress,
		accountHints:         dependencies.AccountHints,
		effortBindings:       dependencies.EffortBindings,
		effortLadders:        dependencies.EffortLadders,
		effortPolicies:       dependencies.EffortPolicies,
	}, nil
}

// Execute 依次执行有界路由计划中的 Canonical Request。
func (coordinator *Coordinator) Execute(
	ctx context.Context,
	request inference.Request,
	emit EventSink,
) error {
	if err := coordinator.validateExecute(ctx, request, emit); err != nil {
		return err
	}
	if reasoning, ok := request.Reasoning(); ok && accountrouting.RelayEffort(ctx) == "" {
		ctx = accountrouting.WithRelayEffort(ctx, reasoning.Effort())
	}
	if bindingPlan := coordinator.resolveBindingPlan(ctx, request); bindingPlan.active {
		ctx = withBindingPlan(ctx, bindingPlan)
	}
	if exchange := gatewaytraffic.From(ctx); exchange != nil {
		reasoning, _ := request.Reasoning()
		exchange.Requested(request.Model(), string(reasoning.Effort()))
		// Only events emitted to the client are terminal; hidden retries do not count.
		downstream := emit
		emit = func(event inference.StreamEvent) error {
			if failed, ok := event.(inference.ResponseFailedEvent); ok {
				exchange.Failed(failed.Failure().Code())
			}
			return downstream(event)
		}
	}
	if hint := request.AccountHint(); hint != "" && coordinator.accountHints != nil {
		accountRef, provider, resolveErr := coordinator.accountHints.ResolveAccountHint(ctx, hint, request.ProviderHint())
		if resolveErr != nil {
			return resolveErr
		}
		if request.ProviderHint() == "" && provider != "" {
			request = request.WithProviderHint(provider)
		}
		pinnedCtx, pinErr := WithPinnedAccount(ctx, accountRef)
		if pinErr != nil {
			return pinErr
		}
		ctx = pinnedCtx
	}
	plan, err := coordinator.routes.Resolve(ctx, request)
	if err != nil {
		gatewaytraffic.From(ctx).Failed(coordinatorErrorCode(err, ctx.Err()))
		emitRequestFailure(ctx, RequestFailure{
			Surface: "canonical:" + string(request.ClientProtocol()),
			Model:   request.Model(),
			Error:   err.Error(),
		})
		return fmt.Errorf("解析 Canonical 推理路由失败: %w", err)
	}
	if !plan.IsValid() {
		return ErrInvalidRoutePlan
	}
	if err := coordinator.executePlan(ctx, request, plan, emit); err != nil {
		gatewaytraffic.From(ctx).Failed(coordinatorErrorCode(err, ctx.Err()))
		// 客户端主动断开（Canceled）不是网关失败：不写失败事件，避免刷屏；
		// 服务端截止时间（DeadlineExceeded）仍然保留，属于可追查异常。
		if !errors.Is(err, context.Canceled) {
			emitRequestFailure(ctx, RequestFailure{
				Surface: "canonical:" + string(request.ClientProtocol()),
				Model:   request.Model(),
				Error:   err.Error(),
			})
		}
		return err
	}
	return nil
}

func coordinatorErrorCode(err error, ctxErr error) string {
	switch {
	case errors.Is(err, context.Canceled) || errors.Is(ctxErr, context.Canceled):
		return "client_canceled"
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctxErr, context.DeadlineExceeded):
		return "deadline_exceeded"
	case errors.Is(err, ErrAccountEgressUnavailable):
		return "account_egress_unavailable"
	case errors.Is(err, ErrNoRoutableAccount):
		return "no_available_account"
	case errors.Is(err, ErrRequestNotRepresentable):
		return "unsupported_parameter"
	case errors.Is(err, ErrUnsupportedRouteCapabilities):
		return "unsupported_capabilities"
	case errors.Is(err, ErrEffortBindingNoRoute):
		return "effort_binding_no_route"
	case errors.Is(err, ErrRouteNotFound):
		return "model_not_found"
	}
	if _, ok := admission.AsRejection(err); ok {
		return admission.CodeAccountTemporarilyUnavailable
	}
	return "inference_failed"
}

// executePlan 顺序尝试支持请求能力的候选，并保留最后一个安全失败。
func (coordinator *Coordinator) executePlan(
	ctx context.Context,
	request inference.Request,
	plan RoutePlan,
	emit EventSink,
) error {
	_, requestPinned := PinnedAccount(ctx)
	if !requestPinned {
		plan = coordinator.orderRoutePlan(request, plan)
	}
	// 请求级尝试记账（插件看到的 attempt 序号与最近失败文本）；没有插件时只多一次 ctx 包装。
	ctx = withAttemptJournal(ctx)
	ctx, reqState := upstreamretry.EnsureRequestState(ctx)
	poolRetryPermit := coordinator.newRequestPoolRetryPermit(ctx)
	defer poolRetryPermit.close()
	var pendingFailure *attemptStream
	var concurrencyExhausted bool
	var admissionRejection *admission.Rejection
	var egressUnavailable bool
	var egressProvider, egressAccountRef, egressModel string
	accountFailures := newRequestAccountFailureRecorder(
		coordinator.attempts,
	)
	providerMatched := false
	supported := false
	notRepresentable := false
	bindingNoRoute := false
	var notRepresentableErr error
	// 先遍历所有路由寻找钉选账号；不能在第一个不属于该账号的 Provider
	// 路由上提前放弃钉选，否则用户指定 Codex 也可能被交给 Claude。
	plans := []RoutePlan{plan}
	if requestPinned && !StrictPinnedAccount(ctx) {
		plans = append(plans, coordinator.orderRoutePlan(request, plan))
	}
	for phase, phasePlan := range plans {
		phaseCtx := ctx
		phasePinned := requestPinned && phase == 0
		if phase > 0 {
			phaseCtx = withoutPinnedAccount(ctx)
		}
		phaseTracker := &upstream429Tracker{}
		for _, route := range phasePlan.candidates[:phasePlan.count] {
			if hint := request.ProviderHint(); hint != "" && hint != "auto" && hint != string(route.ProviderID()) {
				continue
			}
			if scope := currentProviderScope(); scope != "" && scope != "auto" && scope != string(route.ProviderID()) {
				continue
			}
			providerMatched = true
			if !route.Supports(request.RequiredCapabilities()) {
				continue
			}
			supported = true
			routeCtx := phaseCtx
			if planBinding, bindingActive := bindingPlanFromContext(phaseCtx); bindingActive {
				routeTiers := effortbinding.FilterTiersForProvider(planBinding.tiers, string(route.ProviderID()))
				if pinnedAccount, ok := PinnedAccount(phaseCtx); ok {
					routeTiers = effortbinding.FilterTiersForAccount(routeTiers, pinnedAccount.String())
				}
				if len(routeTiers) == 0 {
					bindingNoRoute = true
					continue
				}
				routeCtx = withRouteEffortTiers(phaseCtx, routeTiers)
			}
			// 准入（系统/Key/账号/账号+模型）在 runUpstreamAttempt 里紧贴真实上游调用获取，
			// 路由层不再持有 Provider 级长生命周期名额。
			execution, err := coordinator.executeCandidate(
				routeCtx,
				request,
				route,
				emit,
				accountFailures,
				poolRetryPermit,
				phasePinned,
				phaseTracker,
				reqState,
			)
			if execution.pendingFailure != nil {
				pendingFailure = execution.pendingFailure
			}
			if execution.concurrencyExhausted {
				concurrencyExhausted = true
			}
			if execution.admissionRejection != nil {
				admissionRejection = execution.admissionRejection
			}
			if execution.egressUnavailable {
				egressUnavailable = true
				egressProvider = execution.egressProvider
				egressAccountRef = execution.egressAccountRef
				egressModel = execution.egressModel
			}
			if errors.Is(err, ErrRequestNotRepresentable) {
				// 预检失败是候选级的客户端错误：不记账号失败，继续试其它协议候选。
				notRepresentable = true
				notRepresentableErr = err
				continue
			}
			if err != nil {
				if finalizeErr := accountFailures.FinalizeFailure(ctx); finalizeErr != nil {
					return finishInterruptedPlan(
						pendingFailure,
						fmt.Errorf(
							"提交请求级上游失败状态失败: %w",
							finalizeErr,
						),
					)
				}
				return finishInterruptedPlan(pendingFailure, err)
			}
			if execution.terminal {
				return nil
			}
		}
		if phaseTracker.HasCandidates() && (pendingFailure == nil || !pendingFailure.Visible()) {
			recovered, retryErr := coordinator.runUpstream429RetryLoop(
				phaseCtx,
				request,
				phasePinned,
				phaseTracker,
				reqState,
				emit,
				accountFailures,
				&pendingFailure,
			)
			if retryErr != nil {
				if errors.Is(retryErr, context.Canceled) || errors.Is(retryErr, context.DeadlineExceeded) {
					_ = accountFailures.FinalizeFailure(ctx)
					return retryErr
				}
				if finalizeErr := accountFailures.FinalizeFailure(ctx); finalizeErr != nil {
					return finishInterruptedPlan(
						pendingFailure,
						fmt.Errorf("提交请求级上游失败状态失败: %w", finalizeErr),
					)
				}
				return finishInterruptedPlan(pendingFailure, retryErr)
			}
			if recovered {
				return nil
			}
		}
	}
	if !providerMatched {
		return ErrRouteNotFound
	}
	if !supported {
		return ErrUnsupportedRouteCapabilities
	}
	if err := accountFailures.FinalizeFailure(ctx); err != nil {
		return fmt.Errorf("提交请求级上游失败状态失败: %w", err)
	}
	coordinator.finalizeExhausted429Headers(ctx, request, reqState, pendingFailure)
	if concurrencyExhausted && pendingFailure == nil {
		// 整轮候选都因为并发上限被跳过：这是「稍后重试」而不是永久没有账号，
		// 由统一 429 契约交付，不能落成 502/503。优先保留真实准入拒绝，让
		// Retry-After 反映实际窗口（RPM/TPM/每日 token）而不是固定秒数。
		if admissionRejection != nil {
			return admissionRejection
		}
		return admission.NewTransientError(admission.ReasonAccountSaturated, admissionRetryAfter())
	}
	if egressUnavailable && pendingFailure == nil {
		if egressProvider != "" || egressAccountRef != "" {
			gatewaytraffic.From(ctx).Routed(egressProvider, egressAccountRef, egressModel)
		}
		return ErrAccountEgressUnavailable
	}
	// 跨协议预检失败只是候选级结论：任何真实上游失败、并发暂不可用或出口
	// 不可用都应优先暴露，不能用 400 unsupported_parameter 掩盖服务端故障。
	if notRepresentable && pendingFailure == nil {
		if notRepresentableErr != nil {
			return notRepresentableErr
		}
		return ErrRequestNotRepresentable
	}
	if bindingNoRoute && pendingFailure == nil {
		return ErrEffortBindingNoRoute
	}
	return finishExhaustedPlan(pendingFailure)
}

// admissionRetryAfter 返回配置的 Retry-After；未安装控制器时用默认 1s。
func admissionRetryAfter() time.Duration {
	config := admission.Current().Config()
	if config.RetryAfterSeconds <= 0 {
		return time.Second
	}
	return time.Duration(config.RetryAfterSeconds) * time.Second
}

// shouldFallBackFromPin 判断钉选尝试是否可以安全回落普通账号池：只在没有终态、
// 没有内部错误，且失败尚未对客户端可见（没有任何字节写出）时回落。
func shouldFallBackFromPin(ctx context.Context, execution routeExecution, err error) bool {
	if _, pinned := PinnedAccount(ctx); !pinned || StrictPinnedAccount(ctx) {
		return false
	}
	if err != nil || execution.terminal {
		return false
	}
	return execution.pendingFailure == nil || !execution.pendingFailure.Visible()
}

// orderRoutePlan 优先使用请求模型的原生 source；只有没有原生 source 时才走
// 别名 fallback。同一真实模型的跨 Provider routes 继续独立轮转，但别名不得
// 静默替换一个已经存在的精确模型（例如 claude-* 不能把真实 Claude 模型换成
// deepseek-flash）。
func (coordinator *Coordinator) orderRoutePlan(
	request inference.Request,
	plan RoutePlan,
) RoutePlan {
	preferred := preferredUpstreamProtocol(request.ClientProtocol())
	_, nativeRoutes := partitionRouteSources(plan, request.Model())
	if len(nativeRoutes) > 0 {
		if len(nativeRoutes) > 1 {
			start := (coordinator.routeCursor.Add(1) - 1) % uint64(len(nativeRoutes))
			nativeRoutes = rotateRoutesWithinTiers(nativeRoutes, preferred, int(start))
		}
		return joinRouteSources(nil, nativeRoutes, true)
	}
	if plan.hasEquivalentModelRoutes() {
		start := (coordinator.routeCursor.Add(1) - 1) % uint64(plan.count)
		routes := rotateRoutesWithinTiers(
			plan.candidates[:plan.count],
			preferred,
			int(start),
		)
		rotated, err := NewRoutePlan(routes...)
		if err != nil {
			return plan
		}
		return rotated
	}
	return plan
}

// rotateRoutesWithinTiers 在「同协议优先」的前提下轮转候选。
//
// 轮转只为跨 Provider 公平，不能改变「客户端说哪种协议就先走哪种上游」：
// 先把候选按协议分成两层（同协议 / 其余），各层内部轮转，层间顺序固定。
// 没有协议偏好时不分层，保持原有整表轮转语义。
func rotateRoutesWithinTiers(
	routes []Route,
	preferred inference.ProtocolID,
	start int,
) []Route {
	if len(routes) <= 1 || preferred == "" {
		return rotateRoutes(routes, start)
	}
	preferredRoutes := make([]Route, 0, len(routes))
	others := make([]Route, 0, len(routes))
	for _, route := range routes {
		if route.ProtocolID() == preferred {
			preferredRoutes = append(preferredRoutes, route)
			continue
		}
		others = append(others, route)
	}
	rotated := make([]Route, 0, len(routes))
	if len(preferredRoutes) > 0 {
		rotated = append(rotated, rotateRoutes(preferredRoutes, start%len(preferredRoutes))...)
	}
	if len(others) > 0 {
		rotated = append(rotated, rotateRoutes(others, start%len(others))...)
	}
	return rotated
}

// partitionRouteSources 使用请求模型本身识别 native route；其余候选均属于
// 有序 alias fallback chain。分区稳定，因此 alias priority 不会被打乱。
func partitionRouteSources(
	plan RoutePlan,
	requestedModel string,
) ([]Route, []Route) {
	aliases := make([]Route, 0, plan.count)
	native := make([]Route, 0, plan.count)
	for _, route := range plan.candidates[:plan.count] {
		if route.EffectiveModel() == requestedModel {
			native = append(native, route)
			continue
		}
		aliases = append(aliases, route)
	}
	return aliases, native
}

func rotateRoutes(routes []Route, start int) []Route {
	if len(routes) <= 1 || start <= 0 || start >= len(routes) {
		return routes
	}
	rotated := make([]Route, len(routes))
	for index := range routes {
		rotated[index] = routes[(start+index)%len(routes)]
	}
	return rotated
}

func joinRouteSources(
	aliasRoutes []Route,
	nativeRoutes []Route,
	nativeFirst bool,
) RoutePlan {
	ordered := make([]Route, 0, len(aliasRoutes)+len(nativeRoutes))
	if nativeFirst {
		ordered = append(ordered, nativeRoutes...)
		ordered = append(ordered, aliasRoutes...)
	} else {
		ordered = append(ordered, aliasRoutes...)
		ordered = append(ordered, nativeRoutes...)
	}
	plan, _ := NewRoutePlan(ordered...)
	return plan
}

// hasEquivalentModelRoutes 只允许同一真实模型的跨 Provider route 参与公平轮转。
// 不同 effective model 表示显式 alias fallback 链，必须保留目录 priority。
func (plan RoutePlan) hasEquivalentModelRoutes() bool {
	if plan.count <= 1 {
		return false
	}
	model := plan.candidates[0].EffectiveModel()
	for index := 1; index < int(plan.count); index++ {
		if plan.candidates[index].EffectiveModel() != model {
			return false
		}
	}
	return true
}

// rotateRoutePlan 只改变本次请求的起点，保留完整候选集合和环形相对顺序。
// 原子 cursor 只保存公平票号，不保存 Provider 健康状态；账号层公平性仍由
// Recruiter 独立维护。
func rotateRoutePlan(plan RoutePlan, start int) RoutePlan {
	if plan.count <= 1 || start <= 0 || start >= int(plan.count) {
		return plan
	}
	var rotated RoutePlan
	rotated.count = plan.count
	for index := range int(plan.count) {
		rotated.candidates[index] = plan.candidates[(start+index)%int(plan.count)]
	}
	return rotated
}

// finishInterruptedPlan 在编排被内部故障中断时优先交付已经记录的真实上游失败。
//
// 内部故障只说明「不能再试下一个账号」，并不否定上游已经给出的裁决。把它写成
// 通用的服务不可用会抹掉真实状态码：客户端把限流当成网关故障，于是立即重试，
// 与退避语义正好相反。因此终态成功送达后按正常编排返回，只有无失败可交付或
// 交付本身失败时才上抛原始故障。
func finishInterruptedPlan(
	pendingFailure *attemptStream,
	cause error,
) error {
	if pendingFailure == nil {
		return cause
	}
	if err := pendingFailure.FlushTerminal(); err != nil {
		return cause
	}
	return nil
}

// executeCandidate 解析精确协议 Adapter 后执行一个路由候选。
func (coordinator *Coordinator) executeCandidate(
	ctx context.Context,
	request inference.Request,
	route Route,
	emit EventSink,
	accountFailures *requestAccountFailureRecorder,
	poolRetryPermit *requestPoolRetryPermit,
	pinned bool,
	tracker *upstream429Tracker,
	reqState *upstreamretry.RequestState,
) (routeExecution, error) {
	upstream, err := coordinator.upstreams.Resolve(route.ProtocolID())
	if err != nil {
		return routeExecution{}, err
	}
	return coordinator.executeRoute(
		ctx,
		request,
		route,
		upstream,
		emit,
		accountFailures,
		poolRetryPermit,
		pinned,
		tracker,
		reqState,
	)
}

// executeRoute 在 AGY 非 429 模糊整池失败且零输出时最多执行一次有界第二轮。
func (coordinator *Coordinator) executeRoute(
	ctx context.Context,
	request inference.Request,
	route Route,
	upstream UpstreamAdapter,
	emit EventSink,
	accountFailures *requestAccountFailureRecorder,
	poolRetryPermit *requestPoolRetryPermit,
	pinned bool,
	tracker *upstream429Tracker,
	reqState *upstreamretry.RequestState,
) (routeExecution, error) {
	first, err := coordinator.executeRouteRound(
		ctx,
		request,
		route,
		upstream,
		emit,
		accountFailures,
		pinned,
		tracker,
		reqState,
	)
	if err != nil || first.terminal ||
		!coordinator.claimPoolRetry(ctx, route, first, poolRetryPermit) {
		return first, err
	}
	retryCtx := poolRetryPermit.routeContext(ctx, coordinator.poolRetries, route)
	if err := coordinator.poolRetries.wait(retryCtx); err != nil {
		if poolRetryPermit.exhaustedInternalBudget(err) {
			return first, nil
		}
		return first, err
	}
	return coordinator.executeRouteRound(
		retryCtx,
		request,
		route,
		upstream,
		emit,
		accountFailures,
		pinned,
		tracker,
		reqState,
	)
}

// rewriteForRoute 在派发前应用按 Provider 生效的请求改写。
//
// 它按路由而非按请求生效：同一个模型在不同 Provider 下的模态可能不同，因此判定必须
// 带上已解析的 Provider。未配置改写器时原样返回。
func (coordinator *Coordinator) rewriteForRoute(
	request inference.Request,
	route Route,
) inference.Request {
	if coordinator == nil || coordinator.requestRewriter == nil {
		return request
	}
	return coordinator.requestRewriter.Rewrite(request, route.ProviderID())
}

// executeRouteRound 在一个固定候选快照中扫描一次不同账号。
func (coordinator *Coordinator) executeRouteRound(
	ctx context.Context,
	request inference.Request,
	route Route,
	upstream UpstreamAdapter,
	emit EventSink,
	accountFailures *requestAccountFailureRecorder,
	pinned bool,
	tracker *upstream429Tracker,
	reqState *upstreamretry.RequestState,
) (routeExecution, error) {
	request = coordinator.rewriteForRoute(request, route)
	var pendingFailure *attemptStream
	onlyDeferred := true
	sawRawHTTP429 := false
	// admissionSaturated 记录本次扫描是否至少有一次候选仅因并发上限被挡下。
	admissionSaturated := false
	var admissionRejection *admission.Rejection
	egressUnavailable := false
	var egressProvider, egressAccountRef, egressModel string
	attempted := 0
	session, err := coordinator.beginRouteSession(ctx, request, route, upstream)
	if err != nil {
		return routeExecution{}, err
	}
	refreshedCandidateSnapshot := false
	for attempted < coordinator.upstreamAttemptLimit {
		recruited, err := session.Next(ctx)
		if errors.Is(err, accountcredentials.ErrCredentialIdentityChanged) && !refreshedCandidateSnapshot && attempted == 0 && !request.IncludeEncryptedReasoning() {
			if _, pinned := PinnedAccount(ctx); !pinned {
				// No upstream attempt or output has occurred. Reload once after the
				// account reference changed; never reuse a mismatched candidate/binding.
				refreshedCandidateSnapshot = true
				session, err = coordinator.beginRouteSession(ctx, request, route, upstream)
				if err == nil {
					recruited, err = session.Next(ctx)
				}
			}
		}
		if err != nil {
			if errors.Is(err, accountrouting.ErrNoRoutableAccount) {
				if errors.Is(err, accountrouting.ErrModelCooldown) && route.EffectiveModel() == request.Model() {
					reportChatCooldown(ctx, recruited.PinnedCooldown())
				}
				return routeExecution{
					pendingFailure:       pendingFailure,
					poolExhausted:        true,
					onlyDeferred:         attempted > 0 && onlyDeferred,
					sawRawHTTP429:        sawRawHTTP429,
					concurrencyExhausted: errors.Is(err, accountrouting.ErrConcurrencyExhausted) || admissionSaturated,
					admissionRejection:   admissionRejection,
					egressUnavailable:    egressUnavailable,
					egressProvider:       egressProvider,
					egressAccountRef:     egressAccountRef,
					egressModel:          egressModel,
				}, nil
			}
			// 征召中断发生在任何写出之前，已记录的真实上游失败仍然可交付。
			return routeExecution{pendingFailure: pendingFailure, sawRawHTTP429: sawRawHTTP429}, err
		}
		invokeRequest := request
		attemptCtx := ctx
		if targetEffort := session.TargetEffort(); targetEffort != "" {
			ladder, ladderKnown := lookupBindingLadder(
				coordinator.effortLadders,
				lookupAccountLadders(coordinator.effortLadders),
				recruited.Account().Ref().String(),
				string(route.ProviderID()),
				route.EffectiveModel(),
			)
			wireEffort, supportedTarget := effortalign.ResolveTargetEffort(targetEffort, ladder, ladderKnown)
			if !supportedTarget {
				continue
			}
			alignedRequest, alignErr := request.WithExplicitReasoningEffort(wireEffort)
			if alignErr != nil {
				continue
			}
			invokeRequest = alignedRequest
			attemptCtx = accountrouting.WithRelayEffort(ctx, targetEffort)
		}
		invocation, err := newInvocation(
			invokeRequest,
			route,
			recruited.Account(),
			recruited.Binding(),
			recruited.CredentialObservation(),
			recruited.QuotaBucket(),
		)
		if err != nil {
			return routeExecution{pendingFailure: pendingFailure, sawRawHTTP429: sawRawHTTP429}, err
		}
		outcome, err := coordinator.executeAttempt(
			attemptCtx,
			invocation,
			upstream,
			emit,
			accountFailures,
		)
		if errors.Is(err, ErrAccountEgressUnavailable) {
			egressUnavailable = true
			egressProvider = string(invocation.Route().ProviderID())
			egressAccountRef = invocation.Account().Ref().String()
			egressModel = invocation.Route().EffectiveModel()
			if recruited.SourceExhausted() {
				return routeExecution{
					pendingFailure:       pendingFailure,
					poolExhausted:        true,
					onlyDeferred:         attempted > 0 && onlyDeferred,
					sawRawHTTP429:        sawRawHTTP429,
					concurrencyExhausted: admissionSaturated,
					admissionRejection:   admissionRejection,
					egressUnavailable:    true,
					egressProvider:       egressProvider,
					egressAccountRef:     egressAccountRef,
					egressModel:          egressModel,
				}, nil
			}
			continue
		}
		if errors.Is(err, errAdmittedAccountUnavailable) {
			// Admission is local, not an upstream attempt or account failure.
			continue
		}
		if errors.Is(err, errAdmittedAccountConcurrency) {
			// 排队复核时账号并发已满：本请求仍可稍后重试，不能落成永久无号。
			admissionSaturated = true
			continue
		}
		if rejection, ok := admission.AsRejection(err); ok {
			admissionRejection = rejection
			// 账号/模型自身满额：换下一个候选账号，不算一次上游尝试。
			if rejection.IsOwnAccountSaturated() {
				admissionSaturated = true
				if recruited.SourceExhausted() {
					return routeExecution{
						pendingFailure:       pendingFailure,
						onlyDeferred:         attempted > 0 && onlyDeferred,
						sawRawHTTP429:        sawRawHTTP429,
						concurrencyExhausted: true,
						admissionRejection:   rejection,
						egressUnavailable:    egressUnavailable,
						egressProvider:       egressProvider,
						egressAccountRef:     egressAccountRef,
						egressModel:          egressModel,
					}, nil
				}
				continue
			}
			// 系统/Key/队列满：本路由暂时无法承载，交给其它路由或最终 429 契约。
			return routeExecution{
				pendingFailure:       pendingFailure,
				onlyDeferred:         attempted > 0 && onlyDeferred,
				sawRawHTTP429:        sawRawHTTP429,
				concurrencyExhausted: true,
				admissionRejection:   rejection,
				egressUnavailable:    egressUnavailable,
				egressProvider:       egressProvider,
				egressAccountRef:     egressAccountRef,
				egressModel:          egressModel,
			}, nil
		}
		attempted++
		if err != nil {
			if outcome.Visible() {
				// 本次调用已经写出事件，补发更早的失败会破坏事件序列。
				return routeExecution{}, err
			}
			return routeExecution{pendingFailure: pendingFailure, sawRawHTTP429: sawRawHTTP429}, err
		}
		if !outcome.retry {
			return routeExecution{terminal: true}, nil
		}
		if outcome.capacityRejected && attempted < coordinator.upstreamAttemptLimit {
			return routeExecution{terminal: true}, coordinator.retryChatCapacity(ctx, invocation, upstream, emit, accountFailures, outcome)
		}
		if !outcome.failure.DefersAccountFailureUntilRequestOutcome() {
			onlyDeferred = false
		}
		pendingFailure = outcome.stream
		recordFailureRetryAfterHint(reqState, outcome.failure)
		if isRawHTTP429Failure(outcome.failure) {
			sawRawHTTP429 = true
			evidence := buildUpstream429Evidence(
				"canonical:"+string(request.ClientProtocol()),
				route,
				recruited.Account().Ref(),
				pinned,
				outcome.stream,
				outcome.failure,
			)
			if upstreamretry.Eligible(evidence) {
				coordinator.upstream429Retries.FreezePolicyAtObservation(ctx, reqState, evidence)
				tracker.Record(upstream429Candidate{
					route:             route,
					accountRef:        recruited.Account().Ref(),
					evidence:          evidence,
					cooldownReceipt:   outcome.cooldownReceipt,
					originObservation: outcome.observation,
					stream:            outcome.stream,
				})
			}
		}
		if session.SourceExhausted() {
			return routeExecution{
				pendingFailure:    pendingFailure,
				poolExhausted:     true,
				onlyDeferred:      onlyDeferred,
				sawRawHTTP429:     sawRawHTTP429,
				egressUnavailable: egressUnavailable,
				egressProvider:    egressProvider,
				egressAccountRef:  egressAccountRef,
				egressModel:       egressModel,
			}, nil
		}
	}
	return routeExecution{
		pendingFailure:    pendingFailure,
		poolExhausted:     false,
		onlyDeferred:      attempted > 0 && onlyDeferred,
		sawRawHTTP429:     sawRawHTTP429,
		egressUnavailable: egressUnavailable,
		egressProvider:    egressProvider,
		egressAccountRef:  egressAccountRef,
		egressModel:       egressModel,
	}, nil
}

func (coordinator *Coordinator) newRequestPoolRetryPermit(
	ctx context.Context,
) *requestPoolRetryPermit {
	if coordinator.poolRetries == nil {
		return nil
	}
	if _, pinned := PinnedAccount(ctx); pinned {
		return nil
	}
	return &requestPoolRetryPermit{parent: ctx}
}

func (coordinator *Coordinator) claimPoolRetry(
	ctx context.Context,
	route Route,
	execution routeExecution,
	permit *requestPoolRetryPermit,
) bool {
	// Raw HTTP 429 is governed exclusively by the new upstream 429 retry policy
	// (including when disabled); legacy AGY 500ms pool retry handles only non-429
	// ambiguous failures and never multiplies or overrides 429 attempts.
	if coordinator.poolRetries == nil ||
		permit == nil ||
		route.ProviderID() != inference.ProviderAgy ||
		execution.sawRawHTTP429 ||
		execution.pendingFailure == nil ||
		execution.pendingFailure.Visible() ||
		!execution.poolExhausted ||
		!execution.onlyDeferred {
		return false
	}
	_, pinned := PinnedAccount(ctx)
	return !pinned && permit.claim()
}

// beginRecruitment 创建真实模型征召请求并固定当前不可变候选快照。
func (coordinator *Coordinator) beginRecruitment(
	ctx context.Context,
	request inference.Request,
	route Route,
	transport accountrouting.CredentialTransportPolicy,
) (*accountrouting.RecruitmentSession, error) {
	recruitment, err := coordinator.newRecruitmentRequest(ctx, request, route)
	if err != nil {
		return nil, err
	}
	return coordinator.recruiter.Begin(ctx, recruitment, transport)
}

// newRecruitmentRequest 把 HTTP/CLI Gateway 的请求级账号约束下沉到征召边界。
func (coordinator *Coordinator) newRecruitmentRequest(
	ctx context.Context,
	request inference.Request,
	route Route,
) (accountrouting.Request, error) {
	accountRef, pinned := PinnedAccount(ctx)
	if pinned {
		return accountrouting.NewPinnedRequest(
			coordinator.catalog,
			string(route.ProviderID()),
			route.EffectiveModel(),
			accountRef,
		)
	}
	var recruitment accountrouting.Request
	var err error
	if excluded, found := excludedFallbackAccount(ctx); found {
		recruitment, err = accountrouting.NewRequestExcluding(
			coordinator.catalog,
			string(route.ProviderID()),
			route.EffectiveModel(),
			[]accountcore.AccountRef{excluded},
		)
	} else {
		recruitment, err = accountrouting.NewRequest(
			coordinator.catalog,
			string(route.ProviderID()),
			route.EffectiveModel(),
		)
	}
	if err != nil {
		return accountrouting.Request{}, err
	}
	// 会话亲和键来自客户端请求（请求头/请求体）；携带加密推理链的续接请求要求
	// 绑定账号硬性优先，避免换号导致上游拒绝同账号续接。
	return recruitment.WithSessionAffinity(
		RequestSessionKey(ctx),
		request.IncludeEncryptedReasoning(),
	), nil
}

// preflightCrossProtocol 在跨协议候选派发前做纯本地 encode 预检。
//
// 预检失败不记账号失败、不冷却、不占用准入名额；调用方会把候选跳过并继续
// 其它协议路由。没有预检能力的 adapter 不能承接跨协议请求（fail closed）。
func (coordinator *Coordinator) preflightCrossProtocol(
	ctx context.Context,
	invocation Invocation,
	upstream UpstreamAdapter,
) error {
	native := nativeUpstreamProtocol(invocation.Request().ClientProtocol())
	if native != "" && invocation.Route().ProtocolID() == native {
		return nil
	}
	preflighter, ok := upstream.(RequestPreflighter)
	if !ok {
		return ErrRequestNotRepresentable
	}
	err := preflighter.Preflight(ctx, invocation)
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrRequestNotRepresentable) {
		// 保留底层字段信息给服务端日志；HTTP 客户端仍收到固定的安全文案。
		return fmt.Errorf("%w: %v", ErrRequestNotRepresentable, err)
	}
	return fmt.Errorf("上游请求预检失败: %w", err)
}

// executeAttempt 执行单账号调用并返回尚未对客户端可见的可重试失败。
//
// 请求固定的插件代次有 gateway.attempt 贡献项时，真实尝试被包在该中间件里面（插件可以
// 在 next() 之前拒绝这次尝试，或在未提交的失败上停止换号）；没有插件时行为与之前完全一致。
func (coordinator *Coordinator) executeAttempt(
	ctx context.Context,
	invocation Invocation,
	upstream UpstreamAdapter,
	emit EventSink,
	accountFailures *requestAccountFailureRecorder,
) (attemptOutcome, error) {
	// 每次实际尝试单独解析，包括退避后重新征召的 429 重试。不要把当前
	// 账号的出口写回候选循环的 ctx，也不能在绑定出口失效时回落到直连。
	if coordinator.accountEgress != nil {
		var egressInfo AccountEgressInfo
		if detailResolver, ok := coordinator.accountEgress.(AccountEgressDetailResolver); ok {
			info, err := detailResolver.ResolveAccountEgressInfo(
				ctx, invocation.Route().ProviderID(), invocation.Account().Ref().String(),
			)
			if err != nil || info.Bound && !info.Direct && strings.TrimSpace(info.ProxyURL) == "" {
				if ctx.Err() != nil {
					return attemptOutcome{}, ctx.Err()
				}
				return attemptOutcome{}, ErrAccountEgressUnavailable
			}
			egressInfo = info
		} else {
			proxyURL, required, err := coordinator.accountEgress.ResolveAccountProxy(
				ctx, invocation.Route().ProviderID(), invocation.Account().Ref().String(),
			)
			if err != nil || required && strings.TrimSpace(proxyURL) == "" {
				if ctx.Err() != nil {
					return attemptOutcome{}, ctx.Err()
				}
				return attemptOutcome{}, ErrAccountEgressUnavailable
			}
			egressInfo = AccountEgressInfo{
				Bound:    required,
				ProxyURL: strings.TrimSpace(proxyURL),
			}
		}
		ctx = WithAccountEgressInfo(ctx, egressInfo)
		if egressInfo.ProxyURL != "" {
			ctx = WithAccountProxyURL(ctx, egressInfo.ProxyURL)
		}
		ctx = WithAccountProxyMeta(
			ctx,
			invocation.Route().ProviderID(),
			invocation.Account().Ref().String(),
			invocation.Route().EffectiveModel(),
		)
	}
	stream := newAttemptStream(emit, coordinator.clock)
	observeAccount(ctx, invocation.Account().Ref(), invocation.Account().ProviderID())
	outcome, err, ran := coordinator.runPluginAttemptStage(
		ctx,
		invocation,
		stream,
		accountFailures,
		func(runCtx context.Context) (attemptOutcome, error) {
			return coordinator.runUpstreamAttempt(runCtx, invocation, upstream, stream, accountFailures)
		},
	)
	if ran {
		return outcome, err
	}
	return coordinator.runUpstreamAttempt(ctx, invocation, upstream, stream, accountFailures)
}

// runUpstreamAttempt 执行一次真实上游尝试，并记录它的成功或失败终态。
func (coordinator *Coordinator) runUpstreamAttempt(
	ctx context.Context,
	invocation Invocation,
	upstream UpstreamAdapter,
	stream *attemptStream,
	accountFailures *requestAccountFailureRecorder,
) (attemptOutcome, error) {
	outcome := newAttemptOutcome(stream, false)
	// 先做排队后的资格/凭据复核，再获取准入名额：准入计数会把本次尝试算作
	// 在途，若在复核前获取，账号上限为 1 时会把「自己」判成饱和而误拒。
	invocation, err := coordinator.refreshAdmittedInvocationForAttempt(ctx, invocation, upstream)
	if err != nil {
		return outcome, err
	}
	if err := coordinator.preflightCrossProtocol(ctx, invocation, upstream); err != nil {
		return outcome, err
	}
	if invocation.capacityRetry {
		invocation, err = coordinator.refreshCapacityRetry(ctx, invocation, upstream)
		if err != nil {
			return outcome, err
		}
	}
	lease, err := coordinator.acquireAttemptSlots(ctx, invocation)
	if err != nil {
		return outcome, err
	}
	defer lease.Release()
	attemptScope := clientkeystats.AttemptBegin(
		ctx,
		invocation.Account().ProviderID(),
		invocation.Account().Ref().String(),
		invocation.Route().EffectiveModel(),
	)
	defer func() {
		aborted := ctx.Err() != nil || stream.Err() != nil
		attemptScope.Finish(aborted)
	}()
	result, executeErr := coordinator.executeChatAware(ctx, invocation, upstream, stream)
	if stream.Err() != nil {
		return outcome, stream.Err()
	}
	if executeErr != nil {
		return outcome, fmt.Errorf("执行上游推理失败: %w", executeErr)
	}
	if !result.IsValid() {
		return outcome, ErrInvalidAttemptResult
	}
	route, err := runtimecore.NewModelRoute(
		invocation.Account().Ref(),
		invocation.Route().EffectiveModel(),
	)
	if err != nil {
		return outcome, ErrInvalidInvocation
	}
	if result.Completed() {
		success, successErr := NewAttemptSuccess(stream.TerminalAt())
		if successErr != nil {
			return outcome, successErr
		}
		if usage, ok := stream.Usage(); ok {
			success = success.WithUsage(usage)
		}
		success = success.WithQuotaBucket(invocation.QuotaBucket())
		providerID := string(invocation.Route().ProviderID())
		accountFailures.ForgetPending(providerID, route)
		return outcome, coordinator.completeAttempt(
			ctx,
			providerID,
			route,
			invocation.CredentialObservation(),
			success,
			stream,
			accountFailures,
		)
	}
	retry, receipt, err := coordinator.failAttempt(
		ctx,
		route,
		string(invocation.Route().ProviderID()),
		invocation.CredentialObservation(),
		result.Failure(),
		stream,
		accountFailures,
	)
	if err != nil {
		return outcome, err
	}
	outcome = newFailedAttemptOutcomeWithReceipt(
		stream,
		retry,
		result.Failure(),
		receipt,
		invocation.CredentialObservation(),
	)
	outcome.capacityRejected = result.capacityRejected
	return outcome, nil
}

// completeAttempt 先清理当前元组状态，再提交成功终态。
func (coordinator *Coordinator) completeAttempt(
	ctx context.Context,
	providerID string,
	route runtimecore.ModelRoute,
	observation accountcredentials.CredentialObservation,
	success AttemptSuccess,
	stream *attemptStream,
	accountFailures *requestAccountFailureRecorder,
) error {
	if !stream.Completed() {
		return ErrInvalidUpstreamEventStream
	}
	if err := accountFailures.FinalizeSuccess(ctx, providerID, route); err != nil {
		return fmt.Errorf("提交请求级上游失败状态失败: %w", err)
	}
	if _, err := coordinator.attempts.RecordSuccess(
		ctx,
		route,
		observation,
		success,
	); err != nil {
		return fmt.Errorf("记录上游成功状态失败: %w", err)
	}
	return stream.FlushTerminal()
}

// failAttempt 先记录失败，再决定换号或向客户端提交失败终态。
func (coordinator *Coordinator) failAttempt(
	ctx context.Context,
	route runtimecore.ModelRoute,
	providerID string,
	observation accountcredentials.CredentialObservation,
	failure AttemptFailure,
	stream *attemptStream,
	accountFailures *requestAccountFailureRecorder,
) (bool, runtimecore.CooldownReceipt, error) {
	if stream.Completed() ||
		stream.FailedWithDifferent(failure.ResponseFailure()) {
		return false, runtimecore.CooldownReceipt{}, ErrInvalidUpstreamEventStream
	}
	if err := stream.EnsureFailureWithMetadata(failure.ResponseFailure(), failure.ResponseMetadata()); err != nil {
		return false, runtimecore.CooldownReceipt{}, err
	}
	receipt, err := accountFailures.RecordWithReceipt(
		ctx,
		providerID,
		route,
		observation,
		failure,
	)
	if err != nil {
		return false, runtimecore.CooldownReceipt{}, fmt.Errorf("记录上游失败状态失败: %w", err)
	}
	if failure.RuntimeKind() == runtimecore.FailureModelUnsupported {
		// 刷新是修复后续路由快照的旁路任务；队列关闭或拒绝入队不能覆盖
		// 已经记录的真实上游终态，也不能阻止当前请求按原策略换号。
		_ = coordinator.modelRefreshes.ScheduleModelRefresh(
			ctx,
			route.AccountRef(),
			providerID,
		)
	}
	reportChatCapacity(ctx, failure, receipt, coordinator.clock)
	if !stream.Visible() && failure.retriesAnotherAccount() {
		return true, receipt, nil
	}
	if err := accountFailures.FinalizeFailure(ctx); err != nil {
		return false, runtimecore.CooldownReceipt{}, fmt.Errorf("提交请求级上游失败状态失败: %w", err)
	}
	if reqState, ok := upstreamretry.RequestStateFromContext(ctx); ok {
		recordFailureRetryAfterHint(reqState, failure)
		if !stream.Visible() && isRawHTTP429Failure(failure) {
			now := time.Now().UTC()
			if coordinator.clock != nil {
				now = coordinator.clock().UTC()
			}
			retries, totalWait := reqState.Summary()
			retryAfter, action := reqState.RetryAfterHeader(now)
			if retries > 0 || action == upstreamretry.RetryAfterHeaderSet {
				observeUpstream429Headers(ctx, retries, totalWait, retryAfter)
			}
		}
	}
	return false, runtimecore.CooldownReceipt{}, stream.FlushTerminal()
}

// validateExecute 在调用任何外部端口前拒绝零值。
func (coordinator *Coordinator) validateExecute(
	ctx context.Context,
	request inference.Request,
	emit EventSink,
) error {
	if coordinator == nil ||
		coordinator.catalog == nil ||
		coordinator.routes == nil ||
		coordinator.recruiter == nil ||
		coordinator.upstreams == nil ||
		coordinator.attempts == nil ||
		coordinator.modelRefreshes == nil ||
		coordinator.clock == nil ||
		ctx == nil ||
		emit == nil ||
		!request.ClientProtocol().IsValid() ||
		request.Model() == "" ||
		!request.RequiredCapabilities().IsValid() {
		return ErrInvalidExecuteRequest
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return nil
}

// finishExhaustedPlan 提交最后一个已记录的安全失败，或返回无账号错误。
func finishExhaustedPlan(pendingFailure *attemptStream) error {
	if pendingFailure == nil {
		return ErrNoRoutableAccount
	}
	return pendingFailure.FlushTerminal()
}
