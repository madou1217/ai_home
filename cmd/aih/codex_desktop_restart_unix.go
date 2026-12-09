//go:build !windows

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func findRunningHostDesktop(ctx context.Context, spec hostDesktopTargetSpec) []runningDesktopApp {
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
		bundle, execPath, matched := matchHostDesktopUnix(args, spec)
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

// matchHostDesktopUnix 只匹配主桌面应用进程：
//   - macOS：要求命令行以真实绝对可执行路径开头并命中对应 .app/Contents/MacOS/，
//     排除 shell 参数命中以及 Contents/Frameworks/ 或 Contents/Resources/ 下的 Helper 子进程。
//   - Linux：匹配可执行文件名且排除 Electron --type= 渲染/工具子进程。
func matchHostDesktopUnix(args string, spec hostDesktopTargetSpec) (bundlePath, execPath string, ok bool) {
	trimmed := strings.TrimSpace(args)
	if !strings.HasPrefix(trimmed, "/") {
		return "", "", false
	}
	lower := strings.ToLower(trimmed)
	if runtime.GOOS == "darwin" {
		for _, marker := range spec.MacMarkers {
			idx := strings.Index(lower, marker)
			if idx < 0 {
				continue
			}
			prefix := trimmed[:idx]
			if strings.Contains(strings.ToLower(prefix), ".app/contents/") || strings.ContainsAny(prefix, "\"'|;&<>") {
				continue
			}
			// 排除 Electron 渲染/GPU/Utility 子进程，只关闭主应用进程。
			if strings.Contains(lower, " --type=") {
				continue
			}
			macOSOffset := strings.Index(marker, "/contents/macos/")
			if macOSOffset < 0 {
				continue
			}
			bundle := trimmed[:idx+macOSOffset]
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
	if strings.Contains(lower, " --type=") {
		return "", "", false
	}
	candidateExec := trimmed
	if sp := strings.IndexAny(trimmed, " \t"); sp > 0 {
		candidateExec = trimmed[:sp]
	}
	base := strings.ToLower(filepath.Base(candidateExec))
	for _, want := range spec.LinuxExecs {
		if base == want {
			if info, err := os.Stat(candidateExec); err == nil && !info.IsDir() {
				return "", candidateExec, true
			}
		}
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
