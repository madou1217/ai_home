package aihcli

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	opencodesessionmigrate "github.com/madou1217/ai_home/internal/adapters/opencode/sessionmigrate"
)

// repairOpenCodeLimitedSessions 在启动 OpenCode 会话前迁移已按会话限额的旧会话。
//
// OpenCode 的免费额度按 x-session-affinity（会话 ID）计算，切换账号不会重置旧会话；
// 因此客户端不再把 free-limit 记到账号头上，而是在下次启动时把旧会话历史迁移到
// 新的合法会话 ID，并改写 tabs.json / 显式 --session 参数。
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
	migrations, repairErr := opencodesessionmigrate.RepairLaunchSessions(repairCtx, opencodesessionmigrate.Options{
		HostHomeDir: app.hostHomeDir,
		WorkDir:     workDir,
		Arguments:   arguments,
		Interactive: interactive,
	})
	if repairErr != nil && app.stderr != nil {
		_, _ = fmt.Fprintf(app.stderr, "[aih] OpenCode 会话迁移检查失败: %v\n", repairErr)
	}
	if len(migrations) == 0 {
		return arguments
	}
	if app.stderr != nil {
		for _, migration := range migrations {
			_, _ = fmt.Fprintf(app.stderr,
				"[aih] OpenCode 旧会话 %s 的免费额度已按会话用尽；已保留历史迁移到新会话 %s（原会话已归档）。\n",
				shortOpenCodeSessionID(migration.OldID),
				shortOpenCodeSessionID(migration.NewID),
			)
		}
	}
	return opencodesessionmigrate.RewriteArguments(arguments, migrations)
}

func shortOpenCodeSessionID(id string) string {
	id = strings.TrimSpace(id)
	if len(id) > 8 {
		return id[len(id)-8:]
	}
	return id
}
