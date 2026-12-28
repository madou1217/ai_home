package inferencegateway

import (
	"context"
	"errors"
	"sort"

	"github.com/madou1217/ai_home/application/accountrouting"
	"github.com/madou1217/ai_home/application/effortalign"
	"github.com/madou1217/ai_home/application/effortbinding"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/inference"
	"github.com/madou1217/ai_home/core/providers"
)

// ErrEffortBindingNoRoute 表示该客户端源档位配置了绑定，但当前请求的目标 Provider/账号
// 不在任何绑定连线的覆盖范围内。显式绑定绝不静默漂移到未绑定的 Provider/账号。
var ErrEffortBindingNoRoute = errors.New("effort 绑定未覆盖当前目标路由，显式绑定不回落到未绑定目标")

// EffortLadderReader 查询模型级推理档位阶梯（与 effortalign.LadderReader 同构）。
type EffortLadderReader interface {
	LookupReasoningEfforts(providerID string, modelID string) ([]inference.ReasoningEffort, bool)
}

// AccountEffortLadderReader 是可选的账号级阶梯端口（CapabilityRegistry 实现）。
type AccountEffortLadderReader interface {
	LookupAccountReasoningEfforts(accountRef string, providerID string, modelID string) ([]inference.ReasoningEffort, bool)
}

// coordinatorSession 统一普通征召会话与分层绑定征召会话在 executeRouteRound 中的用法。
type coordinatorSession interface {
	Next(ctx context.Context) (accountrouting.Result, error)
	SourceExhausted() bool
	TargetEffort() inference.ReasoningEffort
}

type standardCoordinatorSession struct {
	session             *accountrouting.RecruitmentSession
	lastSourceExhausted bool
}

func (s *standardCoordinatorSession) Next(ctx context.Context) (accountrouting.Result, error) {
	recruited, err := s.session.Next(ctx)
	if err == nil {
		s.lastSourceExhausted = recruited.SourceExhausted()
	}
	return recruited, err
}

func (s *standardCoordinatorSession) SourceExhausted() bool {
	return s.lastSourceExhausted
}

func (s *standardCoordinatorSession) TargetEffort() inference.ReasoningEffort {
	return ""
}

type bindingSessionDeps struct {
	catalog       *providers.Catalog
	recruiter     AccountRecruiter
	ladders       EffortLadderReader
	accountLadder AccountEffortLadderReader
	policies      accountrouting.RelayEffortPolicySource
}

type bindingSubpool struct {
	targetEffort    inference.ReasoningEffort
	allowAnyAccount bool
	allowedRefs     map[string]bool
	session         *accountrouting.RecruitmentSession
	exhausted       bool
}

// tieredBindingSession 在单个 route（固定 Provider + EffectiveModel）上按 priority 分层选号。
//
// 每一层按目标档位拆成若干子池（子池携带对应 targetEffort 的 RelayEffort ctx 进入 Recruiter，
// 使既有 RelayEffortAllowed 准入门禁按「实际要发往该账号的目标档位」判定，而不是客户端原值）。
// 层内子池按轮询公平合池；整层所有子池都耗尽才进入下一层。
type tieredBindingSession struct {
	deps          bindingSessionDeps
	transport     accountrouting.CredentialTransportPolicy
	request       inference.Request
	route         Route
	tiers         []effortbinding.Tier
	pinnedAccount accountcore.AccountRef

	tierIndex     int
	subpools      []*bindingSubpool
	rr            int
	allExhausted  bool
	currentEffort inference.ReasoningEffort
}

func newTieredBindingSession(
	ctx context.Context,
	deps bindingSessionDeps,
	request inference.Request,
	route Route,
	tiers []effortbinding.Tier,
	transport accountrouting.CredentialTransportPolicy,
) (*tieredBindingSession, error) {
	session := &tieredBindingSession{
		deps:      deps,
		transport: transport,
		request:   request,
		route:     route,
		tiers:     tiers,
	}
	if pinned, ok := PinnedAccount(ctx); ok {
		session.pinnedAccount = pinned
	}
	if len(tiers) == 0 {
		session.allExhausted = true
	}
	return session, nil
}

func (s *tieredBindingSession) enterTier(ctx context.Context, index int) error {
	tier := s.tiers[index]
	groups := make(map[inference.ReasoningEffort][]effortbinding.Rule)
	for _, rule := range tier.Rules {
		target := inference.ReasoningEffort(rule.TargetEffort)
		groups[target] = append(groups[target], rule)
	}
	efforts := make([]inference.ReasoningEffort, 0, len(groups))
	for effort := range groups {
		efforts = append(efforts, effort)
	}
	sort.Slice(efforts, func(i, j int) bool {
		return effortOrderIndex(efforts[i]) < effortOrderIndex(efforts[j])
	})
	subpools := make([]*bindingSubpool, 0, len(efforts))
	for _, targetEffort := range efforts {
		rules := groups[targetEffort]
		allowAny := false
		allowed := make(map[string]bool)
		for _, rule := range rules {
			if rule.AccountRef == "" {
				allowAny = true
				break
			}
			allowed[rule.AccountRef] = true
		}
		var req accountrouting.Request
		var err error
		providerID := string(s.route.ProviderID())
		modelID := s.route.EffectiveModel()
		switch {
		case s.pinnedAccount.IsValid():
			if !allowAny {
				if _, ok := allowed[s.pinnedAccount.String()]; !ok {
					continue
				}
			}
			req, err = accountrouting.NewPinnedRequest(s.deps.catalog, providerID, modelID, s.pinnedAccount)
		case !allowAny && len(allowed) == 1:
			for refText := range allowed {
				ref, parseErr := accountcore.ParseAccountRef(refText)
				if parseErr != nil {
					err = parseErr
					break
				}
				req, err = accountrouting.NewPinnedRequest(s.deps.catalog, providerID, modelID, ref)
			}
		default:
			req, err = accountrouting.NewRequest(s.deps.catalog, providerID, modelID)
		}
		if err != nil {
			return err
		}
		req = req.WithSessionAffinity(RequestSessionKey(ctx), s.request.IncludeEncryptedReasoning())
		subCtx := accountrouting.WithRelayEffort(ctx, targetEffort)
		recruitment, beginErr := s.deps.recruiter.Begin(subCtx, req, s.transport)
		if beginErr != nil {
			return beginErr
		}
		subpools = append(subpools, &bindingSubpool{
			targetEffort:    targetEffort,
			allowAnyAccount: allowAny,
			allowedRefs:     allowed,
			session:         recruitment,
		})
	}
	s.subpools = subpools
	s.rr = 0
	return nil
}

func (s *tieredBindingSession) Next(ctx context.Context) (accountrouting.Result, error) {
	if s == nil || s.allExhausted {
		return accountrouting.Result{}, accountrouting.ErrNoRoutableAccount
	}
	for s.tierIndex < len(s.tiers) {
		if s.subpools == nil {
			if err := s.enterTier(ctx, s.tierIndex); err != nil {
				return accountrouting.Result{}, err
			}
		}
		n := len(s.subpools)
		if n > 0 {
			for checked := 0; checked < n; checked++ {
				idx := (s.rr + checked) % n
				sub := s.subpools[idx]
				if sub.exhausted {
					continue
				}
				for {
					callCtx := accountrouting.WithRelayEffort(ctx, sub.targetEffort)
					recruited, err := sub.session.Next(callCtx)
					if errors.Is(err, accountrouting.ErrNoRoutableAccount) {
						sub.exhausted = true
						break
					}
					if err != nil {
						return accountrouting.Result{}, err
					}
					accountRef := recruited.Account().Ref()
					refText := accountRef.String()
					if !sub.allowAnyAccount && !sub.allowedRefs[refText] {
						continue
					}
					if !s.candidateEligible(refText, sub.targetEffort) {
						continue
					}
					s.currentEffort = sub.targetEffort
					s.rr = (idx + 1) % n
					return recruited, nil
				}
			}
		}
		s.tierIndex++
		s.subpools = nil
		s.rr = 0
	}
	s.allExhausted = true
	return accountrouting.Result{}, accountrouting.ErrNoRoutableAccount
}

func (s *tieredBindingSession) SourceExhausted() bool {
	return s == nil || s.allExhausted
}

func (s *tieredBindingSession) TargetEffort() inference.ReasoningEffort {
	if s == nil {
		return ""
	}
	return s.currentEffort
}

func (s *tieredBindingSession) candidateEligible(accountRef string, targetEffort inference.ReasoningEffort) bool {
	ladder, known := lookupBindingLadder(s.deps.ladders, s.deps.accountLadder, accountRef, string(s.route.ProviderID()), s.route.EffectiveModel())
	if _, ok := effortalign.ResolveTargetEffort(targetEffort, ladder, known); !ok {
		return false
	}
	if s.deps.policies != nil {
		ref, err := accountcore.ParseAccountRef(accountRef)
		if err != nil {
			return false
		}
		modelID, err := runtimecore.NewModelID(s.route.EffectiveModel())
		if err != nil {
			return false
		}
		return s.deps.policies.RelayEffortAllowed(ref, modelID, targetEffort)
	}
	return true
}

func lookupAccountLadders(ladders EffortLadderReader) AccountEffortLadderReader {
	if ladders == nil {
		return nil
	}
	accountLadders, _ := ladders.(AccountEffortLadderReader)
	return accountLadders
}

func lookupBindingLadder(
	ladders EffortLadderReader,
	accountLadders AccountEffortLadderReader,
	accountRef string,
	providerID string,
	modelID string,
) ([]inference.ReasoningEffort, bool) {
	if accountLadders != nil && accountRef != "" {
		if ladder, ok := accountLadders.LookupAccountReasoningEfforts(accountRef, providerID, modelID); ok {
			return ladder, true
		}
	}
	if ladders != nil {
		return ladders.LookupReasoningEfforts(providerID, modelID)
	}
	return nil, false
}

func effortOrderIndex(target inference.ReasoningEffort) int {
	for index, value := range inference.CanonicalEffortOrder() {
		if value == target {
			return index
		}
	}
	return len(inference.CanonicalEffortOrder())
}

type bindingPlanInContext struct {
	active bool
	intent effortbinding.Intent
	tiers  []effortbinding.Tier
}

type bindingPlanContextKey struct{}
type routeBindingTiersContextKey struct{}

func withBindingPlan(ctx context.Context, plan bindingPlanInContext) context.Context {
	return context.WithValue(ctx, bindingPlanContextKey{}, plan)
}

func bindingPlanFromContext(ctx context.Context) (bindingPlanInContext, bool) {
	if ctx == nil {
		return bindingPlanInContext{}, false
	}
	plan, ok := ctx.Value(bindingPlanContextKey{}).(bindingPlanInContext)
	return plan, ok && plan.active
}

func withRouteEffortTiers(ctx context.Context, tiers []effortbinding.Tier) context.Context {
	return context.WithValue(ctx, routeBindingTiersContextKey{}, tiers)
}

func routeEffortTiersFromContext(ctx context.Context) []effortbinding.Tier {
	if ctx == nil {
		return nil
	}
	tiers, _ := ctx.Value(routeBindingTiersContextKey{}).([]effortbinding.Tier)
	return tiers
}

// resolveBindingPlan 根据 HTTP 中间件写入的 Intent 或请求体 reasoning 计算绑定计划。
func (coordinator *Coordinator) resolveBindingPlan(ctx context.Context, request inference.Request) bindingPlanInContext {
	intent, ok := effortbinding.IntentFromContext(ctx)
	if !ok {
		if reasoning, hasReasoning := request.Reasoning(); hasReasoning && reasoning.Effort() != "" {
			intent = effortbinding.Intent{Source: reasoning.Effort()}
			ok = true
		}
	}
	if !ok {
		return bindingPlanInContext{}
	}
	if intent.Explicit {
		return bindingPlanInContext{active: true, intent: intent, tiers: effortbinding.ExplicitTier(intent.Target)}
	}
	if coordinator == nil || coordinator.effortBindings == nil {
		return bindingPlanInContext{}
	}
	rules := coordinator.effortBindings.RulesForSource(intent.Source)
	if len(rules) == 0 {
		return bindingPlanInContext{}
	}
	return bindingPlanInContext{active: true, intent: intent, tiers: effortbinding.BuildTiers(rules)}
}

// beginRouteSession 按当前上下文选择分层绑定会话或原有普通征召会话。
func (coordinator *Coordinator) beginRouteSession(
	ctx context.Context,
	request inference.Request,
	route Route,
	transport accountrouting.CredentialTransportPolicy,
) (coordinatorSession, error) {
	if tiers := routeEffortTiersFromContext(ctx); len(tiers) > 0 {
		accountLadders, _ := coordinator.effortLadders.(AccountEffortLadderReader)
		return newTieredBindingSession(ctx, bindingSessionDeps{
			catalog:       coordinator.catalog,
			recruiter:     coordinator.recruiter,
			ladders:       coordinator.effortLadders,
			accountLadder: accountLadders,
			policies:      coordinator.effortPolicies,
		}, request, route, tiers, transport)
	}
	session, err := coordinator.beginRecruitment(ctx, request, route, transport)
	if err != nil {
		return nil, err
	}
	return &standardCoordinatorSession{session: session}, nil
}
