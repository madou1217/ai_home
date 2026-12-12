package requirements

import (
	"fmt"
	"reflect"
	"strings"
)

// Cursor, polling time and serialization's nil/empty distinction are not new
// user-visible facts. They may still need to be persisted independently.
func stageContentChanged(before, after StageRun) bool {
	before.Cursor, after.Cursor = 0, 0
	before.UpdatedAt, after.UpdatedAt = 0, 0
	before.LastActivityAt, after.LastActivityAt = 0, 0
	if len(before.Subagents) == 0 {
		before.Subagents = nil
	}
	if len(after.Subagents) == 0 {
		after.Subagents = nil
	}
	return !reflect.DeepEqual(before, after)
}

func syncStageProjection(item *Requirement, run *StageRun) {
	item.ActiveStageRunID, item.ActiveStage, item.ActiveStageStatus = run.ID, run.Stage, run.Status
	item.ReviewVerdict = ""
	if run.Revision != item.ExecutionRevision {
		// Replanning retains the old run for the next boundary, not its verdict.
		item.ActiveStage, item.ActiveStageStatus = "", ""
		if item.Status == StatusReady {
			item.CurrentAction, item.NextAction = "等待重新规划", "基于已保存的纠偏指导启动 Plan"
		}
		return
	}
	switch item.Status {
	case StatusReady:
		if run.Stage == "plan" && run.Status == "completed" {
			item.CurrentAction, item.NextAction = "规划已完成", "待调度执行 Do"
		}
	case StatusReview:
		item.CurrentAction, item.NextAction = "等待独立 Review", "核对当前候选的审查结果"
		candidate := item.ReviewSnapshot
		if run.Stage != "review" || run.Status != "completed" {
			return
		}
		if candidate == nil || candidate.Revision != run.Revision || candidate.CommitSHA == "" || run.CandidateSHA != candidate.CommitSHA {
			item.ActiveStage, item.ActiveStageStatus = "", ""
			item.ProgressNote = "候选已变化，等待重新审查"
			return
		}
		switch run.Verdict {
		case "approve":
			item.ReviewVerdict = run.Verdict
			item.CurrentAction, item.NextAction = "独立 Review 已通过，等待人工验收", "核对固定候选、验证结果和风险后保存验收快照"
			if item.ReviewedAt > 0 && item.ReviewedRevision == run.Revision && item.ReviewedCommitSHA == run.CandidateSHA {
				item.CurrentAction, item.NextAction = "人工验收已记录", "保存已批准的验收快照"
			}
		case "changes_requested":
			item.ReviewVerdict = run.Verdict
			item.CurrentAction, item.NextAction = "独立 Review 要求修改", "根据审查结果纠偏并重新规划"
		}
	case StatusQueued, StatusRunning, StatusWaiting:
		if run.Stage == "plan" || run.Stage == "review" || run.Status == "queued" {
			item.CurrentAction, item.NextAction = run.CurrentAction, run.NextAction
		}
	case StatusBlocked:
		if run.BlockedReason != "" {
			item.CurrentAction, item.NextAction = run.BlockedReason, "查看阶段记录并处理阻塞"
		}
	}
}

func stageObservationActivity(before, after StageRun, includeAction bool) (string, string) {
	kind := after.Status
	var notes []string
	if before.Status != after.Status {
		notes = append(notes, fmt.Sprintf("阶段状态 %s → %s", before.Status, after.Status))
	}
	if !reflect.DeepEqual(before.Resolved, after.Resolved) && after.Resolved != nil {
		notes = append(notes, "已解析本轮执行配置")
		kind = "resolved"
	}
	if !reflect.DeepEqual(before.Observed, after.Observed) && after.Observed != nil {
		notes = append(notes, stageObservedIdentityNote(after.Observed))
		kind = "observed"
	}
	if before.NativeThreadID != after.NativeThreadID && after.NativeThreadID != "" {
		notes = append(notes, "已关联原生线程")
	}
	if !reflect.DeepEqual(before.Subagents, after.Subagents) && (len(before.Subagents) > 0 || len(after.Subagents) > 0) {
		notes = append(notes, fmt.Sprintf("原生子代理记录已更新，共 %d 个", len(after.Subagents)))
	}
	if before.BoundarySHA != after.BoundarySHA && after.BoundarySHA != "" {
		notes = append(notes, "执行边界已固定："+after.BoundarySHA)
	}
	if includeAction && (before.CurrentAction != after.CurrentAction || before.NextAction != after.NextAction) {
		if after.CurrentAction != "" {
			notes = append(notes, after.CurrentAction)
		}
		if after.NextAction != "" && after.NextAction != before.NextAction {
			notes = append(notes, "下一步："+after.NextAction)
		}
	}
	return kind, strings.Join(notes, "；")
}

func stageObservedIdentityNote(identity *StageIdentity) string {
	var details []string
	for _, value := range []string{identity.Provider, identity.Model, identity.ReasoningEffort, identity.ServiceTier, identity.Sandbox, identity.ApprovalPolicy} {
		if value != "" {
			details = append(details, value)
		}
	}
	if identity.NetworkAccess != nil {
		details = append(details, fmt.Sprintf("network=%t", *identity.NetworkAccess))
	}
	note := "已核对本轮原生执行证据"
	if len(details) > 0 {
		note += "：" + strings.Join(details, " / ")
	}
	return note
}
