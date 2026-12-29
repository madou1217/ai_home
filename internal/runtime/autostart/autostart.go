// Package autostart installs and removes the AI Home background service.
//
// It owns the launchd plist on macOS and the systemd user unit on Linux. The
// installed service always runs the Go aih-server directly; Node is not part of
// the service command.
package autostart

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/projectedhome"
)

const (
	DefaultLabel   = "com.meadeo.ai_home"
	commandTimeout = 30 * time.Second
	// launchdShutdownWait 覆盖 plist 里的 ExitTimeOut（12s）加余量：旧进程还在
	// 退出时 launchd 会拒绝注册同名作业（Bootstrap failed: 5: Input/output error）。
	launchdShutdownWait = 40 * time.Second
	// launchdBootstrapWindow 是 bootstrap 的重试窗口，给 launchd 回收旧作业留时间。
	launchdBootstrapWindow = 20 * time.Second
)

var ErrUnsupportedPlatform = errors.New("autostart_platform_unsupported")

// ErrServiceLabelRequired 表示调用方没给出服务 label，无法定位受管作业。
var ErrServiceLabelRequired = errors.New("autostart_label_required")

// ErrSCMAccessDenied 表示当前 Windows 进程缺少管理员权限，无法操作 Windows SCM。
var ErrSCMAccessDenied = errors.New("autostart_windows_scm_access_denied")

// ServiceRestartCommand 是"在受管服务内重启进程"的唯一实现点，避免平台事实
// 在多个包里各推导一遍。
//
//   - macOS：`launchctl kickstart -k <target>`。它在**同一作业内**原子替换进程，
//     不存在先注销再注册的窗口。作为对比，`launchctl bootout` 是异步的（实测 9ms
//     返回），旧进程仍按 ExitTimeOut 存活最长 12s，这期间 `bootstrap` 必定返回
//     "Bootstrap failed: 5: Input/output error"。
//   - Linux：`systemctl --user restart <unit>`，本身就在同一 unit 内重启。
func ServiceRestartCommand(label string) (string, []string, error) {
	label = strings.TrimSpace(label)
	if label == "" {
		return "", nil, ErrServiceLabelRequired
	}
	switch runtime.GOOS {
	case "darwin":
		return "launchctl", []string{"kickstart", "-k", launchdDomain() + "/" + label}, nil
	case "linux":
		return "systemctl", []string{"--user", "restart", label + ".service"}, nil
	default:
		return "", nil, ErrUnsupportedPlatform
	}
}

// Start 在受管服务已安装但进程未运行时把它拉起来（重启的后半段）。
// 与 Install 分开：Install 会重建 plist/unit，Start 只负责启动。
func Start(ctx context.Context, options Options) error {
	options, err := normalizeBase(options)
	if err != nil {
		return err
	}
	if err := rejectProjectedHome(options); err != nil {
		return err
	}
	switch runtime.GOOS {
	case "darwin":
		if options.Role == RoleClipboard {
			_, err := startClipboardLaunchd(ctx, options, false)
			return err
		}
		if options.Role == RoleServer || (options.Role == "" && options.Label == DefaultLabel) {
			return startServerLaunchd(ctx, launchdDomain()+"/"+options.Label)
		}
		return startLaunchdService(ctx, options)
	case "linux":
		_, err := run(ctx, "systemctl", "--user", "start", options.Label+".service")
		return err
	case "windows":
		if !options.PreferTaskScheduler {
			if handled, err := tryStartWindowsSCM(ctx, options); handled {
				return err
			}
		}
		_, err := run(ctx, "schtasks", "/Run", "/TN", options.Label)
		return err
	default:
		return ErrUnsupportedPlatform
	}
}

// The managed process can be an app wrapper. On graceful restart its child
// disappears first. A plain kickstart can then succeed against the outgoing
// wrapper, which exits with code 0 and is not relaunched by KeepAlive. Recheck
// and kick only a vacant job. Never use -k here: a successor may already run.
func startServerLaunchd(ctx context.Context, target string) error {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var lastErr error
	var lastPID int
	var since time.Time
	for {
		pids := launchdPIDs(ctx, target)
		if len(pids) == 0 {
			lastPID = 0
			_, lastErr = run(ctx, "launchctl", "kickstart", target)
		} else if pids[0] != lastPID {
			lastPID, since = pids[0], time.Now()
		} else if time.Since(since) >= 400*time.Millisecond {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.Join(ctx.Err(), lastErr)
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// ServiceJobLoaded 判断 label 是否已在服务管理器注册。平台差异收敛在这里，
// 调用方（CLI 重启、WebUI 重启按钮）不需要各自 switch。
func ServiceJobLoaded(ctx context.Context, label string) bool {
	label = strings.TrimSpace(label)
	if label == "" {
		return false
	}
	switch runtime.GOOS {
	case "darwin":
		_, err := run(ctx, "launchctl", "print", launchdDomain()+"/"+label)
		return err == nil
	case "linux":
		_, err := run(ctx, "systemctl", "--user", "cat", label+".service")
		return err == nil
	default:
		return false
	}
}

type Options struct {
	Role         ServiceRole
	Label        string
	Home         string
	HostHome     string
	ServerBinary string
	WebDir       string
	LogFile      string
	// Args 非空时完全替代默认的 aih-server 启动参数（不含可执行文件本身）。
	Args []string
	// Env 是额外的服务环境变量；同名标准变量（HOME/PATH/AIH_HOME_DIR）会被覆盖。
	Env map[string]string
	// Description 用于 systemd unit；空值保持服务器默认文案。
	Description string
	// WorkingDir 是服务工作目录；空值使用可执行文件目录。
	WorkingDir string
	// NodeDependency 仅在安装且服务 PATH 缺少 node 时查询目标数据目录。
	// 返回需要 node 的已启用插件名；空串表示不需要。其他服务不注入此依赖。
	NodeDependency func(context.Context, string) (string, error)
	// NodeBinary 是显式指定的 node 可执行文件绝对路径；为空时只通过 PATH 解析。
	// 显式指定时会把其目录补进服务 PATH，保证运行时仍能执行 node。
	NodeBinary string
	// PreferTaskScheduler 在 Windows 上跳过 SCM 直接使用计划任务（schtasks）。
	PreferTaskScheduler bool
}

// ErrProjectedHome 表示操作目标位于账号投影或临时登录 HOME。
// 投影 HOME 的 Library 常被软链到宿主，且在投影 HOME 下运行服务会误用空库接管端口。
var ErrProjectedHome = errors.New("autostart_projected_home_refused")

// ErrNodeUnavailable 表示服务需要 node，但服务 PATH 无法解析到它。
var ErrNodeUnavailable = errors.New("autostart_node_unavailable")

type Status struct {
	Supported bool   `json:"supported"`
	Installed bool   `json:"installed"`
	Loaded    bool   `json:"loaded"`
	File      string `json:"file,omitempty"`
	Label     string `json:"label"`
	// PID 是服务管理器当前托管的进程号；0 表示拿不到（例如未运行）。
	// 调用方用它校验"端口上应答的进程"就是本次拉起的那个，避免假成功。
	PID int `json:"pid,omitempty"`
	// Strategy 记录本次安装实际走的路径，便于排查"重启为什么慢/为什么卡"：
	// in_place = 同一作业内重启进程；reinstall = 注销后重新注册。
	Strategy string `json:"strategy,omitempty"`
	// Backend 记录底层服务管理器（launchd / systemd-user / windows-scm / windows-schtasks / windows-startup-folder）。
	Backend string `json:"backend,omitempty"`
	// LingerEnabled 仅在 Linux systemd --user 下有意义，反映 loginctl Linger 状态。
	LingerEnabled *bool  `json:"lingerEnabled,omitempty"`
	LingerStatus  string `json:"lingerStatus,omitempty"`
	// Remediation 在服务配置存在可修复隐患（如 Linux linger 关闭）时给出明确修复命令。
	Remediation string `json:"remediation,omitempty"`
}

// normalizeBase 归一化 status/stop/restart 也需要的字段，但不要求
// ServerBinary 存在：这些动作按 label/pid 操作，二进制解析失败不应让
// 诊断入口跟着失效。
func normalizeBase(options Options) (Options, error) {
	if strings.TrimSpace(options.Label) == "" {
		options.Label = DefaultLabel
	}
	if strings.TrimSpace(options.Home) == "" || strings.TrimSpace(options.HostHome) == "" {
		return options, errors.New("autostart_home_required")
	}
	home, err := filepath.Abs(options.Home)
	if err != nil {
		return options, err
	}
	hostHome, err := filepath.Abs(options.HostHome)
	if err != nil {
		return options, err
	}
	options.Home = filepath.Clean(home)
	options.HostHome = filepath.Clean(hostHome)
	if server := strings.TrimSpace(options.ServerBinary); server != "" {
		abs, err := filepath.Abs(server)
		if err != nil {
			return options, err
		}
		options.ServerBinary = filepath.Clean(abs)
	}
	if strings.TrimSpace(options.WebDir) != "" {
		webDir, err := filepath.Abs(options.WebDir)
		if err != nil {
			return options, err
		}
		options.WebDir = filepath.Clean(webDir)
		if info, err := os.Stat(filepath.Join(options.WebDir, "index.html")); err != nil || info.IsDir() {
			options.WebDir = ""
		}
	}
	if strings.TrimSpace(options.LogFile) == "" {
		options.LogFile = filepath.Join(options.Home, "logs", "services", "background-supervisor.log")
	}
	if strings.TrimSpace(options.Description) == "" {
		options.Description = "AI Home local server"
	}
	if strings.TrimSpace(options.WorkingDir) == "" && options.ServerBinary != "" {
		options.WorkingDir = filepath.Dir(options.ServerBinary)
	} else if strings.TrimSpace(options.WorkingDir) != "" {
		if abs, err := filepath.Abs(options.WorkingDir); err == nil {
			options.WorkingDir = filepath.Clean(abs)
		}
	}
	return options, nil
}

// normalizeCommand checks executable service definitions. Operations on an
// existing registration need only its label and home.
func normalizeCommand(options Options) (Options, error) {
	options, err := normalizeBase(options)
	if err != nil {
		return options, err
	}
	if strings.TrimSpace(options.ServerBinary) == "" {
		return options, errors.New("autostart_server_binary_required")
	}
	if options.Role == RoleClipboard {
		args := options.Args
		if len(args) < 4 || args[0] != "network" || args[1] != "clipboard-e2ee" || args[2] != "resident-run" || strings.TrimSpace(args[3]) == "" {
			return options, errors.New("clipboard autostart requires resident-run <role> and its approved arguments")
		}
	}
	// Render and install must agree on the executable and environment. Only
	// install reads plugin state; status/stop/restart never require Node.
	if explicit := strings.TrimSpace(options.NodeBinary); options.NodeDependency != nil && explicit != "" {
		return pinNodeBinary(options, explicit)
	}
	return options, nil
}

func normalize(options Options) (Options, error) {
	options, err := normalizeCommand(options)
	if err != nil {
		return options, err
	}
	if info, err := os.Stat(options.ServerBinary); err != nil || info.IsDir() {
		return options, fmt.Errorf("autostart_server_binary_unavailable: %s", options.ServerBinary)
	}
	return options, nil
}

// validateInstallEnvironment 在真正写服务文件之前拦截两类会装坏宿主服务的输入：
//   - HOME/AIH_HOME_DIR 位于账号投影或临时登录目录；
//   - 服务需要 node，但写进服务的 PATH 解析不到 node。
func validateInstallEnvironment(ctx context.Context, options Options) (Options, error) {
	if err := rejectProjectedHome(options); err != nil {
		return options, err
	}
	return ensureNodeAvailable(ctx, options)
}

func rejectProjectedHome(options Options) error {
	for _, candidate := range []string{options.Home, options.HostHome} {
		if projectedhome.IsProjected(candidate) {
			return fmt.Errorf("%w: %s 位于账号投影目录；宿主服务必须在宿主 HOME 下管理", ErrProjectedHome, candidate)
		}
	}
	return nil
}

// pinNodeBinary validates an explicit override even if no plugins are currently enabled.
func pinNodeBinary(options Options, explicit string) (Options, error) {
	if !filepath.IsAbs(explicit) {
		return options, fmt.Errorf("%w: AIH_NODE_BIN 必须是绝对路径（当前 %s）", ErrNodeUnavailable, explicit)
	}
	abs := filepath.Clean(explicit)
	if !isExecutableFile(abs) {
		return options, fmt.Errorf("%w: AIH_NODE_BIN 不可执行（%s）", ErrNodeUnavailable, abs)
	}
	base := strings.ToLower(filepath.Base(abs))
	if base != "node" && base != "node.exe" {
		return options, fmt.Errorf("%w: AIH_NODE_BIN 必须指向名为 node 的可执行文件（当前 %s）", ErrNodeUnavailable, filepath.Base(abs))
	}
	// The JS host reads AIH_NODE_BIN; process plugins use PATH. Pin both
	// even when another Node precedes the chosen installation on PATH.
	dir := filepath.Dir(abs)
	dirs := []string{dir}
	for _, item := range filepath.SplitList(servicePathEnv(options)) {
		if filepath.Clean(item) != dir {
			dirs = append(dirs, item)
		}
	}
	env := make(map[string]string, len(options.Env)+2)
	maps.Copy(env, options.Env)
	env["AIH_NODE_BIN"] = abs
	env["PATH"] = strings.Join(dirs, string(os.PathListSeparator))
	options.Env = env
	return options, nil
}

// Only an enabled plugin can require a PATH-provided Node. No interpreter is
// started to determine the requirements of a new service.
func ensureNodeAvailable(ctx context.Context, options Options) (Options, error) {
	if options.NodeDependency == nil || strings.TrimSpace(options.NodeBinary) != "" {
		return options, nil
	}
	if _, ok := lookPathIn("node", servicePathEnv(options)); ok {
		return options, nil
	}
	dependency, err := options.NodeDependency(ctx, options.Home)
	if err != nil {
		return options, fmt.Errorf("无法确认已启用插件的 Node 依赖: %w", err)
	}
	if dependency != "" {
		return options, fmt.Errorf("%w: 已启用插件 %s 需要 node，但服务 PATH 中找不到 node。请设置 AIH_NODE_BIN=<node 绝对路径> 或停用该插件", ErrNodeUnavailable, dependency)
	}
	return options, nil
}

func servicePathEnv(options Options) string {
	if options.Env != nil {
		if value, ok := options.Env["PATH"]; ok {
			return value
		}
	}
	return os.Getenv("PATH")
}

func lookPathIn(name, pathEnv string) (string, bool) {
	if strings.TrimSpace(pathEnv) == "" {
		return "", false
	}
	extensions := []string{""}
	if runtime.GOOS == "windows" {
		extensions = []string{".exe", ".cmd", ".bat", ".com", ""}
	}
	for _, dir := range filepath.SplitList(pathEnv) {
		if !filepath.IsAbs(dir) {
			continue
		}
		for _, extension := range extensions {
			candidate := filepath.Join(dir, name+extension)
			if isExecutableFile(candidate) {
				return candidate, true
			}
		}
	}
	return "", false
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
		return false
	}
	return true
}

func serviceArgs(options Options) []string {
	server, args := serverCommand(options)
	command := append([]string{server}, args...)
	if options.Role == RoleClipboard {
		// launchd must observe the resident owner's exit. The app wrapper
		// also appends a parent-watch flag that the Clipboard CLI does not accept.
		return command
	}
	// macOS TCC attributes Screen Recording and Accessibility to the job's
	// responsible process. A stable launcher keeps that identity across server
	// upgrades, so the user grants the permissions once instead of on every
	// rebuild.
	if app := stableApp(options); app != "" {
		command = append(command, "--exit-with-parent")
		return append([]string{app, "--service", "--"}, command...)
	}
	if launcher := stableLauncher(options); launcher != "" {
		return append([]string{launcher, "--"}, command...)
	}
	return command
}

// stableApp returns the AI Home.app executable when it is installed. The app is
// the preferred TCC owner because it is a foreground bundle: the system can list
// it and prompt for Screen Recording and Accessibility without manual path entry.
func stableApp(options Options) string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	candidate := filepath.Join(options.Home, "apps", "AI Home.app", "Contents", "MacOS", "ai-home")
	info, err := os.Stat(candidate)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
		return ""
	}
	return candidate
}

// stableLauncher returns the rarely changed parent process installed beside the
// AIH home. It is optional: installs without it keep running the server directly.
func stableLauncher(options Options) string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	candidate := filepath.Join(options.Home, "bin", "aih-launch")
	info, err := os.Stat(candidate)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
		return ""
	}
	return candidate
}

func serverCommand(options Options) (string, []string) {
	if len(options.Args) > 0 {
		return options.ServerBinary, append([]string(nil), options.Args...)
	}
	args := []string{"--host", "127.0.0.1"}
	if options.WebDir != "" {
		args = append(args, "--web-dir", options.WebDir)
	}
	if port := strings.TrimSpace(os.Getenv("AIH_SERVER_PORT")); port != "" {
		args = append(args, "--port", port)
	}
	return options.ServerBinary, args
}

// serviceEnv 返回确定顺序的服务环境变量，额外 Env 覆盖标准值。
func serviceEnv(options Options, managed ...[2]string) [][2]string {
	env := map[string]string{
		"HOME":         options.HostHome,
		"PATH":         os.Getenv("PATH"),
		"AIH_HOME_DIR": options.Home,
	}
	for key, value := range options.Env {
		if key = strings.TrimSpace(key); key != "" {
			env[key] = value
		}
	}
	for _, item := range managed {
		env[item[0]] = item[1]
	}
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([][2]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, [2]string{key, env[key]})
	}
	return out
}

func Install(ctx context.Context, options Options) (Status, error) {
	return InstallWithMode(ctx, options, false)
}

// InstallWithMode 在安装/补装时区分强制与平滑：force=true 直接结束旧进程。
func InstallWithMode(ctx context.Context, options Options, force bool) (Status, error) {
	options, err := normalize(options)
	if err != nil {
		return Status{}, err
	}
	options, err = validateInstallEnvironment(ctx, options)
	if err != nil {
		return Status{}, err
	}
	switch runtime.GOOS {
	case "darwin":
		return installLaunchd(ctx, options, force)
	case "linux":
		return installSystemd(ctx, options)
	case "windows":
		return installWindows(ctx, options)
	default:
		return Status{Label: options.Label}, ErrUnsupportedPlatform
	}
}

func Stop(ctx context.Context, options Options) error {
	return StopWithMode(ctx, options, false)
}

// StopWithMode 停止受管服务。force=true 在注销作业后立刻 SIGKILL 残留进程，
// 不等服务端收尾（默认 stop 的语义）；force=false 让进程按自己的收尾预算退出。
func StopWithMode(ctx context.Context, options Options, force bool) error {
	options, err := normalizeBase(options)
	if err != nil {
		return err
	}
	if err := rejectProjectedHome(options); err != nil {
		return err
	}
	switch runtime.GOOS {
	case "darwin":
		if options.Role == RoleClipboard {
			return stopClipboardLaunchd(ctx, options, force)
		}
		target := launchdDomain() + "/" + options.Label
		previous := launchdPIDs(ctx, target)
		// 先注销作业再杀进程：反过来的话 KeepAlive 会立刻把进程拉回来。
		_, _ = run(ctx, "launchctl", "bootout", target)
		for attempt := 0; attempt < 50; attempt++ {
			if _, err := run(ctx, "launchctl", "print", target); err != nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if force {
			for _, pid := range previous {
				_, _ = run(ctx, "kill", "-KILL", strconv.Itoa(pid))
			}
			return nil
		}
		waitProcessExit(previous, launchdShutdownWait)
		return nil
	case "linux":
		unit := options.Label + ".service"
		if force {
			// systemctl stop 会先 SIGTERM 再等 TimeoutStopSec，强制模式直接 SIGKILL。
			_, _ = run(ctx, "systemctl", "--user", "kill", "--signal=SIGKILL", unit)
		}
		_, err := run(ctx, "systemctl", "--user", "stop", unit)
		return err
	case "windows":
		if !options.PreferTaskScheduler {
			if handled, err := tryStopWindowsSCM(ctx, options); handled {
				return err
			}
		}
		_, _ = run(ctx, "schtasks", "/End", "/TN", options.Label)
		return nil
	default:
		return ErrUnsupportedPlatform
	}
}

func Uninstall(ctx context.Context, options Options) error {
	options, err := normalizeBase(options)
	if err != nil {
		return err
	}
	if err := rejectProjectedHome(options); err != nil {
		return err
	}
	switch runtime.GOOS {
	case "darwin":
		return uninstallLaunchd(ctx, options)
	case "linux":
		return uninstallSystemd(ctx, options)
	case "windows":
		return uninstallWindows(ctx, options)
	default:
		return ErrUnsupportedPlatform
	}
}

func StatusFor(ctx context.Context, options Options) (Status, error) {
	options, err := normalizeBase(options)
	if err != nil {
		return Status{}, err
	}
	switch runtime.GOOS {
	case "darwin":
		if options.Role == RoleClipboard {
			return clipboardLaunchdRegistration(ctx, options)
		}
		return statusLaunchd(ctx, options)
	case "linux":
		return statusSystemd(ctx, options)
	case "windows":
		return statusWindows(options)
	default:
		return Status{Label: options.Label}, ErrUnsupportedPlatform
	}
}

func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	op, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(op, name, args...)
	cmd.Env = os.Environ()
	hideCommandWindow(cmd)
	raw, err := cmd.CombinedOutput()
	if err != nil {
		return raw, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(raw)))
	}
	return raw, nil
}

func atomicWrite(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".autostart-*")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if err := temp.Chmod(mode); err != nil {
		temp.Close()
		return err
	}
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(tempName, path)
}

func xmlEscape(value string) string {
	var buffer bytes.Buffer
	_ = xml.EscapeText(&buffer, []byte(value))
	return buffer.String()
}

func plistPath(options Options) string {
	return filepath.Join(options.HostHome, "Library", "LaunchAgents", options.Label+".plist")
}

func launchdDomain() string {
	return fmt.Sprintf("gui/%d", os.Getuid())
}

func buildPlist(options Options) []byte {
	keepAliveKey, keepAliveValue := "SuccessfulExit", "<false/>"
	var managed [][2]string
	if options.Role == RoleClipboard {
		demand := clipboardLaunchdDemand(options.Home, options.Label)
		keepAliveKey = "PathState"
		keepAliveValue = "<dict><key>" + xmlEscape(demand.path) + "</key><true/></dict>"
		managed = [][2]string{{clipboardLaunchdLabelEnv, options.Label}, {"AIH_HOME_DIR", options.Home}}
	}
	// Go 1.27 on darwin verifies TLS through Security.framework even with CGO
	// disabled, and that path fails in non-GUI audit sessions with
	// "x509: OSStatus -26276" for every outbound HTTPS request. File-based roots
	// work in every session, so each launchd job opts into them instead of
	// depending on the audit session it happens to be restarted in.
	managed = append(managed, [2]string{"GODEBUG", "x509usefallbackroots=1"})
	lines := []string{
		"<?xml version='1.0' encoding='UTF-8'?>",
		"<!DOCTYPE plist PUBLIC '-//Apple//DTD PLIST 1.0//EN' 'http://www.apple.com/DTDs/PropertyList-1.0.dtd'>",
		"<plist version='1.0'>",
		"  <dict>",
		"    <key>Label</key>",
		"    <string>" + xmlEscape(options.Label) + "</string>",
		"    <key>ProgramArguments</key>",
		"    <array>",
	}
	for _, argument := range serviceArgs(options) {
		lines = append(lines, "      <string>"+xmlEscape(argument)+"</string>")
	}
	lines = append(lines,
		"    </array>",
		"    <key>RunAtLoad</key>",
		"    <true/>",
		"    <key>KeepAlive</key>",
		"    <dict>",
		"      <key>"+keepAliveKey+"</key>",
		"      "+keepAliveValue,
		"    </dict>",
		"    <key>ExitTimeOut</key>",
		// 服务端退出前会等正在生成的回答收尾（最多 30s），这里必须给足，
		// 否则 launchd 会在推理流没写完时 SIGKILL，客户端表现为会话中断。
		"    <integer>45</integer>",
		"    <key>ProcessType</key>",
		"    <string>Standard</string>",
		"    <key>ThrottleInterval</key>",
		"    <integer>1</integer>",
		"    <key>StandardOutPath</key>",
		"    <string>"+xmlEscape(options.LogFile)+"</string>",
		"    <key>StandardErrorPath</key>",
		"    <string>"+xmlEscape(options.LogFile)+"</string>",
		// launchd 的默认 soft limit 是 256；Server 的 SSE/PTY/SQLite/插件子进程
		// 很快就会耗尽，表现为 accept: too many open files 与大量 5xx。
		"    <key>SoftResourceLimits</key>",
		"    <dict>",
		"      <key>NumberOfFiles</key>",
		"      <integer>262144</integer>",
		"    </dict>",
		"    <key>HardResourceLimits</key>",
		"    <dict>",
		"      <key>NumberOfFiles</key>",
		"      <integer>262144</integer>",
		"    </dict>",
		"    <key>EnvironmentVariables</key>",
		"    <dict>",
	)
	for _, item := range serviceEnv(options, managed...) {
		lines = append(lines, "      <key>"+xmlEscape(item[0])+"</key>")
		lines = append(lines, "      <string>"+xmlEscape(item[1])+"</string>")
	}
	lines = append(lines,
		"    </dict>",
		"  </dict>",
		"</plist>",
		"",
	)
	return []byte(strings.Join(lines, string(rune(10))))
}

func installLaunchd(ctx context.Context, options Options, force bool) (Status, error) {
	path := plistPath(options)
	domain := launchdDomain()
	target := domain + "/" + options.Label
	desired := buildPlist(options)
	if options.Role == RoleClipboard {
		if err := StopWithMode(ctx, options, force); err != nil {
			return Status{}, err
		}
	} else {
		// 作业已注册且 plist 未变时，重启只是在**同一作业内换进程**：
		// `launchctl kickstart -k` 原子替换，没有未注册窗口。
		// 真机实测（2026-11-20）：`launchctl bootout` 9ms 就返回，而旧进程会按
		// ExitTimeOut 继续存活最长 12s；这期间 `bootstrap` 一律返回
		// "Bootstrap failed: 5: Input/output error"，重试再多也只能等。
		if current, err := os.ReadFile(path); err == nil && bytes.Equal(current, desired) {
			// 只有强制重启才在作业内直接换进程；普通安装（force=false）保持
			// 原有的 bootout/bootstrap 流程，避免 install 顺手 SIGKILL 运行中的服务。
			if force && ServiceJobLoaded(ctx, options.Label) {
				if status, ok := kickstartLaunchd(ctx, target, options); ok {
					status.Strategy = "in_place"
					return status, nil
				}
			}
		}
		previous := launchdPIDs(ctx, target)
		if force {
			// 强制：先 SIGKILL，避免 bootout 之后还要等收尾窗口。
			for _, pid := range previous {
				_, _ = run(ctx, "kill", "-KILL", strconv.Itoa(pid))
			}
		}
		_, _ = run(ctx, "launchctl", "bootout", target)
		// bootout 只把作业从 launchd 注销，旧进程仍可能在优雅关闭（最长 10s）。
		// 只要旧进程还活着，launchctl bootstrap 就一律返回 Input/output error，
		// 重试再多也没用，所以先等进程真正退出。
		for attempt := 0; attempt < 50; attempt++ {
			if _, err := run(ctx, "launchctl", "print", target); err != nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if !force {
			waitProcessExit(previous, launchdShutdownWait)
		}
	}
	if err := atomicWrite(path, desired, 0600); err != nil {
		return Status{}, err
	}
	manager := launchctlBinary(options)
	var bootstrapErr error
	deadline := time.Now().Add(launchdBootstrapWindow)
	for {
		if _, bootstrapErr = run(ctx, manager, "bootstrap", domain, path); bootstrapErr == nil {
			break
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if bootstrapErr != nil {
		// launchctl load is the legacy fallback for older launchd versions.
		if _, loadErr := run(ctx, manager, "load", path); loadErr != nil {
			return Status{}, fmt.Errorf("launchctl bootstrap: %w; load: %v", bootstrapErr, loadErr)
		}
	}
	if options.Role == RoleClipboard {
		// RunAtLoad issued one start. Retrying an ordinary receipt refusal here
		// would override the launchd policy the installer just registered.
		status, err := waitClipboardLaunchd(ctx, options)
		if err == nil {
			status.Strategy = "reinstall"
		}
		return status, err
	}
	time.Sleep(100 * time.Millisecond)
	// bootstrap 成功后 RunAtLoad 已经拉起进程，这里**不能再 kickstart -k**：
	// 那会把刚起来的实例再杀一次，重启凭空多出一个"关停→启动"窗口（旧进程退出
	// 期间的上游请求会直接失联）。只有作业在、进程却没起来时才补一次启动。
	for attempt := 0; attempt < 40; attempt++ {
		raw, err := run(ctx, "launchctl", "print", target)
		if err != nil {
			_, _ = run(ctx, "launchctl", "bootstrap", domain, path)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		if len(parseLaunchdPIDs(raw)) == 0 {
			_, _ = run(ctx, "launchctl", "kickstart", target)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		time.Sleep(150 * time.Millisecond)
		if status, statusErr := statusLaunchd(ctx, options); statusErr == nil && status.Loaded && status.PID > 0 {
			status.Strategy = "reinstall"
			return status, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return Status{}, fmt.Errorf("launchctl job did not stay loaded: %v", bootstrapErr)
}

// kickstartLaunchd 在已注册的 launchd 作业内原子重启进程。返回 ok=false 时由
// 调用方退回完整的 bootout → 等旧进程退出 → bootstrap 流程（例如作业已进入
// 异常状态、或 kickstart 被系统拒绝）。
// Restart 在同一作业内强制重启服务。
//
// 重启只有一种语义：立即结束旧进程再拉起。不存在“先关准入、等存量请求收尾”
// 的中间状态——那种状态会让服务端在 /readyz 仍返回就绪的同时对全部新推理
// 回 503，客户端无法区分“在重启”和“服务坏了”（2026-11-21 实测回归）。
// 进程自身的关闭路径仍按它自己的预算收尾，但重启动作不再等待它。
func Restart(ctx context.Context, options Options) (Status, error) {
	options, err := normalizeBase(options)
	if err != nil {
		return Status{}, err
	}
	if err := rejectProjectedHome(options); err != nil {
		return Status{}, err
	}
	switch runtime.GOOS {
	case "darwin":
		return restartLaunchd(ctx, options)
	case "linux":
		return restartSystemd(ctx, options)
	case "windows":
		return restartWindows(ctx, options)
	default:
		return Status{}, ErrUnsupportedPlatform
	}
}

func restartLaunchd(ctx context.Context, options Options) (Status, error) {
	target := launchdDomain() + "/" + options.Label
	if options.Role == RoleClipboard {
		return startClipboardLaunchd(ctx, options, true)
	}
	// 重启不比对 plist：plist 里带有调用方 PATH 等环境差异，逐次比较会把每次
	// restart 都降级成 bootout+bootstrap（慢且多一个未注册窗口）。真正的重新
	// 安装由 install/start 负责；restart 只在同一作业内换进程。
	if ServiceJobLoaded(ctx, options.Label) {
		if status, ok := kickstartLaunchd(ctx, target, options); ok {
			status.Strategy = "in_place"
			return status, nil
		}
	}
	return InstallWithMode(ctx, options, true)
}

func restartSystemd(ctx context.Context, options Options) (Status, error) {
	unit := options.Label + ".service"
	// The clipboard owner commits its clean finish after its workers join on TERM.
	if options.Role != RoleClipboard {
		_, _ = run(ctx, "systemctl", "--user", "kill", "--signal=SIGKILL", unit)
	}
	if _, err := run(ctx, "systemctl", "--user", "restart", unit); err != nil {
		return Status{}, err
	}
	status, err := statusSystemd(ctx, options)
	if err != nil {
		return Status{}, err
	}
	return status, nil
}

func restartWindows(ctx context.Context, options Options) (Status, error) {
	if !options.PreferTaskScheduler {
		if status, handled, err := tryRestartWindowsSCM(ctx, options); handled {
			return status, err
		}
	}
	_, _ = run(ctx, "schtasks", "/End", "/TN", options.Label)
	// /End 对控制台程序是 TerminateProcess，返回即进程已消失；留一点窗口给句柄释放。
	time.Sleep(500 * time.Millisecond)
	if _, err := run(ctx, "schtasks", "/Run", "/TN", options.Label); err != nil {
		return Status{}, err
	}
	return statusWindows(options)
}

// kickstartLaunchd 强制重启已注册作业：kickstart -k 直接 SIGKILL 旧进程后
// 在同一作业内拉起，不等待服务端收尾，也不存在排空窗口。
func kickstartLaunchd(ctx context.Context, target string, options Options) (Status, bool) {
	name, args, err := ServiceRestartCommand(options.Label)
	if err != nil {
		return Status{}, false
	}
	before := launchdPIDs(context.Background(), target)
	if _, err := run(ctx, name, args...); err != nil {
		return Status{}, false
	}
	// kickstart 返回不代表新进程已在服务：等到作业报出与旧进程不同的 pid，
	// 否则"作业还在、进程没换"会被当成重启成功。
	deadline := time.Now().Add(launchdBootstrapWindow)
	for time.Now().Before(deadline) {
		if pid := firstPIDNotIn(launchdPIDs(context.Background(), target), before); pid > 0 {
			status, err := statusLaunchd(ctx, options)
			if err != nil {
				return Status{}, false
			}
			status.PID = pid
			return status, true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return Status{}, false
}

func firstPIDNotIn(pids []int, previous []int) int {
	for _, pid := range pids {
		found := false
		for _, old := range previous {
			if pid == old {
				found = true
				break
			}
		}
		if !found {
			return pid
		}
	}
	return 0
}

func uninstallLaunchd(ctx context.Context, options Options) error {
	if options.Role == RoleClipboard {
		if err := StopWithMode(ctx, options, false); err != nil {
			return err
		}
	} else {
		_, _ = run(ctx, "launchctl", "bootout", launchdDomain()+"/"+options.Label)
	}
	if err := os.Remove(plistPath(options)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// launchdPIDs 读取 launchctl print 里的 pid，用于在重启前等待旧进程退出。
func launchdPIDs(ctx context.Context, target string) []int {
	raw, err := run(ctx, "launchctl", "print", target)
	if err != nil {
		return nil
	}
	return parseLaunchdPIDs(raw)
}

func parseLaunchdPIDs(raw []byte) []int {
	var pids []int
	for _, line := range strings.Split(string(raw), string(rune(10))) {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "pid = ") {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "pid = ")))
		if err == nil && pid > 0 {
			pids = append(pids, pid)
		}
	}
	return pids
}

// waitProcessExit 阻塞到给定进程全部消失或超时。launchd 的 bootstrap 在旧进程
// 存活期间必定失败，这里是重启可靠性的关键等待。多个 pid 共享同一个截止时间，
// 避免逐个 pid 各自计时而把最长等待放大成 N 倍。
func waitProcessExit(pids []int, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for _, pid := range pids {
		if pid <= 0 {
			continue
		}
		for processAlive(pid) && time.Now().Before(deadline) {
			time.Sleep(100 * time.Millisecond)
		}
	}
}

// processAlive 用信号 0 探测进程是否存在，避免每 100ms 起一个 kill 子进程。
func processAlive(pid int) bool {
	process, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return process.Signal(syscall.Signal(0)) == nil
}

func launchctlBinary(options Options) string {
	if options.Role == RoleClipboard {
		return "/bin/launchctl"
	}
	return "launchctl"
}

func statusLaunchd(ctx context.Context, options Options) (Status, error) {
	status, _, err := readLaunchdStatus(ctx, options)
	return status, err
}

func readLaunchdStatus(ctx context.Context, options Options) (Status, []byte, error) {
	path := plistPath(options)
	status := Status{Supported: true, Label: options.Label, File: path, Backend: "launchd"}
	if _, err := os.Stat(path); err == nil {
		status.Installed = true
	} else if options.Role == RoleClipboard && !errors.Is(err, os.ErrNotExist) {
		return status, nil, err
	}
	target := launchdDomain() + "/" + options.Label
	raw, err := run(ctx, launchctlBinary(options), "print", target)
	if err != nil {
		if options.Role == RoleClipboard && !missingClipboardLaunchdJob(raw, err, options.Label) {
			return status, nil, err
		}
		return status, nil, nil
	}
	status.Loaded = true
	if options.Role == RoleClipboard {
		for _, line := range strings.Split(string(raw), "\n") {
			if value, ok := strings.CutPrefix(line, "\tpid = "); ok {
				pid, err := strconv.Atoi(value)
				if err != nil || pid <= 0 || status.PID != 0 {
					return status, nil, errors.New("unexpected clipboard launchd PID")
				}
				status.PID = pid
			}
		}
	} else if pids := parseLaunchdPIDs(raw); len(pids) > 0 {
		status.PID = pids[0]
	}
	return status, raw, nil
}

func unitPath(options Options) string {
	return filepath.Join(options.HostHome, ".config", "systemd", "user", options.Label+".service")
}

func systemdQuote(value string) string {
	backslash := string(rune(92))
	quote := string(rune(34))
	value = strings.ReplaceAll(value, backslash, backslash+backslash)
	value = strings.ReplaceAll(value, quote, backslash+quote)
	value = strings.ReplaceAll(value, "%", "%%")
	return quote + value + quote
}

func buildUnit(options Options) []byte {
	args := serviceArgs(options)
	quoted := make([]string, 0, len(args))
	for _, argument := range args {
		quoted = append(quoted, systemdQuote(argument))
	}
	lines := []string{
		"[Unit]",
		"Description=" + options.Description,
		"After=network-online.target",
		"Wants=network-online.target",
	}
	restart := "always"
	if options.Role == RoleClipboard {
		// Approval and certificate failures exit normally with a nonzero status.
		// Only retry an abnormal process death, subject to the manager's limit.
		restart = "on-abnormal"
		lines = append(lines, "StartLimitIntervalSec=60", "StartLimitBurst=3")
	}
	lines = append(lines,
		"",
		"[Service]",
		"Type=simple",
		"ExecStart="+strings.Join(quoted, " "),
		"WorkingDirectory="+options.WorkingDir,
		"Restart="+restart,
		"RestartSec=5",
		"TimeoutStopSec=45",
		"",
		"[Install]",
		"WantedBy=default.target",
	)
	for _, item := range serviceEnv(options) {
		insertAt := len(lines) - 3
		lines = append(lines, "")
		copy(lines[insertAt+1:], lines[insertAt:])
		lines[insertAt] = "Environment=" + systemdQuote(item[0]+"="+item[1])
	}
	return []byte(strings.Join(lines, string(rune(10))))
}

// WindowsServerLauncherScript is the VBS the ONLOGON task and the WScript
// launcher run. It starts the serve script with a hidden window: launching a
// .cmd directly from Task Scheduler opens a console (and, with Windows 11's
// default-terminal routing, a terminal tab), which the product must never show.
func WindowsServerLauncherScript(home string) string {
	return filepath.Join(home, "run", "aih-server-launch.vbs")
}

func windowsPaths(options Options) (serveScript, marker, startupDir, startupScript, legacyStartupScript, taskLauncher string) {
	runDir := filepath.Join(options.Home, "run")
	startupDir = filepath.Join(options.HostHome, "AppData", "Roaming", "Microsoft", "Windows", "Start Menu", "Programs", "Startup")
	if options.Label == "" || options.Label == DefaultLabel {
		return filepath.Join(runDir, "aih-server-serve.cmd"),
			filepath.Join(runDir, "windows-autostart-task.json"),
			startupDir,
			filepath.Join(startupDir, options.Label+".vbs"),
			filepath.Join(startupDir, options.Label+".cmd"),
			WindowsServerLauncherScript(options.Home)
	}
	safe := sanitizeWindowsLabel(options.Label)
	return filepath.Join(runDir, safe+"-serve.cmd"),
		filepath.Join(runDir, "windows-autostart-task-"+safe+".json"),
		startupDir,
		filepath.Join(startupDir, options.Label+".vbs"),
		filepath.Join(startupDir, options.Label+".cmd"),
		filepath.Join(runDir, safe+"-launch.vbs")
}

func windowsQuote(value string) string {
	quote := string(rune(34))
	return quote + strings.ReplaceAll(value, quote, quote+quote) + quote
}

func psSingleQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func windowsScriptCommand(options Options) string {
	args := serviceArgs(options)
	quoted := make([]string, 0, len(args))
	for _, argument := range args {
		quoted = append(quoted, windowsQuote(argument))
	}
	command := strings.Join(quoted, " ")
	if options.LogFile != "" {
		command += " >> " + windowsQuote(options.LogFile) + " 2>&1"
	}
	return command
}

func buildWindowsServeScript(options Options) []byte {
	crlf := string(rune(13)) + string(rune(10))
	lines := []string{
		"@echo off",
		"set " + windowsQuote("AIH_HOME_DIR="+options.Home),
	}
	if node := options.Env["AIH_NODE_BIN"]; node != "" && options.NodeDependency != nil {
		// Preserve only the explicitly selected executable, not unrelated
		// installer PATH entries. A literal percent in a .cmd must be doubled.
		lines = append(lines, "setlocal DisableDelayedExpansion",
			"set "+windowsQuote("AIH_NODE_BIN="+strings.ReplaceAll(node, "%", "%%")),
			"set "+windowsQuote("PATH="+strings.ReplaceAll(filepath.Dir(node), "%", "%%")+";%PATH%"))
	}
	lines = append(lines, windowsScriptCommand(options), "")
	return []byte(strings.Join(lines, crlf))
}

// buildWindowsLauncher starts the canonical serve script through WScript.Shell
// with window style 0. wscript.exe is a GUI-subsystem host, so neither the task
// action nor the Startup fallback ever owns a visible console window.
func buildWindowsLauncher(options Options) []byte {
	crlf := string(rune(13)) + string(rune(10))
	comspec := strings.TrimSpace(os.Getenv("ComSpec"))
	if comspec == "" {
		comspec = filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	}
	serveScript, _, _, _, _, _ := windowsPaths(options)
	commandLine := windowsQuote(comspec) + " /d /s /c " + windowsQuote(serveScript)

	lines := []string{
		"Option Explicit",
		"Dim shell, wmi, procs, hasServer, p",
		"hasServer = False",
		"On Error Resume Next",
		"Set wmi = GetObject(" + windowsQuote("winmgmts:root\\cimv2") + ")",
	}
	if options.Role == RoleServer || (options.Role == "" && options.Label == DefaultLabel) {
		lines = append(lines,
			"Set procs = wmi.ExecQuery("+windowsQuote("SELECT ProcessId FROM Win32_Process WHERE Name='aih-server.exe'")+")",
			"If Err.Number = 0 Then",
			"  If procs.Count > 0 Then hasServer = True",
			"End If",
		)
	} else {
		lines = append(lines,
			"Set procs = wmi.ExecQuery("+windowsQuote("SELECT CommandLine FROM Win32_Process WHERE Name='cmd.exe'")+")",
			"If Err.Number = 0 Then",
			"  For Each p In procs",
			"    If Not IsNull(p.CommandLine) Then",
			"      If InStr(p.CommandLine, "+windowsQuote(serveScript)+") > 0 Then hasServer = True",
			"    End If",
			"  Next",
			"End If",
		)
	}
	lines = append(lines,
		"Err.Clear",
		"On Error GoTo 0",
		"If hasServer Then WScript.Quit 0",
		"Set shell = CreateObject("+windowsQuote("WScript.Shell")+")",
		"shell.Run "+windowsQuote(commandLine)+", 0, False",
		"",
	)
	return []byte(strings.Join(lines, crlf))
}

func windowsScheduledTask(options Options) WindowsScheduledTaskDescriptor {
	serveScript, _, _, _, _, launcher := windowsPaths(options)
	user := strings.TrimSpace(os.Getenv("USERNAME"))
	bin, args := serverCommand(options)
	return WindowsScheduledTaskDescriptor{
		TaskName:                  options.Label,
		Trigger:                   "ONLOGON",
		RunAsUser:                 user,
		InteractiveOnly:           user != "",
		ActionProgram:             "wscript.exe",
		ActionArguments:           "//nologo " + windowsQuote(launcher),
		ServeScript:               serveScript,
		BinaryPath:                bin,
		Args:                      args,
		DataDir:                   options.Home,
		LogFile:                   options.LogFile,
		BestEffortSettingsCommand: "$s=New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -DontStopOnIdleEnd -MultipleInstances IgnoreNew; Set-ScheduledTask -TaskName " + psSingleQuote(options.Label) + " -Settings $s | Out-Null",
		Preferred:                 options.PreferTaskScheduler,
	}
}

func (task WindowsScheduledTaskDescriptor) registrationArgs() []string {
	return task.registrationArgsWithRunLevel(true)
}

// registrationArgsWithRunLevel 生成 schtasks /Create 参数。highest=true 时
// 以最高权限运行：AIH 的网络修复需要对网卡 Enable/Restart-NetAdapter，这些
// 操作要求管理员令牌，否则只能静默失败（退出码 1）。无管理员权限时由调用方
// 退回不带 /RL 的注册，保持旧行为。
func (task WindowsScheduledTaskDescriptor) registrationArgsWithRunLevel(highest bool) []string {
	// /TR is one argv. Go handles the outer CreateProcess quoting.
	action := task.ActionProgram + " " + task.ActionArguments
	args := []string{"/Create", "/SC", task.Trigger, "/TN", task.TaskName, "/TR", action, "/F"}
	if task.InteractiveOnly {
		args = append(args, "/RU", task.RunAsUser, "/IT")
	}
	if highest {
		args = append(args, "/RL", "HIGHEST")
	}
	return args
}

func installWindows(ctx context.Context, options Options) (Status, error) {
	scmFallbackNote := ""
	if options.PreferTaskScheduler {
		_ = UninstallWindowsSCMService(ctx, options)
	}
	if !options.PreferTaskScheduler {
		if scmStatus, ok, scmErr := tryInstallWindowsSCM(ctx, options); ok {
			return scmStatus, nil
		} else if errors.Is(scmErr, ErrSCMAccessDenied) {
			scmFallbackNote = "Windows SCM requires Administrator privileges; fell back to Task Scheduler (schtasks)."
		}
	}
	serveScript, marker, startupDir, startupScript, legacyStartupScript, taskLauncher := windowsPaths(options)
	if err := os.MkdirAll(filepath.Dir(serveScript), 0700); err != nil {
		return Status{}, err
	}
	if err := os.MkdirAll(filepath.Dir(options.LogFile), 0700); err != nil {
		return Status{}, err
	}
	if err := atomicWrite(serveScript, buildWindowsServeScript(options), 0600); err != nil {
		return Status{}, err
	}
	if err := atomicWrite(taskLauncher, buildWindowsLauncher(options), 0600); err != nil {
		return Status{}, err
	}
	task := windowsScheduledTask(options)
	// 优先以最高权限注册（网络修复需要管理员令牌）；拒绝时退回普通权限注册，
	// 再不行才落到启动文件夹。
	_, registerErr := run(ctx, "schtasks", task.registrationArgs()...)
	if registerErr != nil {
		_, registerErr = run(ctx, "schtasks", task.registrationArgsWithRunLevel(false)...)
	}
	if err := registerErr; err != nil {
		_ = os.Remove(marker)
		// Fall back to the Startup folder only when Task Scheduler refuses.
		if startupErr := os.MkdirAll(startupDir, 0700); startupErr != nil {
			return Status{}, err
		}
		if startupErr := atomicWrite(startupScript, buildWindowsLauncher(options), 0600); startupErr != nil {
			return Status{}, err
		}
		// Older installs used a .cmd wrapper, which Explorer runs with a console.
		_ = os.Remove(legacyStartupScript)
		status, statusErr := statusWindows(options)
		if scmFallbackNote != "" {
			status.Strategy = "startup_folder_fallback"
			status.Remediation = scmFallbackNote
		}
		return status, statusErr
	}
	// schtasks defaults stop the task on battery and when the machine goes idle;
	// the AIH service must keep running in both cases. Best-effort: never fail
	// the installation because the settings refresh was rejected.
	_, _ = run(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", task.BestEffortSettingsCommand)

	// 计划任务只声明 ONLOGON 触发；安装流程必须当场拉起一次，否则安装器随后的
	// 启动验证没有任何进程可连。Linux/macOS 的安装路径本身就带 restart，Windows
	// 的 schtasks /Create 不带。这里不把 /Run 的失败直接判死：服务是否真的起来
	// 由安装器的启动验证统一决定（任务已运行时 /Run 也返回成功）。
	_, _ = run(ctx, "schtasks", "/Run", "/TN", options.Label)
	payload, _ := json.Marshal(map[string]string{"task": options.Label, "script": serveScript})
	body := append(payload, byte(rune(10)))
	if err := atomicWrite(marker, body, 0600); err != nil {
		return Status{}, err
	}
	status, statusErr := statusWindows(options)
	if scmFallbackNote != "" {
		status.Strategy = "schtasks_fallback"
		status.Remediation = scmFallbackNote
	}
	return status, statusErr
}

func uninstallWindows(ctx context.Context, options Options) error {
	_, _ = tryUninstallWindowsSCM(ctx, options)
	serveScript, marker, _, startupScript, legacyStartupScript, taskLauncher := windowsPaths(options)
	_, _ = run(ctx, "schtasks", "/End", "/TN", options.Label)
	if runtime.GOOS == "windows" {
		stopWindowsManagedProcessTrees(ctx, options)
	}
	for _, file := range []string{serveScript, marker, startupScript, legacyStartupScript, taskLauncher} {
		if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	_, _ = run(ctx, "schtasks", "/End", "/TN", options.Label)
	_, _ = run(ctx, "schtasks", "/Delete", "/TN", options.Label, "/F")
	return nil
}

func statusWindows(options Options) (Status, error) {
	if scmStatus, ok, _ := tryQueryWindowsSCM(options); ok {
		return scmStatus, nil
	}
	serveScript, marker, _, startupScript, _, _ := windowsPaths(options)
	status := Status{Supported: true, Label: options.Label, Backend: "windows-schtasks"}
	if _, err := os.Stat(marker); err == nil {
		status.Installed, status.Loaded, status.File = true, true, serveScript
	} else if _, err := os.Stat(startupScript); err == nil {
		status.Installed, status.Loaded, status.File = true, true, startupScript
		status.Backend = "windows-startup-folder"
	}
	return status, nil
}

func installSystemd(ctx context.Context, options Options) (Status, error) {
	if _, err := run(ctx, "systemctl", "--user", "--version"); err != nil {
		return Status{}, err
	}
	if err := atomicWrite(unitPath(options), buildUnit(options), 0600); err != nil {
		return Status{}, err
	}
	if _, err := run(ctx, "systemctl", "--user", "daemon-reload"); err != nil {
		return Status{}, err
	}
	if _, err := run(ctx, "systemctl", "--user", "enable", options.Label+".service"); err != nil {
		return Status{}, err
	}
	if _, err := run(ctx, "systemctl", "--user", "restart", options.Label+".service"); err != nil {
		return Status{}, err
	}
	return StatusFor(ctx, options)
}

func uninstallSystemd(ctx context.Context, options Options) error {
	_, _ = run(ctx, "systemctl", "--user", "disable", "--now", options.Label+".service")
	if err := os.Remove(unitPath(options)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	_, _ = run(ctx, "systemctl", "--user", "daemon-reload")
	_, _ = run(ctx, "systemctl", "--user", "reset-failed", options.Label+".service")
	return nil
}

func statusSystemd(ctx context.Context, options Options) (Status, error) {
	path := unitPath(options)
	status := Status{Supported: true, Label: options.Label, File: path, Backend: "systemd-user"}
	if _, err := os.Stat(path); err == nil {
		status.Installed = true
	}
	service := options.Label + ".service"
	if _, err := run(ctx, "systemctl", "--user", "is-active", service); err == nil {
		status.Loaded = true
	}
	if raw, err := run(ctx, "systemctl", "--user", "show", "-p", "MainPID", "--value", service); err == nil {
		if pid, convErr := strconv.Atoi(strings.TrimSpace(string(raw))); convErr == nil && pid > 0 {
			status.PID = pid
		}
	}
	enabled, stateText, remediation := inspectSystemdLinger(ctx)
	status.LingerEnabled = enabled
	status.LingerStatus = stateText
	status.Remediation = remediation
	return status, nil
}

func inspectSystemdLinger(ctx context.Context) (*bool, string, string) {
	username := strings.TrimSpace(os.Getenv("USER"))
	if current, err := user.Current(); err == nil && strings.TrimSpace(current.Username) != "" {
		username = strings.TrimSpace(current.Username)
	}
	if username == "" {
		return nil, "unknown", "could not determine current user to check loginctl linger"
	}
	raw, err := run(ctx, "loginctl", "show-user", username, "-p", "Linger")
	if err != nil {
		// Fall back to /var/lib/systemd/linger/<user> when loginctl/dbus is absent.
		if _, statErr := os.Stat(filepath.Join("/var/lib/systemd/linger", username)); statErr == nil {
			v := true
			return &v, "enabled", ""
		}
		return nil, "unknown", fmt.Sprintf("unable to query loginctl linger for %s; verify with: loginctl show-user %s -p Linger", username, username)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Linger=") {
			val := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trimmed, "Linger=")))
			switch val {
			case "yes", "true", "1":
				v := true
				return &v, "enabled", ""
			case "no", "false", "0":
				v := false
				return &v, "disabled", fmt.Sprintf("systemd user linger is disabled; resident services will stop on logout. Enable with: sudo loginctl enable-linger %s", username)
			}
		}
	}
	return nil, "unknown", ""
}
