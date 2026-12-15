package requirements

import (
	"fmt"
	"slices"
	"strings"
)

// Editors can send the whole form. Describe the normalized changes in a
// single event, without copying user text or account details to the timeline.
func editEventSummary(before, after *Requirement) (string, string) {
	kind := "updated"
	var notes []string
	if before.Status != after.Status {
		switch after.Status {
		case StatusCompleted:
			kind, notes = "completed", []string{"执行完成，等待进入 Review"}
		case StatusReview:
			kind, notes = "review.started", []string{"已进入 Review"}
		case StatusReady:
			kind, notes = "scheduled", []string{"已进入待排期"}
		case StatusIdea:
			notes = append(notes, "已返回想法")
		case StatusArchived:
			notes = append(notes, "已归档")
		case StatusBlocked:
			notes = append(notes, "已阻塞")
		}
	}
	var fields []string
	add := func(changed bool, label string) {
		if changed {
			fields = append(fields, label)
		}
	}
	add(before.Title != after.Title, "标题")
	add(before.Description != after.Description, "需求说明")
	add(before.Priority != after.Priority, "优先级")
	add(before.Position != after.Position, "排序")
	add(before.Mode != after.Mode, "执行模式")
	add(before.Parallel != after.Parallel, "并行设置")
	add(before.WorkspacePath != after.WorkspacePath || before.WorkspaceKind != after.WorkspaceKind || before.WorkspaceLabel != after.WorkspaceLabel, "工作区")
	if !slices.Equal(before.Steps, after.Steps) {
		fields = append(fields, fmt.Sprintf("验收步骤（共 %d 项）", len(after.Steps)))
	}
	if !slices.Equal(before.DependsOn, after.DependsOn) {
		fields = append(fields, fmt.Sprintf("前置依赖（共 %d 项）", len(after.DependsOn)))
	}
	if len(fields) > 0 {
		notes = append(notes, strings.Join(fields, "、")+"已更新")
	}
	if change := workflowEditSummary(before.Workflow, after.Workflow); change != "" {
		notes = append(notes, change)
	}
	if before.RequirePublishedDeps != after.RequirePublishedDeps {
		if after.RequirePublishedDeps {
			notes = append(notes, "已启用前置源码分支要求")
		} else {
			notes = append(notes, "已关闭前置源码分支要求")
		}
	}
	if len(notes) == 0 {
		return kind, "已保存需求"
	}
	return kind, strings.Join(notes, "；")
}

func workflowEditSummary(before, after *WorkflowConfig) string {
	switch {
	case before == after:
		return ""
	case before == nil:
		return "已启用阶段工作流"
	case after == nil:
		return "已关闭阶段工作流"
	}
	var stages []string
	if before.Plan != after.Plan {
		stages = append(stages, "Plan")
	}
	if before.Do != after.Do {
		stages = append(stages, "Do")
	}
	if before.Review != after.Review {
		stages = append(stages, "Review")
	}
	if len(stages) == 0 {
		return ""
	}
	return strings.Join(stages, "/") + " 阶段配置已更新"
}
