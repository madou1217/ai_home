package requirements

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// buildExecutionPrompt reads each reviewed snapshot while the dispatch or resume
// claim holds submitMu, so the prompt and the scheduling decision see the same state.
func (service *Service) buildExecutionPrompt(ctx context.Context, item Requirement) (string, error) {
	if len(item.DependsOn) == 0 {
		return BuildWorkPrompt(item), nil
	}
	var prompt strings.Builder
	prompt.WriteString("## 已验收前置需求\n以下是上游需求已审核的交付资料。本轮的工作范围、纠偏和步骤见后文。\n")
	for _, id := range item.DependsOn {
		dependency, err := service.store.GetRequirement(ctx, id)
		if errors.Is(err, ErrNotFound) {
			return "", fmt.Errorf("%w: 前置需求 %s 不存在", ErrConflict, id)
		}
		if err != nil {
			return "", err
		}
		submitted := dependency.Status == StatusDone || dependency.Status == StatusArchived
		if !submitted || dependency.ReviewedAt == 0 || dependency.ReviewedRevision != dependency.ExecutionRevision ||
			dependency.CommitSHA == "" || dependency.CommitSHA != dependency.ReviewedCommitSHA || strings.TrimSpace(dependency.ReviewSummary) == "" {
			return "", fmt.Errorf("%w: 前置需求 %s 尚无当前修订的已验收提交", ErrConflict, id)
		}
		prompt.WriteString(dependencyHandoff(dependency))
	}
	prompt.WriteByte('\n')
	prompt.WriteString(BuildWorkPrompt(item))
	return prompt.String(), nil
}

// Keep the checkpoint and a portion of each step's evidence when long review
// notes would otherwise consume the whole handoff.
func dependencyHandoff(dependency Requirement) string {
	const limit = 6000
	header := fmt.Sprintf("\n前置需求 ID：%s\n已验收提交：%s\n%s标题：%s\n工作区：%s\n",
		dependency.ID, dependency.ReviewedCommitSHA, sourceHandoff(dependency), dependency.Title, dependency.WorkspacePath)
	lines := []string{"审核结论：" + dependency.ReviewSummary}
	for index, step := range dependency.Steps {
		lines = append(lines, fmt.Sprintf("步骤 %d 产出：%s", index+1, step.OutputSummary))
	}
	block := header + strings.Join(lines, "\n") + "\n"
	if utf8.RuneCountInString(block) <= limit {
		return block
	}
	notice := fmt.Sprintf("资料已节选。完整产物请在上述工作区查看 git show %s。\n", dependency.ReviewedCommitSHA)
	remaining := limit - utf8.RuneCountInString(notice)
	header = truncateRunes(header, max(0, remaining-2))
	var excerpt strings.Builder
	excerpt.WriteString(header)
	remaining -= utf8.RuneCountInString(header)
	for index, line := range lines {
		share := remaining / (len(lines) - index)
		if share < 2 {
			break
		}
		part := truncateRunes(line, share-2)
		excerpt.WriteString(part)
		excerpt.WriteByte('\n')
		remaining -= utf8.RuneCountInString(part) + 1
	}
	excerpt.WriteString(notice)
	return excerpt.String()
}
