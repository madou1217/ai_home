package requirements

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"
)

// StageWorktree is an explicit, single-use replan binding, not a path edit.
// The operator prepares a clean, detached linked checkout. Neither directory
// is materialized, restored or cleaned by the requirements service.
type StageWorktree struct {
	ExpectedUpdatedAt int64  `json:"expectedUpdatedAt"`
	OriginalPath      string `json:"originalPath"`
	TargetPath        string `json:"targetPath"`
	BaseRequirementID string `json:"baseRequirementId"`
	ExpectedBaseSHA   string `json:"expectedBaseSha"`
	ExpectedInputSHA  string `json:"expectedInputSha"`
}

func (item *Requirement) StageWorktree() *StageWorktree {
	for _, change := range item.Interventions {
		if change.Worktree != nil {
			return change.Worktree
		}
	}
	return nil
}

func (item *Requirement) needsCleanCheckout() bool {
	for _, change := range item.Interventions {
		if change.Worktree != nil {
			return !slices.ContainsFunc(item.StageRuns, func(r StageRun) bool { return r.Revision >= change.ToRevision && r.Stage == "do" && r.TurnID != "" })
		}
	}
	return false
}

func (m StageWorktree) matches(base Requirement) bool {
	return base.ID == m.BaseRequirementID && base.WorkspacePath == m.OriginalPath && base.WorkspaceKind == WorkspaceKindLocal &&
		base.reviewedDependency() && hasSourceReceipt(base) && base.CommitSHA == m.ExpectedBaseSHA
}

func (m StageWorktree) publishedBase(all []Requirement) *Requirement {
	for i := range all {
		if m.matches(all[i]) {
			return &all[i]
		}
	}
	return nil
}

// A workspace anchor adds a mandatory receipt check, not a new DAG edge.
func (item *Requirement) sourceIDs() []string {
	if m := item.StageWorktree(); m != nil && !slices.Contains(item.DependsOn, m.BaseRequirementID) {
		return append(slices.Clone(item.DependsOn), m.BaseRequirementID)
	}
	return item.DependsOn
}

func overlapsCheckout(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	sep := string(filepath.Separator)
	a, b = strings.ToLower(filepath.Clean(a)), strings.ToLower(filepath.Clean(b))
	return a == sep || b == sep || strings.HasPrefix(a+sep, b+sep) || strings.HasPrefix(b+sep, a+sep)
}

// Resolve aliases (including macOS /var -> /private/var). New cards may
// name paths that do not exist yet; still reserve their nearest real parent.
func checkoutPath(path string) string {
	if !filepath.IsAbs(path) {
		return path
	}
	for prefix := path; ; prefix = filepath.Dir(prefix) {
		if actual, err := filepath.EvalSymlinks(prefix); err == nil {
			return filepath.Join(actual, strings.TrimPrefix(path, prefix))
		}
		if prefix == filepath.Dir(prefix) {
			return path
		}
	}
}

func checkWorktreeReservation(all []Requirement, path string) error {
	for i := range all {
		if move := all[i].StageWorktree(); move != nil && (overlapsCheckout(path, move.TargetPath) || overlapsCheckout(checkoutPath(path), move.TargetPath)) {
			return fmt.Errorf("%w: 该独立工作树已绑定其他需求", ErrConflict)
		}
	}
	return nil
}

func (s *Service) checkWorktreePath(ctx context.Context, previous, path string) error {
	if path == "" || previous == path {
		return nil
	}
	all, err := s.store.ListRequirements(ctx)
	if err != nil {
		return err
	}
	return checkWorktreeReservation(all, path)
}

type worktreeVerifier interface {
	VerifyLinkedWorktree(context.Context, StageWorktree, bool) error
}

func (s *Service) verifyLinkedWorktree(ctx context.Context, m StageWorktree, clean bool) error {
	v, ok := s.submitter.(worktreeVerifier)
	if !ok {
		return ErrUnavailable
	}
	return v.VerifyLinkedWorktree(ctx, m, clean)
}

// A completed Do owns edits, but it must still be the original linked
// checkout. A broken binding cannot authorize freezing a different folder.
func (s *Service) checkLinkedBoundary(ctx context.Context, item Requirement, parent string) error {
	m := item.StageWorktree()
	if m == nil {
		return nil
	}
	if item.WorkspacePath != m.TargetPath || item.Parallel || !item.RequirePublishedDeps || parent != m.ExpectedBaseSHA {
		return ErrConflict
	}
	return s.verifyLinkedWorktree(ctx, *m, false)
}

func (s *Service) worktreeBase(ctx context.Context, item Requirement, m StageWorktree) (*Requirement, error) {
	all, err := s.store.ListRequirements(ctx)
	if err != nil {
		return nil, err
	}
	busy := false
	for i := range all {
		other := &all[i]
		if overlapsCheckout(other.WorkspacePath, m.TargetPath) || overlapsCheckout(checkoutPath(other.WorkspacePath), m.TargetPath) {
			return nil, fmt.Errorf("%w: 目标工作树已绑定需求", ErrConflict)
		}
		if other.reservesWorkspace() && other.excludes(&item) {
			busy = true
		}
	}
	latest := latestReviewedWorkspaceVersion(all, item.WorkspacePath)
	if !busy || latest == nil || !m.matches(*latest) {
		return nil, fmt.Errorf("%w: 原工作区未被占用或最近发布基线已变化", ErrConflict)
	}
	return latest, nil
}

// Called under lockExecution, outside submitMu. Re-read card, ownership and
// receipts under submitMu before writing the intervention and event together.
func (s *Service) replanInWorktree(ctx context.Context, item Requirement, old StageRun, in StageControlInput, record func(*StageRun, string)) (Requirement, StageRun, error) {
	m := *in.Worktree
	path, err := NormalizeWorkspacePath(m.TargetPath)
	if err != nil || path == "" || path != m.TargetPath || strings.ContainsAny(path, "\x00\r\n") || in.TargetStepIndex == nil || *in.TargetStepIndex != 0 ||
		in.RequestID == "" || in.RequestID != strings.TrimSpace(in.RequestID) || in.Instruction != strings.TrimSpace(in.Instruction) || in.Recovery != nil || in.Workflow != nil || in.ExpectedSnapshotSHA != "" || in.autoLoopID != "" ||
		!publicationID.MatchString(m.BaseRequirementID) || !publicationSHA.MatchString(m.ExpectedInputSHA) || !publicationSHA.MatchString(m.ExpectedBaseSHA) {
		return item, old, ErrInvalid
	}
	if item.UpdatedAt != m.ExpectedUpdatedAt || item.WorkspacePath != m.OriginalPath {
		return item, old, ErrEditConflict
	}
	if item.WorkspaceKind != WorkspaceKindLocal || item.Parallel || item.Workflow == nil || item.StageWorktree() != nil || !untouchedPlan(&item, &old) ||
		item.Progress != 0 || item.CommitSHA != "" || item.Publication != nil || item.ReviewedAt != 0 || item.SubmittedAt != 0 || old.Recovery != nil || old.DeferredLoopID != "" ||
		old.BoundarySHA != "" || old.BoundaryParent != "" || old.BoundaryTurnID != "" || old.CandidateSHA != "" || old.InputBoundarySHA != m.ExpectedInputSHA || old.InputBoundaryParent != m.ExpectedBaseSHA {
		return item, old, fmt.Errorf("%w: 仅可迁移当前修订尚未实施的只读规划", ErrConflict)
	}
	if err = s.verifyStageEvidence(ctx, &item, true); err != nil {
		return item, old, err
	}
	base, err := s.worktreeBase(ctx, item, m)
	if err != nil {
		return item, old, err
	}
	if err = s.stageRuntime.VerifyStageStopped(ctx, item, old); err != nil {
		return item, old, err
	}
	reader, ok := s.submitter.(stageSnapshotReader)
	if !ok {
		return item, old, ErrUnavailable
	}
	bounded, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	input, err := reader.DescribeReviewSnapshot(bounded, item, m.ExpectedInputSHA, m.ExpectedBaseSHA)
	if err != nil {
		return item, old, err
	}
	if input.Mode != "local" || input.CommitSHA != m.ExpectedInputSHA || input.BaseSHA != m.ExpectedBaseSHA || input.TreeSHA != base.Publication.SourceTree || input.TotalFiles != 0 {
		return item, old, fmt.Errorf("%w: 固定输入包含未发布的改动", ErrConflict)
	}
	target := item
	target.WorkspacePath, target.RequirePublishedDeps = m.TargetPath, true
	target.Interventions = append(slices.Clone(item.Interventions), Intervention{Worktree: &m, ToRevision: item.ExecutionRevision + 1})
	sources, err := s.inspectDependencySources(bounded, target)
	if err != nil {
		return item, old, err
	}
	s.submitMu.Lock()
	defer s.submitMu.Unlock()
	fresh, err := s.store.GetRequirement(ctx, item.ID)
	if err != nil {
		return item, old, err
	}
	r := fresh.activeRun()
	if !sameDispatchSnapshot(item, fresh) || r == nil || !reflect.DeepEqual(old, *r) {
		return fresh, old, ErrEditConflict
	}
	if _, err = s.worktreeBase(ctx, fresh, m); err != nil {
		return fresh, old, err
	}
	if err = sources.verify(ctx, s, target); err != nil {
		return fresh, old, err
	}
	record(r, r.ID)
	err = s.saveReplan(ctx, &fresh, r, in, in.Instruction, 0)
	return fresh, *r, err
}
