package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/madou1217/ai_home/internal/host/codexdefault"
)

const codexDefaultShowUsage = `用法: aih codex default [--json]
只读显示本机 Codex 宿主的默认选择：原生账号、AIH Server 网关档或未配置。
与 aih codex set-default / unset-default 使用同一宿主范围，不修改凭据或配置、不重启客户端。
这不是远端 Server 的原生账号关系，也不证明已运行客户端已经加载该配置。
目标 Server 的原生账号关系请使用 aih account default show codex。
`

func runCodexDefaultShow(ctx context.Context, arguments []string, runtime commandRuntime) error {
	asJSON := false
	for _, argument := range arguments {
		switch argument {
		case "--help", "-h":
			out, done := ofHelpOutput(runtime.stdout)
			_, _ = fmt.Fprint(out, codexDefaultShowUsage)
			done()
			return nil
		case "--json":
			if asJSON {
				return errInvalidCommand
			}
			asJSON = true
		default:
			return fmt.Errorf("%w: %s", errInvalidCommand, codexDefaultShowUsage)
		}
	}
	root, err := resolveAIHomeDir(runtime)
	if err != nil {
		return err
	}
	selection, err := codexdefault.Inspect(ctx, root)
	if err != nil {
		return fmt.Errorf("读取本机 Codex 宿主默认配置失败（未修改配置）: %w", err)
	}
	if asJSON {
		result := struct {
			OK       bool   `json:"ok"`
			Provider string `json:"provider"`
			Scope    string `json:"scope"`
			codexdefault.Inspection
		}{selection.Mode != "unset", "codex", "local_host", selection}
		if err := json.NewEncoder(runtime.stdout).Encode(result); err != nil {
			return err
		}
	} else {
		mode := "未配置"
		if selection.Mode == "gateway" {
			mode = "AIH Server（网关模式）"
		} else if selection.Mode == "native" {
			mode = "原生账号 #" + selection.CLIAccountID
		}
		fields := []cliKV{{"范围", "本机宿主"}, {"模式", mode}, {"选择器", selection.Selector}, {"AccountRef", selection.AccountRef}, {"来源", selection.Source}}
		notes := []string{"只读配置选择；不代表已运行客户端已加载。远端原生账号关系使用 aih account default show codex。"}
		if !renderOperationHUD(runtime, "Codex 默认配置", mode, fields, notes) {
			_, _ = fmt.Fprintln(runtime.stdout, "Codex 默认配置（本机宿主）:")
			for _, field := range fields {
				if field.Value != "" {
					writeAccountDetailField(runtime.stdout, field.Key, field.Value)
				}
			}
			_, _ = fmt.Fprintln(runtime.stdout, notes[0])
		}
	}
	if selection.Mode == "unset" {
		return cliExitCode{code: 1}
	}
	return nil
}
