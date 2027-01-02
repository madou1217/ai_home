package aihcli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	opencodesessionmigrate "github.com/madou1217/ai_home/internal/adapters/opencode/sessionmigrate"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
)

// repairOpenCodeLimitedSessions 在启动 OpenCode 会话前迁移已按会话限额的旧会话。
//
// OpenCode 的免费额度按 x-session-affinity（会话 ID）计算，切换账号不会重置旧会话；
// 因此客户端不再把 free-limit 记到账号头上，而是在下次启动时把旧会话历史迁移到
// 新的合法会话 ID，关闭仍停在旧会话的 tmux 面板，并直接打开迁移后的会话。
func (app *App) repairOpenCodeLimitedSessions(ctx context.Context, arguments []string, interactive bool) []string {
	if app == nil || strings.TrimSpace(app.hostHomeDir) == "" {
		return arguments
	}
	workDir, err := os.Getwd()
	if err != nil {
		workDir = ""
	}
	repairCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	options := opencodesessionmigrate.Options{
		HostHomeDir: app.hostHomeDir,
		WorkDir:     workDir,
		Arguments:   arguments,
		Interactive: interactive,
	}
	migrations, repairErr := opencodesessionmigrate.RepairLaunchSessions(repairCtx, options)
	if repairErr != nil && app.stderr != nil {
		_, _ = fmt.Fprintf(app.stderr, "[aih] OpenCode 会话迁移检查失败: %v\n", repairErr)
	}
	if len(migrations) == 0 {
		return arguments
	}
	stopped := app.stopOpenCodePanesForSessions(repairCtx, migrations)
	// 旧 TUI 退出时可能把旧 session id 写回 tabs.json；再跑一次修复把标签页对齐到新 ID。
	if _, secondErr := opencodesessionmigrate.RepairLaunchSessions(repairCtx, options); secondErr != nil && app.stderr != nil {
		_, _ = fmt.Fprintf(app.stderr, "[aih] OpenCode 标签页迁移确认失败: %v\n", secondErr)
	}
	if app.stderr != nil {
		for _, migration := range migrations {
			suffix := ""
			if stopped > 0 {
				suffix = "，原 tmux 面板已自动关闭"
			}
			_, _ = fmt.Fprintf(app.stderr,
				"[aih] OpenCode 旧会话 %s 的免费额度已按会话用尽；已保留历史迁移到新会话 %s%s。\n",
				shortOpenCodeSessionID(migration.OldID),
				shortOpenCodeSessionID(migration.NewID),
				suffix,
			)
		}
	}
	rewritten := opencodesessionmigrate.RewriteArguments(arguments, migrations)
	// TUI 默认会新开会话；迁移后必须显式续接新会话，用户只需重新运行 aih opencode。
	if interactive && opencodesessionmigrate.ExplicitSessionArgument(rewritten) == "" &&
		!opencodesessionmigrate.WantsContinue(rewritten) {
		rewritten = append(rewritten, "--session", migrations[0].NewID)
	}
	return rewritten
}

func (app *App) stopOpenCodePanesForSessions(ctx context.Context, migrations []opencodesessionmigrate.Migration) int {
	if len(migrations) == 0 || strings.TrimSpace(app.aiHomeDir) == "" {
		return 0
	}
	oldIDs := make(map[string]bool, len(migrations))
	for _, migration := range migrations {
		if id := strings.TrimSpace(migration.OldID); id != "" {
			oldIDs[id] = true
		}
	}
	if len(oldIDs) == 0 {
		return 0
	}
	registry, err := persistent.NewRegistry(filepath.Join(app.aiHomeDir, "run"))
	if err != nil {
		return 0
	}
	store := &persistent.TmuxSessionStore{AIHomeDir: app.aiHomeDir, Registry: registry}
	rows, err := store.CollectLiveSessions(ctx)
	if err != nil {
		return 0
	}
	stopped := 0
	for _, row := range rows {
		if !strings.EqualFold(strings.TrimSpace(row.Provider), "opencode") {
			continue
		}
		if !oldIDs[strings.TrimSpace(row.NativeID)] {
			continue
		}
		killCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		closeErr := store.CloseSession(killCtx, row)
		cancel()
		if closeErr == nil {
			stopped++
		}
	}
	return stopped
}

func shortOpenCodeSessionID(id string) string {
	id = strings.TrimSpace(id)
	if len(id) > 8 {
		return id[len(id)-8:]
	}
	return id
}
