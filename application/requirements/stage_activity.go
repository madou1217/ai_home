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
