package requirements

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Ordinary scheduling conflicts are skips. A mismatch between a saved receipt
// and Git, however, needs to be visible until a successful recheck.
var ErrDependencySource = errors.New("前置源码分支核验失败")

// The board and the scheduler can inspect persisted receipts without starting
// Git. This alone is never enough to launch a release task.
func hasSourceReceipt(item Requirement) bool {
	p, snapshot := item.Publication, item.ReviewSnapshot
	return p != nil && snapshot != nil && item.SubmittedAt > 0 && p.PublishedAt > 0 &&
		p.Revision == item.ExecutionRevision && p.Revision == snapshot.Revision &&
		p.CandidateSHA == item.CommitSHA && p.SourceCommit == item.CommitSHA && snapshot.CommitSHA == item.CommitSHA &&
		p.SourceTree != "" && p.SourceTree == snapshot.TreeSHA && p.OperationID != "" &&
		strings.HasPrefix(p.SourceRef, "refs/heads/") && strings.HasPrefix(p.ReceiptRef, "refs/aih/publications/")
}

// One claim only. Inspect the actual branch, commit, tree and immutable Git
// receipt outside submitMu; a plan (or a Git-only recovery) is not delivery.
type dependencySources map[string]SourcePublication

func (s *Service) inspectDependencySources(ctx context.Context, item Requirement) (dependencySources, error) {
	if m := item.StageWorktree(); m != nil && (item.WorkspacePath != m.TargetPath || !item.RequirePublishedDeps || item.Parallel) {
		return nil, fmt.Errorf("%w: 独立工作树绑定已变化", ErrConflict)
	}
	if !item.RequirePublishedDeps {
		return nil, nil
	}
	if len(item.DependsOn) == 0 {
		return nil, fmt.Errorf("%w: 缺少源码分支依赖", ErrConflict)
	}
	if pending, err := s.DependencyBlockers(ctx, item); err != nil {
		return nil, err
	} else if len(pending) != 0 {
		return nil, fmt.Errorf("%w: 前置需求未完成：%s", ErrConflict, strings.Join(pending, "；"))
	}
	bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if move := item.StageWorktree(); move != nil {
		// Ignore superseded Do attempts; only a post-move Do can own edits.
		clean := item.needsCleanCheckout()
		if err := s.verifyLinkedWorktree(bounded, *move, clean); err != nil {
			return nil, err
		}
	}
	ids := item.sourceIDs()
	sources := make(dependencySources, len(ids))
	for _, id := range ids {
		p, err := s.PlanPublication(bounded, id)
		if err != nil {
			return nil, fmt.Errorf("%w（%s）：%w", ErrDependencySource, id, err)
		}
		if p.PublishedAt <= 0 {
			return nil, fmt.Errorf("%w: 前置需求 %s 尚未提交源码分支", ErrConflict, id)
		}
		sources[id] = p
	}
	return sources, nil
}

// Called under submitMu just before persisting a claim, after capacity and
// review checks. Never hand off a different revision from the one inspected.
func (sources dependencySources) verify(ctx context.Context, s *Service, item Requirement) error {
	if !item.RequirePublishedDeps && sources == nil {
		return nil
	}
	ids := item.sourceIDs()
	if !item.RequirePublishedDeps || len(sources) == 0 || len(sources) != len(ids) {
		return fmt.Errorf("%w: 源码分支依赖已变化，请重试", ErrConflict)
	}
	for _, id := range ids {
		d, err := s.store.GetRequirement(ctx, id)
		if err != nil {
			return err
		}
		if move := item.StageWorktree(); move != nil && id == move.BaseRequirementID && !move.matches(d) {
			return fmt.Errorf("%w: 独立工作树基线已变化", ErrConflict)
		}
		if !hasSourceReceipt(d) || sources[id] != *d.Publication {
			return fmt.Errorf("%w: 前置需求 %s 源码分支回执已变化，请重试", ErrConflict, id)
		}
	}
	return nil
}

func sourceHandoff(item Requirement) string {
	if !hasSourceReceipt(item) {
		return ""
	}
	p := item.Publication
	return fmt.Sprintf("前置需求 %s 的本地源码分支回执（不代表远程发布或部署）：revision=%d sourceRef=%s sourceCommit=%s sourceTree=%s receiptRef=%s\n",
		item.ID, p.Revision, p.SourceRef, p.SourceCommit, p.SourceTree, p.ReceiptRef)
}
