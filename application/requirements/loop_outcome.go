package requirements

import (
	"fmt"
	"strings"
)

// Auto-continuation starts at the first unfinished step. A marker cannot
// authorize skipping a blocked prerequisite or renewing an exhausted grant.
func loopNextStep(steps []Step) (first int, runnable, blocked bool) {
	first = -1
	for i, step := range steps {
		if step.Status == "done" {
			continue
		}
		if first < 0 {
			first = i
			runnable = step.Status == "pending" || step.Status == "running"
		}
		blocked = blocked || step.Status == "blocked"
	}
	return first, runnable, blocked
}

// loopOutcome classifies the bound turn only. The caller checks the receipts
// before classification and rechecks execution capacity before any dispatch.
func loopOutcome(item Requirement, final string, hadWork, repeated, recovery bool) (pending int, kind, note string) {
	pending, runnable, blocked := loopNextStep(item.Steps)
	done, cont := 0, 0
	for _, line := range strings.Split(final, "\n") {
		switch strings.TrimSpace(line) {
		case LoopDoneMarker:
			done++
		case LoopContinueMarker:
			cont++
		}
	}

	kind, note = "loop.waiting", "没有唯一的循环决策标记，请核对本轮产物后继续"
	switch {
	case !hadWork:
		note = "本轮没有可确认的已结束工具活动，请人工核对"
	case repeated:
		note = "本轮重复了已有回复，自动续跑已停止"
	case done == 1 && cont == 0 && executionEvidence(item) == nil:
		kind, note = "loop.completed", "循环执行完成，等待独立 Review"
	case item.LoopCount+1 >= LoopSafetyLimit:
		note = fmt.Sprintf("已达到 %d 轮上限，请人工确认", LoopSafetyLimit)
	case cont == 1 && done == 0 && pending >= 0 && !runnable:
		note = fmt.Sprintf("收到继续标记，但步骤 %d 暂不可执行，已暂停。请核对原因后手动继续", pending+1)
	case cont == 1 && done == 0 && pending >= 0 && recovery:
		note = "已核对原生继续标记，等待手动继续原会话"
	case cont == 1 && done == 0 && pending >= 0:
		kind, note = "loop.continue", fmt.Sprintf("继续第 %d 轮，从步骤 %d 接着执行", item.LoopCount+2, pending+1)
	case done == 1 && cont == 0:
		note = "收到结束标记，但步骤产出尚未齐全，请人工确认"
	case cont == 1 && done == 0:
		note = "收到继续标记，但没有待执行步骤，请确认新的目标"
	case done == 0 && cont == 0 && blocked:
		// A blocked worker is explicitly instructed to omit both markers.
		// Never infer a decision (or a cause) from the assistant's prose.
		note = "仍有步骤受阻，已暂停。请核对阻塞原因，处理后再继续"
	}
	return pending, kind, note
}
