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
		_, _ = fmt.Fprintln(rt.stdout, "用法: aih toolkit source <app-id> [--method <来源> [--path <已扫描路径>]] [--json]")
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
	for _, m := range view.Methods {
		marker := " "
		if m.ID == view.SelectedMethod {
			marker = "*"
		}
		state := "仅检测"
		if m.Installable {
			state = "可安装"
			if !m.Available {
				state = "安装器不可用"
			}
		}
		_, _ = fmt.Fprintf(rt.stdout, "%s %-12s %s  [%s]\n", marker, m.ID, m.Label, state)
		for _, instance := range m.Instances {
			marker = " "
			if instance.Path == view.SelectedPath && m.ID == view.SelectedMethod {
				marker = "*"
			}
			_, _ = fmt.Fprintf(rt.stdout, "    %s %s  %s\n", marker, instance.Path, instance.Version)
		}
	}
	return nil
}
