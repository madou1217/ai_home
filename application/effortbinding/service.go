package effortbinding

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/inference"
	"github.com/madou1217/ai_home/core/providers"
)

// Service 提供 effort bindings 的写用例：校验 Provider 目录归属、分配 ID 与时间戳，
// 所有集合级校验与持久化原子性交给 Store。
type Service struct {
	store     *Store
	providers *providers.Catalog
	clock     func() time.Time
}

// NewService 创建写服务；catalog 非空时用于校验并归一 TargetProvider。
func NewService(store *Store, catalog *providers.Catalog) (*Service, error) {
	if store == nil {
		return nil, ErrInvalidDependencies
	}
	return &Service{store: store, providers: catalog, clock: time.Now}, nil
}

// List 返回当前全部规则（含禁用）。
func (service *Service) List() []Rule {
	if service == nil || service.store == nil {
		return []Rule{}
	}
	return service.store.List()
}

// Generation 返回当前持久化/内存代次。
func (service *Service) Generation() int64 {
	if service == nil || service.store == nil {
		return 0
	}
	return service.store.Generation()
}

func (service *Service) nowMS() int64 {
	if service.clock != nil {
		return service.clock().UnixMilli()
	}
	return time.Now().UnixMilli()
}

func (service *Service) normalizeInput(input RuleInput, base *Rule) (Rule, error) {
	record := Rule{
		TargetProvider: TargetProviderAuto,
		Enabled:        true,
	}
	if base != nil {
		record = *base
	}
	record.Source = strings.ToLower(strings.TrimSpace(input.Source))
	record.TargetEffort = strings.ToLower(strings.TrimSpace(input.TargetEffort))
	provider := strings.ToLower(strings.TrimSpace(input.TargetProvider))
	if provider == "" {
		provider = TargetProviderAuto
	}
	if provider != TargetProviderAuto {
		if service.providers != nil {
			canonical, found := service.providers.CanonicalID(provider)
			if !found {
				return Rule{}, errors.Join(ErrInvalidTargetProvider, errors.New(provider))
			}
			provider = canonical
		}
	}
	record.TargetProvider = provider
	record.AccountRef = strings.TrimSpace(input.AccountRef)
	if record.AccountRef != "" {
		ref, err := accounts.ParseAccountRef(record.AccountRef)
		if err != nil {
			return Rule{}, ErrInvalidAccountRef
		}
		record.AccountRef = ref.String()
	}
	record.Priority = input.Priority
	record.Note = strings.TrimSpace(input.Note)
	if input.Enabled != nil {
		record.Enabled = *input.Enabled
	}
	return record, nil
}

// Create 新增一条规则并立即持久化生效。
func (service *Service) Create(ctx context.Context, input RuleInput) (Rule, int64, error) {
	if service == nil || service.store == nil || ctx == nil {
		return Rule{}, 0, ErrInvalidDependencies
	}
	now := service.nowMS()
	record, err := service.normalizeInput(input, nil)
	if err != nil {
		return Rule{}, 0, err
	}
	record.ID = generateRuleID()
	record.CreatedAtMS = now
	record.UpdatedAtMS = now
	var saved Rule
	generation, err := service.store.mutate(ctx, func(current []Rule) ([]Rule, error) {
		saved = record
		return append(CloneRules(current), record), nil
	})
	if err != nil {
		return Rule{}, 0, err
	}
	return saved, generation, nil
}

// Update 按 ID 更新一条规则；nil 字段保持不变。
func (service *Service) Update(ctx context.Context, id string, input UpdateInput) (Rule, int64, error) {
	trimmedID := strings.TrimSpace(id)
	if service == nil || service.store == nil || ctx == nil || trimmedID == "" {
		return Rule{}, 0, ErrRuleNotFound
	}
	var updated Rule
	found := false
	generation, err := service.store.mutate(ctx, func(current []Rule) ([]Rule, error) {
		next := CloneRules(current)
		now := service.nowMS()
		for index := range next {
			if next[index].ID != trimmedID {
				continue
			}
			base := next[index]
			merged := RuleInput{
				Source:         base.Source,
				TargetEffort:   base.TargetEffort,
				TargetProvider: base.TargetProvider,
				AccountRef:     base.AccountRef,
				Priority:       base.Priority,
				Enabled:        &base.Enabled,
				Note:           base.Note,
			}
			if input.Source != nil {
				merged.Source = *input.Source
			}
			if input.TargetEffort != nil {
				merged.TargetEffort = *input.TargetEffort
			}
			if input.TargetProvider != nil {
				merged.TargetProvider = *input.TargetProvider
			}
			if input.AccountRef != nil {
				merged.AccountRef = *input.AccountRef
			}
			if input.Priority != nil {
				merged.Priority = *input.Priority
			}
			if input.Enabled != nil {
				merged.Enabled = input.Enabled
			}
			if input.Note != nil {
				merged.Note = *input.Note
			}
			record, buildErr := service.normalizeInput(merged, &base)
			if buildErr != nil {
				return nil, buildErr
			}
			record.ID = base.ID
			record.CreatedAtMS = base.CreatedAtMS
			record.UpdatedAtMS = now
			next[index] = record
			updated = record
			found = true
			break
		}
		if !found {
			return nil, ErrRuleNotFound
		}
		return next, nil
	})
	if err != nil {
		return Rule{}, 0, err
	}
	return updated, generation, nil
}

// SetEnabled 启停一条规则。
func (service *Service) SetEnabled(ctx context.Context, id string, enabled bool) (Rule, int64, error) {
	return service.Update(ctx, id, UpdateInput{Enabled: &enabled})
}

// Delete 按 ID 删除一条规则。
func (service *Service) Delete(ctx context.Context, id string) (int64, error) {
	trimmedID := strings.TrimSpace(id)
	if service == nil || service.store == nil || ctx == nil || trimmedID == "" {
		return 0, ErrRuleNotFound
	}
	deleted := false
	generation, err := service.store.mutate(ctx, func(current []Rule) ([]Rule, error) {
		next := make([]Rule, 0, len(current))
		for _, rule := range current {
			if rule.ID == trimmedID {
				deleted = true
				continue
			}
			next = append(next, rule)
		}
		if !deleted {
			return nil, ErrRuleNotFound
		}
		return next, nil
	})
	if err != nil {
		return 0, err
	}
	return generation, nil
}

// ReplaceSource 原子替换某个客户端源档位的全部连线（可视化连线面板一次保存一个源节点）。
// rules 为空切片即删除该源档位的全部绑定，使其回到默认自动阶梯对齐。
func (service *Service) ReplaceSource(
	ctx context.Context,
	source inference.ReasoningEffort,
	inputs []RuleInput,
) ([]Rule, int64, error) {
	if service == nil || service.store == nil || ctx == nil || !source.IsValid() {
		return nil, 0, ErrInvalidSource
	}
	built := make([]Rule, 0, len(inputs))
	now := service.nowMS()
	for _, input := range inputs {
		sourceText := strings.TrimSpace(input.Source)
		if sourceText != "" && !strings.EqualFold(sourceText, string(source)) {
			return nil, 0, errors.New(ErrInvalidSource.Error() + ": ReplaceSource 内所有规则的 source 必须一致")
		}
		record, err := service.normalizeInput(input, nil)
		if err != nil {
			return nil, 0, err
		}
		record.ID = generateRuleID()
		record.Source = string(source)
		record.CreatedAtMS = now
		record.UpdatedAtMS = now
		built = append(built, record)
	}
	var result []Rule
	generation, err := service.store.mutate(ctx, func(current []Rule) ([]Rule, error) {
		next := make([]Rule, 0, len(current)+len(built))
		for _, rule := range current {
			if rule.Source != string(source) {
				next = append(next, rule)
			}
		}
		next = append(next, built...)
		result = CloneRules(built)
		return next, nil
	})
	if err != nil {
		return nil, 0, err
	}
	return result, generation, nil
}

func generateRuleID() string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "eb_" + strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return "eb_" + hex.EncodeToString(raw[:])
}
