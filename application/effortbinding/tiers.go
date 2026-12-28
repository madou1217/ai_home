package effortbinding

import (
	"sort"
	"strings"

	"github.com/madou1217/ai_home/core/inference"
)

// Tier 是一个优先级层：Priority 越大越先尝试，同层内的规则共同构成一个候选池。
type Tier struct {
	Priority int32
	Rules    []Rule
}

// Reader 是推理热路径读取启用绑定规则的窄端口（由 Store 实现，读锁-free 快照）。
type Reader interface {
	// RulesForSource 返回该客户端源档位当前全部启用的规则（不含禁用规则）。
	RulesForSource(source inference.ReasoningEffort) []Rule
}

// BuildTiers 把同一 Source 的规则集规范为按 Priority 降序排列的启用分层。
// 层内顺序只用于稳定展示与确定性遍历（AccountRef 精确规则在前，便于阅读与预览）。
func BuildTiers(rules []Rule) []Tier {
	grouped := make(map[int32][]Rule)
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		grouped[rule.Priority] = append(grouped[rule.Priority], rule)
	}
	priorities := make([]int, 0, len(grouped))
	for priority := range grouped {
		priorities = append(priorities, int(priority))
	}
	sort.Sort(sort.Reverse(sort.IntSlice(priorities)))
	tiers := make([]Tier, 0, len(priorities))
	for _, rawPriority := range priorities {
		priority := int32(rawPriority)
		bucket := grouped[priority]
		sort.Slice(bucket, func(i, j int) bool {
			left, right := bucket[i], bucket[j]
			if (left.AccountRef != "") != (right.AccountRef != "") {
				return left.AccountRef != ""
			}
			if left.AccountRef != right.AccountRef {
				return left.AccountRef < right.AccountRef
			}
			if left.TargetProvider != right.TargetProvider {
				return left.TargetProvider < right.TargetProvider
			}
			if left.TargetEffort != right.TargetEffort {
				return effortRank(left.TargetEffort) < effortRank(right.TargetEffort)
			}
			return left.ID < right.ID
		})
		tiers = append(tiers, Tier{Priority: priority, Rules: bucket})
	}
	return tiers
}

// FilterTiersForProvider 过滤出对指定目标 Provider 有意义的规则层（不改动原切片）。
func FilterTiersForProvider(tiers []Tier, providerID string) []Tier {
	provider := strings.ToLower(strings.TrimSpace(providerID))
	out := make([]Tier, 0, len(tiers))
	for _, tier := range tiers {
		rules := make([]Rule, 0, len(tier.Rules))
		for _, rule := range tier.Rules {
			if rule.TargetProvider == TargetProviderAuto || strings.ToLower(rule.TargetProvider) == provider {
				rules = append(rules, rule)
			}
		}
		if len(rules) > 0 {
			out = append(out, Tier{Priority: tier.Priority, Rules: rules})
		}
	}
	return out
}

// FilterTiersForAccount 在 Provider 过滤之上再按钉选账号过滤 AccountRef 限定。
func FilterTiersForAccount(tiers []Tier, accountRef string) []Tier {
	trimmed := strings.TrimSpace(accountRef)
	if trimmed == "" {
		return tiers
	}
	out := make([]Tier, 0, len(tiers))
	for _, tier := range tiers {
		rules := make([]Rule, 0, len(tier.Rules))
		for _, rule := range tier.Rules {
			if rule.AccountRef == "" || rule.AccountRef == trimmed {
				rules = append(rules, rule)
			}
		}
		if len(rules) > 0 {
			out = append(out, Tier{Priority: tier.Priority, Rules: rules})
		}
	}
	return out
}

// TargetEffortForAccount 返回某一层中匹配该候选账号的目标档位。
// 依靠写边界的不变量，同层重叠命中规则必然指向同一个 TargetEffort，结果与顺序无关。
func TargetEffortForAccount(tier Tier, providerID string, accountRef string) (inference.ReasoningEffort, bool) {
	for _, rule := range tier.Rules {
		if MatchRule(rule, providerID, accountRef) {
			return inference.ReasoningEffort(rule.TargetEffort), true
		}
	}
	return "", false
}

// ExplicitTier 构造 --effort src:dst 的单层显式目标（不引用任何持久化规则）。
func ExplicitTier(target inference.ReasoningEffort) []Tier {
	return []Tier{{
		Priority: 0,
		Rules: []Rule{{
			ID:             "explicit:" + string(target),
			Source:         "",
			TargetEffort:   string(target),
			TargetProvider: TargetProviderAuto,
			Priority:       0,
			Enabled:        true,
		}},
	}}
}

func effortRank(value string) int {
	order := inference.CanonicalEffortOrder()
	for index, effort := range order {
		if string(effort) == value {
			return index
		}
	}
	return len(order)
}
