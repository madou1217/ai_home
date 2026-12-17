package requirementruntime

import (
	"context"
	"fmt"
	"strings"

	"github.com/madou1217/ai_home/application/requirements"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
)

// CheckpointSubmitter 把 Review 通过后的工作区写入 AIH 的隔离 Git 检查点。
// 它不会移动当前分支，也不会绕过用户的 Git 工作区；返回的 SHA 可用于
// 审计、Review 差异与恢复。
type CheckpointSubmitter struct {
	verifiedPublication func(repository, receiptOID string)
	open                chatruntime.WorkspaceCheckpointsOpener
	aiHomeDir           string
}

// NewCheckpointSubmitter 创建本机/SSH 工作区提交适配器。
func NewCheckpointSubmitter(aiHomeDir, hostHomeDir string) *CheckpointSubmitter {
	return &CheckpointSubmitter{
		open:      chatruntime.DefaultWorkspaceCheckpointsOpener(aiHomeDir, hostHomeDir, nil),
		aiHomeDir: strings.TrimSpace(aiHomeDir),
	}
}

// Submit 创建以需求为标签的隔离检查点。
func (submitter *CheckpointSubmitter) Submit(ctx context.Context, requirement requirements.Requirement, message string) (requirements.Submission, error) {
	return submitter.submitCheckpoint(ctx, requirement, message, nil)
}

func (submitter *CheckpointSubmitter) submitCheckpoint(ctx context.Context, requirement requirements.Requirement, message string, reviewBase *string) (requirements.Submission, error) {
	if submitter == nil || submitter.open == nil {
		return requirements.Submission{}, fmt.Errorf("requirement_submitter_unavailable")
	}
	workspacePath := strings.TrimSpace(requirement.WorkspacePath)
	if workspacePath == "" {
		return requirements.Submission{}, fmt.Errorf("requirement_workspace_required")
	}
	checkpoints, err := submitter.open(ctx, workspacePath)
	if err != nil {
		return requirements.Submission{}, fmt.Errorf("open_workspace_checkpoints: %w", err)
	}
	if checkpoints == nil {
		return requirements.Submission{}, fmt.Errorf("workspace_checkpoints_unavailable")
	}
	sessionID := strings.TrimSpace(requirement.SessionID)
	if sessionID == "" {
		sessionID = requirement.ID
	}
	label := strings.TrimSpace(message)
	if label == "" {
		label = requirement.Title
	}
	var result *chatruntime.CheckpointSnapshotResult
	if reviewBase == nil {
		result, err = checkpoints.Snapshot(ctx, sessionID, "aih requirement: "+label)
	} else {
		result, err = checkpoints.SnapshotForReview(ctx, sessionID, "aih requirement: "+label, *reviewBase)
	}
	if err != nil {
		return requirements.Submission{}, err
	}
	if result == nil || strings.TrimSpace(result.Skipped) != "" {
		reason := "workspace_not_git"
		if result != nil && result.Skipped != "" {
			reason = result.Skipped
		}
		return requirements.Submission{}, fmt.Errorf("requirement_submit_skipped: %s", reason)
	}
	if strings.TrimSpace(result.Commit) == "" {
		return requirements.Submission{}, fmt.Errorf("requirement_submit_commit_missing")
	}
	return requirements.Submission{
		Commit:  result.Commit,
		Mode:    checkpoints.Kind(),
		Message: label,
	}, nil
}

// ObservePublicationReads creates a separate inspector for a maintenance command.
// Report the repository only after the real Git transaction has been verified.
func (submitter CheckpointSubmitter) ObservePublicationReads(verified func(repository, receiptOID string)) *CheckpointSubmitter {
	submitter.verifiedPublication = verified
	return &submitter
}
