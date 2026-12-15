package requirementruntime

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/madou1217/ai_home/application/requirements"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
)

func (submitter *CheckpointSubmitter) PrepareReviewSnapshot(ctx context.Context, item requirements.Requirement, message string, comparisonBases ...string) (requirements.ReviewSnapshot, error) {
	if len(comparisonBases) > 1 {
		return requirements.ReviewSnapshot{}, fmt.Errorf("%w: 审核基线不唯一", requirements.ErrInvalid)
	}
	base := ""
	if len(comparisonBases) == 1 {
		base = comparisonBases[0]
	}
	submission, err := submitter.submitCheckpoint(ctx, item, message, &base)
	if err != nil {
		return requirements.ReviewSnapshot{}, err
	}
	candidate, err := submitter.DescribeReviewSnapshot(ctx, item, submission.Commit, base)
	if err == nil {
		candidate.Message = submission.Message
	}
	return candidate, err
}

// DescribeReviewSnapshot reads an existing checkpoint. In particular a staged
// review must never snapshot a second, possibly different, working directory.
func (submitter *CheckpointSubmitter) DescribeReviewSnapshot(ctx context.Context, item requirements.Requirement, commit, base string) (requirements.ReviewSnapshot, error) {
	if submitter == nil || submitter.open == nil {
		return requirements.ReviewSnapshot{}, requirements.ErrUnavailable
	}
	checkpoints, err := submitter.open(ctx, item.WorkspacePath)
	if err != nil {
		return requirements.ReviewSnapshot{}, err
	}
	if checkpoints == nil {
		return requirements.ReviewSnapshot{}, fmt.Errorf("%w: 审核快照不可用", requirements.ErrUnavailable)
	}
	details, err := checkpoints.DescribeReview(ctx, commit, 500)
	if errors.Is(err, chatruntime.ErrReviewCheckpoint) {
		return requirements.ReviewSnapshot{}, fmt.Errorf("%w: 审核快照 Git 对象缺失或无效", requirements.ErrConflict)
	}
	if err != nil {
		return requirements.ReviewSnapshot{}, err
	}
	if base != "" && details.Base != base {
		return requirements.ReviewSnapshot{}, fmt.Errorf("%w: 待审提交的 Git 父版本与基线不一致", requirements.ErrConflict)
	}
	files := make([]requirements.ReviewFileChange, 0, len(details.Files))
	for _, file := range details.Files {
		files = append(files, requirements.ReviewFileChange{Status: file.Status, Path: file.Path})
	}
	return requirements.ReviewSnapshot{
		CommitSHA: commit, TreeSHA: details.Tree, BaseSHA: details.Base,
		Mode:  checkpoints.Kind(),
		Files: files, TotalFiles: details.TotalFiles, FilesTruncated: details.TotalFiles > len(files),
	}, nil
}

// VerifyWorkspace compares without restoring or overwriting user files.
func (submitter *CheckpointSubmitter) VerifyWorkspace(ctx context.Context, item requirements.Requirement, commit string) error {
	if submitter == nil || submitter.open == nil {
		return fmt.Errorf("%w: 工作区检查器未就绪", requirements.ErrUnavailable)
	}
	checkpoints, err := submitter.open(ctx, item.WorkspacePath)
	if err != nil {
		return err
	}
	if checkpoints == nil {
		return fmt.Errorf("%w: 工作区无法读取审核快照", requirements.ErrUnavailable)
	}
	changes, err := checkpoints.Changes(ctx, commit)
	if err != nil {
		return err
	}
	if changes == nil || changes.Skipped != "" {
		return fmt.Errorf("%w: 工作区无法核对审核快照", requirements.ErrUnavailable)
	}
	if len(changes.Files) == 0 {
		return nil
	}
	var paths []string
	for _, file := range changes.Files {
		if len(paths) == 8 {
			break
		}
		paths = append(paths, file.Path)
	}
	return fmt.Errorf("%w: 工作区与最近验收快照 %s 有 %d 项差异（%s）；请核对差异并通过补充需求验收，或明确恢复版本后重新排期", requirements.ErrConflict, commit, len(changes.Files), strings.Join(paths, "、"))
}

func (submitter *CheckpointSubmitter) SupportsRecoveryCheckpoints() bool {
	return submitter != nil && submitter.open != nil
}

func (submitter *CheckpointSubmitter) InspectRecoveryTree(ctx context.Context, item requirements.Requirement, input string) (string, int, error) {
	if submitter == nil || submitter.open == nil {
		return "", 0, requirements.ErrUnavailable
	}
	checkpoints, err := submitter.open(ctx, item.WorkspacePath)
	if err != nil || checkpoints == nil {
		return "", 0, requirements.ErrUnavailable
	}
	tree, count, err := checkpoints.InspectRecoveryTree(ctx, input)
	if err != nil {
		return "", 0, fmt.Errorf("%w: 无法核对现场树和阶段输入", requirements.ErrConflict)
	}
	return tree, count, nil
}

// A recovery checkpoint is private to the failed session. It must have both
// the accepted parent and the operator's independently inspected tree.
func (submitter *CheckpointSubmitter) FreezeRecoveryBoundary(ctx context.Context, item requirements.Requirement, parent, expectedTree string) (requirements.ReviewSnapshot, error) {
	if submitter == nil || submitter.open == nil {
		return requirements.ReviewSnapshot{}, requirements.ErrUnavailable
	}
	checkpoints, err := submitter.open(ctx, item.WorkspacePath)
	if err != nil || checkpoints == nil {
		return requirements.ReviewSnapshot{}, requirements.ErrUnavailable
	}
	result, err := checkpoints.SnapshotForRecovery(ctx, item.SessionID, "阶段失败核对交接 "+item.ID, parent, expectedTree)
	if err != nil || result == nil || result.Tree != expectedTree || result.Commit == "" {
		return requirements.ReviewSnapshot{}, fmt.Errorf("%w: 无法按核对的现场树 SHA 固定工作区，请重新核对", requirements.ErrConflict)
	}
	return submitter.DescribeReviewSnapshot(ctx, item, result.Commit, parent)
}
