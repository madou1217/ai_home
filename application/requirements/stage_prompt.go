package requirements

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

func (s *Service) stagePrompt(ctx context.Context, item Requirement, run StageRun) (string, error) {
	// A first resume constructs its prompt before the new run is saved. Recovery
	// may already have it. Build a local view without mutating either history.
	if run.Instruction != "" && !slices.ContainsFunc(item.StageRuns, func(stored StageRun) bool { return stored.ID == run.ID }) {
		item.StageRuns = append(slices.Clone(item.StageRuns), run)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "需求 %s，修订 %d，阶段 %s。\n", item.ID, item.ExecutionRevision, run.Stage)
	b.WriteString("本阶段的原生执行账号、模型、推理强度和档位由本次派发配置指定，实际执行身份以本轮原生回执为准。不得从需求正文、历史纠偏、前置资料或方案中的账号文字推断或切换执行身份。\n")
	b.WriteString("执行账号不代表业务授权；保留全部业务账号、目标、权限和验收约束。发现身份冲突且无法确认时停止并报告。\n")
	// Do gets the full description, indexed steps and guidance from the same
	// execution prompt as an ordinary dispatch. Do not prepend a second copy.
	if run.Stage != "do" {
		fmt.Fprintf(&b, "%s\n%s\n", item.Title, item.Description)
		for _, step := range item.Steps {
			fmt.Fprintf(&b, "步骤 %s：%s\n", step.ID, step.Text)
		}
		writeRevisionGuidance(&b, item)
		b.WriteString("阶段报告只用脱敏结论；认证问题只写 HTTP 状态、公开错误码和核对结果，不复制请求头、挑战头、认证方案与值、登录链接或凭据。\n")
	}
	if run.Stage == "plan" || run.Stage == "do" {
		if m := item.StageWorktree(); m != nil {
			fmt.Fprintf(&b, "本修订已显式隔离工作树：仅在 %s 规划或实施，取代旧目录指示。原目录和其他会话不是实施现场。固定验收基线来自 %s，不代表其他分支已合入。\n", m.TargetPath, m.BaseRequirementID)
		}
		writeStageHandoff(&b, run)
	}
	switch run.Stage {
	case "plan":
		for _, id := range item.DependsOn {
			p, e := s.store.GetRequirement(ctx, id)
			if e != nil {
				return "", e
			}
			b.WriteString(dependencyHandoff(p))
		}
		b.WriteString("只读规划。为既定步骤制定具体实施顺序、验证方法和风险。最终只输出 JSON 对象 {\"summary\":\"具体执行方案及验证\"}。")
	case "do":
		text, e := s.buildExecutionPrompt(ctx, item)
		if e != nil {
			return "", e
		}
		b.WriteString(text)
		// A first Do has a direct Plan parent, including a refreshed Plan.
		// Resumed and looped Do runs retain the latest completed Plan in
		// their revision; their direct parent is another Do.
		parent := slices.IndexFunc(item.StageRuns, func(r StageRun) bool { return r.ID == run.ParentRunID })
		if parent >= 0 && item.StageRuns[parent].Stage == "plan" {
			r := item.StageRuns[parent]
			if r.Status != "completed" || r.Revision != run.Revision {
				return "", fmt.Errorf("%w: 本次执行的父规划尚未完成或修订已变化", ErrConflict)
			}
			b.WriteString("\n已接受的执行方案：\n" + r.OutputSummary)
			break
		}
		for i := len(item.StageRuns) - 1; i >= 0; i-- {
			r := item.StageRuns[i]
			if r.Stage == "plan" && r.Status == "completed" && r.Revision == run.Revision {
				b.WriteString("\n已接受的执行方案：\n" + r.OutputSummary)
				break
			}
		}
	case "review":
		if item.RequirePublishedDeps {
			for _, id := range item.DependsOn {
				dependency, err := s.store.GetRequirement(ctx, id)
				if err != nil {
					return "", err
				}
				b.WriteString(sourceHandoff(dependency))
			}
		}
		c := item.ReviewSnapshot
		fmt.Fprintf(&b, "独立只读审核。候选 %s，比较基线 %s。用 git show / git diff 检查固定提交和验证证据，以实际代码变更判定是否满足每项验收。最终只输出 JSON 对象 {\"candidateSha\":\"%s\",\"verdict\":\"approve 或 changes_requested\",\"summary\":\"逐项证据、问题和风险\"}。\n", c.CommitSHA, c.BaseSHA, c.CommitSHA)
		for _, st := range item.Steps {
			fmt.Fprintf(&b, "实施证据 %s：%s\n", st.ID, st.OutputSummary)
		}
	}
	return b.String(), nil
}
