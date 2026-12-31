package main

import (
	"fmt"
	"sort"

	"github.com/madou1217/ai_home/internal/runtime/managementops"
	"github.com/madou1217/ai_home/internal/runtime/nativeagentrun"
)

func renderUsageScanHUD(runtime commandRuntime, result managementops.UsageScanResult, dryRun bool) bool {
	mode := "write"
	if dryRun {
		mode = "dry-run"
	}
	h, ok := newCLIHUD(runtime, "用量扫描", mode+" · "+result.Status)
	if !ok {
		return false
	}
	h.Section("汇总", result.Status)
	h.KVGrid([]cliKV{{"文件", fmt.Sprint(result.Files)}, {"记录", fmt.Sprint(result.Records)}, {"提示词", fmt.Sprint(result.Prompts)}, {"跳过", fmt.Sprint(result.Skipped)}, {"延后文件", fmt.Sprint(result.FilesDeferred)}, {"待重建", fmt.Sprint(result.ReindexRequired)}})
	names := make([]string, 0, len(result.Providers))
	for name := range result.Providers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		item := result.Providers[name]
		h.Section(name, item.Status)
		h.KVGrid([]cliKV{{"文件", fmt.Sprint(item.Files)}, {"记录", fmt.Sprint(item.Records)}, {"提示词", fmt.Sprint(item.Prompts)}, {"跳过", fmt.Sprint(item.Skipped)}, {"延后文件", fmt.Sprint(item.FilesDeferred)}, {"待重建", fmt.Sprint(item.ReindexRequired)}, {"错误", fmt.Sprint(item.Errors)}})
		if item.Reason != "" {
			h.ReportText(item.Reason)
		}
	}
	if len(result.Warnings) > 0 {
		h.Section("扫描提示", fmt.Sprint(len(result.Warnings)))
		for _, warning := range result.Warnings {
			h.ReportText(fmt.Sprintf("%s · %s · %s (%d)", warning.Provider, warning.Code, warning.Detail, warning.Count))
		}
	}
	if result.ReindexRequired > 0 {
		h.ReportText("需要显式维护：aih usage scan --reindex-codex-forks")
	}
	h.WriteTo(runtime.stdout)
	return true
}

func renderHistoryPrunePreviewHUD(runtime commandRuntime, report nativeagentrun.HistoryPrunePreview) bool {
	h, ok := newCLIHUD(runtime, "历史代清理", "仅预览")
	if !ok {
		return false
	}
	h.Section("保护边界", "")
	h.KVGrid([]cliKV{{"活动代", report.Active}, {"原始索引保留", fmt.Sprint(report.OriginalPreserved)}})
	h.ReportText("只清理显式确认的非活动恢复代；原始索引和权威记录保留。")
	if len(report.Candidates) == 0 {
		h.Empty("没有恢复代")
	}
	for _, candidate := range report.Candidates {
		h.Section(candidate.Generation, candidate.Status)
		h.KVGrid([]cliKV{{"文件", fmt.Sprint(candidate.Files)}, {"逻辑字节", fmt.Sprint(candidate.LogicalBytes)}})
		if candidate.Confirmation != "" {
			h.ReportText("确认命令（完整单行见下方）：")
		}
	}
	h.WriteTo(runtime.stdout)
	// Confirmation-bearing commands must stay copyable, never ellipsized by a card.
	for _, candidate := range report.Candidates {
		if candidate.Confirmation != "" {
			fmt.Fprintf(runtime.stdout, "aih usage history-prune --apply %s --confirm %s\n", candidate.Generation, candidate.Confirmation)
		}
	}
	return true
}
