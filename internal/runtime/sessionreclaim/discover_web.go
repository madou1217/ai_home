package sessionreclaim

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const (
	// webTerminalSocketPrefix 是 Web 终端 tmux server 的 socket 前缀
	// （webuiterminalapi/tmux.go 的 aih-web-<hash>）。
	webTerminalSocketPrefix = "aih-web-"
	// cliSessionSocketPrefix 是交互式 CLI 持久会话 tmux server 的 socket 前缀。
	cliSessionSocketPrefix = "aih-tmux-"
)

// discoverManagedTmuxSessions 枚举 AIH 自己创建的 Web 终端（aih-web-*）与
// 缺失注册表记录的 CLI 持久会话（aih-tmux-*）。
//
// 这些会话不写入或缺失 run/persistent-sessions 注册表，旧的回收器因此永远看不到它们；
// 这里把它们并入同一套四证据判定。
func discoverManagedTmuxSessions(ctx context.Context) []Session {
	if runtime.GOOS == "windows" {
		return nil
	}
	dir := tmuxSocketDir()
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	sessions := make([]Session, 0, len(entries))
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return sessions
		}
		name := entry.Name()
		provider := managedSocketProvider(name)
		if provider == "" {
			continue
		}
		fullPath := filepath.Join(dir, name)
		info, statErr := os.Lstat(fullPath)
		if statErr != nil || info.Mode()&os.ModeSocket == 0 {
			continue
		}
		// Use printable ASCII "|" instead of "\t": under launchd/systemd C locale,
		// tmux escapes TAB to "_", breaking tab-delimited parsing.
		output, runErr := runShort(ctx, "tmux", "-L", name, "list-sessions", "-F",
			"#{session_name}|#{session_activity}|#{session_created}")
		if runErr != nil {
			continue
		}
		for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
			fields := strings.Split(line, "|")
			if len(fields) < 3 {
				continue
			}
			sessionName := strings.TrimSpace(fields[0])
			if sessionName == "" {
				continue
			}
			activity := parseUnixSeconds(fields[1])
			if activity <= 0 {
				activity = parseUnixSeconds(fields[2])
			}
			cwd := ""
			if pathOutput, pathErr := runShort(ctx, "tmux", "-L", name, "display-message", "-p",
				"-t", sessionName, "#{pane_current_path}"); pathErr == nil {
				cwd = strings.TrimSpace(pathOutput)
			}
			updatedAt := int64(0)
			if activity > 0 {
				updatedAt = activity * 1000
			}
			sessions = append(sessions, Session{
				Provider:  provider,
				Socket:    name,
				Name:      sessionName,
				Cwd:       cwd,
				UpdatedAt: updatedAt,
			})
		}
	}
	return sessions
}

func managedSocketProvider(socket string) string {
	switch {
	case strings.HasPrefix(socket, webTerminalSocketPrefix):
		return "web-terminal"
	case strings.HasPrefix(socket, cliSessionSocketPrefix):
		provider := strings.TrimPrefix(socket, cliSessionSocketPrefix)
		if provider != "" {
			return provider
		}
	}
	return ""
}

// tmuxSocketDir 与 tmux 自身的规则一致：TMUX_TMPDIR 覆盖 /tmp；
// 隔离验收因此可以用独立目录，不触碰真实终端会话。
func tmuxSocketDir() string {
	base := strings.TrimSpace(os.Getenv("TMUX_TMPDIR"))
	if base == "" {
		base = "/tmp"
	}
	return filepath.Join(base, fmt.Sprintf("tmux-%d", os.Getuid()))
}

func parseUnixSeconds(value string) int64 {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return 0
	}
	seconds, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || seconds <= 0 {
		return 0
	}
	return seconds
}
