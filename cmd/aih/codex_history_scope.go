package main

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/codexappconfig"
	"github.com/madou1217/ai_home/internal/runtime/codexhistoryscope"
)

// resolveCodexHistoryScope decides the /resume account scope for one TUI
// launch: AIH_CODEX_HISTORY_SCOPE (launch) > the launched account's setting >
// global > shared. accountRef is the account AIH launched explicitly; empty
// means the native `codex` command, which signs in with the Codex default
// account (`aih codex set-default`). An inherited AIH_PROVIDER_ACCOUNT_REF is
// deliberately ignored: a native codex started inside an account's shell still
// uses the host credentials. Storage failures fall back to the default and are
// reported, never blocking the launch.
func resolveCodexHistoryScope(ctx context.Context, env []string, accountRef string, stderr io.Writer) *bool {
	envMap := environmentSliceMap(env)
	launch, err := codexhistoryscope.ParseMode(envMap[codexhistoryscope.EnvOverride])
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "[aih] 忽略无效的 %s=%q（可选 inherit/shared/isolated）\n", codexhistoryscope.EnvOverride, envMap[codexhistoryscope.EnvOverride])
		launch = codexhistoryscope.ModeUnset
	}
	aiHome := resolveAIHomePath(envMap)
	accountRef = strings.TrimSpace(accountRef)
	if accountRef == "" {
		if accounts, openErr := codexappconfig.OpenAccountStore(aiHome); openErr == nil {
			accountRef = accounts.DefaultCodexAccountRef(ctx)
		}
	}
	store, err := codexhistoryscope.NewStore(aiHome)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "[aih] 会话范围配置不可用，按默认 %s：%v\n", codexhistoryscope.DefaultMode, err)
		return codexhistoryscope.Resolve(launch, codexhistoryscope.ModeUnset, codexhistoryscope.ModeUnset).Effective.CurrentAccountOnly()
	}
	resolution, err := store.Resolve(ctx, accountRef, launch)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "[aih] 读取会话范围配置失败，按默认 %s：%v\n", codexhistoryscope.DefaultMode, err)
		resolution = codexhistoryscope.Resolve(launch, codexhistoryscope.ModeUnset, codexhistoryscope.ModeUnset)
	}
	return resolution.Effective.CurrentAccountOnly()
}
