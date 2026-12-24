package aihcli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/application/providerlaunch"
	accountcore "github.com/madou1217/ai_home/core/accounts"
)

const (
	maxAccountOverviewPages    = 20
	maxDisplayedLaunchAccounts = 10
	maxAccountSelectAttempts   = 3
)

// ErrLoginCancelled 表示用户在登录提示阶段主动取消，命令应以退出码 0 结束。
var ErrLoginCancelled = errors.New("login_cancelled")

// launchAccountMissingExit 表示已完成缺少账号引导并取消启动，命令入口不再重复打印。
type launchAccountMissingExit struct{}

func (launchAccountMissingExit) Error() string { return "launch_account_missing" }
func (launchAccountMissingExit) ExitCode() int { return 1 }
func (launchAccountMissingExit) SilentExit()   {}

// recoverMissingLaunchAccount 在用户显式指定了不存在的账号编号时提供可操作的恢复：
//   - 列出同 Provider 可用账号（邮箱/名称），交互式终端允许直接选号或登录新账号；
//   - 没有可用账号时，支持 Go 登录的 Provider 直接询问是否现在登录，否则给出 Web/import 指引；
//   - 非交互终端打印明确的重试或添加命令后安静退出。
func (app *App) recoverMissingLaunchAccount(
	ctx context.Context,
	providerID string,
	intent providerlaunch.LaunchIntent,
	arguments []string,
	planErr error,
) ([]string, bool, error) {
	if !errors.Is(planErr, accountapp.ErrAccountNotFound) ||
		intent.Mode() != providerlaunch.LaunchModeNativeDirect ||
		!intent.HasPinnedAccount() ||
		app == nil ||
		app.accountStore == nil ||
		len(arguments) == 0 {
		return nil, false, nil
	}
	parsedID, parseErr := accountcore.ParseCLIAccountID(arguments[0])
	if parseErr != nil || parsedID != intent.CLIAccountID() {
		return nil, false, nil
	}

	normalizedProvider := strings.ToLower(strings.TrimSpace(providerID))
	label := app.providerCLILabel(normalizedProvider)
	stderr := app.stderr
	if stderr == nil {
		stderr = io.Discard
	}
	_, _ = fmt.Fprintf(stderr, "[aih] %s 账号 #%d 不存在。\n", label, intent.CLIAccountID().Int64())

	available := app.listLaunchableAccounts(ctx, normalizedProvider)
	if len(available) > 0 {
		return app.promptSelectExistingLaunchAccount(ctx, stderr, normalizedProvider, label, arguments, available, true)
	}
	return app.promptCreateMissingLaunchAccount(ctx, stderr, normalizedProvider, label, arguments, true)
}

// recoverMissingBareLaunchAccount 处理非 Gateway Provider 裸启动（无账号编号）时的缺号引导：
// 有账号时让用户选号或登录，无账号时在交互终端直接进入登录流程。
func (app *App) recoverMissingBareLaunchAccount(
	ctx context.Context,
	providerID string,
	arguments []string,
) ([]string, bool, error) {
	if app == nil || app.accountStore == nil {
		return nil, false, nil
	}
	normalizedProvider := strings.ToLower(strings.TrimSpace(providerID))
	label := app.providerCLILabel(normalizedProvider)
	stderr := app.stderr
	if stderr == nil {
		stderr = io.Discard
	}
	available := app.listLaunchableAccounts(ctx, normalizedProvider)
	if len(available) > 0 {
		return app.promptSelectExistingLaunchAccount(ctx, stderr, normalizedProvider, label, arguments, available, false)
	}
	return app.promptCreateMissingLaunchAccount(ctx, stderr, normalizedProvider, label, arguments, false)
}

func (app *App) listLaunchableAccounts(ctx context.Context, providerID string) []accountapp.AccountOverview {
	var afterRef accountcore.AccountRef
	var matched []accountapp.AccountOverview
	for page := 0; page < maxAccountOverviewPages; page++ {
		query, err := accountapp.NewOverviewQuery(afterRef, accountapp.MaxOverviewLimit)
		if err != nil {
			return nil
		}
		overviews, err := app.accountStore.ListAccountOverviews(ctx, query)
		if err != nil {
			return nil
		}
		for _, overview := range overviews {
			account := overview.Account()
			if account.ProviderID() == providerID && account.Enabled() && overview.HasCredential() {
				matched = append(matched, overview)
			}
		}
		if len(overviews) < accountapp.MaxOverviewLimit {
			break
		}
		afterRef = overviews[len(overviews)-1].Account().Ref()
	}
	sort.Slice(matched, func(i, j int) bool {
		return matched[i].Account().CLIAccountID() < matched[j].Account().CLIAccountID()
	})
	return matched
}

func (app *App) promptSelectExistingLaunchAccount(
	ctx context.Context,
	stderr io.Writer,
	providerID string,
	label string,
	arguments []string,
	available []accountapp.AccountOverview,
	replaceFirst bool,
) ([]string, bool, error) {
	displayCount := min(len(available), maxDisplayedLaunchAccounts)
	parts := make([]string, 0, displayCount)
	for _, overview := range available[:displayCount] {
		parts = append(parts, formatLaunchableAccountLabel(overview))
	}
	summary := strings.Join(parts, "、")
	if len(available) > maxDisplayedLaunchAccounts {
		summary += fmt.Sprintf(" … 共 %d 个，查看全部：aih %s ls", len(available), providerID)
	}
	_, _ = fmt.Fprintf(stderr, "[aih] 现有 %s 账号：%s\n", label, summary)
	if !app.interactive {
		_, _ = fmt.Fprintf(stderr, "[aih] 改用现有账号重试：aih %s <编号>\n", providerID)
		return nil, true, launchAccountMissingExit{}
	}

	availableIDs := make(map[accountcore.CLIAccountID]struct{}, len(available))
	for _, overview := range available {
		availableIDs[overview.Account().CLIAccountID()] = struct{}{}
	}
	prompt := "[aih] 输入账号编号改用该账号启动（直接回车取消）："
	if app.loginAccount != nil {
		prompt = "[aih] 输入账号编号改用该账号启动，输入 login 登录新账号（直接回车取消）："
	}
	for attempt := 0; attempt < maxAccountSelectAttempts; attempt++ {
		_, _ = fmt.Fprint(stderr, prompt)
		answer, readErr := readConfirmation(app.stdin)
		if errors.Is(readErr, io.EOF) && strings.TrimSpace(answer) == "" {
			_, _ = fmt.Fprintln(stderr)
			_, _ = fmt.Fprintln(stderr, "[aih] 未读取到输入，已取消启动。")
			return nil, true, launchAccountMissingExit{}
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return nil, true, fmt.Errorf("读取账号选择失败: %w", readErr)
		}
		trimmed := strings.TrimSpace(answer)
		switch strings.ToLower(trimmed) {
		case "", "n", "no", "q", "quit", "取消":
			_, _ = fmt.Fprintln(stderr, "[aih] 已取消启动。")
			return nil, true, nil
		case "l", "login", "登录":
			if app.loginAccount != nil {
				return app.runMissingAccountLogin(ctx, stderr, providerID, label, arguments, replaceFirst)
			}
		}
		candidate := strings.TrimPrefix(trimmed, "#")
		if selectedID, parseErr := accountcore.ParseCLIAccountID(candidate); parseErr == nil {
			if _, exists := availableIDs[selectedID]; exists {
				_, _ = fmt.Fprintf(stderr, "[aih] 改用 %s 账号 #%d 启动。\n", label, selectedID.Int64())
				return applyLaunchAccountArgument(selectedID, arguments, replaceFirst), true, nil
			}
		}
		_, _ = fmt.Fprintf(stderr, "[aih] #%s 不是可用账号编号。\n", candidate)
	}
	return nil, true, launchAccountMissingExit{}
}

func (app *App) promptCreateMissingLaunchAccount(
	ctx context.Context,
	stderr io.Writer,
	providerID string,
	label string,
	arguments []string,
	replaceFirst bool,
) ([]string, bool, error) {
	if app.loginAccount == nil {
		_, _ = fmt.Fprintf(stderr, "[aih] 还没有可用的 %s 账号。\n", label)
		_, _ = fmt.Fprintf(
			stderr,
			"[aih] 添加账号：在 AIH Web 管理页添加 %s 账号，或运行 aih %s import <备份文件>；查看账号：aih %s ls\n",
			label,
			providerID,
			providerID,
		)
		return nil, true, launchAccountMissingExit{}
	}
	if !app.interactive {
		_, _ = fmt.Fprintf(stderr, "[aih] 还没有可用的 %s 账号。\n", label)
		_, _ = fmt.Fprintf(
			stderr,
			"[aih] 添加账号：aih %s login；之后重试：aih %s <编号>\n",
			providerID,
			providerID,
		)
		return nil, true, launchAccountMissingExit{}
	}
	_, _ = fmt.Fprintf(stderr, "[aih] 还没有可用的 %s 账号，直接进入登录流程…\n", label)
	return app.runMissingAccountLogin(ctx, stderr, providerID, label, arguments, replaceFirst)
}

func (app *App) runMissingAccountLogin(
	ctx context.Context,
	stderr io.Writer,
	providerID string,
	label string,
	arguments []string,
	replaceFirst bool,
) ([]string, bool, error) {
	account, err := app.loginAccount(ctx, providerID)
	if err != nil {
		if errors.Is(err, ErrLoginCancelled) {
			_, _ = fmt.Fprintln(stderr, "[aih] 已取消启动。")
			return nil, true, nil
		}
		if errors.Is(err, context.Canceled) {
			return nil, true, err
		}
		return nil, true, fmt.Errorf("登录 %s 账号失败: %w", label, err)
	}
	if !account.CLIAccountID().IsValid() || account.ProviderID() != providerID {
		return nil, true, fmt.Errorf("登录未返回可用的 %s 账号", label)
	}
	_, _ = fmt.Fprintf(stderr, "[aih] 已登录 %s 账号 #%d，继续启动。\n", label, account.CLIAccountID().Int64())
	return applyLaunchAccountArgument(account.CLIAccountID(), arguments, replaceFirst), true, nil
}

func formatLaunchableAccountLabel(overview accountapp.AccountOverview) string {
	id := overview.Account().CLIAccountID().Int64()
	name := strings.TrimSpace(overview.Email())
	if name == "" {
		name = strings.TrimSpace(overview.DisplayName())
	}
	if name == "" {
		return fmt.Sprintf("#%d", id)
	}
	return fmt.Sprintf("#%d %s", id, name)
}

func applyLaunchAccountArgument(
	id accountcore.CLIAccountID,
	arguments []string,
	replaceFirst bool,
) []string {
	rest := arguments
	if replaceFirst && len(arguments) > 0 {
		rest = arguments[1:]
	}
	next := make([]string, 0, 1+len(rest))
	next = append(next, id.String())
	next = append(next, rest...)
	return next
}
