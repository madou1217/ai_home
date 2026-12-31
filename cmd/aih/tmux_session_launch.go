package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/providerlaunch"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/runtime/codexhistoryscope"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/providersessionhook"
	"github.com/madou1217/ai_home/internal/runtime/sshbridge"
)

// newLaunchToken mirrors the registry's accepted pattern: 128 random bits.
func newLaunchToken() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return ""
	}
	return hex.EncodeToString(raw[:])
}

// maybeRunInTmux 把交互式 provider/harness 启动包进一个 tmux 持久会话。
// 只包装真正的交互启动：models/sessions/help/exec/登录等管理或一次性命令
// 继续走原生路径；ss 只读，永远不会调用这里。
func maybeRunInTmux(
	ctx context.Context,
	runtime commandRuntime,
	category string,
	commandArgs []string,
) (bool, error) {
	transport, _ := runtime.lookupEnv("AIH_SSH_CLIPBOARD")
	explicitClipboard := transport == "tmux" && sshbridge.SupportsNegotiatedProvider(category)
	wrapped, _ := runtime.lookupEnv("AIH_TMUX_WRAPPED")
	if !shouldWrapInTmux(runtime, category, commandArgs) {
		if explicitClipboard && wrapped != "1" {
			return true, fmt.Errorf("--clip-tmux requires a new interactive managed tmux session; use --clip-frames for direct PTY")
		}
		return false, nil
	}
	if _, found := runtime.lookupEnv("AIH_TMUX_DRY_RUN"); found {
		_, _ = fmt.Fprintf(runtime.stderr, "[aih] tmux dry-run: %s %s\n", category, strings.Join(commandArgs, " "))
		return true, nil
	}
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		if explicitClipboard {
			return true, fmt.Errorf("--clip-tmux: tmux is not available in the remote PATH: %w", err)
		}
		return false, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return false, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return false, nil
	}
	aiHomeDir, err := resolveAIHomeDir(runtime)
	if err != nil {
		return false, nil
	}
	category = sanitizeTMUXPart(category)
	if category == "" {
		return false, nil
	}
	socket := "aih-tmux-" + category
	suffix := "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	project := sanitizeTMUXPart(filepath.Base(cwd))
	name := "p-" + project[:min(len(project), 58-len(suffix))] + suffix

	registry, err := persistent.NewRegistry(filepath.Join(aiHomeDir, "run"))
	if err != nil {
		return true, err
	}
	titleEnabled := providerTerminalTitleEnabled(runtime)
	// The title runtime must stay in the outer process: OSC written from inside
	// the tmux pane is intercepted by tmux. exec(2) would replace the only
	// process that can keep the terminal title updated.
	execDirect := canExecTmuxClient(runtime, socket) && !titleEnabled
	var receipt *os.File
	if !execDirect {
		receipt, err = registry.CreateTmuxReceipt(socket, name)
		if err != nil {
			return true, err
		}
		defer receipt.Close()
	}
	forwardArgs := []string(nil)
	if len(commandArgs) > 1 {
		forwardArgs = append(forwardArgs, commandArgs[1:]...)
	}
	// Persist an explicitly pinned account before the process starts. Without this,
	// an ss reconnect sees a generic gateway row and may resume with the provider
	// default/account pool instead of the account selected for this session.
	accountRef, accountID := tmuxPinnedAccount(ctx, runtime, category, commandArgs)
	runtimeScope := "gateway"
	gateway := true
	if accountRef != "" {
		runtimeScope = accountRef
		gateway = false
	}
	// The launch token is this pane's proof of identity: the provider CLI
	// passes it to its hooks, and the server binds the native session id to
	// this entry only when the token comes back. No project-directory guess.
	launchToken := newLaunchToken()
	if err := registry.Write(ctx, persistent.Entry{
		Provider: category, RuntimeScope: runtimeScope, AccountRef: accountRef, Gateway: gateway, Socket: socket,
		Session: name, CWD: cwd, Label: category, ForwardArgs: forwardArgs, LaunchToken: launchToken, CreatedAt: time.Now(),
	}); err != nil {
		if receipt != nil {
			_ = os.Remove(receipt.Name())
		}
		return true, fmt.Errorf("登记 tmux 会话失败: %w", err)
	}
	handoffTerminalActivity()

	// Keep the outer terminal's tab title on the same carousel as the session
	// (session name / account identity / remaining usage). The provider's own
	// title remains observable through the tmux pane title.
	stopTitle := func() {}
	if titleEnabled && !execDirect {
		titleRuntime := withLocalGatewayDefaults(ctx, runtime)
		hostHome := readEnv(runtime.lookupEnv, "AIH_HOST_HOME")
		if strings.TrimSpace(hostHome) == "" {
			hostHome, _ = runtime.userHomeDir()
		}
		accountIDText := ""
		if accountID > 0 {
			accountIDText = strconv.FormatInt(accountID, 10)
		}
		stopTitle = startProviderTerminalTitle(ctx, providerTitleOptions{
			Home:          aiHomeDir,
			HostHome:      hostHome,
			Socket:        socket,
			Session:       name,
			Provider:      category,
			ProjectPath:   cwd,
			AccountRef:    accountRef,
			AccountID:     accountIDText,
			Gateway:       gateway,
			Arguments:     commandArgs,
			Stdout:        runtime.stdout,
			BaseURL:       lookupOrDefault(titleRuntime.lookupEnv, "AIH_SERVER_BASE_URL", defaultGatewayBaseURL),
			ManagementKey: lookupOrDefault(titleRuntime.lookupEnv, "AIH_SERVER_MANAGEMENT_KEY", ""),
			LaunchToken:   launchToken,
		})
	}
	defer stopTitle()

	// One server command queue: set local policy and attach before even a
	// short-lived provider can race a second tmux client. Never set -g.
	pane := "=" + name + ":"
	core := append([]string{exe, tmuxPaneCommand, aiHomeDir, socket, name}, commandArgs...)
	// env 的 -u 选项必须排在 NAME=VALUE 之前，否则会被当成命令。
	// A long-lived tmux server may keep an earlier launch's session intent;
	// this pane reports identity through its own launch token instead.
	unsets := []string{"-u", providersessionhook.SessionIntentEnv}
	assigns := []string{}
	if launchToken != "" {
		assigns = append(assigns, providersessionhook.LaunchTokenEnv+"="+launchToken)
	} else {
		unsets = append(unsets, "-u", providersessionhook.LaunchTokenEnv)
	}
	if explicitClipboard {
		assigns = append(assigns, sshbridge.PaneEndpointEnv+"="+sshbridge.PaneEndpointID(aiHomeDir, socket, name))
	} else {
		// A long-lived tmux server may have inherited an earlier launch's env.
		unsets = append(unsets, "-u", sshbridge.PaneEndpointEnv)
	}
	if execDirect {
		assigns = append(assigns, tmuxExecModeEnv+"=1")
	} else {
		unsets = append(unsets, "-u", tmuxExecModeEnv)
	}
	// 单次启动的会话范围（--history-scope）只属于这次启动：显式传递或清掉
	// tmux 服务端可能残留的旧值。
	if scope, _ := runtime.lookupEnv(codexhistoryscope.EnvOverride); strings.TrimSpace(scope) != "" {
		assigns = append(assigns, codexhistoryscope.EnvOverride+"="+strings.TrimSpace(scope))
	} else {
		unsets = append(unsets, "-u", codexhistoryscope.EnvOverride)
	}
	inner := append(append(append([]string{"env"}, unsets...), assigns...), core...)
	tmuxArgs := []string{"-L", socket,
		"new-session", "-d", "-s", name, "-c", cwd, "",
		";", "set-option", "-p", "-t", pane, "remain-on-exit", "off",
		";", "set-option", "-t", pane, "detach-on-destroy", "on",
		";", "set-option", "-t", pane, "destroy-unattached", "off",
		";", "respawn-pane", "-k", "-t", pane, "exec " + shellJoin(inner)}
	// Session-local statusline (never -g): keeps tmux persistence while replacing
	// the default [session]0:aih-go* bar with a live, customizable statusline.
	tmuxArgs = append(tmuxArgs, managedTmuxStatusArgs(ctx, runtime, exe, aiHomeDir, socket, name, cwd)...)
	tmuxArgs = append(tmuxArgs, ";", "attach-session", "-t", "="+name)
	if execDirect {
		command := exec.Command(tmuxPath, tmuxArgs...)
		if execErr := execTmuxClient(command); execErr != nil {
			_ = registry.Remove(context.Background(), socket, name)
			return true, execErr
		}
		return true, nil
	}
	command := exec.CommandContext(ctx, tmuxPath, tmuxArgs...)
	return true, runTmuxClient(ctx, command, runtime, registry, aiHomeDir, socket, name, receipt)
}

// tmuxPinnedAccount resolves only an explicitly pinned numeric account. Bare
// gateway launches intentionally remain account-pool sessions and must not be
// silently pinned to whichever account happens to be the current default.
func tmuxPinnedAccount(ctx context.Context, runtime commandRuntime, category string, commandArgs []string) (string, int64) {
	if len(commandArgs) == 0 || ctx == nil {
		return "", 0
	}
	catalog, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		return "", 0
	}
	intent, err := providerlaunch.ParseLaunchIntent(catalog, category, commandArgs[1:])
	if err != nil || !intent.HasPinnedAccount() {
		return "", 0
	}
	view, err := resolveProviderAccountView(
		ctx,
		intent.RelayProviderID(),
		strconv.FormatInt(intent.CLIAccountID().Int64(), 10),
		runtime,
	)
	if err != nil {
		return "", 0
	}
	return strings.TrimSpace(view.AccountRef.String()), view.CLIAccountID.Int64()
}

func shouldWrapInTmux(runtime commandRuntime, category string, commandArgs []string) bool {
	if strings.TrimSpace(category) == "" || len(commandArgs) == 0 {
		return false
	}
	if !terminalWriterIsTTY(runtime.stdin) || !terminalWriterIsTTY(runtime.stdout) {
		return false
	}
	if value, found := runtime.lookupEnv("TMUX"); found && strings.TrimSpace(value) != "" {
		return false
	}
	if value, found := runtime.lookupEnv("AIH_TMUX_WRAPPED"); found && strings.TrimSpace(value) != "" {
		return false
	}
	if value, found := runtime.lookupEnv("AIH_NO_TMUX"); found && strings.TrimSpace(value) != "" {
		return false
	}
	if value, found := runtime.lookupEnv("AIH_NO_PERSIST"); found && strings.TrimSpace(value) != "" {
		return false
	}
	if hasNonSessionLaunchToken(commandArgs) {
		return false
	}
	return true
}

var nonSessionLaunchTokens = map[string]bool{
	"--help": true, "-h": true, "help": true, "--version": true, "-v": true, "--json": true,
	"models": true, "sessions": true, "ss": true, "login": true, "logout": true,
	"account": true, "config": true, "update": true, "install": true, "--desktop": true,
	"--restart-client": true, "--force-quit-client": true, "--print": true, "-p": true,
	"exec": true, "app-server": true, "mcp": true, "mcp-server": true, "serve": true,
	"apply": true, "completion": true, "proto": true, "list": true, "adapters": true,
	"--plan": true, "--dry-run": true,
}

// hasNonSessionLaunchToken is the shared non-session token rule used by both tmux
// wrapping and command-title selection, so management invocations stay consistent.
func hasNonSessionLaunchToken(commandArgs []string) bool {
	for _, argument := range commandArgs {
		if nonSessionLaunchTokens[strings.ToLower(strings.TrimSpace(argument))] {
			return true
		}
	}
	return false
}

func shellJoin(values []string) string {
	quoted := make([]string, 0, len(values))
	for _, value := range values {
		quoted = append(quoted, "'"+strings.ReplaceAll(value, "'", `'\''`)+"'")
	}
	return strings.Join(quoted, " ")
}

func sanitizeTMUXPart(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	var builder strings.Builder
	for _, char := range value {
		if (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') || char == '-' || char == '_' || char == '.' {
			builder.WriteRune(char)
		}
	}
	return builder.String()
}
