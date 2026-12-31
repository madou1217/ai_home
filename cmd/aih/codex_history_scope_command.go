package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/adapters/accounts/sqliteaccount"
	"github.com/madou1217/ai_home/internal/runtime/codexappconfig"
	"github.com/madou1217/ai_home/internal/runtime/codexhistoryscope"
)

const codexHistoryScopeUsage = `用法:
  aih codex history-scope                         查看全局与默认账号的生效值
  aih codex history-scope <id|acct_ref>           查看某个账号
  aih codex history-scope <id|acct_ref> <mode>    设置账号级（持久化）
  aih codex history-scope --global <mode>         设置全局默认（持久化）
  aih codex [<id>] --history-scope=<mode> ...     仅本次启动
mode: shared（同项目所有账号互相可见，默认）| isolated（只看本账号）| inherit（透传客户端）| unset（清除本级）
原生 codex 使用 set-default 账号的设置；也可用 AIH_CODEX_HISTORY_SCOPE=<mode> codex 单次覆盖。`

// runCodexHistoryScopeCommand views and persists the /resume account scope.
func runCodexHistoryScopeCommand(ctx context.Context, arguments []string, runtime commandRuntime) error {
	global := false
	jsonOutput := false
	positional := make([]string, 0, 2)
	for _, argument := range arguments {
		switch argument {
		case "--help", "-h":
			_, _ = fmt.Fprintln(runtime.stdout, codexHistoryScopeUsage)
			return nil
		case "--global":
			global = true
		case "--json":
			jsonOutput = true
		default:
			if strings.HasPrefix(argument, "-") {
				return fmt.Errorf("%w: %s", errInvalidCommand, codexHistoryScopeUsage)
			}
			positional = append(positional, argument)
		}
	}
	aiHome, err := resolveAIHomeDir(runtime)
	if err != nil {
		return err
	}
	store, err := codexhistoryscope.NewStore(aiHome)
	if err != nil {
		return err
	}
	if global {
		if len(positional) > 1 {
			return fmt.Errorf("%w: %s", errInvalidCommand, codexHistoryScopeUsage)
		}
		if len(positional) == 1 {
			mode, parseErr := parseHistoryScopeArgument(positional[0])
			if parseErr != nil {
				return parseErr
			}
			if err := store.SetGlobal(ctx, mode); err != nil {
				return err
			}
		}
		return printHistoryScope(ctx, runtime, store, "", "", jsonOutput)
	}
	if len(positional) > 2 {
		return fmt.Errorf("%w: %s", errInvalidCommand, codexHistoryScopeUsage)
	}
	if len(positional) == 0 {
		accounts, openErr := codexappconfig.OpenAccountStore(aiHome)
		defaultRef := ""
		if openErr == nil {
			defaultRef = accounts.DefaultCodexAccountRef(ctx)
		}
		return printHistoryScope(ctx, runtime, store, defaultRef, "默认账号", jsonOutput)
	}
	accountRef, label, err := resolveCodexAccountSelector(ctx, aiHome, positional[0])
	if err != nil {
		return err
	}
	if len(positional) == 2 {
		mode, parseErr := parseHistoryScopeArgument(positional[1])
		if parseErr != nil {
			return parseErr
		}
		if err := store.SetAccount(ctx, accountRef, mode); err != nil {
			return err
		}
	}
	return printHistoryScope(ctx, runtime, store, accountRef, label, jsonOutput)
}

func parseHistoryScopeArgument(raw string) (codexhistoryscope.Mode, error) {
	if strings.EqualFold(strings.TrimSpace(raw), "unset") {
		return codexhistoryscope.ModeUnset, nil
	}
	mode, err := codexhistoryscope.ParseMode(raw)
	if err != nil || mode == codexhistoryscope.ModeUnset {
		return codexhistoryscope.ModeUnset, fmt.Errorf("%w: mode 只能是 shared / isolated / inherit / unset", errInvalidCommand)
	}
	return mode, nil
}

func resolveCodexAccountSelector(ctx context.Context, aiHome string, selector string) (string, string, error) {
	selector = strings.TrimSpace(selector)
	catalog, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		return "", "", err
	}
	store, err := sqliteaccount.Open(ctx, sqliteaccount.OpenOptions{AIHomeDir: aiHome, Catalog: catalog})
	if err != nil {
		return "", "", err
	}
	defer store.Close()
	var account accounts.Account
	if strings.HasPrefix(selector, "acct_") {
		ref, parseErr := accounts.ParseAccountRef(selector)
		if parseErr != nil {
			return "", "", fmt.Errorf("invalid_codex_account_id")
		}
		account, err = store.GetByRef(ctx, ref)
	} else {
		alias, parseErr := accounts.ParseCLIAccountID(selector)
		if parseErr != nil {
			return "", "", fmt.Errorf("invalid_codex_account_id")
		}
		account, err = store.GetByCLIAccountID(ctx, "codex", alias)
	}
	if err != nil {
		return "", "", err
	}
	if account.ProviderID() != "codex" {
		return "", "", errors.New("account_not_codex")
	}
	return account.Ref().String(), "账号 " + account.CLIAccountID().String(), nil
}

func printHistoryScope(ctx context.Context, runtime commandRuntime, store *codexhistoryscope.Store, accountRef, label string, jsonOutput bool) error {
	resolution, err := store.Resolve(ctx, accountRef, codexhistoryscope.ModeUnset)
	if err != nil {
		return err
	}
	if jsonOutput {
		return json.NewEncoder(runtime.stdout).Encode(map[string]any{"accountRef": accountRef, "resolution": resolution})
	}
	show := func(mode codexhistoryscope.Mode) string {
		if mode == codexhistoryscope.ModeUnset {
			return "(未设置)"
		}
		return string(mode)
	}
	envOverride := ""
	if env := strings.TrimSpace(os.Getenv(codexhistoryscope.EnvOverride)); env != "" {
		envOverride = codexhistoryscope.EnvOverride + "=" + env
	}
	if renderHistoryScopeHUD(runtime, accountRef, label, show(resolution.Account), show(resolution.Global), string(resolution.Default), string(resolution.Effective), string(resolution.Source), envOverride) {
		return nil
	}
	if accountRef != "" {
		_, _ = fmt.Fprintf(runtime.stdout, "%s (%s): %s\n", label, accountRef, show(resolution.Account))
	} else if label != "" {
		_, _ = fmt.Fprintf(runtime.stdout, "%s: (无，使用 AIH Server 或未设置)\n", label)
	}
	_, _ = fmt.Fprintf(runtime.stdout, "全局: %s\n默认: %s\n生效: %s（来源 %s）\n", show(resolution.Global), resolution.Default, resolution.Effective, resolution.Source)
	if env := strings.TrimSpace(os.Getenv(codexhistoryscope.EnvOverride)); env != "" {
		_, _ = fmt.Fprintf(runtime.stdout, "注意: 当前 shell 设置了 %s=%s，会覆盖以上结果\n", codexhistoryscope.EnvOverride, env)
	}
	return nil
}

// extractHistoryScopeFlag strips the AIH launch flag --history-scope before the
// native argv is built and returns its validated value.
func extractHistoryScopeFlag(args []string) ([]string, codexhistoryscope.Mode, error) {
	kept := make([]string, 0, len(args))
	mode := codexhistoryscope.ModeUnset
	for index := 0; index < len(args); index++ {
		argument := args[index]
		if argument == "--" {
			kept = append(kept, args[index:]...)
			break
		}
		value, matched := "", false
		switch {
		case argument == "--history-scope":
			if index+1 >= len(args) {
				return nil, mode, errors.New("--history-scope 需要 shared / isolated / inherit")
			}
			index++
			value, matched = args[index], true
		case strings.HasPrefix(argument, "--history-scope="):
			value, matched = strings.TrimPrefix(argument, "--history-scope="), true
		}
		if !matched {
			kept = append(kept, argument)
			continue
		}
		parsed, err := codexhistoryscope.ParseMode(value)
		if err != nil || parsed == codexhistoryscope.ModeUnset {
			return nil, mode, errors.New("--history-scope 只能是 shared / isolated / inherit")
		}
		mode = parsed
	}
	return kept, mode, nil
}
