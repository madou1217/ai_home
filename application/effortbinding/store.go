package effortbinding

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/madou1217/ai_home/core/inference"
)

// Repository 是 effort bindings 的持久化端口（实现位于 internal/adapters/effortbindingkv）。
type Repository interface {
	// Load 返回持久化规则与代次；从未写入时返回空集与 0。
	Load(ctx context.Context) ([]Rule, int64, error)
	// Save 整体替换规则集合并推进代次，返回新代次；只在事务提交成功后返回。
	Save(ctx context.Context, rules []Rule) (int64, error)
}

type snapshotState struct {
	generation int64
	rules      []Rule
	bySource   map[string][]Rule
}

func newSnapshotState(generation int64, rules []Rule) *snapshotState {
	copied := CloneRules(rules)
	enabledBySource := make(map[string][]Rule)
	for _, rule := range copied {
		if rule.Enabled {
			enabledBySource[rule.Source] = append(enabledBySource[rule.Source], rule)
		}
	}
	return &snapshotState{generation: generation, rules: copied, bySource: enabledBySource}
}

// Store 保存绑定快照：请求热路径通过 atomic 指针无锁读取，写路径串行化并先落库再发布。
type Store struct {
	mu         sync.Mutex
	repository Repository
	state      atomic.Pointer[snapshotState]
}

// NewStore 创建绑定存储；repository 为 nil 时只保存在内存（用于隔离验证或只读装配）。
func NewStore(repository Repository) *Store {
	store := &Store{repository: repository}
	store.state.Store(newSnapshotState(0, nil))
	return store
}

// Restore 从持久层恢复绑定快照到内存（启动时调用一次）。
func (store *Store) Restore(ctx context.Context) error {
	if store == nil {
		return ErrInvalidDependencies
	}
	if store.repository == nil {
		return nil
	}
	rules, generation, err := store.repository.Load(ctx)
	if err != nil {
		return err
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if err := ValidateCollection(rules); err != nil {
		return err
	}
	store.state.Store(newSnapshotState(generation, rules))
	return nil
}

// Generation 返回当前内存快照代次。
func (store *Store) Generation() int64 {
	if store == nil || store.state.Load() == nil {
		return 0
	}
	return store.state.Load().generation
}

// List 返回当前全部规则（含禁用规则）的副本。
func (store *Store) List() []Rule {
	if store == nil || store.state.Load() == nil {
		return []Rule{}
	}
	return CloneRules(store.state.Load().rules)
}

// RulesForSource 实现 Reader：无锁读取该客户端源档位全部启用的规则副本。
func (store *Store) RulesForSource(source inference.ReasoningEffort) []Rule {
	if store == nil || store.state.Load() == nil {
		return nil
	}
	return CloneRules(store.state.Load().bySource[string(source)])
}

// Replace 整体替换规则集合（先落库、后发布内存快照）。
func (store *Store) Replace(ctx context.Context, rules []Rule) (int64, error) {
	if store == nil || ctx == nil {
		return 0, ErrInvalidDependencies
	}
	return store.mutate(ctx, func([]Rule) ([]Rule, error) {
		return CloneRules(rules), nil
	})
}

// mutate 在写互斥锁内完成「读当前 → 改 → 校验 → 落库 → 发布」，避免并发写互相覆盖丢规则。
func (store *Store) mutate(
	ctx context.Context,
	fn func(current []Rule) ([]Rule, error),
) (int64, error) {
	if store == nil || ctx == nil || fn == nil {
		return 0, ErrInvalidDependencies
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	current := store.List()
	next, err := fn(current)
	if err != nil {
		return 0, err
	}
	next = CloneRules(next)
	if err := ValidateCollection(next); err != nil {
		return 0, err
	}
	var generation int64
	if store.repository != nil {
		generation, err = store.repository.Save(ctx, next)
		if err != nil {
			return 0, err
		}
	} else {
		generation = store.Generation() + 1
	}
	store.state.Store(newSnapshotState(generation, next))
	return generation, nil
}

var _ Reader = (*Store)(nil)
