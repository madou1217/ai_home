package requirements

import "strings"

// StageFailureSummary is presentation only. Never infer a terminal state,
// permission to retry, or the outcome of a tool from a diagnostic code.
func StageFailureSummary(code string) string {
	switch code {
	case "stage_deadline_exceeded":
		return "管理端记录了超时，不能据此判断原生轮次已停止，请核对原会话，勿重试"
	case "stage_projection_busy":
		return "管理端写入时间线时数据库忙，原生轮次可能仍在运行，请核对原会话，勿重试"
	case "stage_projection_timeout":
		return "管理端写入时间线超时，原生轮次可能仍在运行，请核对原会话，勿重试"
	case "codex_app_server_notification_overflow":
		return "原生通知队列已满，记录可能不完整，请核对原会话，勿重试"
	case "codex_tool_order_capacity":
		return "工具事件队列已满，工具结果待核对，勿重试"
	case "codex_turn_failed":
		return "原生轮次报告失败，请核对工具回执和实际影响"
	default:
		return "管理端收到失败记录，原生执行结果待核对"
	}
}

// Older versions stored a formatted diagnostic map. Only replace its public
// presentation. The persisted receipt and recovery evidence remain unchanged.
func legacyFailureText(text string) string {
	if !strings.HasPrefix(text, "map[") {
		return text
	}
	if text == "map[code:chat_turn_failed message:context deadline exceeded]" {
		return StageFailureSummary("stage_deadline_exceeded")
	}
	rest, _ := strings.CutPrefix(text, "map[code:")
	code, _, _ := strings.Cut(rest, " ")
	return StageFailureSummary(code)
}

func (run StageRun) displayFailure() StageRun {
	if run.Status == "failed" {
		run.BlockedReason = legacyFailureText(run.BlockedReason)
	}
	return run
}

func (item *Requirement) displayStageFailure(active *StageRun) {
	if active != nil && active.Status == "failed" && active.Revision == item.ExecutionRevision &&
		(item.Status == StatusBlocked || item.Status == StatusArchived) {
		item.CurrentAction = legacyFailureText(item.CurrentAction)
		item.ProgressNote = legacyFailureText(item.ProgressNote)
	}
}

// StageControlDisplay also covers synchronous retries returning a historical
// run while the card has already advanced. Only project the active card's reason.
func StageControlDisplay(item Requirement, run StageRun) (Requirement, StageRun) {
	item.displayStageFailure(item.activeRun())
	return item, run.displayFailure()
}

func (e *Event) displayFailure() {
	if e.Kind != "stage.failed" || e.Actor != "runtime" || e.StageRunID == "" {
		return
	}
	stage, note, ok := strings.Cut(e.Message, " · ")
	if ok && (stage == "do" || stage == "plan" || stage == "review") {
		e.Message = stage + " · " + legacyFailureText(note)
	}
}
