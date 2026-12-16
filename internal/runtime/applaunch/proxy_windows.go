//go:build windows

package applaunch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"github.com/madou1217/ai_home/application/launcher"
	"golang.org/x/sys/windows"
)

const (
	createSuspended      = 0x00000004
	processSuspendResume = 0x0800
)

var (
	ntdllDLL        = syscall.NewLazyDLL("ntdll.dll")
	ntResumeProcess = ntdllDLL.NewProc("NtResumeProcess")
)

// resumeProcess resumes a process created with CREATE_SUSPENDED. Go's
// os/exec closes the initial thread handle, so NtResumeProcess is used.
func resumeProcess(pid int) error {
	handle, err := syscall.OpenProcess(processSuspendResume, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("打开挂起进程失败: %w", err)
	}
	defer syscall.CloseHandle(handle)
	status, _, callErr := ntResumeProcess.Call(uintptr(handle))
	if status != 0 {
		return fmt.Errorf("恢复挂起进程失败 (ntstatus=0x%x): %v", status, callErr)
	}
	return nil
}

func openWithProxy(ctx context.Context, app launcher.App, mode ProxyMode, proxyURL string, options ProxyOptions) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	target := strings.TrimSpace(app.Path)
	if target == "" {
		return errors.New("应用缺少可启动路径")
	}

	if options.HoldFor != nil && NeedsWindowsShell(app) {
		return errors.New("此 Windows 应用无法在启动前挂载严格隔离，未启动")
	}
	// A packaged ...!App is a generic activation ID, not an image name.
	// COM cannot carry the launcher's proxy environment or startup guard.
	if options.Activation != nil && proxyURL == "" && app.Kind == launcher.KindUWP &&
		strings.HasPrefix(strings.ToLower(target), `shell:appsfolder\`) && strings.Contains(target, "!") {
		return activatePackage(target, options.Activation)
	}
	arguments := []string{}
	if mode == ProxyModeChromium && proxyURL != "" {
		if err := ensureProfileDir(options.ProfileDir); err != nil {
			return err
		}
		arguments = chromiumArguments(proxyURL, options.ProfileDir, options.ExtraArgs)
	}
	shellTarget := strings.HasPrefix(strings.ToLower(target), "shell:appsfolder\\") ||
		strings.HasSuffix(strings.ToLower(target), ".lnk")
	var command *exec.Cmd
	switch {
	case shellTarget && mode == ProxyModeChromium && proxyURL != "":
		// shell:AppsFolder 与 .lnk 都不能透传 Chromium 参数：必须解析真实
		// chrome.exe/msedge.exe 再带上 --proxy-server 与独立 profile。
		executable := resolveChromiumExecutable(app)
		if executable == "" {
			return errors.New("无法定位浏览器可执行文件，代理参数无法生效")
		}
		command = exec.Command(executable, arguments...)
	case shellTarget:
		// The shell cannot carry a caller's per-process environment. Never
		// run catalog strings through cmd.exe or report proxy success here.
		if proxyURL != "" {
			return ErrSystemNetwork
		}
		return openApp(ctx, app)
	default:
		command = exec.Command(target, arguments...)
	}
	// SW_HIDE also hides GUI windows (including Character Map). Only the
	// background server and proxy children should request hidden startup.
	if options.HoldFor != nil {
		command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createSuspended}
	}
	command.Env = windowsLaunchEnvironment(proxyURL)
	if err := command.Start(); err != nil {
		return err
	}
	pid := command.Process.Pid
	// Capture the generation before starting Wait. The process handle held by
	// os/exec prevents PID reuse here. Keep Chromium's profile handoff matching.
	if options.Activation != nil && mode != ProxyModeChromium {
		if handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid)); err == nil {
			var created, exited, kernel, user windows.Filetime
			if windows.GetProcessTimes(handle, &created, &exited, &kernel, &user) == nil {
				*options.Activation = Activation{PID: pid, StartedMicro: created.Nanoseconds() / 1000, Image: command.Path}
			}
			windows.CloseHandle(handle)
		}
	}
	if options.HoldFor != nil {
		err := options.HoldFor(pid)
		if err == nil {
			err = resumeProcess(pid)
		}
		if err != nil {
			_ = command.Process.Kill()
			_ = command.Wait()
			return err
		}
	}
	go func() { _ = command.Wait() }()
	return nil
}

// windowsLaunchEnvironment replaces any inherited proxy variables with the
// per-instance values. Windows environment variables are case-insensitive, so
// appending a second HTTP_PROXY would leave the effective value undefined.
func windowsLaunchEnvironment(proxyURL string) []string {
	entries := os.Environ()
	overrides := ProxyEnvironment(proxyURL)
	blocked := map[string]struct{}{
		"HTTP_PROXY": {}, "HTTPS_PROXY": {}, "ALL_PROXY": {}, "NO_PROXY": {},
		"AIH_SERVER_MANAGEMENT_KEY": {}, "AIH_GATEWAY_API_KEY": {},
	}
	filtered := make([]string, 0, len(entries)+len(overrides))
	for _, entry := range entries {
		key, _, ok := strings.Cut(entry, "=")
		if ok {
			if _, drop := blocked[strings.ToUpper(key)]; drop {
				continue
			}
		}
		filtered = append(filtered, entry)
	}
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY"} {
		if value := overrides[key]; value != "" {
			filtered = append(filtered, key+"="+value)
		}
	}
	return filtered
}
