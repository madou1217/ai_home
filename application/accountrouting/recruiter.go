// Package accountrouting 负责从紧凑账号候选中征召一个当前可用的账号。
//
// 该应用层只组合候选读取、运行态资格和凭据可用化，不认识 SQLite、HTTP、
// Provider SDK、usage 存储或具体运行态实现。
package accountrouting

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/madou1217/ai_home/application/accountcredentials"
	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/application/accountscheduling"
	"github.com/madou1217/ai_home/application/admission"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	schedcore "github.com/madou1217/ai_home/core/accountscheduling"
	"github.com/madou1217/ai_home/core/providers"
)

const (
	// MaxExcludedAccounts 限制跨尝试排除集合，固定小数组避免热路径 Map。
	MaxExcludedAccounts = 4
)

var (
	// ErrInvalidDependencies 表示征召器缺少模型候选、运行态或凭据端口。
	ErrInvalidDependencies = errors.New("账号征召器依赖无效")
	// ErrInvalidRequest 表示 Provider、真实模型或上下文无效。
	ErrInvalidRequest = errors.New("账号征召请求无效")
	// ErrInvalidCandidateSnapshot 表示候选源违反了快照、Provider 或身份合同。
	ErrInvalidCandidateSnapshot = errors.New("账号征召候选快照无效")
	// ErrInvalidResolvedCredential 表示凭据解析结果不属于候选账号。
	ErrInvalidResolvedCredential = errors.New("账号征召凭据无效")
	// ErrInvalidRuntimeEligibility 表示运行态端口返回了不完整的资格值。
	ErrInvalidRuntimeEligibility = errors.New("账号征召运行态资格无效")
	// ErrInvalidCredentialTransport 表示调用方没有提供当前上游协议的凭据传输策略。
	ErrInvalidCredentialTransport = errors.New("账号征召凭据传输策略无效")
	// ErrNoRoutableAccount 表示当前候选快照没有可直接交给上游的账号。
	ErrNoRoutableAccount = errors.New("没有可征召账号")
	// ErrConcurrencyExhausted 表示没有可征召账号的唯一原因是并发上限。
	//
	// 它包装 ErrNoRoutableAccount（errors.Is 仍成立），让入站层把「全部候选都被
	// 并发上限挡下」映射成可重试的 429，而不是永久的 503。
	ErrConcurrencyExhausted = errors.New("候选账号仅因并发上限不可征召")
	// ErrModelCooldown 表示没有可征召账号的唯一原因是 (账号,模型) 软冷却。
	//
	// 它同样包装 ErrNoRoutableAccount。429 等待后的重征召遇到它时，调用方应继续
	// 按策略等待，而不是立刻把上游 429 交还给客户端：冷却通常正是本次 429 留下的。
	ErrModelCooldown = errors.New("候选账号仅因模型冷却不可征召")
)

// CandidateSource 提供已经按 Provider、模型和启用状态筛选的不可变候选快照。
type CandidateSource interface {
	// LoadRoutingCandidates 返回当前原子发布的完整本地候选快照。
	LoadRoutingCandidates(
		ctx context.Context,
		providerID string,
		modelID runtimecore.ModelID,
	) (*accountapp.RoutingCandidates, error)
}

// PinnedCandidateSource 是 CandidateSource 的可选扩展：显式钉选时返回该账号自身的
// 候选快照。
//
// “不参与自动选号池”（alias-pool opt-out）和“手动路由排除”表达的是“不要自动选我”，
// 不是“禁止显式使用我”。钉选是调用方的显式选择，必须绕过这两类排除；启停（enabled）
// 与凭据/能力硬阻塞（credentialExcluded）仍然生效。
type PinnedCandidateSource interface {
	LoadPinnedCandidate(
		ctx context.Context,
		providerID string,
		modelID runtimecore.ModelID,
		accountRef accountcore.AccountRef,
	) (*accountapp.RoutingCandidates, error)
}

// CredentialResolver 把候选账号凭据解析为当前可直接使用的版本。
type CredentialResolver interface {
	// ResolveObservedCredentialBinding 延迟读取凭据，并从同一快照返回低敏观察。
	ResolveObservedCredentialBinding(
		ctx context.Context,
		accountRef accountcore.AccountRef,
	) (
		accountapp.CredentialBinding,
		accountcredentials.CredentialObservation,
		error,
	)
}

// CredentialTransportPolicy 判断领域凭据能否由当前上游协议安全承载。
//
// 该策略只表达本地协议兼容性，不执行网络请求，也不改变账号运行态。
type CredentialTransportPolicy interface {
	// SupportsCredential 返回当前 Adapter 是否可以直接使用该凭据。
	SupportsCredential(credential accountapp.Credential) bool
}

// RuntimeEligibilitySource 提供账号与真实模型元组的当前运行态资格。
type RuntimeEligibilitySource interface {
	// CheckEligibility 在读取凭据前判断硬阻塞或模型 cooldown。
	CheckEligibility(
		ctx context.Context,
		route runtimecore.ModelRoute,
	) (runtimecore.Eligibility, error)
}

// UsageDecision 是选号前的额度判定结果。
//
// Blocked 为 true 时 Status/Reason 携带与 Node account-usage-gate 相同的稳定码，
// 供调用方记录日志或展示；空值表示不阻断。
type UsageDecision struct {
	Blocked bool
	Status  string
	Reason  string
	// Buckets 是该账号对该模型的额度档位事实，交给调度策略选择消费档位。
	Buckets []schedcore.Bucket
}

// UsageGate 提供账号对指定真实模型的额度资格。
//
// 实现必须在读取凭据前给出结论；返回错误表示门禁本身不可用，调用方应终止本次
// 征召而不是把账号当作可用（额度真相不可得时 fail-closed）。
type UsageGate interface {
	EvaluateScheduling(
		ctx context.Context,
		providerID string,
		accountRef accountcore.AccountRef,
		modelID runtimecore.ModelID,
	) (UsageDecision, error)
}

// ConcurrencyObserver 提供账号/模型的实时在途并发（准入控制器实现）。
//
// 为 nil 时不做并发饱和判定，行为与引入准入前一致。
type ConcurrencyObserver interface {
	Observe(provider, accountRef, model string) admission.Observation
}

// Dependencies 声明征召器所需的四个最小应用端口。
type Dependencies struct {
	// Candidates 负责从本地模型倒排读取启用账号的不可变紧凑快照。
	Candidates CandidateSource
	// Runtime 负责在敏感凭据读取前排除运行态不可用元组。
	Runtime RuntimeEligibilitySource
	// Credentials 负责单账号凭据读取和必要刷新。
	Credentials CredentialResolver
	// Weights 提供账号剩余额度；为空时所有账号按等概率参与随机选号。
	Weights AccountWeightSource
	// Usage 是选号前的额度门禁；为空表示不启用（等价 Node 没有额度策略）。
	Usage UsageGate
	// Scheduling 是账号/Provider 调度策略，与 WebUI 路由诊断共用同一套判定。
	// 为空时退回"运行态资格 + 额度门禁"的内联判定（旧组合方式）。
	Scheduling *accountscheduling.Evaluator
	// Concurrency 提供实时在途并发，用于在选号时跳过已饱和账号；可为空。
	Concurrency ConcurrencyObserver
	// Strategy 是选号策略；零值非法，必须由调用方显式解析。
	Strategy SelectionStrategy
}

// RateLimitCooldownWaiver 把运行态原子返回的 CooldownReceipt 与失败尝试当时读取的
// 原始 CredentialObservation 绑定成请求级豁免凭证，确保 429 等待期间若账号已重新认证
// 换代，旧代次的自冷却豁免绝不会转移到新凭据代次。
type RateLimitCooldownWaiver struct {
	Receipt     runtimecore.CooldownReceipt
	Observation accountcredentials.CredentialObservation
}

// IsValid 检查豁免凭证同时具备有效的 FailureRateLimited 代次凭证与匹配的凭据观察。
func (waiver RateLimitCooldownWaiver) IsValid() bool {
	return waiver.Receipt.IsValid() &&
		waiver.Receipt.Kind() == runtimecore.FailureRateLimited &&
		waiver.Observation.IsValid() &&
		waiver.Observation.AccountRef() == waiver.Receipt.Route().AccountRef()
}

// IsZero 判断豁免凭证是否为零值。
func (waiver RateLimitCooldownWaiver) IsZero() bool {
	return waiver.Receipt == (runtimecore.CooldownReceipt{}) &&
		waiver.Observation == (accountcredentials.CredentialObservation{})
}

func sameCredentialObservation(
	left accountcredentials.CredentialObservation,
	right accountcredentials.CredentialObservation,
) bool {
	return left.IsValid() &&
		right.IsValid() &&
		left.AccountRef() == right.AccountRef() &&
		left.ProviderID() == right.ProviderID() &&
		left.UpdatedAt().Equal(right.UpdatedAt()) &&
		left.IsStaticSecret() == right.IsStaticSecret()
}

// Request 是经过 Provider 注册表校验的征召请求。
type Request struct {
	providerID    string
	modelID       runtimecore.ModelID
	pinnedAccount accountcore.AccountRef
	excluded      [MaxExcludedAccounts]accountcore.AccountRef
	excludedCount uint8
	// sessionKey 是客户端会话标识；非空时启用会话亲和。
	sessionKey string
	// preserveAffinity 表示该请求携带必须同账号续接的加密推理链，绑定账号即使仅被
	// （账号,模型）软冷却挡住也要硬性优先（与 Node 的 preserveEncryptedReasoningAffinity 同构）。
	preserveAffinity bool
	// rateLimitCooldownWaiver 仅用于 429 退避等待后的单次同账号重征召：只允许
	// 越过由本次请求写入并从运行态同锁返回的精确 FailureRateLimited 代次凭证，且
	// 要求重解析后的凭据仍属于失败当时观察到的同一持久化凭据代次；绝不放行任何硬阻塞、
	// 额度门禁、不同模型、更新的并发冷却或已换代凭据。
	rateLimitCooldownWaiver RateLimitCooldownWaiver
}

// NewRequest 规范化 Provider，并校验别名解析后的真实模型。
//
// modelID 必须是别名解析后的真实上游模型，不能使用客户端模型别名。
func NewRequest(
	catalog *providers.Catalog,
	providerID string,
	modelID string,
) (Request, error) {
	return newRequest(catalog, providerID, modelID, "", nil)
}

// NewRequestExcluding 创建普通公平征召请求，并跳过当前调用已经尝试的账号。
//
// 排除集合有固定上限且必须去重；该能力只用于响应尚未提交前的失败换号，
// 不能与固定账号请求组合。
func NewRequestExcluding(
	catalog *providers.Catalog,
	providerID string,
	modelID string,
	excluded []accountcore.AccountRef,
) (Request, error) {
	return newRequest(catalog, providerID, modelID, "", excluded)
}

// NewPinnedRequest 创建只允许征召指定稳定账号的请求。
//
// 固定账号仍必须存在于目标 Provider、模型的启用候选快照中，并继续经过运行态、
// 凭据和传输能力校验；任何失败都不得回退到同池其他账号。
func NewPinnedRequest(
	catalog *providers.Catalog,
	providerID string,
	modelID string,
	accountRef accountcore.AccountRef,
) (Request, error) {
	if !accountRef.IsValid() {
		return Request{}, ErrInvalidRequest
	}
	return newRequest(catalog, providerID, modelID, accountRef, nil)
}

// newRequest 统一普通征召和固定账号征召的 Provider、模型校验。
func newRequest(
	catalog *providers.Catalog,
	providerID string,
	modelID string,
	pinnedAccount accountcore.AccountRef,
	excluded []accountcore.AccountRef,
) (Request, error) {
	if catalog == nil {
		return Request{}, ErrInvalidRequest
	}
	canonicalProviderID, found := catalog.CanonicalID(providerID)
	if !found {
		return Request{}, ErrInvalidRequest
	}
	runtimeModelID, err := runtimecore.NewModelID(modelID)
	if err != nil {
		return Request{}, errors.Join(ErrInvalidRequest, err)
	}
	if len(excluded) > MaxExcludedAccounts ||
		(pinnedAccount.IsValid() && len(excluded) > 0) {
		return Request{}, ErrInvalidRequest
	}
	request := Request{
		providerID:    canonicalProviderID,
		modelID:       runtimeModelID,
		pinnedAccount: pinnedAccount,
		excludedCount: uint8(len(excluded)),
	}
	for index, accountRef := range excluded {
		if !accountRef.IsValid() || request.excludesBefore(accountRef, index) {
			return Request{}, ErrInvalidRequest
		}
		request.excluded[index] = accountRef
	}
	return request, nil
}

// ProviderID 返回规范 Provider ID。
func (request Request) ProviderID() string {
	return request.providerID
}

// ModelID 返回别名解析后的真实上游模型 ID。
func (request Request) ModelID() runtimecore.ModelID {
	return request.modelID
}

// PinnedAccount 返回请求唯一允许的账号；普通公平征召返回 false。
func (request Request) PinnedAccount() (accountcore.AccountRef, bool) {
	return request.pinnedAccount, request.pinnedAccount.IsValid()
}

// WithSessionAffinity 返回附带会话亲和信息的请求副本。
//
// sessionKey 为空时不改变请求；preserve 只对携带加密推理链的续接请求为真。
func (request Request) WithSessionAffinity(
	sessionKey string,
	preserve bool,
) Request {
	if sessionKey == "" {
		return request
	}
	request.sessionKey = sessionKey
	request.preserveAffinity = preserve
	return request
}

// WithRateLimitCooldownWaiver 附加本次 429 等待后允许重入的原子运行态与凭据代次豁免凭证。
//
// 仅对与 pinnedAccount、providerID、modelID 一致的单账号生效，且要求运行态当前仍精确
// 匹配该 FailureRateLimited 的单调代次与 RetryAt，同时重解析凭据仍匹配失败时的原始
// CredentialObservation；任何新并发失败、凭据换代、恢复、硬阻塞或额度阻断都会拒绝。
func (request Request) WithRateLimitCooldownWaiver(
	waiver RateLimitCooldownWaiver,
) Request {
	if !waiver.IsValid() ||
		!request.pinnedAccount.IsValid() ||
		request.pinnedAccount != waiver.Receipt.Route().AccountRef() ||
		request.modelID != waiver.Receipt.Route().ModelID() ||
		waiver.Observation.ProviderID() != request.providerID {
		return request
	}
	request.rateLimitCooldownWaiver = waiver
	return request
}

// allowsRateLimitCooldownRetry 判断候选是否严格命中本次 429 写入返回的原子代次凭证。
func (request Request) allowsRateLimitCooldownRetry(
	route runtimecore.ModelRoute,
	eligibility runtimecore.Eligibility,
) bool {
	return request.rateLimitCooldownWaiver.IsValid() &&
		request.pinnedAccount == route.AccountRef() &&
		request.modelID == route.ModelID() &&
		request.rateLimitCooldownWaiver.Observation.ProviderID() == request.providerID &&
		request.rateLimitCooldownWaiver.Receipt.Matches(route, eligibility)
}

// isValid 防止零值或跨层篡改请求进入候选端口。
func (request Request) isValid() bool {
	if request.ProviderID() == "" ||
		!request.ModelID().IsValid() ||
		request.excludedCount > MaxExcludedAccounts ||
		(request.pinnedAccount != "" && !request.pinnedAccount.IsValid()) ||
		(request.pinnedAccount.IsValid() && request.excludedCount > 0) ||
		(!request.rateLimitCooldownWaiver.IsZero() &&
			(!request.rateLimitCooldownWaiver.IsValid() ||
				request.pinnedAccount != request.rateLimitCooldownWaiver.Receipt.Route().AccountRef() ||
				request.modelID != request.rateLimitCooldownWaiver.Receipt.Route().ModelID() ||
				request.rateLimitCooldownWaiver.Observation.ProviderID() != request.providerID)) {
		return false
	}
	for index := 0; index < int(request.excludedCount); index++ {
		accountRef := request.excluded[index]
		if !accountRef.IsValid() || request.excludesBefore(accountRef, index) {
			return false
		}
	}
	return true
}

// excludesBefore 在线性固定小数组中检查重复或候选排除。
func (request Request) excludesBefore(
	accountRef accountcore.AccountRef,
	limit int,
) bool {
	for index := 0; index < limit; index++ {
		if request.excluded[index] == accountRef {
			return true
		}
	}
	return false
}

// excludes 判断当前候选是否已经在同一调用中失败过。
func (request Request) excludes(accountRef accountcore.AccountRef) bool {
	return request.excludesBefore(accountRef, int(request.excludedCount))
}

// Result 保存一次征召的账号、凭据和本次扫描进度。
type Result struct {
	account         accountapp.RoutingAccount
	binding         accountapp.CredentialBinding
	observation     accountcredentials.CredentialObservation
	examined        int
	sourceExhausted bool
	// quotaBucket 是调度策略为本次请求选定的额度档位；空表示不区分档位。
	quotaBucket string
	// usedRateLimitCooldownWaiver 表示本次选中依赖了 429 自冷却豁免而非独立可用。
	usedRateLimitCooldownWaiver bool
	// concurrencyBlocked 统计仅因并发上限被跳过的候选数。
	concurrencyBlocked int
	// modelCooldownBlocked 统计仅因 (账号,模型) 软冷却被跳过的候选数。
	modelCooldownBlocked int
	pinnedCooldown       runtimecore.Eligibility
	// otherBlocked 表示扫描中出现了并发/冷却以外的跳过，不能把整轮归因为可重试状态。
	otherBlocked bool
}

// Account 返回本次选中的紧凑账号投影。
func (result Result) Account() accountapp.RoutingAccount {
	return result.account
}

// Binding 返回已经按候选账号复核的稳定凭据绑定。
func (result Result) Binding() accountapp.CredentialBinding {
	return result.binding
}

// CredentialObservation 返回解析该凭据时看到的持久化时间，不包含秘密。
func (result Result) CredentialObservation() accountcredentials.CredentialObservation {
	return result.observation
}

// QuotaBucket 返回策略为本次请求选定的额度档位，供用量记账归因。
func (result Result) QuotaBucket() string {
	return result.quotaBucket
}

// Credential 返回稳定绑定中的当前 Provider 凭据。
func (result Result) Credential() accountapp.Credential {
	return result.binding.Credential()
}

// Examined 返回本次实际尝试解析凭据的候选数量。
func (result Result) Examined() int {
	return result.examined
}

// SourceExhausted 表示当前请求固定的候选快照已经扫描完毕。
func (result Result) SourceExhausted() bool {
	return result.sourceExhausted
}

// ModelCooldownBlocked 返回仅因 (账号,模型) 软冷却被跳过的候选数。
func (result Result) ModelCooldownBlocked() int {
	return result.modelCooldownBlocked
}

// PinnedCooldown 只保留指定账号实际被挡下的冷却，不从账号池推断单个账号状态。
func (result Result) PinnedCooldown() runtimecore.Eligibility { return result.pinnedCooldown }

// ConcurrencyBlocked 返回仅因并发上限被跳过的候选数。
func (result Result) ConcurrencyBlocked() int {
	return result.concurrencyBlocked
}

// OtherBlocked 表示扫描中出现了并发或软冷却以外的跳过（额度门禁、模型目录、
// 凭据、策略等）。只用于低敏诊断，不参与路由判定。
func (result Result) OtherBlocked() bool {
	return result.otherBlocked
}

// UsedRateLimitCooldownWaiver 返回本次征召是否实际依赖了 429 自冷却豁免。
// 账号已独立可调度（冷却到期/已清除）时为 false，允许正常使用重新认证后的新凭据。
func (result Result) UsedRateLimitCooldownWaiver() bool {
	return result.usedRateLimitCooldownWaiver
}

// Recruiter 编排本地模型候选、运行态和凭据可用化。
type Recruiter struct {
	candidates  CandidateSource
	runtime     RuntimeEligibilitySource
	credentials CredentialResolver
	weights     AccountWeightSource
	usage       UsageGate
	scheduling  *accountscheduling.Evaluator
	concurrency ConcurrencyObserver
	strategy    SelectionStrategy
	scheduler   *FairRoundRobinScheduler
	// affinity 保存 (Provider, 会话键) -> 账号的粘性绑定。
	affinity *SessionAffinity
	// randomIntN 是加权随机的可注入随机源；生产使用全局随机源。
	randomIntN func(int) int
	// now 是会话亲和 TTL 的时钟；生产使用 time.Now。
	now func() time.Time
}

// RecruitmentSession 固定一次请求的候选快照、轮转起点和扫描位置。
//
// 一个 Session 最多访问快照中的每个位置一次，因此无需请求级 Map 或 Set
// 也能保证同一请求不会重复调用同一账号。
type RecruitmentSession struct {
	recruiter       *Recruiter
	request         Request
	transport       CredentialTransportPolicy
	candidates      *accountapp.RoutingCandidates
	pinned          bool
	pinnedCandidate accountapp.RoutingAccount
	pinnedFound     bool
	start           int
	offset          int
	softCooldown    softCooldownFallback
	// affinityAccount 是本次会话命中的绑定账号；无效表示未命中会话亲和。
	affinityAccount accountcore.AccountRef
	// order 是账号偏好重排后的扫描顺序（见 preference.go）；为 nil 时按环形起点扫描。
	order []int
}

// NewRecruiter 创建不缓存凭据、按已解析策略选号的账号征召器。
//
// Strategy 必须由调用方通过 ParseSelectionStrategy 显式解析后传入：空值与未知值都
// 直接失败，绝不静默取默认值。这样「默认策略改变」会变成构造期错误，而不是让调用方
// 在毫不知情的情况下换一套选号行为。
func NewRecruiter(dependencies Dependencies) (*Recruiter, error) {
	if dependencies.Candidates == nil ||
		dependencies.Runtime == nil ||
		dependencies.Credentials == nil {
		return nil, ErrInvalidDependencies
	}
	strategy := dependencies.Strategy
	if !strategy.IsValid() {
		return nil, errors.Join(
			ErrInvalidDependencies,
			ErrUnknownSelectionStrategy,
		)
	}
	return &Recruiter{
		candidates:  dependencies.Candidates,
		runtime:     dependencies.Runtime,
		credentials: dependencies.Credentials,
		weights:     dependencies.Weights,
		usage:       dependencies.Usage,
		scheduling:  dependencies.Scheduling,
		concurrency: dependencies.Concurrency,
		strategy:    strategy,
		scheduler:   &FairRoundRobinScheduler{},
		affinity:    NewSessionAffinity(),
		randomIntN:  defaultRandomIntN,
		now:         time.Now,
	}, nil
}

// Strategy 返回当前生效的选号策略。
func (recruiter *Recruiter) Strategy() SelectionStrategy {
	if recruiter == nil {
		return ""
	}
	return recruiter.strategy
}

// Begin 固定当前路由快照并为本请求分配公平的环形扫描起点。
func (recruiter *Recruiter) Begin(
	ctx context.Context,
	request Request,
	transport CredentialTransportPolicy,
) (*RecruitmentSession, error) {
	if recruiter == nil ||
		recruiter.candidates == nil ||
		recruiter.runtime == nil ||
		recruiter.credentials == nil ||
		recruiter.scheduler == nil {
		return nil, ErrInvalidDependencies
	}
	if ctx == nil || !request.isValid() {
		return nil, ErrInvalidRequest
	}
	if transport == nil {
		return nil, ErrInvalidCredentialTransport
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	pinnedAccountRef, pinned := request.PinnedAccount()
	var candidates *accountapp.RoutingCandidates
	var err error
	if pinned {
		if pinnedSource, ok := recruiter.candidates.(PinnedCandidateSource); ok {
			candidates, err = pinnedSource.LoadPinnedCandidate(
				ctx,
				request.ProviderID(),
				request.ModelID(),
				pinnedAccountRef,
			)
		} else {
			candidates, err = recruiter.candidates.LoadRoutingCandidates(
				ctx,
				request.ProviderID(),
				request.ModelID(),
			)
		}
	} else {
		candidates, err = recruiter.candidates.LoadRoutingCandidates(
			ctx,
			request.ProviderID(),
			request.ModelID(),
		)
	}
	if err != nil {
		return nil, fmt.Errorf("读取账号征召候选失败: %w", err)
	}
	if candidates == nil {
		return nil, ErrInvalidCandidateSnapshot
	}
	session := &RecruitmentSession{
		recruiter:  recruiter,
		request:    request,
		transport:  transport,
		candidates: candidates,
	}
	if pinned {
		session.pinned = true
		session.pinnedCandidate, session.pinnedFound = candidates.FindByRef(pinnedAccountRef)
		return session, nil
	}
	session.start = recruiter.startPosition(request, candidates)
	affinityOffset, affinityAccount, hasAffinity := recruiter.affinityLookup(
		request,
		candidates,
	)
	session.affinityAccount = affinityAccount
	if err := session.preferredOrder(ctx, affinityOffset, hasAffinity); err != nil {
		return nil, err
	}
	return session, nil
}

// affinityLookup 返回会话键绑定账号在当前候选中的下标与账号引用。
//
// 绑定账号已不在候选（账号被删除/禁用/换池）或没有绑定时返回未命中，调用方照常按
// 策略起点扫描并重新绑定。
func (recruiter *Recruiter) affinityLookup(
	request Request,
	candidates *accountapp.RoutingCandidates,
) (int, accountcore.AccountRef, bool) {
	if recruiter.affinity == nil || request.sessionKey == "" {
		return 0, "", false
	}
	bound, found := recruiter.affinity.Lookup(
		request.ProviderID(),
		request.sessionKey,
		recruiter.now(),
	)
	if !found {
		return 0, "", false
	}
	for index := 0; index < candidates.Len(); index++ {
		candidate, ok := candidates.At(index)
		if ok && candidate.Ref() == bound {
			return index, bound, true
		}
	}
	return 0, "", false
}

// startPosition 按当前策略返回环形扫描起点。
//
// round-robin 使用 Provider、模型的公平票号；random 使用剩余额度加权随机。两者都只
// 决定起点，候选快照与资格判定完全一致。
func (recruiter *Recruiter) startPosition(
	request Request,
	candidates *accountapp.RoutingCandidates,
) int {
	if recruiter.strategy == StrategyRandom {
		return weightedStart(candidates, recruiter.weights, recruiter.randomIntN)
	}
	return recruiter.scheduler.NextStart(
		request.ProviderID(),
		request.ModelID(),
		candidates.Len(),
	)
}

// Recruit 从新建会话中返回首个当前可用账号。
//
// 单账号缺失凭据、需要重新认证、刷新被拒绝或刷新暂时失败时继续检查下一候选；
// 凭据不能由当前 Adapter 承载时也只跳过该账号，不写入 cooldown 或硬阻塞；
// 未分类的存储、解码和合同错误立即失败，避免静默掩盖系统问题。
func (recruiter *Recruiter) Recruit(
	ctx context.Context,
	request Request,
	transport CredentialTransportPolicy,
) (Result, error) {
	session, err := recruiter.Begin(ctx, request, transport)
	if err != nil {
		return Result{}, err
	}
	return session.Next(ctx)
}

// Next 从固定快照的上次位置继续，返回下一个可直接调用的不同账号。
func (session *RecruitmentSession) Next(ctx context.Context) (Result, error) {
	if session == nil ||
		session.recruiter == nil ||
		session.transport == nil ||
		session.candidates == nil ||
		!session.request.isValid() ||
		ctx == nil {
		return Result{}, ErrInvalidRequest
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	progress := Result{}
	for {
		offset, scanning := session.nextScanPosition()
		if !scanning {
			break
		}
		candidate, found := session.candidateAt(offset)
		if !found {
			return progress, ErrInvalidCandidateSnapshot
		}
		progress.examined++
		progress.sourceExhausted = session.scanExhausted()
		if !validCandidate(candidate, session.request.ProviderID()) {
			return progress, ErrInvalidCandidateSnapshot
		}
		if !session.recruiter.RelayEffortAllowed(candidate.Ref(), session.request.ModelID(), RelayEffort(ctx)) {
			progress.otherBlocked = true
			continue
		}
		if session.request.excludes(candidate.Ref()) {
			progress.otherBlocked = true
			continue
		}
		route, routeErr := candidateModelRoute(candidate, session.request.ModelID())
		if routeErr != nil {
			return progress, routeErr
		}
		eligibility, eligibilityErr := session.recruiter.runtimeEligibility(ctx, route)
		if eligibilityErr != nil {
			return progress, eligibilityErr
		}
		// 额度门禁与运行态资格都是 Evidence；判定本身交给 Provider 策略。
		usage, usageErr := session.usageDecision(ctx, candidate)
		if usageErr != nil {
			return progress, usageErr
		}
		verdict := session.evaluate(candidate, eligibility, usage)
		admitted, usedRateLimitWaiver := session.admits(route, verdict, eligibility, usage.Blocked, offset, candidate)
		if !admitted {
			switch {
			case verdict.Reason == schedcore.ReasonModelCooldown:
				progress.modelCooldownBlocked++
				if session.pinned && !usage.Blocked && eligibility.Status() == runtimecore.EligibilityModelCooldown {
					progress.pinnedCooldown = eligibility
				}
			case isConcurrencyReason(verdict.Reason):
				progress.concurrencyBlocked++
			default:
				progress.otherBlocked = true
			}
			continue
		}
		binding, observation, resolveErr := session.recruiter.credentials.ResolveObservedCredentialBinding(
			ctx,
			candidate.Ref(),
		)
		if resolveErr != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return progress, ctxErr
			}
			if isAccountUnavailable(resolveErr) {
				progress.otherBlocked = true
				continue
			}
			return progress, fmt.Errorf(
				"解析账号征召凭据失败: %w",
				resolveErr,
			)
		}
		if !credentialMatchesCandidate(candidate, binding, observation) {
			return progress, ErrInvalidResolvedCredential
		}
		if usedRateLimitWaiver && !sameCredentialObservation(observation, session.request.rateLimitCooldownWaiver.Observation) {
			// 自冷却豁免严格绑定失败时的原始持久化凭据代次；等待期间若账号已换代，
			// 不得将旧代次的冷却豁免权转移给新凭据代次。
			progress.otherBlocked = true
			continue
		}
		credential := binding.Credential()
		if !session.transport.SupportsCredential(credential) {
			progress.otherBlocked = true
			continue
		}
		progress.account = candidate
		progress.binding = binding
		progress.observation = observation
		progress.quotaBucket = verdict.Bucket
		progress.usedRateLimitCooldownWaiver = usedRateLimitWaiver
		session.bindAffinity(candidate.Ref())
		return progress, nil
	}
	progress.sourceExhausted = true
	if progress.modelCooldownBlocked > 0 && !progress.otherBlocked {
		// 全部候选都只因 (账号,模型) 软冷却被挡下：等待后的重征召应继续等待。
		return progress, fmt.Errorf("%w: %w", ErrNoRoutableAccount, ErrModelCooldown)
	}
	if progress.concurrencyBlocked > 0 && !progress.otherBlocked {
		// 全部候选都只因并发上限被挡下：这是可重试的饱和，不是永久无号。
		return progress, fmt.Errorf("%w: %w", ErrNoRoutableAccount, ErrConcurrencyExhausted)
	}
	return progress, ErrNoRoutableAccount
}

// isConcurrencyReason 报告调度原因码是否只表达"并发/容量已满"。
func isConcurrencyReason(reason schedcore.Reason) bool {
	return reason == schedcore.ReasonAccountConcurrency ||
		reason == schedcore.ReasonModelConcurrency
}

// bindAffinity 把本次选中的账号记为该会话键的绑定。
//
// 绑定发生在选号成功、上游调用之前（与 Node 一致）；同会话的后续请求据此续接同一账号。
func (session *RecruitmentSession) bindAffinity(accountRef accountcore.AccountRef) {
	if session.pinned || session.request.sessionKey == "" {
		return
	}
	session.recruiter.affinity.Bind(
		session.request.ProviderID(),
		session.request.sessionKey,
		accountRef,
		session.recruiter.now(),
	)
}

// candidateCount 返回当前会话可检查的候选数量；固定账号最多为一。
func (session *RecruitmentSession) candidateCount() int {
	if session.pinned {
		if session.pinnedFound {
			return 1
		}
		return 0
	}
	return session.candidates.Len()
}

// candidateAt 统一普通环形快照和固定账号单元素视图，不复制候选切片。
func (session *RecruitmentSession) candidateAt(offset int) (accountapp.RoutingAccount, bool) {
	if session.pinned {
		return session.pinnedCandidate, session.pinnedFound && offset == 0
	}
	if session.order != nil {
		if offset < 0 || offset >= len(session.order) {
			return accountapp.RoutingAccount{}, false
		}
		return session.candidates.At(session.order[offset])
	}
	index := (session.start + offset) % session.candidates.Len()
	return session.candidates.At(index)
}

// runtimeEligibility 在读取敏感凭据前检查账号与真实模型元组。
//
// 返回完整资格值而非布尔：调用方必须能区分「软冷却」与凭据/额度/策略硬阻塞，
// 只有前者可以被逃生阀放行。
func (recruiter *Recruiter) runtimeEligibility(
	ctx context.Context,
	route runtimecore.ModelRoute,
) (runtimecore.Eligibility, error) {
	eligibility, err := recruiter.runtime.CheckEligibility(ctx, route)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return runtimecore.Eligibility{}, ctxErr
		}
		return runtimecore.Eligibility{}, fmt.Errorf("读取账号征召运行态失败: %w", err)
	}
	if !eligibility.IsValid() {
		return runtimecore.Eligibility{}, ErrInvalidRuntimeEligibility
	}
	return eligibility, nil
}

// usageDecision 在读取凭据前取回该候选的额度判定与档位事实。
//
// 门禁错误按 fail-closed 处理：拿不到额度真相时终止本次征召，而不是把账号当作可用。
func (session *RecruitmentSession) usageDecision(
	ctx context.Context,
	candidate accountapp.RoutingAccount,
) (UsageDecision, error) {
	gate := session.recruiter.usage
	if gate == nil {
		return UsageDecision{}, nil
	}
	decision, err := gate.EvaluateScheduling(
		ctx,
		session.request.ProviderID(),
		candidate.Ref(),
		session.request.ModelID(),
	)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return UsageDecision{}, ctxErr
		}
		return UsageDecision{}, fmt.Errorf("读取账号额度门禁失败: %w", err)
	}
	return decision, nil
}

// evaluate 把运行态资格与额度门禁取证成 Evidence，交给 Provider 策略判定。
//
// 与 WebUI 路由诊断同一套 Policy：新增 Provider 的调度语义只加策略，不改这里。
func (session *RecruitmentSession) evaluate(
	candidate accountapp.RoutingAccount,
	eligibility runtimecore.Eligibility,
	usage UsageDecision,
) schedcore.Verdict {
	if session.recruiter.scheduling == nil {
		return legacyVerdict(eligibility, usage.Blocked)
	}
	evidence := accountscheduling.Evidence{
		Provider:   session.request.ProviderID(),
		AccountRef: string(candidate.Ref()),
		ModelID:    session.request.ModelID().String(),
		// 候选快照已按"启用 + 该模型已物化"筛选，账号级事实到这里恒为真。
		Account: accountscheduling.AccountFacts{Enabled: true, Configured: true},
	}
	if usage.Blocked {
		evidence.Eligibility.UsageGate = schedcore.ReasonUsageGate
	}
	// 档位事实来自额度层，选哪一档由策略决定。
	evidence.Buckets = usage.Buckets
	if reason := eligibilityStatusReason(eligibility.Status()); reason != "" {
		evidence.Observed.ModelReasons = append(evidence.Observed.ModelReasons, reason)
	}
	if retryAt := eligibility.RetryAt(); !retryAt.IsZero() {
		evidence.Observed.ModelCooldownUntil = retryAt
	}
	if observer := session.recruiter.concurrency; observer != nil {
		observation := observer.Observe(
			session.request.ProviderID(),
			string(candidate.Ref()),
			session.request.ModelID().String(),
		)
		evidence.Observed.AccountInFlight = observation.AccountInFlight
		evidence.Observed.AccountConcurrencyLimit = observation.AccountLimit
		evidence.Observed.ModelInFlight = observation.ModelInFlight
		evidence.Observed.ModelConcurrencyLimit = observation.ModelLimit
	}
	return session.recruiter.scheduling.Evaluate(evidence)
}

// legacyVerdict 是没有注入策略时的内联判定，保持旧组合方式的行为。
func legacyVerdict(eligibility runtimecore.Eligibility, usageBlocked bool) schedcore.Verdict {
	if usageBlocked {
		return schedcore.Blocked(schedcore.ReasonUsageGate)
	}
	if eligibility.Eligible() {
		return schedcore.Allowed("")
	}
	if reason := eligibilityStatusReason(eligibility.Status()); reason != "" {
		return schedcore.Blocked(reason)
	}
	return schedcore.Blocked(schedcore.ReasonRuntimeBlocked)
}

// eligibilityStatusReason 把运行态资格状态映射成稳定原因码。
func eligibilityStatusReason(status runtimecore.EligibilityStatus) schedcore.Reason {
	switch status {
	case runtimecore.EligibilityAvailable:
		return ""
	case runtimecore.EligibilityModelCooldown:
		return schedcore.ReasonModelCooldown
	case runtimecore.EligibilityCredentialBlocked:
		return schedcore.ReasonRuntimeAuthInvalid
	case runtimecore.EligibilityQuotaBlocked:
		return schedcore.ReasonQuotaExhausted
	case runtimecore.EligibilityPolicyBlocked:
		return schedcore.ReasonRuntimeBlocked
	default:
		return schedcore.ReasonRuntimeBlocked
	}
}

// admits 判定该候选能否继续解析凭据。
//
// 仅因软冷却被拦下的候选会被记入逃生阀，等整轮扫描落空后重放；硬阻塞直接跳过。
// 携带加密推理链的续接请求会硬性优先其绑定账号：该账号只要不是硬阻塞，即使仅被
// （账号,模型）软冷却挡住也放行（与 Node 的 preserveEncryptedReasoningAffinity 同构）。
func (session *RecruitmentSession) admits(
	route runtimecore.ModelRoute,
	verdict schedcore.Verdict,
	eligibility runtimecore.Eligibility,
	usageBlocked bool,
	offset int,
	candidate accountapp.RoutingAccount,
) (bool, bool) {
	if verdict.Schedulable() {
		return true, false
	}
	// 只有"该模型软冷却"还能走逃生阀；额度、凭据、策略硬阻塞一律跳过。
	if usageBlocked || verdict.Reason != schedcore.ReasonModelCooldown {
		return false, false
	}
	// 429 等待后的单账号重征召：严格校验精确账号、模型与本请求写入返回的原子 FailureRateLimited 代次凭证。
	if session.request.allowsRateLimitCooldownRetry(route, eligibility) {
		return true, true
	}
	// An upstream throttle is not a local transport hiccup. Preserve its
	// backoff even when every account is cooling or affinity is requested.
	switch eligibility.FailureKind() {
	case runtimecore.FailureRateLimited, runtimecore.FailureModelOverloaded:
		return false, false
	}
	if session.softCooldown.bypassesCooldown() {
		return true, false
	}
	if session.request.preserveAffinity &&
		session.affinityAccount.IsValid() &&
		candidate.Ref() == session.affinityAccount {
		return true, false
	}
	session.softCooldown.deferCandidate(offset)
	return false, false
}

// nextScanPosition 先按公平起点走完快照，再重放被软冷却延后的位置。
func (session *RecruitmentSession) nextScanPosition() (int, bool) {
	if session.offset < session.candidateCount() {
		offset := session.offset
		session.offset++
		return offset, true
	}
	return session.softCooldown.nextDeferred()
}

// scanExhausted 表示快照已走完且没有待重放的候选。
func (session *RecruitmentSession) scanExhausted() bool {
	return session.offset >= session.candidateCount() &&
		!session.softCooldown.hasPending()
}

// candidateModelRoute 创建运行态和模型权限端口共享的精确元组键。
func candidateModelRoute(
	candidate accountapp.RoutingAccount,
	modelID runtimecore.ModelID,
) (runtimecore.ModelRoute, error) {
	route, err := runtimecore.NewModelRoute(
		candidate.Ref(),
		modelID.String(),
	)
	if err != nil {
		return runtimecore.ModelRoute{}, ErrInvalidCandidateSnapshot
	}
	return route, nil
}

// validCandidate 复核候选源返回的 Provider、身份和 CLI 别名。
func validCandidate(
	candidate accountapp.RoutingAccount,
	providerID string,
) bool {
	return candidate.Ref().IsValid() &&
		candidate.ProviderID() == providerID &&
		candidate.CLIAccountID().IsValid()
}

// credentialMatchesCandidate 防止错误缓存或适配器把其他账号凭据交给当前请求。
func credentialMatchesCandidate(
	candidate accountapp.RoutingAccount,
	binding accountapp.CredentialBinding,
	observation accountcredentials.CredentialObservation,
) bool {
	return binding.IsValid() &&
		binding.AccountRef() == candidate.Ref() &&
		binding.ProviderID() == candidate.ProviderID() &&
		observation.IsValid() &&
		observation.AccountRef() == candidate.Ref() &&
		observation.ProviderID() == candidate.ProviderID()
}

// isAccountUnavailable 只允许明确的单账号凭据故障进入候选降级。
func isAccountUnavailable(err error) bool {
	return errors.Is(err, accountapp.ErrCredentialNotFound) ||
		errors.Is(err, accountapp.ErrCredentialConflict) ||
		errors.Is(err, accountcredentials.ErrRefreshUnavailable) ||
		errors.Is(err, accountcredentials.ErrRefreshRejected) ||
		errors.Is(err, accountcredentials.ErrReauthenticationRequired)
}
