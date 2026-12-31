package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/toolkit/apps"
)

func runToolkitSource(ctx context.Context, args []string, rt commandRuntime) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		out, done := ofHelpOutput(rt.stdout)
		defer done()
		_, _ = fmt.Fprintln(out, "用法: aih toolkit source <app-id> [--method <来源> [--path <已扫描路径>]] [--json]")
		return nil
	}
	appID := args[0]
	var method, path string
	asJSON := false
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg == "--json" {
			asJSON = true
			continue
		}
		flag, value, separated := strings.Cut(arg, "=")
		if flag != "--method" && flag != "--path" {
			return fmt.Errorf("%w: 未知选项 %q", errInvalidCommand, flag)
		}
		if !separated {
			i++
			if i >= len(args) || strings.HasPrefix(args[i], "--") {
				return fmt.Errorf("%w: %s 缺少值", errInvalidCommand, flag)
			}
			value = args[i]
		}
		if value == "" {
			return fmt.Errorf("%w: %s 缺少值", errInvalidCommand, flag)
		}
		if flag == "--method" {
			method = value
		} else {
			path = value
		}
	}
	if path != "" && method == "" {
		return fmt.Errorf("%w: --path 需要同时指定 --method", errInvalidCommand)
	}
	hostHome := lookupOrDefault(rt.lookupEnv, "AIH_HOST_HOME", "")
	if hostHome == "" {
		var err error
		hostHome, err = rt.userHomeDir()
		if err != nil {
			return err
		}
	}
	aiHome, err := resolveAIHomeDir(rt)
	if err != nil {
		return err
	}
	opts := apps.Options{HostHomeDir: hostHome, AIHomeDir: aiHome}
	var view apps.AppInstallSourceView
	if method == "" {
		view, err = apps.GetAppInstallSource(ctx, appID, opts)
	} else {
		view, err = apps.SetAppInstallSource(ctx, appID, method, path, opts)
	}
	if err != nil {
		return err
	}
	if asJSON {
		enc := json.NewEncoder(rt.stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(view)
	}
	if renderToolkitSourceHUD(rt, appID, view) {
		return nil
	}
	for _, m := range view.Methods {
		marker := " "
		if m.ID == view.SelectedMethod {
			marker = "*"
		}
		state := "未安装"
		if len(m.Instances) > 0 {
			state = strings.TrimSpace("已安装 " + m.Instances[0].Version)
		} else if m.InstallationIssue != "" {
			state = "需修复"
		} else if m.AvailableVersion != "" {
			state += " · 可安装 " + m.AvailableVersion
		}
		_, _ = fmt.Fprintf(rt.stdout, "%s %-10s %s  [%s]  %s\n", marker, m.ID, m.Label, state, m.Package)
		if len(m.Instances) > 0 {
			_, _ = fmt.Fprintln(rt.stdout, "    "+m.Instances[0].Path)
			if m.DuplicateCount > 0 {
				_, _ = fmt.Fprintf(rt.stdout, "    另检测到 %d 个同方式副本；仅管理上方路径\n", m.DuplicateCount)
			}
		}
		if m.InstallationIssue != "" {
			_, _ = fmt.Fprintln(rt.stdout, "    "+m.InstallationIssue)
		}
		if m.PrepareManager && len(m.Instances) == 0 {
			_, _ = fmt.Fprintln(rt.stdout, "    安装时自动准备 "+m.Label)
		} else if m.Prerequisite != "" {
			_, _ = fmt.Fprintln(rt.stdout, "    "+m.Prerequisite)
		}
	}
	return nil
}
