package requirements

import (
	"fmt"
	"strings"
)

// BuildWorkPrompt includes the current revision, preserved evidence and pending
// corrections. Step identities remain stable across resumed provider turns.
func BuildWorkPrompt(item Requirement) string {
	var b strings.Builder
	fmt.Fprintf(&b, "你是 AI Home 需求管理派发的执行代理，负责完成真实项目工作。\n需求 ID：%s；执行修订：%d。\n\n## 需求\n%s\n\n%s\n\n", item.ID, item.ExecutionRevision, item.Title, item.Description)
	fmt.Fprintf(&b, "## 工作区\n主目录：%s\n名称：%s\n只在授权工作区执行；先读取适用 AGENTS.md。保留其他人的未提交改动。\n\n", item.WorkspacePath, item.WorkspaceLabel)
	b.WriteString("## 本次执行的固定步骤（stepIndex 从 0 开始，不要重新编号）\n")
	for index, step := range item.Steps {
		fmt.Fprintf(&b, "- stepIndex=%d [%s] %s\n", index, step.Status, step.Text)
		if step.InputSummary != "" {
			fmt.Fprintf(&b, "  输入：%s\n", step.InputSummary)
		}
		if step.OutputSummary != "" {
			fmt.Fprintf(&b, "  已有产出：%s\n", step.OutputSummary)
		}
		if step.BlockedReason != "" {
			fmt.Fprintf(&b, "  阻塞：%s\n", step.BlockedReason)
		}
	}
	b.WriteString("\n## 用户补充与纠偏（按顺序执行，最新指令优先）\n")
	for _, guidance := range item.Interventions {
		fmt.Fprintf(&b, "- 修订 %d / %s / %s / 目标 stepIndex=%d：%s\n", guidance.ToRevision, guidance.Type, guidance.Status, guidance.TargetStepIndex, guidance.Message)
	}
	b.WriteString("done 步骤是已有成果，请先核对并保留；纠偏已将需要重做的步骤重置为 pending。不要无理由重写已确认的前半部分。\n")
	b.WriteString("\n## 实时进度协议\n在开始每个步骤、获得可验证产出、遇到阻塞时，发送一条独立的 assistant 消息，以 AIH_STEP 开头，后面是单行 JSON。例如：\n")
	b.WriteString("AIH_STEP {\"stepIndex\":0,\"stepStatus\":\"running\",\"currentAction\":\"正在核对服务入口\",\"nextAction\":\"实现持久化\",\"inputSummary\":\"实际读取的文件/约束\"}\n")
	b.WriteString("AIH_STEP {\"stepIndex\":0,\"stepStatus\":\"done\",\"currentAction\":\"入口已核对\",\"outputSummary\":\"实际修改/产物路径、执行过的验证命令、结果及关键发现\"}\n")
	b.WriteString("状态仅使用 pending/running/done/blocked。outputSummary 必须说明真实产物或验证结果；没有完成不得报告 done。不要把此标记只写入工具命令或代码文件，必须实际发送进度消息。\n")
	b.WriteString("\n## 执行与验收\n- 直接完成本需求范围内的真实改动和验证，不把建议、假数据或伪造日志当完成。\n- 工具输出与步骤报告应包含必要证据，严禁回显密钥、token或私密认证配置。\n- 发现后续方向不对时，报告受影响步骤、保留哪些已有成果以及建议，不悄悄扩大范围。\n- 有缺失权限、依赖或必须由用户决定的事项时，明确 blocked 原因；不可跳过门禁或切换指定账号。\n- 本工作流是执行→独立 Review→提交。执行阶段保留真实文件改动，不自行 git commit/push；由 Review 后的需求提交操作创建审计快照。\n- 所有步骤完成后，给出改动摘要、实际验证、遗留风险，等待独立 Review；不要自行改需求状态或伪造提交凭证。\n")
	if item.Mode == ModeLoop {
		fmt.Fprintf(&b, "\n循环模式第 %d 轮。完成全部步骤且验证通过后，最后单独输出 [[REQUIREMENT_DONE]]；尚有可继续工作则输出 [[REQUIREMENT_CONTINUE]] 并列出下一步。\n", item.LoopCount+1)
	} else if item.Mode == ModeGoal {
		b.WriteString("\n目标模式：持续推进已定义的验收标准，达到标准后交付 Review。\n")
	} else {
		b.WriteString("\n计划模式：按固定步骤顺序推进，每步报告真实状态。\n")
	}
	return b.String()
}
