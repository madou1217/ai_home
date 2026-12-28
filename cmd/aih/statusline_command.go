package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/tmuxstatus"
)

const statuslineUsage = "用法：\n  aih statusline show [--json]                       查看当前生效配置（默认子命令）\n  aih statusline on | off                            开启/关闭会话底部状态栏（实时作用于活跃会话）\n  aih statusline preset default|plain                切换内置配色 / 无色纯文本预设\n  aih statusline interval <1..60>                    刷新间隔秒数（默认 3）\n  aih statusline template [--left <模板>] [--right <模板>]   自定义左/右模板（--left \"\" 恢复默认左）\n  aih statusline command <命令...>                    使用外部 statusLine 命令（Claude Code statusLine 协议）\n  aih statusline reset                               恢复出厂默认（内置精美布局，3s 刷新）\n\n模板变量（写入时字面 # 与 #{} 自动转义，可直接写 provider#{cli_id}）：\n  {provider} {provider_label} {cli_id} {account_id} {account_ref} {account_provider} {plan}\n  {session_id} {native_id} {session_id_short} {session_title} {title} {project} {cwd}\n  {model} {context_pct} {tokens} {usage} {state} {state_badge} {question}\n  {duration} {time} {gateway} {tmux_session} {tmux_socket}\n模板里可直接使用 tmux 颜色标签（如 #[fg=#89b4fa,bold]）或 ANSI 颜色。\n\n命令模式（与 provider/harness 的 statusLine 一致）：\n  stdin 收到 JSON：session_id、cwd、current_dir、workspace.current_dir、model.{id,display_name}，\n                  以及 aih.{provider,cli_id,account_ref,native_session_id,session_title,context_pct,...}。\n  stdout 支持：单行（放左侧，右侧用默认/模板右栏）、两行（第一行左、第二行右），\n              或 JSON {\"left\":\"...\",\"right\":\"...\"}；ANSI 颜色自动转成 tmux 颜色。\n  直接复用现有脚本示例：\n    aih statusline command ~/.codebuddy/statusline-command.sh\n"

// runStatuslineCommand handles the 'aih statusline ...' command from execute().
func runStatuslineCommand(ctx context.Context, arguments []string, runtime commandRuntime) (bool, error) {
	if len(arguments) == 0 || arguments[0] != "statusline" {
		return false, nil
	}
	args := arguments[1:]
	for _, a := range args {
		if a == "--help" || a == "-h" || a == "help" {
			_, _ = fmt.Fprint(runtime.stdout, statuslineUsage)
			return true, nil
		}
	}

	home, err := resolveAIHome(runtime)
	if err != nil {
		return true, err
	}
	dbPath, err := appstate.DatabasePath(home)
	if err != nil {
		return true, err
	}

	action := "show"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action = strings.ToLower(strings.TrimSpace(args[0]))
		args = args[1:]
	}

	switch action {
	case "show", "list", "ls":
		cfg, err := tmuxstatus.Load(ctx, dbPath)
		if err != nil {
			return true, err
		}
		jsonOut := false
		for _, a := range args {
			if a == "--json" {
				jsonOut = true
			}
		}
		if jsonOut {
			encoded, _ := json.MarshalIndent(cfg, "", "  ")
			_, _ = fmt.Fprintln(runtime.stdout, string(encoded))
			return true, nil
		}
		leftDesc := cfg.Left
		if leftDesc == "" {
			leftDesc = "(内置布局)"
		}
		rightDesc := cfg.Right
		if rightDesc == "" {
			rightDesc = "(内置布局)"
		}
		state := "on"
		if !cfg.Enabled {
			state = "off"
		}
		_, _ = fmt.Fprintf(runtime.stdout, "statusline: %s · theme=%s · type=%s · interval=%ds\n", state, cfg.Theme, cfg.Type, cfg.Interval)
		_, _ = fmt.Fprintf(runtime.stdout, "  left:   %s\n  right:  %s\n", leftDesc, rightDesc)
		if cfg.Type == tmuxstatus.TypeCommand {
			_, _ = fmt.Fprintf(runtime.stdout, "  command: %s\n", cfg.Command)
		}
		_, _ = fmt.Fprintln(runtime.stdout, "运行 aih statusline --help 查看模板变量与 statusLine 命令定制示例。")
		return true, nil

	case "on", "off":
		enabled := action == "on"
		cfg, err := tmuxstatus.Update(ctx, dbPath, func(c *tmuxstatus.Config) { c.Enabled = enabled })
		if err != nil {
			return true, err
		}
		applied := applyStatuslineToLiveSessions(ctx, home, cfg)
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] statusline 已%s（已同步 %d 个活跃会话）\n", actionLabel(enabled), applied)
		return true, nil

	case "preset":
		if len(args) != 1 || (args[0] != "default" && args[0] != "plain") {
			return true, errors.New("用法: aih statusline preset default|plain")
		}
		theme := args[0]
		cfg, err := tmuxstatus.Update(ctx, dbPath, func(c *tmuxstatus.Config) {
			*c = tmuxstatus.DefaultConfig()
			c.Theme = theme
		})
		if err != nil {
			return true, err
		}
		applied := applyStatuslineToLiveSessions(ctx, home, cfg)
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] statusline 已切换到 %s 预设（已同步 %d 个活跃会话）\n", theme, applied)
		return true, nil

	case "interval":
		if len(args) != 1 {
			return true, errors.New("用法: aih statusline interval <1..60>")
		}
		sec, err := strconv.Atoi(strings.TrimSpace(args[0]))
		if err != nil || sec < 1 || sec > 60 {
			return true, errors.New("interval 必须是 1..60 的整数秒")
		}
		cfg, err := tmuxstatus.Update(ctx, dbPath, func(c *tmuxstatus.Config) { c.Interval = sec })
		if err != nil {
			return true, err
		}
		applied := applyStatuslineToLiveSessions(ctx, home, cfg)
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] statusline 刷新间隔已设为 %ds（已同步 %d 个活跃会话）\n", sec, applied)
		return true, nil

	case "template":
		flags, positionals, err := parseStatuslineFlags(args, map[string]bool{"left": true, "right": true, "interval": true})
		if err != nil {
			return true, err
		}
		if len(positionals) > 0 {
			return true, fmt.Errorf("未知参数: %s", strings.Join(positionals, " "))
		}
		if len(flags) == 0 {
			return true, errors.New("template 至少需要 --left 或 --right（--left \"\" 恢复默认左栏）")
		}
		var interval int
		if raw, ok := flags["interval"]; ok {
			sec, convErr := strconv.Atoi(raw)
			if convErr != nil || sec < 1 || sec > 60 {
				return true, errors.New("--interval 必须是 1..60 的整数秒")
			}
			interval = sec
		}
		cfg, err := tmuxstatus.Update(ctx, dbPath, func(c *tmuxstatus.Config) {
			c.Type = tmuxstatus.TypeTemplate
			c.Enabled = true
			if v, ok := flags["left"]; ok {
				c.Left = v
			}
			if v, ok := flags["right"]; ok {
				c.Right = v
			}
			if interval > 0 {
				c.Interval = interval
			}
		})
		if err != nil {
			return true, err
		}
		applied := applyStatuslineToLiveSessions(ctx, home, cfg)
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] statusline 模板已保存（已同步 %d 个活跃会话）\n", applied)
		return true, nil

	case "command":
		flags, positionals, err := parseStatuslineFlags(args, map[string]bool{"cmd": true})
		if err != nil {
			return true, err
		}
		command := strings.TrimSpace(flags["cmd"])
		if command == "" {
			command = strings.TrimSpace(strings.Join(positionals, " "))
		}
		if command == "" {
			return true, errors.New("用法: aih statusline command '<命令>'（例如 aih statusline command ~/.codebuddy/statusline-command.sh）")
		}
		cfg, err := tmuxstatus.Update(ctx, dbPath, func(c *tmuxstatus.Config) {
			c.Type = tmuxstatus.TypeCommand
			c.Command = command
			c.Enabled = true
		})
		if err != nil {
			return true, err
		}
		sample := tmuxstatus.Data{
			Provider: "provider", ProviderLabel: "Provider", CLIID: "12",
			NativeID: "01234567-89ab-cdef-0123-456789abcdef", SessionTitle: "示例会话标题",
			Project: filepath.Base(mustGetwd()), Model: "model",
		}
		previewCtx, cancelPreview := context.WithTimeout(ctx, 1500*time.Millisecond)
		pl, pr, runErr := tmuxstatus.RunCommand(previewCtx, command, sample)
		cancelPreview()
		applied := applyStatuslineToLiveSessions(ctx, home, cfg)
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] statusline 命令已保存（已同步 %d 个活跃会话）\n", applied)
		if runErr != nil {
			_, _ = fmt.Fprintf(runtime.stdout, "[aih] 试跑提示: %v；会话中若命令失败将回落默认布局并在右侧显示 statusline ⚠。\n", runErr)
		} else {
			_, _ = fmt.Fprintf(runtime.stdout, "试跑预览（去样式）:\n  左: %s\n", stripTmuxStylesPreview(pl))
			if pr != "" {
				_, _ = fmt.Fprintf(runtime.stdout, "  右: %s\n", stripTmuxStylesPreview(pr))
			}
		}
		return true, nil

	case "reset":
		if err := tmuxstatus.Reset(ctx, dbPath); err != nil {
			return true, err
		}
		cfg := tmuxstatus.DefaultConfig()
		applied := applyStatuslineToLiveSessions(ctx, home, cfg)
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] statusline 已恢复默认（已同步 %d 个活跃会话）\n", applied)
		return true, nil
	}
	return true, fmt.Errorf("未知 statusline 子命令: %s（运行 aih statusline --help 查看用法）", action)
}

func actionLabel(enabled bool) string {
	if enabled {
		return "开启"
	}
	return "关闭"
}

func mustGetwd() string {
	wd, err := os.Getwd()
	if err != nil {
		return "/"
	}
	return wd
}

// parseStatuslineFlags supports --flag value and --flag=value.
func parseStatuslineFlags(args []string, valueFlags map[string]bool) (map[string]string, []string, error) {
	flags := map[string]string{}
	positionals := make([]string, 0)
	for i := 0; i < len(args); i++ {
		token := args[i]
		if !strings.HasPrefix(token, "--") {
			positionals = append(positionals, token)
			continue
		}
		body := strings.TrimPrefix(token, "--")
		name, inlineVal, hasInline := strings.Cut(body, "=")
		if !valueFlags[name] {
			return nil, nil, fmt.Errorf("不支持的旗标: --%s", name)
		}
		if hasInline {
			flags[name] = inlineVal
			continue
		}
		if i+1 >= len(args) {
			return nil, nil, fmt.Errorf("--%s 需要一个值", name)
		}
		i++
		flags[name] = args[i]
	}
	return flags, positionals, nil
}

func stripTmuxStylesPreview(value string) string {
	out := value
	for {
		start := strings.Index(out, "#[")
		if start < 0 {
			break
		}
		end := strings.IndexByte(out[start:], ']')
		if end < 0 {
			break
		}
		out = out[:start] + out[start+end+1:]
	}
	return strings.ReplaceAll(out, "##", "#")
}

// applyStatuslineToLiveSessions immediately updates tmux session-local options
// on already running aih-managed sessions and triggers a status-only redraw.
func applyStatuslineToLiveSessions(ctx context.Context, aiHomeDir string, cfg tmuxstatus.Config) int {
	exe, err := os.Executable()
	if err != nil {
		return 0
	}
	registry, err := persistent.NewRegistry(filepath.Join(aiHomeDir, "run"))
	if err != nil {
		return 0
	}
	listCtx, cancelList := context.WithTimeout(ctx, 2*time.Second)
	entries, err := registry.List(listCtx)
	cancelList()
	if err != nil {
		return 0
	}
	tmuxPath := resolveStatusTmuxPath()
	applied := 0
	for _, entry := range entries {
		if ctx.Err() != nil {
			break
		}
		if !strings.HasPrefix(entry.Socket, "aih-tmux-") || !strings.HasPrefix(entry.Session, "p-") {
			continue
		}
		windowLabel := ""
		if entry.CWD != "" {
			windowLabel = filepath.Base(filepath.Clean(entry.CWD))
		}
		// Invalidate snapshot cache first so the forced status redraw below
		// recomputes immediately with the new config (even inside freshWindow).
		tmuxstatus.RemoveCache(aiHomeDir, entry.Socket, entry.Session)
		optionArgs := tmuxstatus.SessionOptionArgs(cfg, exe, tmuxStatusCommand, aiHomeDir, entry.Socket, entry.Session, windowLabel)
		tmuxArgs := append([]string{"-L", entry.Socket}, optionArgs...)
		runCtx, cancelRun := context.WithTimeout(ctx, 1500*time.Millisecond)
		runErr := exec.CommandContext(runCtx, tmuxPath, tmuxArgs...).Run()
		cancelRun()
		if runErr != nil {
			continue
		}
		applied++
		if cfg.Enabled {
			refreshCtx, cancelRefresh := context.WithTimeout(ctx, 1200*time.Millisecond)
			refreshSocketStatusClients(refreshCtx, tmuxPath, entry.Socket)
			cancelRefresh()
		}
	}
	return applied
}

// refreshSocketStatusClients redraws only the status line on attached clients.
// refresh-client -t targets a client (not a session), so iterate client names.
func refreshSocketStatusClients(ctx context.Context, tmuxPath, socket string) {
	out, err := exec.CommandContext(ctx, tmuxPath, "-L", socket, "list-clients", "-F", "#{client_name}").Output()
	if err != nil {
		return
	}
	for _, client := range strings.Fields(string(out)) {
		if ctx.Err() != nil {
			return
		}
		_ = exec.CommandContext(ctx, tmuxPath, "-L", socket, "refresh-client", "-S", "-t", client).Run()
	}
}
