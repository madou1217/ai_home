package requirements

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// A resumed Do may have a newer input than the Plan quoted in its prompt.
// A frozen handoff is not itself an acceptance or ownership receipt.
func writeStageHandoff(b *strings.Builder, run StageRun) {
	if run.InputBoundarySHA == "" {
		return
	}
	fmt.Fprintf(b, "\n## 当前阶段的工作区交接\n本轮固定输入检查点：%s。以本轮输入为准，不沿用旧方案中的快照。\n", run.InputBoundarySHA)
	if run.InputBoundaryParent != "" {
		fmt.Fprintf(b, "同工作区最近验收的提交：%s。请只读核对其变更及对既定步骤的影响。\n", run.InputBoundaryParent)
	}
	b.WriteString("需求管理在授权目录使用独立 Git 检查点，不移动共享 HEAD 或索引。请按输入检查点核对文件内容、模式及额外路径（含未跟踪文件），而非仅看 git status。与 HEAD 不同本身不要求清理或另建工作树。\n")
	b.WriteString("检查点不代表全部内容已验收或可覆盖。保留他人改动，核清与验收版本的差异和归属；遇到不明差异、并发写入或权限不明时停下并报告。不得切换分支、重置、清理或改写共享索引。Plan 只读，只有 Do 可按授权范围实施。\n")
}

// BuildWorkPrompt includes the current revision, preserved evidence and applicable
// user guidance. Step identities remain stable across resumed provider turns.
func BuildWorkPrompt(item Requirement) string {
	var b strings.Builder
	fmt.Fprintf(&b, "你是 AI Home 需求管理派发的执行代理，负责完成真实项目工作。\n需求 ID：%s；执行修订：%d。\n\n## 需求\n%s\n\n%s\n\n", item.ID, item.ExecutionRevision, item.Title, item.Description)
	fmt.Fprintf(&b, "## 工作区\n主目录：%s\n名称：%s\n只在授权工作区执行；先读取适用 AGENTS.md。保留其他人的未提交改动。\n\n", item.WorkspacePath, item.WorkspaceLabel)
	b.WriteString("## 本次执行的固定步骤（stepIndex 从 0 开始，不要重新编号）\n")
	for index, step := range item.Steps {
		fmt.Fprintf(&b, "- stepIndex=%d [%s] ", index, step.Status)
		if item.Workflow != nil {
			fmt.Fprintf(&b, "步骤 %s：", step.ID)
		}
		b.WriteString(step.Text)
		b.WriteByte('\n')
		if step.InputSummary != "" {
			fmt.Fprintf(&b, "  输入：%s\n", step.InputSummary)
		}
		if step.OutputSummary != "" {
			label := "已有产出"
			if item.Workflow != nil && step.Status != "done" {
				label = "历史进展（尚未完成，不能代替本轮完成产出）"
			}
			fmt.Fprintf(&b, "  %s：%s\n", label, step.OutputSummary)
		}
		if step.BlockedReason != "" {
			fmt.Fprintf(&b, "  阻塞：%s\n", step.BlockedReason)
		}
	}
	writeRevisionGuidance(&b, item)
	b.WriteString("done 步骤是已有成果，请先核对并保留；纠偏已将需要重做的步骤重置为 pending。不要无理由重写已确认的前半部分。\n")
	b.WriteString("\n## 实时进度协议\n在开始每个步骤、获得可验证产出、遇到阻塞时，发送一条独立的 assistant 消息，以 AIH_STEP 开头，后面是单行 JSON。例如：\n")
	b.WriteString("AIH_STEP {\"stepIndex\":0,\"stepStatus\":\"running\",\"currentAction\":\"正在核对服务入口\",\"nextAction\":\"实现持久化\",\"inputSummary\":\"实际读取的文件/约束\"}\n")
	b.WriteString("AIH_STEP {\"stepIndex\":0,\"stepStatus\":\"done\",\"currentAction\":\"入口已核对\",\"outputSummary\":\"实际修改/产物路径、执行过的验证命令、结果及关键发现\"}\n")
	b.WriteString("状态仅使用 pending/running/done/blocked。每条 blocked 报告必须在 blockedReason 字段简述具体原因和继续所需条件，勿包含凭据、链接或原始日志。outputSummary 必须说明真实产物或验证结果；没有完成不得报告 done。完成时优先写证据相对路径、验证结果和关键发现，尽量控制在 500 字内，不粘贴原始日志或敏感参数。不要把此标记只写入工具命令或代码文件，必须实际发送进度消息。\n")
	b.WriteString("\n## 执行与验收\n- 直接完成本需求范围内的真实改动和验证，不把建议、假数据或伪造日志当完成。\n- 工具输出与步骤报告应包含必要证据，严禁回显密钥、token或私密认证配置。\n- 发现后续方向不对时，报告受影响步骤、保留哪些已有成果以及建议，不悄悄扩大范围。\n- 有缺失权限、依赖或必须由用户决定的事项时，明确 blocked 原因；不可跳过门禁或切换指定账号。\n- 本工作流是执行→独立 Review→提交。执行阶段保留真实文件改动，不自行 git commit/push；由 Review 后的需求提交操作创建审计快照。\n- 所有步骤完成后，给出改动摘要、实际验证、遗留风险，等待独立 Review；不要自行改需求状态或伪造提交凭证。\n")
	if item.Mode == ModeLoop {
		fmt.Fprintf(&b, "\n循环模式第 %d 轮。完成全部步骤且验证通过后，最后单独输出 [[REQUIREMENT_DONE]]；仅在首个未完成步骤为 pending 或 running 且可在现有授权内安全推进时，先列出下一步，最后单独输出 [[REQUIREMENT_CONTINUE]]；首个未完成步骤受阻、授权已用尽或需人工处理时，逐步报告 blocked，说明需补齐的条件，不输出这两个标记。\n", item.LoopCount+1)
	} else if item.Mode == ModeGoal {
		b.WriteString("\n目标模式：持续推进已定义的验收标准，达到标准后交付 Review。\n")
	} else {
		b.WriteString("\n计划模式：按固定步骤顺序推进，每步报告真实状态。\n")
	}
	return b.String()
}

// Intervention rows are appended in user-confirmed order. Older persisted rows
// without revision metadata remain applicable; a future row is never delivered.
func (g Intervention) appliesToRevision(revision int) bool {
	return g.FromRevision <= revision && g.ToRevision <= revision
}

func writeRevisionGuidance(b *strings.Builder, item Requirement) {
	type entry struct {
		revision     int
		createdAt    int64
		source, text string
	}
	var entries []entry
	for _, g := range item.Interventions {
		if g.appliesToRevision(item.ExecutionRevision) {
			source := fmt.Sprintf("id=%s fromRevision=%d toRevision=%d targetStepIndex=%d type=%s status=%s", g.ID, g.FromRevision, g.ToRevision, g.TargetStepIndex, g.Type, g.Status)
			entries = append(entries, entry{g.ToRevision, g.CreatedAt, source, g.Message})
		}
	}
	for _, r := range item.StageRuns {
		if r.Revision <= item.ExecutionRevision && strings.TrimSpace(r.Instruction) != "" {
			source := fmt.Sprintf("type=resume stage=%s runId=%s attempt=%d revision=%d", r.Stage, r.ID, r.Attempt, r.Revision)
			entries = append(entries, entry{r.Revision, r.CreatedAt, source, strings.TrimSpace(r.Instruction)})
		}
	}
	if len(entries) == 0 {
		return
	}
	// Revision order captures causality across replan even if wall time ties
	// or moves backward. Within a revision a correction creates that revision
	// before any resume. Stable ordering preserves append order on equal times.
	slices.SortStableFunc(entries, func(a, b entry) int {
		if n := cmp.Compare(a.revision, b.revision); n != 0 {
			return n
		}
		return cmp.Compare(a.createdAt, b.createdAt)
	})
	b.WriteString("\n## 本修订的用户补充与纠偏\n以下指导与需求及既定验收标准一并执行，按修订和创建时间从早到晚列出。同一事项在其适用范围内采用最新指导。\n跨阶段的需求和验收约束持续有效。附有 stage、runId 和 attempt 的恢复补充保留原阶段语境，临时操作及输出格式仅适用于用户指定的阶段。当前阶段继续遵循本阶段契约。\n纠偏记录的 pending 表示等待执行轮次接收，applied 表示已有执行轮次接收。两种状态的指导都适用于本修订。恢复补充的来源只说明用户在哪次运行提交了指导，实际执行情况请核对该轮证据。\n")
	for _, e := range entries {
		fmt.Fprintf(b, "- %s createdAt=%d\n  %s\n", e.source, e.createdAt, e.text)
	}
}
