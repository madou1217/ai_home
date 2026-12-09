package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/runtime/codexhooks"
	"github.com/madou1217/ai_home/internal/runtime/platform"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/apps"
)

type codexDesktopRestartResult struct {
	Restarted bool
	Launched  bool
	Target    string
	Message   string
}

type runningDesktopApp struct {
	PID            int
	ExecutablePath string
	BundlePath     string
}

type hostDesktopTargetSpec struct {
	ProviderID    string
	MacMarkers    []string
	LinuxExecs    []string
	WindowsProcs  []string
	InstalledRec  *apps.DesktopRecord
}

var desktopSandboxEnvKeys = map[string]bool{
	"CODEX_HOME":                    true,
	"CODEX_SQLITE_HOME":             true,
	"CODEX_ELECTRON_USER_DATA_PATH": true,
	"CLAUDE_CONFIG_DIR":             true,
	"CLAUDE_USER_DATA_DIR":          true,
	"AIH_HOME_DIR":                  true,
	"AIH_HOST_HOME":                 true,
	"AI_HOME_DIR":                   true,
	"AIH_SESSION_INTENT":            true,
	"XDG_CONFIG_HOME":               true,
	"XDG_DATA_HOME":                 true,
	"XDG_STATE_HOME":                true,
}

func restartCodexDesktopClient(ctx context.Context, aiHome, hostHome string, force bool) codexDesktopRestartResult {
	return restartHostDesktopClient(ctx, "codex", aiHome, hostHome, force)
}

func restartHostDesktopClient(ctx context.Context, providerID, aiHome, hostHome string, force bool) codexDesktopRestartResult {
	provider := strings.ToLower(strings.TrimSpace(providerID))
	spec := buildHostDesktopTargetSpec(ctx, provider, aiHome, hostHome)
	running := findRunningHostDesktop(ctx, spec)
	targetBundle := ""
	targetExec := ""
	if len(running) > 0 {
		targetBundle = running[0].BundlePath
		targetExec = running[0].ExecutablePath
		if err := stopRunningCodexDesktop(ctx, running, force); err != nil {
			return codexDesktopRestartResult{
				Target:  firstNonEmptyString(targetBundle, targetExec),
				Message: fmt.Sprintf("%s 桌面端关闭超时或失败（%v），请手动重启客户端。", provider, err),
			}
		}
	}

	if targetBundle == "" && targetExec == "" && spec.InstalledRec != nil {
		targetBundle = strings.TrimSpace(spec.InstalledRec.BundlePath)
		targetExec = strings.TrimSpace(spec.InstalledRec.ExecutablePath)
		if targetBundle == "" && runtime.GOOS == "darwin" {
			targetBundle = strings.TrimSpace(spec.InstalledRec.DisplayPath)
		}
	}
	launchTarget := firstNonEmptyString(targetBundle, targetExec)
	if launchTarget == "" {
		return codexDesktopRestartResult{
			Message: fmt.Sprintf("未找到本地 %s 桌面端；请先安装或手动打开一次后再试 --restart-client。", provider),
		}
	}

	launchEnv := buildHostDesktopLaunchEnv(provider, aiHome, hostHome)
	if err := launchCodexDesktop(ctx, targetBundle, targetExec, launchEnv); err != nil {
		return codexDesktopRestartResult{
			Target:  launchTarget,
			Message: fmt.Sprintf("%s 桌面端拉起失败（%s）: %v", provider, launchTarget, err),
		}
	}
	if len(running) > 0 {
		return codexDesktopRestartResult{
			Restarted: true,
			Target:    launchTarget,
			Message:   fmt.Sprintf("Restarted local %s desktop client (%s).", provider, filepath.Base(launchTarget)),
		}
	}
	return codexDesktopRestartResult{
		Launched: true,
		Target:   launchTarget,
		Message:  fmt.Sprintf("Launched local %s desktop client (%s).", provider, filepath.Base(launchTarget)),
	}
}

func buildHostDesktopTargetSpec(ctx context.Context, providerID, aiHome, hostHome string) hostDesktopTargetSpec {
	spec := hostDesktopTargetSpec{
		ProviderID: providerID,
		InstalledRec: apps.FindDesktopClientRecord(ctx, providerID, apps.Options{
			AIHomeDir:   aiHome,
			HostHomeDir: hostHome,
		}),
	}
	var def *providers.DesktopClient
	if pdef, found := lookupProviderDefinition(providerID); found && pdef.CLI != nil {
		def = pdef.CLI.DesktopClient
	}
	addUniqueLower := func(dst *[]string, value string) {
		trimmed := strings.ToLower(strings.TrimSpace(value))
		if trimmed == "" {
			return
		}
		for _, existing := range *dst {
			if existing == trimmed {
				return
			}
		}
		*dst = append(*dst, trimmed)
	}
	if def != nil {
		if def.MacOS != nil {
			for _, p := range def.MacOS.PathIncludes {
				addUniqueLower(&spec.MacMarkers, p)
			}
			for _, bundle := range def.MacOS.BundleNames {
				if b := strings.TrimSpace(bundle); b != "" {
					addUniqueLower(&spec.MacMarkers, "/"+b+"/contents/macos/")
				}
			}
		}
		if def.Linux != nil {
			for _, name := range def.Linux.ExecNames {
				addUniqueLower(&spec.LinuxExecs, name)
			}
		}
		if def.Windows != nil {
			for _, name := range def.Windows.ProcessNames {
				addUniqueLower(&spec.WindowsProcs, name)
			}
			for _, name := range def.Windows.ExecNames {
				addUniqueLower(&spec.WindowsProcs, name)
			}
		}
	}
	if spec.InstalledRec != nil {
		bundle := firstNonEmptyString(spec.InstalledRec.BundlePath, spec.InstalledRec.DisplayPath)
		if strings.HasSuffix(strings.ToLower(bundle), ".app") {
			addUniqueLower(&spec.MacMarkers, "/"+filepath.Base(bundle)+"/contents/macos/")
		}
		if execPath := strings.TrimSpace(spec.InstalledRec.ExecutablePath); execPath != "" {
			addUniqueLower(&spec.LinuxExecs, filepath.Base(execPath))
			addUniqueLower(&spec.WindowsProcs, filepath.Base(execPath))
		}
	}
	return spec
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func buildHostDesktopLaunchEnv(providerID, aiHome, hostHome string) []string {
	raw := os.Environ()
	filtered := make([]string, 0, len(raw)+4)
	for _, entry := range raw {
		idx := strings.IndexByte(entry, '=')
		if idx <= 0 {
			continue
		}
		key := strings.ToUpper(strings.TrimSpace(entry[:idx]))
		if desktopSandboxEnvKeys[key] {
			continue
		}
		filtered = append(filtered, entry)
	}
	if hostHome != "" && runtime.GOOS != "windows" {
		filtered = replaceEnv(filtered, "HOME", hostHome)
	}
	if providerID == "codex" && runtime.GOOS == "darwin" && strings.TrimSpace(aiHome) != "" {
		for k, v := range codexhooks.ReadDesktopLaunchEnv(aiHome) {
			if strings.TrimSpace(k) != "" {
				filtered = replaceEnv(filtered, k, v)
			}
		}
	}
	return filtered
}

func launchCodexDesktop(ctx context.Context, bundlePath, execPath string, env []string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		target := firstNonEmptyString(bundlePath, execPath)
		if target == "" {
			return fmt.Errorf("desktop executable unavailable")
		}
		// open -a 通过 LaunchServices 以干净宿主环境拉起 .app。
		cmd = exec.CommandContext(ctx, "open", "-a", target)
	default:
		if execPath == "" {
			return fmt.Errorf("desktop executable unavailable")
		}
		cmd = exec.Command(execPath)
	}
	cmd.Env = env
	if err := cmd.Start(); err != nil {
		return err
	}
	if runtime.GOOS == "darwin" {
		return cmd.Wait()
	}
	if cmd.Process != nil {
		_ = cmd.Process.Release()
	}
	return nil
}

func waitDesktopPIDsExit(pids []int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		alive := false
		for _, pid := range pids {
			if pid > 0 && platform.ProcessAlive(pid) {
				alive = true
				break
			}
		}
		if !alive {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}
