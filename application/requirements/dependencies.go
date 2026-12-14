package requirements

import (
	"context"
	"fmt"
	"strings"
)

// DependencyBlockers returns concrete reasons why a requirement cannot start.
// Only reviewed/submitted dependencies satisfy the gate.
func (service *Service) DependencyBlockers(ctx context.Context, item Requirement) ([]string, error) {
	var blockers []string
	for _, id := range item.DependsOn {
		dependency, err := service.store.GetRequirement(ctx, id)
		if err != nil {
			blockers = append(blockers, id+": 依赖不可用")
			continue
		}
		if (dependency.Status != StatusDone && dependency.Status != StatusArchived) || dependency.CommitSHA == "" || dependency.ReviewedCommitSHA != dependency.CommitSHA || dependency.ReviewedAt == 0 || dependency.ReviewedRevision != dependency.ExecutionRevision {
			blockers = append(blockers, dependency.Title+"（"+dependency.Status+"，尚未验收提交）")
		} else if item.RequirePublishedDeps && !hasSourceReceipt(dependency) {
			blockers = append(blockers, dependency.Title+"（等待当前验收版本的源码分支回执）")
		}
	}
	return blockers, nil
}

func (service *Service) prepareDependencies(ctx context.Context, item *Requirement) error {
	if item.RequirePublishedDeps {
		if len(item.DependsOn) == 0 {
			return fmt.Errorf("%w: 要求源码分支时至少选择一项前置需求", ErrInvalid)
		}
		for _, id := range item.DependsOn {
			if strings.TrimSpace(id) == "" {
				return fmt.Errorf("%w: 前置源码需求 ID 不能为空", ErrInvalid)
			}
		}
	}
	item.DependsOn = normalizeDependencies(item.DependsOn)
	seen := map[string]bool{item.ID: true}
	var visit func(string, map[string]bool) error
	visit = func(id string, stack map[string]bool) error {
		if stack[id] {
			return fmt.Errorf("%w: 依赖不能形成循环", ErrInvalid)
		}
		target, err := service.store.GetRequirement(ctx, id)
		if err != nil {
			return fmt.Errorf("%w: 依赖 %s 不存在", ErrInvalid, id)
		}
		stack[id] = true
		defer delete(stack, id)
		for _, parent := range target.DependsOn {
			if err := visit(parent, stack); err != nil {
				return err
			}
		}
		return nil
	}
	for _, id := range item.DependsOn {
		if err := visit(id, seen); err != nil {
			return err
		}
	}
	return nil
}

func normalizeDependencies(ids []string) []string {
	result := []string{}
	seen := map[string]bool{}
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id != "" && !seen[id] {
			result = append(result, id)
			seen[id] = true
		}
	}
	return result
}

// ensureExecutionCapacity is called while holding submitMu, for automatic,
// manual and resumed work alike. Paused work reserves its workspace but no CPU slot.
func (service *Service) ensureExecutionCapacity(ctx context.Context, item Requirement, settings SchedulerSettings) error {
	all, err := service.store.ListRequirements(ctx)
	if err != nil {
		return err
	}
	return service.checkExecutionCapacity(ctx, item, settings, all)
}

func (other *Requirement) reservesWorkspace() bool {
	return other.IsActive() || other.Status == StatusCompleted || other.Status == StatusReview
}

func (other *Requirement) excludes(item *Requirement) bool {
	return other.ID != item.ID && other.WorkspacePath == item.WorkspacePath && (other.OutcomePending() || !item.Parallel || !other.Parallel)
}

func (service *Service) checkExecutionCapacity(ctx context.Context, item Requirement, settings SchedulerSettings, all []Requirement) error {
	blockers, err := service.DependencyBlockers(ctx, item)
	if err != nil {
		return err
	}
	if len(blockers) > 0 {
		return fmt.Errorf("%w: 前置需求未完成：%s", ErrConflict, strings.Join(blockers, "；"))
	}
	active := 0
	for _, other := range all {
		if other.ID == item.ID {
			continue
		}
		running := other.Status == StatusQueued || other.Status == StatusRunning || other.Status == StatusWaiting
		if running {
			active++
		}
		if other.reservesWorkspace() && other.excludes(&item) {
			if other.OutcomePending() {
				return fmt.Errorf("%w: 「%s」执行结果待核对，工作区已保留", ErrConflict, other.Title)
			}
			return fmt.Errorf("%w: 工作区正在处理「%s」，需先验收或归档", ErrConflict, other.Title)
		}
	}
	if active >= settings.Normalized().MaxParallel {
		return fmt.Errorf("%w: 全局执行容量已满", ErrConflict)
	}
	return nil
}
