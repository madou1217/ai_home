package requirements

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// A missing card is a dependency problem. Storage or decoding failures must
// stop the operation, not look like a scheduler skip or an invalid edit.
var errDependencyRead = fmt.Errorf("%w: 无法读取前置需求，请核对本机服务", ErrUnavailable)

func (item *Requirement) reviewedDependency() bool {
	return (item.Status == StatusDone || item.Status == StatusArchived) && item.CommitSHA != "" &&
		item.ReviewedCommitSHA == item.CommitSHA && item.ReviewedAt != 0 && item.ReviewedRevision == item.ExecutionRevision
}

// DependencyBlockers returns concrete reasons why a requirement cannot start.
// Only reviewed/submitted dependencies satisfy the gate.
func (service *Service) DependencyBlockers(ctx context.Context, item Requirement) ([]string, error) {
	var blockers []string
	for _, id := range item.DependsOn {
		dependency, err := service.store.GetRequirement(ctx, id)
		if errors.Is(err, ErrNotFound) {
			blockers = append(blockers, id+": 依赖不可用")
			continue
		}
		if err != nil {
			return nil, errDependencyRead
		}
		if !dependency.reviewedDependency() {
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
	// Only reuse a fully checked subtree within this edit under submitMu.
	// Shared ancestors are common; a node still on the path is a cycle.
	visiting := map[string]bool{item.ID: true}
	checked := make(map[string]bool)
	var visit func(string) error
	visit = func(id string) error {
		id = strings.TrimSpace(id)
		if visiting[id] {
			return fmt.Errorf("%w: 依赖不能形成循环", ErrInvalid)
		}
		if checked[id] {
			return nil
		}
		target, err := service.store.GetRequirement(ctx, id)
		if errors.Is(err, ErrNotFound) {
			return fmt.Errorf("%w: 依赖 %s 不存在", ErrInvalid, id)
		}
		if err != nil {
			return errDependencyRead
		}
		visiting[id] = true
		for _, parent := range target.DependsOn {
			if err := visit(parent); err != nil {
				return err
			}
		}
		delete(visiting, id)
		checked[id] = true
		return nil
	}
	for _, id := range item.DependsOn {
		if err := visit(id); err != nil {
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

// ErrCapacityFull remains a conflict for manual actions, but scheduled work
// should wait for a slot without reporting a failed run.
var ErrCapacityFull = fmt.Errorf("%w: 全局执行容量已满", ErrConflict)

// OccupiesExecutionSlot includes uncertain outcomes. A pause or frozen
// candidate reserves its workspace, not a slot on the execution account.
func (item *Requirement) OccupiesExecutionSlot() bool {
	return item.Status == StatusQueued || item.Status == StatusRunning || item.Status == StatusWaiting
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
		if other.OccupiesExecutionSlot() {
			active++
		}
		if other.reservesWorkspace() && other.excludes(&item) {
			if other.OutcomePending() {
				return fmt.Errorf("%w: 「%s」执行结果待核对，工作区已保留", ErrConflict, other.Title)
			}
			return fmt.Errorf("%w: 工作区正在处理「%s」，需先验收或归档", ErrConflict, other.Title)
		}
	}
	if active >= service.EffectiveParallel(settings) {
		return ErrCapacityFull
	}
	return nil
}
