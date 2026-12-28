package modelmetadata

import (
	"context"
	"fmt"
	"strings"

	runtimecore "github.com/madou1217/ai_home/core/accountruntime"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/inference"
)

// AccountModelFactsRegistrar 接收带账号作用域的运行时模型能力事实。
//
// 这是 ModelFactsRegistrar 的可选扩展端口：调用方在 ctx 里通过 WithAccountScope
// 标记本次目录发现属于哪个账号，发现适配器通过类型断言发现并调用本端口，
// 不改动 ProviderModelDiscoverer 的通用签名（ISP：不把账号维度强加给所有 Provider）。
type AccountModelFactsRegistrar interface {
	MergeAccountModelFacts(ctx context.Context, providerID string, facts []ModelFacts) error
}

// AccountLadderReader 查询账号维度的推理档位阶梯（缺账号事实时回落模型级阶梯）。
type AccountLadderReader interface {
	LookupAccountReasoningEfforts(accountRef string, providerID string, modelID string) ([]inference.ReasoningEffort, bool)
}

type accountScopeContextKey struct{}

type accountLadderFact struct {
	providerID string
	efforts    []inference.ReasoningEffort
}

// WithAccountScope 在模型目录发现上下文里标记所属账号；accountRef 无效时原样返回。
func WithAccountScope(ctx context.Context, accountRef accountcore.AccountRef) context.Context {
	if ctx == nil || !accountRef.IsValid() {
		return ctx
	}
	return context.WithValue(ctx, accountScopeContextKey{}, accountRef)
}

// AccountScope 读取当前目录发现所属的稳定账号引用。
func AccountScope(ctx context.Context) (accountcore.AccountRef, bool) {
	if ctx == nil {
		return "", false
	}
	ref, ok := ctx.Value(accountScopeContextKey{}).(accountcore.AccountRef)
	return ref, ok && ref.IsValid()
}

func copyAccountLadders(source map[string]map[string]accountLadderFact) map[string]map[string]accountLadderFact {
	if len(source) == 0 {
		return make(map[string]map[string]accountLadderFact)
	}
	copied := make(map[string]map[string]accountLadderFact, len(source))
	for account, models := range source {
		inner := make(map[string]accountLadderFact, len(models))
		for modelKey, entry := range models {
			inner[modelKey] = accountLadderFact{
				providerID: entry.providerID,
				efforts:    append([]inference.ReasoningEffort(nil), entry.efforts...),
			}
		}
		copied[account] = inner
	}
	return copied
}

// MergeAccountModelFacts 合并某个账号上报的模型推理档位阶梯。
//
// ctx 没有账号作用域时静默跳过（例如非账号上下文的批量导入仍只走 MergeModelFacts）。
// 只记录声明了非空档位的模型；空档位集合表示该次目录未声明档位，不覆盖已有账号事实。
func (registry *CapabilityRegistry) MergeAccountModelFacts(
	ctx context.Context,
	providerID string,
	facts []ModelFacts,
) error {
	if registry == nil || len(facts) == 0 {
		return nil
	}
	accountRef, scoped := AccountScope(ctx)
	if !scoped {
		return nil
	}
	provider := normalizeProviderID(providerID)
	if provider == "" {
		return fmt.Errorf("%w: empty provider id", ErrInvalidModelFacts)
	}
	ladders := make(map[string][]inference.ReasoningEffort, len(facts))
	for _, fact := range facts {
		if len(fact.ReasoningEfforts) == 0 {
			continue
		}
		modelID, err := runtimecore.NewModelID(fact.ModelID)
		if err != nil || modelID.String() != strings.TrimSpace(fact.ModelID) {
			return fmt.Errorf("%w: invalid model id %q", ErrInvalidModelFacts, fact.ModelID)
		}
		ladder, ok := NormalizeReasoningLadder(fact.ReasoningEfforts)
		if !ok {
			return fmt.Errorf("%w: model %q has invalid reasoning ladder", ErrInvalidModelFacts, fact.ModelID)
		}
		ladders[normalizeModelKey(modelID.String())] = ladder
	}
	if len(ladders) == 0 {
		return nil
	}
	registry.mu.Lock()
	defer registry.mu.Unlock()
	previous := registry.declared.Load()
	next := &declarationSnapshot{
		byProvider:      previous.byProvider,
		byAccount:       copyAccountLadders(previous.byAccount),
		ladderProviders: previous.ladderProviders,
	}
	accountModels := next.byAccount[accountRef.String()]
	if accountModels == nil {
		accountModels = make(map[string]accountLadderFact, len(ladders))
		next.byAccount[accountRef.String()] = accountModels
	}
	for modelKey, ladder := range ladders {
		accountModels[modelKey] = accountLadderFact{
			providerID: provider,
			efforts:    append([]inference.ReasoningEffort(nil), ladder...),
		}
	}
	registry.declared.Store(next)
	return nil
}

// LookupAccountReasoningEfforts 优先返回该账号目录声明的档位阶梯，缺失时回落模型级阶梯。
func (registry *CapabilityRegistry) LookupAccountReasoningEfforts(
	accountRef string,
	providerID string,
	modelID string,
) ([]inference.ReasoningEffort, bool) {
	if registry == nil {
		return nil, false
	}
	trimmedAccount := strings.TrimSpace(accountRef)
	provider := normalizeProviderID(providerID)
	if trimmedAccount != "" && provider != "" {
		snapshot := registry.declared.Load()
		if snapshot != nil {
			if models, ok := snapshot.byAccount[trimmedAccount]; ok {
				if fact, ok := models[normalizeModelKey(modelID)]; ok &&
					fact.providerID == provider && len(fact.efforts) > 0 {
					return append([]inference.ReasoningEffort(nil), fact.efforts...), true
				}
			}
		}
	}
	return registry.LookupReasoningEfforts(providerID, modelID)
}

var (
	_ AccountModelFactsRegistrar = (*CapabilityRegistry)(nil)
	_ AccountLadderReader        = (*CapabilityRegistry)(nil)
)
