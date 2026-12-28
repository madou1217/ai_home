// Package inferenceruntime 装配 Canonical 推理所需的应用服务。
//
// 该组合根不拥有数据库、HTTP 路由或账号运行态策略；调用方必须注入同一个
// 完整运行态端口，供账号征召读取资格并供 Coordinator 记录终态。
package inferenceruntime

import (
	"errors"
	"fmt"
	accountcore "github.com/madou1217/ai_home/core/accounts"

	"github.com/madou1217/ai_home/application/accountcredentials"
	"github.com/madou1217/ai_home/application/accountrouting"
	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/application/accountscheduling"
	"github.com/madou1217/ai_home/application/admission"
	"github.com/madou1217/ai_home/application/effortbinding"
	"github.com/madou1217/ai_home/application/inferencegateway"
	"github.com/madou1217/ai_home/application/upstreamretry"
	"github.com/madou1217/ai_home/core/providers"
)

var (
	// ErrInvalidDependencies 表示 Runtime 缺少必要端口或子组件构造失败。
	ErrInvalidDependencies = errors.New("推理 Runtime 依赖无效")
)

// AccountStore 组合推理热路径所需的候选读取和版本化凭据端口。
//
// 该接口不包含账号管理、Profile、Usage 或模型维护写入，避免组合根依赖胖接口。
type AccountStore interface {
	accountrouting.CandidateSource
	accountapp.CredentialVersionStore
}

// AccountRuntime 是账号征召与推理终态共享的完整运行态边界。
//
// 实现必须处理全部 FailureAction，并使用 AttemptFailure.BlockDirective 决定硬阻塞
// 作用域；只保存模型 cooldown，或重新按 FailureKind 猜测作用域，都不满足该端口语义。
type AccountRuntime interface {
	accountrouting.RuntimeEligibilitySource
	inferencegateway.AttemptRecorder
}

// CredentialResolver is the shared in-process credential authority. A Server
// injects its existing resolver so refresh singleflight and projection/re-key
// callbacks do not vary by management, model, usage or inference entrypoint.
type CredentialResolver interface {
	accountrouting.CredentialResolver
	inferencegateway.CredentialObservationVerifier
}

// Dependencies 声明 Canonical Runtime 的最小生产组合边界。
type Dependencies struct {
	// Catalog 校验 Provider，并供账号征召构造规范请求。
	Catalog *providers.Catalog
	// Store 延迟读取模型倒排候选与版本化凭据。
	Store AccountStore
	// Runtime 同时负责征召资格读取和完整失败状态记录。
	Runtime AccountRuntime
	// Weights 提供账号剩余额度，用于加权随机选号；为空时按等概率随机。
	Weights accountrouting.AccountWeightSource
	// UsageGate 是选号前的额度门禁；为空表示不启用。
	UsageGate accountrouting.UsageGate
	// Scheduling 是账号/Provider 调度策略；为空时退回内联判定。
	Scheduling *accountscheduling.Evaluator
	// Strategy 是选号策略；零值非法，必须由调用方显式解析后传入。
	Strategy accountrouting.SelectionStrategy
	// Routes 负责客户端模型到真实上游路由计划的解析。
	Routes inferencegateway.RouteResolver
	// CredentialStrategies 注册当前 Provider 的凭据刷新策略。
	CredentialStrategies []accountcredentials.RefreshStrategy
	// Credentials is preferred; strategies only construct a standalone resolver.
	Credentials CredentialResolver
	// DelegateCredentialRefresh 表示嵌入宿主独占 OAuth 刷新，解析器不自行刷新。
	DelegateCredentialRefresh bool
	// OwnsCredentialRefresh 判定「这条账号的凭据由本进程刷新」。
	// 嵌入宿主台账里没有的账号（无台账投影账号）在委托模式下也必须自刷新，
	// 否则 token 过期后推理会一路 401 且没人能救。
	OwnsCredentialRefresh func(accountcore.AccountRef) bool
	// Upstreams 注册按真实线协议区分的上游 Adapter。
	Upstreams []inferencegateway.UpstreamAdapter
	// ModelRefreshes 接收模型不支持后的异步本地目录修复信号。
	ModelRefreshes inferencegateway.ModelRefreshScheduler
	// Clock 提供 OAuth 过期判断和凭据版本时间。
	Clock accountapp.Clock
	// UpstreamAttemptLimit 为零时使用 Coordinator 的安全默认值。
	UpstreamAttemptLimit int
	// PoolRetries 是生产必需的 AGY 请求级有界第二轮策略。
	PoolRetries *inferencegateway.RequestPoolRetryPolicy
	// Upstream429Retries 是可选的全局/按账号上游 HTTP 429 有界等待重试控制器。
	Upstream429Retries *upstreamretry.Controller
	// RequestRewriter 在派发前按已解析的 Provider 改写 Canonical 请求。
	//
	// 生产注入的是 vision guard：目标模型看不见图片时把图片换成可借视文本。
	RequestRewriter inferencegateway.RequestRewriter
	// AccountEgress 为每个被选中的账号解析网关侧出口（可选）。
	AccountEgress inferencegateway.AccountEgressResolver
	// AccountHints 解析会话级模型改写携带的一次性账号（可选）。
	AccountHints inferencegateway.AccountHintResolver
	// EffortBindings 可选：持久化 effort 绑定规则读取端口。
	EffortBindings effortbinding.Reader
	// EffortLadders 可选：模型推理档位阶梯（账号级扩展由实现类型断言提供）。
	EffortLadders inferencegateway.EffortLadderReader
	// EffortPolicies 可选：账号级 Relay Effort 准入门禁；为 nil 时默认使用本组件的 Recruiter。
	EffortPolicies accountrouting.RelayEffortPolicySource
}

// Components 保存 Canonical Executor 与其共享的账号征召器。
//
// Host 可以把同一个 Recruiter 注入需要保留原生请求证明的旁路传输，确保
// Canonical 与 Native Relay 使用同一份公平票号、模型倒排和运行态资格。
type Components struct {
	executor  *inferencegateway.Coordinator
	recruiter *accountrouting.Recruiter
	runtime   AccountRuntime
}

// Executor 返回已经完成上游协议注册的 Canonical 执行器。
func (components *Components) Executor() *inferencegateway.Coordinator {
	if components == nil {
		return nil
	}
	return components.executor
}

// Recruiter 返回与 Executor 共用的账号征召器。
func (components *Components) Recruiter() *accountrouting.Recruiter {
	if components == nil {
		return nil
	}
	return components.recruiter
}

// Runtime 返回与 Executor 共用的账号运行态边界。
//
// 需要「账号对某模型当前是否可用」的调用方（例如钉选账号的回落判定）复用它，
// 避免各自另开一条运行态读取路径而产生分叉。
func (components *Components) Runtime() AccountRuntime {
	if components == nil {
		return nil
	}
	return components.runtime
}

// New 创建共享同一账号运行态和凭据解析器的 Canonical Executor。
func New(dependencies Dependencies) (*inferencegateway.Coordinator, error) {
	components, err := NewComponents(dependencies)
	if err != nil {
		return nil, err
	}
	return components.Executor(), nil
}

// NewComponents 创建可由 Canonical 与原生旁路共同复用的推理组件。
func NewComponents(dependencies Dependencies) (*Components, error) {
	if err := validateDependencies(dependencies); err != nil {
		return nil, err
	}
	credentials := dependencies.Credentials
	if credentials == nil {
		standalone, err := accountcredentials.NewResolver(accountcredentials.Dependencies{
			Store: dependencies.Store, Strategies: dependencies.CredentialStrategies,
			Clock: dependencies.Clock, RefreshDelegated: dependencies.DelegateCredentialRefresh,
			OwnsRefresh: dependencies.OwnsCredentialRefresh,
		})
		if err != nil {
			return nil, wrapDependencyError("创建账号凭据解析器失败", err)
		}
		credentials = standalone
	}
	recruiter, err := accountrouting.NewRecruiter(
		accountrouting.Dependencies{
			Candidates:  dependencies.Store,
			Runtime:     dependencies.Runtime,
			Credentials: credentials,
			Weights:     dependencies.Weights,
			Usage:       dependencies.UsageGate,
			Scheduling:  dependencies.Scheduling,
			Concurrency: admission.Observer{},
			Strategy:    dependencies.Strategy,
		},
	)
	if err != nil {
		return nil, wrapDependencyError("创建账号征召器失败", err)
	}
	upstreams, err := inferencegateway.NewUpstreamRegistry(
		dependencies.Upstreams...,
	)
	if err != nil {
		return nil, wrapDependencyError("创建上游协议注册表失败", err)
	}
	effortPolicies := dependencies.EffortPolicies
	if effortPolicies == nil {
		effortPolicies = recruiter
	}
	coordinator, err := inferencegateway.NewCoordinator(
		inferencegateway.Dependencies{
			EffortBindings:         dependencies.EffortBindings,
			EffortLadders:          dependencies.EffortLadders,
			EffortPolicies:         effortPolicies,
			Catalog:                dependencies.Catalog,
			Routes:                 dependencies.Routes,
			Recruiter:              recruiter,
			Upstreams:              upstreams,
			Attempts:               dependencies.Runtime,
			CredentialObservations: credentials,
			Clock:                  dependencies.Clock,
			ModelRefreshes:         dependencies.ModelRefreshes,
			UpstreamAttemptLimit:   dependencies.UpstreamAttemptLimit,
			PoolRetries:            dependencies.PoolRetries,
			Upstream429Retries:     dependencies.Upstream429Retries,
			RequestRewriter:        dependencies.RequestRewriter,
			AccountEgress:          dependencies.AccountEgress,
			AccountHints:           dependencies.AccountHints,
		},
	)
	if err != nil {
		return nil, wrapDependencyError("创建 Canonical Coordinator 失败", err)
	}
	return &Components{
		executor:  coordinator,
		recruiter: recruiter,
		runtime:   dependencies.Runtime,
	}, nil
}

// validateDependencies 在创建任何有状态子组件前拒绝不完整组合。
func validateDependencies(dependencies Dependencies) error {
	if dependencies.Catalog == nil ||
		dependencies.Store == nil ||
		dependencies.Runtime == nil ||
		dependencies.Routes == nil ||
		(dependencies.Credentials == nil && len(dependencies.CredentialStrategies) == 0) ||
		len(dependencies.Upstreams) == 0 ||
		dependencies.ModelRefreshes == nil ||
		dependencies.PoolRetries == nil ||
		dependencies.Clock == nil {
		return ErrInvalidDependencies
	}
	return nil
}

// wrapDependencyError 同时保留组合根错误和具体子组件错误身份。
func wrapDependencyError(message string, err error) error {
	return fmt.Errorf("%w: %s: %w", ErrInvalidDependencies, message, err)
}
