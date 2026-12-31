package main

import (
	"fmt"

	"github.com/madou1217/ai_home/internal/runtime/distributioninstall"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/apps"
)

func renderUninstallHUD(runtime commandRuntime, result distributioninstall.UninstallResult) bool {
	mode := "执行"
	if result.DryRun {
		mode = "仅预览"
	}
	h, ok := newCLIHUD(runtime, "卸载", mode)
	if !ok {
		return false
	}
	h.Section("结果", "")
	h.ReportText(result.Message)
	h.Section("步骤", fmt.Sprint(len(result.Steps)))
	for _, step := range result.Steps {
		h.ReportText("[" + step.State + "] " + step.Detail)
	}
	h.Section("保留", fmt.Sprint(len(result.Retained)))
	for _, note := range result.Retained {
		h.ReportText(note)
	}
	h.WriteTo(runtime.stdout)
	return true
}

func renderToolkitSourceHUD(runtime commandRuntime, app string, view apps.AppInstallSourceView) bool {
	h, ok := newCLIHUD(runtime, "安装来源", app)
	if !ok {
		return false
	}
	h.Section("当前选择", "")
	h.KVGrid([]cliKV{{"来源", view.SelectedMethod}, {"路径", view.SelectedPath}})
	for _, method := range view.Methods {
		state := "未安装"
		if len(method.Instances) > 0 {
			state = "已安装 " + method.Instances[0].Version
		} else if method.InstallationIssue != "" {
			state = "需修复"
		}
		if method.ID == view.SelectedMethod {
			state += " · 当前"
		}
		h.Section(method.Label, state)
		h.KVGrid([]cliKV{{"方式", method.ID}, {"软件包", method.Package}, {"可用版本", method.AvailableVersion}})
		if len(method.Instances) > 0 {
			h.ReportText(method.Instances[0].Path)
			if method.DuplicateCount > 0 {
				h.ReportText(fmt.Sprintf("另检测到 %d 个同方式副本；仅管理上方路径", method.DuplicateCount))
			}
		}
		if method.InstallationIssue != "" {
			h.ReportText(method.InstallationIssue)
		}
		if method.PrepareManager && len(method.Instances) == 0 {
			h.ReportText("安装时自动准备 " + method.Label)
		} else if method.Prerequisite != "" {
			h.ReportText(method.Prerequisite)
		}
	}
	h.WriteTo(runtime.stdout)
	return true
}

func renderToolkitCleanupHUD(runtime commandRuntime, result apps.ResidueCleanupResult) bool {
	h, ok := newCLIHUD(runtime, "残留清理", result.Provider)
	if !ok {
		return false
	}
	h.Section("结果", "")
	h.KVGrid([]cliKV{{"快捷方式", fmt.Sprint(len(result.RemovedShortcuts))}, {"注册表项", fmt.Sprint(len(result.RemovedRegistry))}, {"空目录", fmt.Sprint(len(result.RemovedDirs))}, {"保留无关断链", fmt.Sprint(len(result.KeptBroken))}})
	for _, group := range []struct {
		title  string
		values []string
	}{{"已清理快捷方式", result.RemovedShortcuts}, {"已清理注册表项", result.RemovedRegistry}, {"已清理空目录", result.RemovedDirs}, {"保留无关断链", result.KeptBroken}, {"警告", result.Warnings}} {
		if len(group.values) == 0 {
			continue
		}
		h.Section(group.title, "")
		for _, value := range group.values {
			h.ReportText(value)
		}
	}
	h.WriteTo(runtime.stdout)
	return true
}
