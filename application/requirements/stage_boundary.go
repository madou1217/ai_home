package requirements

import (
	"context"
	"fmt"
	"time"
)

// Record a boundary while the source turn is quiescent; future rework compares
// against these exact objects, never against whatever happens to be on disk then.
func (s *Service) stageBoundary(ctx context.Context, item Requirement) (string, string, error) {
	all, e := s.store.ListRequirements(ctx)
	if e != nil {
		return "", "", e
	}
	parent := ""
	if p := latestReviewedWorkspaceVersion(all, item.WorkspacePath); p != nil {
		parent = p.CommitSHA
	}
	freezer, ok := s.submitter.(ReviewSnapshotter)
	if !ok {
		return "", "", ErrUnavailable
	}
	bounded, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	c, e := freezer.PrepareReviewSnapshot(bounded, item, "阶段工作区交接 "+item.ID, parent)
	if e != nil {
		return "", "", e
	}
	if c.CommitSHA == "" || c.TreeSHA == "" {
		return "", "", fmt.Errorf("%w: 缺少持久工作区交接快照", ErrConflict)
	}
	return c.CommitSHA, parent, nil
}
func (s *Service) verifyStageBoundary(ctx context.Context, item Requirement, sha, parent string) error {
	all, e := s.store.ListRequirements(ctx)
	if e != nil {
		return e
	}
	latest := ""
	if p := latestReviewedWorkspaceVersion(all, item.WorkspacePath); p != nil {
		latest = p.CommitSHA
	}
	if latest != parent {
		return fmt.Errorf("%w: 工作区验收基线已变化，请核对后交接", ErrConflict)
	}
	verifier, ok := s.submitter.(WorkspaceVerifier)
	if !ok {
		return ErrUnavailable
	}
	bounded, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	return verifier.VerifyWorkspace(bounded, item, sha)
}
