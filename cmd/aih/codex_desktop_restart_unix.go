//go:build !windows

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func findRunningCodexDesktop(ctx context.Context) []runningDesktopApp {
	scanCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(scanCtx, "ps", "-axo", "pid=,args=").Output()
	if err != nil {
		return nil
	}
	selfPID := os.Getpid()
	parentPID := os.Getppid()
	var found []runningDesktopApp
	for _, line := range strings.Split(string(out), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		space := strings.IndexAny(trimmed, " \t")
		if space <= 0 {
			continue
		}
		pid, convErr := strconv.Atoi(strings.TrimSpace(trimmed[:space]))
		if convErr != nil || pid <= 0 || pid == selfPID || pid == parentPID {
			continue
		}
		args := strings.TrimSpace(trimmed[space+1:])
		bundle, execPath, matched := matchCodexDesktopMacOrLinux(args)
		if !matched {
			continue
		}
		found = append(found, runningDesktopApp{
			PID:            pid,
			ExecutablePath: execPath,
			BundlePath:     bundle,
		})
	}
	return found
}

// matchCodexDesktopMacOrLinux 只匹配 ChatGPT.app / Codex.app 的主应用进程，
// 要求命令行以真实可执行绝对路径开头，排除 shell 参数命中以及
// Contents/Frameworks/ 或 Contents/Resources/ 下的 Helper 与内置 CLI 子进程。
func matchCodexDesktopMacOrLinux(args string) (bundlePath, execPath string, ok bool) {
	trimmed := strings.TrimSpace(args)
	if !strings.HasPrefix(trimmed, "/") {
		return "", "", false
	}
	lower := strings.ToLower(trimmed)
	for _, marker := range []string{"/chatgpt.app/contents/macos/", "/codex.app/contents/macos/"} {
		idx := strings.Index(lower, marker)
		if idx < 0 {
			continue
		}
		prefix := trimmed[:idx]
		// 排除位于其他 .app/Contents/ 内部的嵌套 Helper 或任何含引号/管道/分号的命令串。
		if strings.Contains(strings.ToLower(prefix), ".app/contents/") || strings.ContainsAny(prefix, "\"'|;&<>") {
			continue
		}
		bundle := trimmed[:idx+strings.Index(marker, "/contents/macos/")]
		rest := trimmed[idx+len(marker):]
		execName := rest
		if sp := strings.IndexAny(rest, " \t"); sp > 0 {
			execName = rest[:sp]
		}
		if execName == "" || strings.ContainsAny(execName, "/\"'|;&<>") {
			continue
		}
		candidateExec := bundle + "/Contents/MacOS/" + execName
		info, err := os.Stat(candidateExec)
		if err != nil || info.IsDir() {
			continue
		}
		return bundle, candidateExec, true
	}
	return "", "", false
}

func stopRunningCodexDesktop(ctx context.Context, apps []runningDesktopApp, force bool) error {
	pids := make([]int, 0, len(apps))
	for _, app := range apps {
		pids = append(pids, app.PID)
	}
	if force {
		for _, pid := range pids {
			if p, err := os.FindProcess(pid); err == nil {
				_ = p.Signal(syscall.SIGKILL)
			}
		}
		if !waitDesktopPIDsExit(pids, 8*time.Second) {
			return fmt.Errorf("force_quit_timeout")
		}
		return nil
	}
	for _, pid := range pids {
		if p, err := os.FindProcess(pid); err == nil {
			_ = p.Signal(syscall.SIGTERM)
		}
	}
	if waitDesktopPIDsExit(pids, 6*time.Second) {
		return nil
	}
	// 温和退出超时则回退强杀，保证 --restart-client 不被弹窗或挂起进程永久卡住。
	for _, pid := range pids {
		if p, err := os.FindProcess(pid); err == nil {
			_ = p.Signal(syscall.SIGKILL)
		}
	}
	if !waitDesktopPIDsExit(pids, 5*time.Second) {
		return fmt.Errorf("stop_timeout")
	}
	return nil
}
