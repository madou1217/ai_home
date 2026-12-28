package relaycore

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/madou1217/ai_home/application/accountrouting"
	"github.com/madou1217/ai_home/application/effortalign"
	"github.com/madou1217/ai_home/application/effortbinding"
	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/inference"
	"github.com/madou1217/ai_home/internal/transport/http/inferenceapi"
)

// EffortLadderReader 查询模型推理档位阶梯（由 CapabilityRegistry 实现）。
type EffortLadderReader interface {
	LookupReasoningEfforts(providerID string, modelID string) ([]inference.ReasoningEffort, bool)
}

type accountEffortLadderReader interface {
	LookupAccountReasoningEfforts(accountRef string, providerID string, modelID string) ([]inference.ReasoningEffort, bool)
}

type relayBindingSubpool struct {
	targetEffort    inference.ReasoningEffort
	tier            effortbinding.Tier // Rules 只含本子池的规则
	allowAnyAccount bool
	allowedRefs     map[string]bool
	cursor          AccountCursor
	exhausted       bool
}

// bindingAccountCursor 在 relaycore 的 AccountSource 上实现「按 priority 分层、同层合池」选号。
//
// 每个子池通过 source.Accounts(WithRelayEffort(ctx, targetEffort), modelID) 打开，
// 使底层 Recruiter 按目标档位执行既有准入门禁；本游标再叠加精确规则匹配、目标阶梯
// 能力核验与 RelayEffortAllowed 复核（钉选 singleAccountCursor 不经过 Recruiter，必须复核）。
type bindingAccountCursor struct {
	handler *Handler
	source  AccountSource
	modelID runtimecore.ModelID
	tiers   []effortbinding.Tier

	tierIndex     int
	subpools      []*relayBindingSubpool
	rr            int
	exhausted     bool
	currentTarget inference.ReasoningEffort
	currentWire   inference.ReasoningEffort
	providerCache map[string]string
}

func newBindingAccountCursor(
	handler *Handler,
	source AccountSource,
	modelID runtimecore.ModelID,
	tiers []effortbinding.Tier,
	pinnedAccountRef string,
) *bindingAccountCursor {
	if pinnedAccountRef != "" {
		tiers = effortbinding.FilterTiersForAccount(tiers, pinnedAccountRef)
	}
	return &bindingAccountCursor{
		handler:       handler,
		source:        source,
		modelID:       modelID,
		tiers:         tiers,
		providerCache: make(map[string]string),
	}
}

func (cursor *bindingAccountCursor) Next(ctx context.Context) (accountcore.AccountRef, bool, error) {
	if cursor == nil || cursor.exhausted {
		return "", false, nil
	}
	for cursor.tierIndex < len(cursor.tiers) {
		if cursor.subpools == nil {
			if err := cursor.enterTier(ctx, cursor.tierIndex); err != nil {
				return "", false, err
			}
		}
		n := len(cursor.subpools)
		if n > 0 {
			for checked := 0; checked < n; checked++ {
				idx := (cursor.rr + checked) % n
				sub := cursor.subpools[idx]
				if sub.exhausted {
					continue
				}
				for {
					subCtx := accountrouting.WithRelayEffort(ctx, sub.targetEffort)
					accountRef, found, err := sub.cursor.Next(subCtx)
					if err != nil || !found {
						sub.exhausted = true
						break
					}
					refText := accountRef.String()
					if !sub.allowAnyAccount && !sub.allowedRefs[refText] {
						continue
					}
					providerID := cursor.providerFor(ctx, accountRef)
					if providerID == "" {
						continue
					}
					if _, matched := effortbinding.TargetEffortForAccount(sub.tier, providerID, refText); !matched {
						continue
					}
					wireEffort, allowed := cursor.candidateWireEffort(accountRef, sub.targetEffort)
					if !allowed {
						continue
					}
					cursor.currentTarget = sub.targetEffort
					cursor.currentWire = wireEffort
					cursor.rr = (idx + 1) % n
					return accountRef, true, nil
				}
			}
		}
		cursor.tierIndex++
		cursor.subpools = nil
		cursor.rr = 0
	}
	cursor.exhausted = true
	return "", false, nil
}

func (cursor *bindingAccountCursor) enterTier(ctx context.Context, index int) error {
	tier := cursor.tiers[index]
	groups := make(map[inference.ReasoningEffort][]effortbinding.Rule)
	for _, rule := range tier.Rules {
		target := inference.ReasoningEffort(rule.TargetEffort)
		groups[target] = append(groups[target], rule)
	}
	subpools := make([]*relayBindingSubpool, 0, len(groups))
	for _, targetEffort := range inference.CanonicalEffortOrder() {
		rules, ok := groups[targetEffort]
		if !ok {
			continue
		}
		allowAny := false
		allowed := make(map[string]bool)
		for _, rule := range rules {
			if rule.AccountRef == "" {
				allowAny = true
				break
			}
			allowed[rule.AccountRef] = true
		}
		subCtx := accountrouting.WithRelayEffort(ctx, targetEffort)
		subCursor, err := cursor.source.Accounts(subCtx, cursor.modelID)
		if err != nil {
			return err
		}
		if subCursor == nil {
			continue
		}
		subpools = append(subpools, &relayBindingSubpool{
			targetEffort:    targetEffort,
			tier:            effortbinding.Tier{Priority: tier.Priority, Rules: rules},
			allowAnyAccount: allowAny,
			allowedRefs:     allowed,
			cursor:          subCursor,
		})
	}
	cursor.subpools = subpools
	cursor.rr = 0
	return nil
}

func (cursor *bindingAccountCursor) providerFor(ctx context.Context, accountRef accountcore.AccountRef) string {
	refText := accountRef.String()
	if cached, ok := cursor.providerCache[refText]; ok {
		return cached
	}
	if cursor.handler == nil || cursor.handler.credentials == nil {
		return ""
	}
	binding, _, err := cursor.handler.credentials.ResolveObservedCredentialBinding(ctx, accountRef)
	if err != nil || !binding.IsValid() {
		return ""
	}
	provider := strings.ToLower(strings.TrimSpace(binding.ProviderID()))
	cursor.providerCache[refText] = provider
	return provider
}

func (cursor *bindingAccountCursor) candidateWireEffort(
	accountRef accountcore.AccountRef,
	targetEffort inference.ReasoningEffort,
) (inference.ReasoningEffort, bool) {
	h := cursor.handler
	if h == nil {
		return "", false
	}
	providerID := cursor.providerCache[accountRef.String()]
	ladder, known := h.lookupLadder(accountRef.String(), providerID, cursor.modelID.String())
	wireEffort, ok := effortalign.ResolveTargetEffort(targetEffort, ladder, known)
	if !ok {
		return "", false
	}
	if h.effortPolicies != nil && !h.effortPolicies.RelayEffortAllowed(accountRef, cursor.modelID, targetEffort) {
		return "", false
	}
	return wireEffort, true
}

func (cursor *bindingAccountCursor) TargetEffort() inference.ReasoningEffort {
	if cursor == nil {
		return ""
	}
	return cursor.currentTarget
}

func (cursor *bindingAccountCursor) WireEffort() inference.ReasoningEffort {
	if cursor == nil {
		return ""
	}
	return cursor.currentWire
}

func (handler *Handler) lookupLadder(accountRef string, providerID string, modelID string) ([]inference.ReasoningEffort, bool) {
	if handler == nil {
		return nil, false
	}
	if handler.accountEffortLadders != nil && accountRef != "" {
		if ladder, ok := handler.accountEffortLadders.LookupAccountReasoningEfforts(accountRef, providerID, modelID); ok {
			return ladder, true
		}
	}
	if handler.effortLadders != nil {
		return handler.effortLadders.LookupReasoningEfforts(providerID, modelID)
	}
	return nil, false
}

// bindingTiersForRequest 计算 relaycore 本次请求是否受 effort 绑定契约约束。
// 返回 active=true 时，若绑定分层耗尽，调用方也不得交还 Canonical 跑一套无绑定逻辑。
func (handler *Handler) bindingTiersForRequest(request *http.Request) ([]effortbinding.Tier, bool) {
	if handler == nil || request == nil {
		return nil, false
	}
	if fromCtx, ok := effortbinding.IntentFromContext(request.Context()); ok {
		if fromCtx.Explicit {
			return effortbinding.ExplicitTier(fromCtx.Target), true
		}
		return handler.persistentBindingTiers(fromCtx.Source)
	}
	specHeader := request.Header.Get(effortbinding.SpecHeaderName)
	bodyEffort := accountrouting.RelayEffort(request.Context())
	intent, present, err := effortbinding.IntentFromSources(specHeader, bodyEffort)
	if err != nil || !present {
		return nil, false
	}
	if intent.Explicit {
		return effortbinding.ExplicitTier(intent.Target), true
	}
	return handler.persistentBindingTiers(intent.Source)
}

func (handler *Handler) persistentBindingTiers(source inference.ReasoningEffort) ([]effortbinding.Tier, bool) {
	if handler == nil || handler.effortBindings == nil {
		return nil, false
	}
	rules := handler.effortBindings.RulesForSource(source)
	if len(rules) == 0 {
		return nil, false
	}
	tiers := effortbinding.BuildTiers(rules)
	return tiers, len(tiers) > 0
}

func pinnedAccountHeaderValue(request *http.Request) string {
	if request == nil {
		return ""
	}
	values := request.Header.Values(inferenceapi.AccountRefHeader)
	if len(values) != 1 {
		return ""
	}
	return strings.TrimSpace(values[0])
}

// rewriteRelayBodyEffort 在透传正文里写入已解析好的线上目标档位：
// Anthropic output_config.effort、Responses reasoning.effort 或 Chat reasoning_effort。
func rewriteRelayBodyEffort(body []byte, wireEffort inference.ReasoningEffort) ([]byte, error) {
	fields, ok := DecodeRawObject(body)
	if !ok {
		return nil, ErrInvalidRequestBody
	}
	encoded, err := json.Marshal(string(wireEffort))
	if err != nil {
		return nil, err
	}
	if raw, exists := fields["output_config"]; exists {
		if object, isObj := DecodeRawObject(raw); isObj {
			object["effort"] = encoded
			merged, marshalErr := json.Marshal(object)
			if marshalErr != nil {
				return nil, marshalErr
			}
			fields["output_config"] = merged
			return json.Marshal(fields)
		}
	}
	if raw, exists := fields["reasoning"]; exists {
		if object, isObj := DecodeRawObject(raw); isObj {
			object["effort"] = encoded
			merged, marshalErr := json.Marshal(object)
			if marshalErr != nil {
				return nil, marshalErr
			}
			fields["reasoning"] = merged
			if _, hasChat := fields["reasoning_effort"]; !hasChat {
				return json.Marshal(fields)
			}
		}
	}
	fields["reasoning_effort"] = encoded
	return json.Marshal(fields)
}
