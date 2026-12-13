// Package codexlocks inspects process and writer-lock evidence. It never
// signals a process, changes locks, or caches ownership across operations.
package codexlocks

import (
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func Exists(ctx context.Context, pid int) bool {
	if pid <= 0 {
		return false
	}
	output, err := exec.CommandContext(ctx, "ps", "-o", "pid=", "-p", strconv.Itoa(pid)).Output()
	return err == nil && strings.TrimSpace(string(output)) != ""
}

func ParentPID(ctx context.Context, pid int) (int, error) {
	output, err := exec.CommandContext(ctx, "ps", "-o", "ppid=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(output)))
}

// Holders 用 lsof 找 flock 持有者；没有 lsof 或无人持有时返回空。
func Holders(ctx context.Context, lockPath string) []int {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "lsof", "-t", lockPath).Output()
	if err != nil {
		return nil
	}
	var pids []int
	for _, field := range strings.Fields(string(output)) {
		if pid, convErr := strconv.Atoi(field); convErr == nil && pid > 0 {
			pids = append(pids, pid)
		}
	}
	return pids
}

func IsThreadID(value string) bool {
	if len(value) != 36 || value[8] != '-' || value[13] != '-' || value[18] != '-' || value[23] != '-' {
		return false
	}
	for index, char := range value {
		if index == 8 || index == 13 || index == 18 || index == 23 {
			continue
		}
		if !((char >= '0' && char <= '9') || (char >= 'a' && char <= 'f') || (char >= 'A' && char <= 'F')) {
			return false
		}
	}
	return true
}

// HasAIHAncestor 只认“由 AIH 的 Codex 启动器/本地 app-server”
// 产生的进程；不能因为外层是 aih-go codebuddy/claude 就把用户在该终端里
// 手动启动的 native codex 也算成 aih 管理。
func HasAIHAncestor(ctx context.Context, pid int) bool {
	seen := make(map[int]bool)
	for current := pid; current > 1 && !seen[current]; {
		seen[current] = true
		command, err := exec.CommandContext(ctx, "ps", "-o", "command=", "-p", strconv.Itoa(current)).Output()
		if err != nil {
			return false
		}
		fields := strings.Fields(strings.TrimSpace(string(command)))
		if len(fields) > 0 {
			base := strings.ToLower(filepath.Base(strings.Trim(fields[0], "\"'")))
			switch base {
			case "aih-server":
				if strings.Contains(strings.ToLower(strings.Join(fields[1:], " ")), "codex") {
					return true
				}
			case "aih", "aih-go":
				for _, argument := range fields[1:] {
					token := strings.ToLower(strings.TrimSpace(argument))
					if token == "codex" || strings.Contains(token, "__codex") {
						return true
					}
				}
			}
		}
		parent, parentErr := ParentPID(ctx, current)
		if parentErr != nil || parent <= 0 {
			return false
		}
		current = parent
	}
	return false
}
