// Package effortbinding 定义客户端推理档位到目标档位/账号的显式绑定契约与持久化快照。
//
// 三层概念严格分开：
//   - 客户端档位（Rule.Source）：客户端（如 OpenCode 会话）发出的推理强度意图；
//   - 绑定规则（Rule）：把某个 Source 映射到目标档位（TargetEffort），可选限定目标
//     Provider（TargetProvider）或具体账号（AccountRef），用 Priority 表达回退层
//     （数值越大越先尝试，同 Priority 同一层合池——与模型别名优先级约定一致）；
//   - 线上 wire 值：由 effortalign.ResolveTargetEffort 结合目标阶梯解析，ultra 这类
//     客户端别名绝不原样写进上游 wire 字段。
//
// 防混乱不变量（在写边界统一校验，调用方不需要再做 tie-break 猜测）：
// 同一 (Source, Priority) 层内，作用域重叠的两条启用规则不允许指定不同的 TargetEffort。
// 因此对任意给定候选账号和层，最多只有一个目标档位命中；跨档回退只能来自用户显式
// 画出的更低 Priority 层，绝不静默降档。
package effortbinding

import (
	"errors"
	"fmt"
	"strings"

	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/inference"
)

const (
	// DatabaseKey 是 aih.db app_kv 中保存 effort bindings 文档的键。
	DatabaseKey = "effort-bindings"
	// DocumentVersion 是当前持久化文档版本。
	DocumentVersion = 1
	// MaxRules 是单次持久化允许的规则总数上限。
	MaxRules = 512
	// TargetProviderAuto 表示不限制目标 Provider（按请求解析出的目标路由/账号归属判断）。
	TargetProviderAuto = "auto"
	// SpecHeaderName 是客户端单次指定 effort 意图（high 或 high:xhigh）的请求头。
	SpecHeaderName = "X-AIH-Effort-Spec"
)

var (
	ErrInvalidRule           = errors.New("effort 绑定规则无效")
	ErrInvalidSource         = errors.New("客户端推理档位无效")
	ErrInvalidTargetEffort   = errors.New("目标推理档位无效")
	ErrInvalidSpec           = errors.New("effort 格式无效：支持 <档位> 或 <客户端档位>:<目标档位>，如 high 或 high:xhigh")
	ErrInvalidTargetProvider = errors.New("目标 Provider 无效")
	ErrInvalidAccountRef     = errors.New("目标账号引用无效")
	ErrDuplicateRule         = errors.New("完全相同的 effort 连线已存在")
	ErrConflictingRule       = errors.New("同一优先级层内重叠目标绑定了不同档位")
	ErrRuleNotFound          = errors.New("effort 绑定规则不存在")
	ErrTooManyRules          = errors.New("effort 绑定规则数量超出上限")
	ErrInvalidDependencies   = errors.New("effort 绑定依赖无效")
)

// Rule 是一条持久化连线。
type Rule struct {
	ID             string `json:"id"`
	Source         string `json:"source"`
	TargetEffort   string `json:"targetEffort"`
	TargetProvider string `json:"targetProvider"`
	AccountRef     string `json:"accountRef,omitempty"`
	Priority       int32  `json:"priority"`
	Enabled        bool   `json:"enabled"`
	Note           string `json:"note,omitempty"`
	CreatedAtMS    int64  `json:"createdAt"`
	UpdatedAtMS    int64  `json:"updatedAt"`
}

// RuleInput 是创建或整组替换时的单条规则输入。
type RuleInput struct {
	Source         string
	TargetEffort   string
	TargetProvider string
	AccountRef     string
	Priority       int32
	Enabled        *bool
	Note           string
}

// UpdateInput 是单条更新的可选字段；nil 表示保持不变。
type UpdateInput struct {
	Source         *string
	TargetEffort   *string
	TargetProvider *string
	AccountRef     *string
	Priority       *int32
	Enabled        *bool
	Note           *string
}

// ValidateRule 校验单条规则的格式不变量（不查数据库、不校验 Provider 目录）。
func ValidateRule(rule Rule) error {
	if !inference.ReasoningEffort(strings.TrimSpace(rule.Source)).IsValid() {
		return fmt.Errorf("%w: %q", ErrInvalidSource, rule.Source)
	}
	if !inference.ReasoningEffort(strings.TrimSpace(rule.TargetEffort)).IsValid() {
		return fmt.Errorf("%w: %q", ErrInvalidTargetEffort, rule.TargetEffort)
	}
	provider := strings.ToLower(strings.TrimSpace(rule.TargetProvider))
	if provider == "" {
		return fmt.Errorf("%w: 空 Provider", ErrInvalidTargetProvider)
	}
	if account := strings.TrimSpace(rule.AccountRef); account != "" {
		ref, err := accountcore.ParseAccountRef(account)
		if err != nil || ref.String() != account {
			return fmt.Errorf("%w: %q", ErrInvalidAccountRef, rule.AccountRef)
		}
	}
	return nil
}

// ValidateCollection 校验整组规则：ID 唯一、数量有界、无重复连线、无同层冲突连线。
func ValidateCollection(rules []Rule) error {
	if len(rules) > MaxRules {
		return fmt.Errorf("%w: %d > %d", ErrTooManyRules, len(rules), MaxRules)
	}
	ids := make(map[string]struct{}, len(rules))
	for _, rule := range rules {
		if strings.TrimSpace(rule.ID) == "" {
			return fmt.Errorf("%w: 缺少 ID", ErrInvalidRule)
		}
		if _, dup := ids[rule.ID]; dup {
			return fmt.Errorf("%w: 重复 ID %s", ErrInvalidRule, rule.ID)
		}
		ids[rule.ID] = struct{}{}
		if err := ValidateRule(rule); err != nil {
			return err
		}
	}
	for i := 0; i < len(rules); i++ {
		if !rules[i].Enabled {
			continue
		}
		for j := i + 1; j < len(rules); j++ {
			if !rules[j].Enabled || rules[i].Source != rules[j].Source || rules[i].Priority != rules[j].Priority {
				continue
			}
			if rules[i].TargetProvider == rules[j].TargetProvider &&
				rules[i].AccountRef == rules[j].AccountRef &&
				rules[i].TargetEffort == rules[j].TargetEffort {
				return fmt.Errorf("%w: %s -> %s (priority=%d)", ErrDuplicateRule, rules[i].Source, rules[i].TargetEffort, rules[i].Priority)
			}
			if scopesOverlap(rules[i], rules[j]) && rules[i].TargetEffort != rules[j].TargetEffort {
				return fmt.Errorf("%w: source=%s priority=%d (%s vs %s)", ErrConflictingRule, rules[i].Source, rules[i].Priority, rules[i].TargetEffort, rules[j].TargetEffort)
			}
		}
	}
	return nil
}

func scopesOverlap(left, right Rule) bool {
	providerOverlap := left.TargetProvider == TargetProviderAuto ||
		right.TargetProvider == TargetProviderAuto ||
		left.TargetProvider == right.TargetProvider
	accountOverlap := left.AccountRef == "" ||
		right.AccountRef == "" ||
		left.AccountRef == right.AccountRef
	return providerOverlap && accountOverlap
}

// MatchRule 判断规则是否命中给定的目标 Provider 与账号（不看 Enabled，调用方先过滤启用集）。
func MatchRule(rule Rule, providerID string, accountRef string) bool {
	provider := strings.ToLower(strings.TrimSpace(providerID))
	targetProvider := strings.ToLower(strings.TrimSpace(rule.TargetProvider))
	if targetProvider != TargetProviderAuto && targetProvider != provider {
		return false
	}
	targetAccount := strings.TrimSpace(rule.AccountRef)
	return targetAccount == "" || targetAccount == strings.TrimSpace(accountRef)
}

// CloneRules 深拷贝规则切片，避免快照与调用方共享底层数组。
func CloneRules(rules []Rule) []Rule {
	if len(rules) == 0 {
		return []Rule{}
	}
	return append([]Rule(nil), rules...)
}
