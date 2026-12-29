package autostart

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const ProxyServiceLabel = "com.meadeo.ai_home.proxy"

// ErrInvalidServiceAction 表示请求了未支持的服务生命周期动作。
var ErrInvalidServiceAction = errors.New("autostart_invalid_action")

// ErrServiceUnitMissing 表示目标服务尚未安装服务单元文件，无法启动。
var ErrServiceUnitMissing = errors.New("autostart_unit_missing")

// ServiceControlInfo 是跨平台常驻服务的统一运行与自启状态。
type ServiceControlInfo struct {
	Status
	Platform         string `json:"platform"`
	Running          bool   `json:"running"`
	AutoStartEnabled bool   `json:"autoStartEnabled"`
	UnitKind         string `json:"unitKind"`
}

// InspectService 读取 OS 服务管理器状态并合并自启开关状态，不修改任何运行状态。
func InspectService(ctx context.Context, options Options) (ServiceControlInfo, error) {
	options, err := normalizeBase(options)
	if err != nil {
		return ServiceControlInfo{}, err
	}
	st, err := StatusFor(ctx, options)
	if err != nil {
		return ServiceControlInfo{}, err
	}
	return serviceControlInfoFrom(ctx, options, st), nil
}

func serviceControlInfoFrom(ctx context.Context, options Options, st Status) ServiceControlInfo {
	platform := runtime.GOOS
	running := st.PID > 0
	if platform == "linux" && st.Loaded {
		running = true
	}
	return ServiceControlInfo{
		Status:           st,
		Platform:         platform,
		Running:          running,
		AutoStartEnabled: autoStartEnabledFor(ctx, options, st),
		UnitKind:         unitKindForPlatform(platform, st),
	}
}

func unitKindForPlatform(platform string, st Status) string {
	switch platform {
	case "darwin":
		return "plist"
	case "linux":
		return "systemd-unit"
	case "windows":
		switch st.Backend {
		case "windows-scm":
			return "windows-scm"
		case "windows-startup-folder":
			return "windows-startup-script"
		default:
			return "windows-schtasks"
		}
	default:
		return st.Backend
	}
}

func autoStartEnabledFor(ctx context.Context, options Options, st Status) bool {
	kind := unitKindForPlatform(runtime.GOOS, st)
	switch runtime.GOOS {
	case "darwin":
		raw, err := run(ctx, launchctlBinary(options), "print-disabled", launchdDomain())
		if err != nil {
			return st.Installed
		}
		return !parseLaunchdDisabled(string(raw), options.Label)
	case "linux":
		raw, err := run(ctx, "systemctl", "--user", "is-enabled", options.Label+".service")
		if err != nil {
			return false
		}
		text := strings.ToLower(strings.TrimSpace(string(raw)))
		return text == "enabled" || text == "enabled-runtime"
	case "windows":
		switch kind {
		case "windows-scm":
			raw, err := run(ctx, "sc.exe", "qc", options.Label)
			if err != nil {
				return false
			}
			return parseSCMStartTypeAuto(string(raw))
		case "windows-startup-script":
			return parseStartupScriptEnabled(windowsStartupScriptPath(options))
		default:
			raw, err := run(ctx, "schtasks", "/Query", "/TN", options.Label, "/XML")
			if err != nil {
				return st.Installed
			}
			return parseSchtasksEnabledXML(string(raw))
		}
	default:
		return st.Installed
	}
}

// parseLaunchdDisabled 解析 launchctl print-disabled 输出；未列出的 label 默认为启用自启。
func parseLaunchdDisabled(raw, label string) bool {
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		quoted := strconv.Quote(label) + " =>"
		if !strings.HasPrefix(line, quoted) {
			continue
		}
		value := strings.TrimSpace(strings.TrimPrefix(line, quoted))
		return value == "disabled" || value == "true" || value == "1"
	}
	return false
}

func parseSchtasksEnabledXML(raw string) bool {
	decoder := xml.NewDecoder(strings.NewReader(raw))
	for {
		tok, err := decoder.Token()
		if err != nil {
			return false
		}
		if se, ok := tok.(xml.StartElement); ok && strings.EqualFold(se.Name.Local, "Enabled") {
			var val string
			if err := decoder.DecodeElement(&val, &se); err != nil {
				return true
			}
			return !strings.EqualFold(strings.TrimSpace(val), "false")
		}
	}
}

func parseSCMStartTypeAuto(raw string) bool {
	// START_TYPE 数值与语言无关：2 = AUTO_START，3 = DEMAND_START，4 = DISABLED。
	for _, line := range strings.Split(raw, "\n") {
		if !strings.Contains(line, "START_TYPE") {
			continue
		}
		idx := strings.Index(line, ":")
		if idx < 0 {
			continue
		}
		parts := strings.Fields(line[idx+1:])
		if len(parts) > 0 {
			return parts[0] == "2"
		}
	}
	return false
}

// ControlService 执行非破坏性的服务生命周期操作：start / stop / restart / enable / disable。
// 绝不删除服务单元文件；彻底卸载仍由 Uninstall 显式负责。
func ControlService(ctx context.Context, options Options, action string) (ServiceControlInfo, error) {
	options, err := normalizeBase(options)
	if err != nil {
		return ServiceControlInfo{}, err
	}
	if err := rejectProjectedHome(options); err != nil {
		return ServiceControlInfo{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	switch strings.ToLower(strings.TrimSpace(action)) {
	case "start":
		err = startServiceManaged(ctx, options)
	case "stop":
		err = stopServiceManaged(ctx, options)
	case "restart":
		if err = stopServiceManaged(ctx, options); err == nil {
			err = startServiceManaged(ctx, options)
		}
	case "enable":
		err = setAutoStartManaged(ctx, options, true)
	case "disable":
		err = setAutoStartManaged(ctx, options, false)
	default:
		return ServiceControlInfo{}, fmt.Errorf("%w: %s（支持 start/stop/restart/enable/disable）", ErrInvalidServiceAction, action)
	}
	if err != nil {
		return ServiceControlInfo{}, err
	}
	return InspectService(ctx, options)
}

func startServiceManaged(ctx context.Context, options Options) error {
	switch runtime.GOOS {
	case "darwin":
		return startLaunchdService(ctx, options)
	case "linux":
		_, _ = run(ctx, "systemctl", "--user", "daemon-reload")
		if _, err := run(ctx, "systemctl", "--user", "start", options.Label+".service"); err != nil {
			return err
		}
		return waitServiceRunning(ctx, options, true, 8*time.Second)
	case "windows":
		_ = setAutoStartManaged(ctx, options, true)
		if err := Start(ctx, options); err != nil {
			return err
		}
		return nil
	default:
		return ErrUnsupportedPlatform
	}
}

// startLaunchdService 启动非主服务的 launchd 作业：处理过 disable 或未加载（bootout 后）的情况。
func startLaunchdService(ctx context.Context, options Options) error {
	target := launchdDomain() + "/" + options.Label
	_, _ = run(ctx, launchctlBinary(options), "enable", target)
	if !ServiceJobLoaded(ctx, options.Label) {
		plist := plistPath(options)
		if info, err := os.Stat(plist); err != nil || info.IsDir() {
			return fmt.Errorf("%w: %s（请先安装常驻服务）", ErrServiceUnitMissing, plist)
		}
		if _, err := run(ctx, launchctlBinary(options), "bootstrap", launchdDomain(), plist); err != nil {
			return err
		}
	}
	if pids := launchdPIDs(ctx, target); len(pids) == 0 {
		if _, err := run(ctx, launchctlBinary(options), "kickstart", target); err != nil {
			return err
		}
	}
	return waitServiceRunning(ctx, options, true, 8*time.Second)
}

func stopServiceManaged(ctx context.Context, options Options) error {
	switch runtime.GOOS {
	case "darwin":
		target := launchdDomain() + "/" + options.Label
		if !ServiceJobLoaded(ctx, options.Label) {
			return nil
		}
		if _, err := run(ctx, launchctlBinary(options), "bootout", target); err != nil {
			return err
		}
		pids := launchdPIDs(ctx, target)
		waitProcessExit(pids, 6*time.Second)
		return nil
	case "linux":
		if _, err := run(ctx, "systemctl", "--user", "stop", options.Label+".service"); err != nil {
			return err
		}
		return waitServiceRunning(ctx, options, false, 8*time.Second)
	case "windows":
		return Stop(ctx, options)
	default:
		return ErrUnsupportedPlatform
	}
}

func setAutoStartManaged(ctx context.Context, options Options, enabled bool) error {
	switch runtime.GOOS {
	case "darwin":
		flag := "enable"
		if !enabled {
			flag = "disable"
		}
		target := launchdDomain() + "/" + options.Label
		_, err := run(ctx, launchctlBinary(options), flag, target)
		return err
	case "linux":
		verb := "enable"
		if !enabled {
			verb = "disable"
		}
		_, err := run(ctx, "systemctl", "--user", verb, options.Label+".service")
		return err
	case "windows":
		st, _ := statusWindows(options)
		kind := unitKindForPlatform("windows", st)
		switch kind {
		case "windows-scm":
			startType := "auto"
			if !enabled {
				startType = "demand"
			}
			_, err := run(ctx, "sc.exe", "config", options.Label, "start=", startType)
			return err
		case "windows-startup-script":
			return setStartupScriptEnabled(windowsStartupScriptPath(options), enabled)
		default:
			flag := "/ENABLE"
			if !enabled {
				flag = "/DISABLE"
			}
			_, err := run(ctx, "schtasks", "/Change", "/TN", options.Label, flag)
			return err
		}
	default:
		return ErrUnsupportedPlatform
	}
}

func waitServiceRunning(ctx context.Context, options Options, wantRunning bool, budget time.Duration) error {
	deadline := time.Now().Add(budget)
	var lastErr error
	for {
		st, err := StatusFor(ctx, options)
		if err == nil {
			lastErr = nil
			running := st.PID > 0 || (runtime.GOOS == "linux" && st.Loaded)
			if running == wantRunning {
				return nil
			}
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			if lastErr != nil {
				return lastErr
			}
			return fmt.Errorf("服务状态未在 %s 内收敛到 running=%t", budget, wantRunning)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func windowsStartupScriptPath(options Options) string {
	_, _, _, startupScript, _, _ := windowsPaths(options)
	return startupScript
}

func parseStartupScriptEnabled(activePath string) bool {
	if _, err := os.Stat(activePath); err == nil {
		return true
	}
	if _, err := os.Stat(activePath + ".disabled"); err == nil {
		return false
	}
	return false
}

func setStartupScriptEnabled(activePath string, enabled bool) error {
	from, to := activePath, activePath+".disabled"
	if enabled {
		from, to = to, from
	}
	if _, err := os.Stat(from); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return os.Rename(from, to)
}
