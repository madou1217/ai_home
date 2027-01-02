package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/autostart"
	runtimeegress "github.com/madou1217/ai_home/internal/runtime/egress"
	"github.com/madou1217/ai_home/internal/runtime/pluginhost"
	"github.com/madou1217/ai_home/internal/runtime/projectedhome"
	"github.com/madou1217/ai_home/internal/runtime/runtimebin"
)

// runServerAutostart manages the native server, connector and clipboard jobs.
func runServerAutostart(ctx context.Context, arguments []string, runtime commandRuntime) (bool, error) {
	if len(arguments) < 2 || (arguments[0] != "server" && arguments[0] != "daemon") || arguments[1] != "autostart" {
		return false, nil
	}
	parsed, err := parseAutostartArgs(arguments[2:])
	if err != nil {
		return true, err
	}
	if parsed.help {
		writeAutostartUsage(runtime.stdout)
		return true, nil
	}
	role, err := autostart.ParseServiceRole(parsed.role)
	if err != nil {
		return true, err
	}
	action := parsed.action
	if action == "remove" {
		action = "uninstall"
	}
	switch action {
	case "install":
		options, err := resolveAutostartRoleOptions(runtime, role, parsed, true)
		if err != nil {
			return true, err
		}
		status, err := autostart.Install(ctx, options)
		if err != nil {
			return true, err
		}
		if parsed.asJSON {
			return true, writeJSONDocument(runtime.stdout, status)
		}
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] %s autostart installed\n", role)
		writeAutostartStatus(runtime, role, status)
	case "uninstall":
		options, err := resolveAutostartRoleOptions(runtime, role, parsed, false)
		if err != nil {
			return true, err
		}
		if err := autostart.Uninstall(ctx, options); err != nil {
			return true, err
		}
		if parsed.asJSON {
			return true, writeJSONDocument(runtime.stdout, map[string]any{"ok": true, "role": role, "label": options.Label, "uninstalled": true})
		}
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] %s autostart uninstalled\n", role)
	case "start":
		options, err := resolveAutostartRoleOptions(runtime, role, parsed, true)
		if err != nil {
			return true, err
		}
		if role == autostart.RoleServer {
			_ = runtimeegress.ClearRestartHandoff(options.Home)
		}
		if err := autostart.Start(ctx, options); err != nil {
			return true, err
		}
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] %s autostart started (%s)\n", role, options.Label)
	case "stop":
		options, err := resolveAutostartRoleOptions(runtime, role, parsed, false)
		if err != nil {
			return true, err
		}
		if role == autostart.RoleServer {
			_ = runtimeegress.ClearRestartHandoff(options.Home)
		}
		if err := autostart.Stop(ctx, options); err != nil {
			return true, err
		}
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] %s autostart stopped (%s)\n", role, options.Label)
	case "restart":
		options, err := resolveAutostartRoleOptions(runtime, role, parsed, false)
		if err != nil {
			return true, err
		}
		if role == autostart.RoleServer {
			_ = runtimeegress.WriteRestartHandoff(options.Home, runtimeegress.DefaultRestartHandoffTTL)
		}
		status, err := autostart.Restart(ctx, options)
		if err != nil {
			return true, err
		}
		if parsed.asJSON {
			return true, writeJSONDocument(runtime.stdout, status)
		}
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] %s autostart restarted\n", role)
		writeAutostartStatus(runtime, role, status)
	case "render":
		options, err := resolveAutostartRoleOptions(runtime, role, parsed, true)
		if err != nil {
			return true, err
		}
		desc, err := autostart.BuildRoleDescriptor(role, options, nil)
		if err != nil {
			return true, err
		}
		if parsed.asJSON {
			return true, writeJSONDocument(runtime.stdout, desc)
		}
		_, _ = fmt.Fprintf(runtime.stdout, "# role=%s label=%s\n\n## systemd\n%s\n\n## launchd\n%s\n", desc.Role, desc.Label, desc.SystemdUnit, desc.LaunchdPlist)
		_, _ = fmt.Fprintln(runtime.stdout, "\n## Windows Task Scheduler")
		if err := writeJSONDocument(runtime.stdout, desc.WindowsScheduledTask); err != nil {
			return true, err
		}
		return true, nil
	default:
		options, err := resolveAutostartRoleOptions(runtime, role, parsed, false)
		if err != nil {
			return true, err
		}
		status, err := autostart.StatusFor(ctx, options)
		if err != nil {
			return true, err
		}
		if parsed.asJSON {
			return true, writeJSONDocument(runtime.stdout, status)
		}
		writeAutostartStatus(runtime, role, status)
	}
	return true, nil
}

type autostartCLIArgs struct {
	action          string
	role            string
	label           string
	asJSON          bool
	preferSchtasks  bool
	help            bool
	connectorRoot   string
	connectorServer string
	connectorState  string
	connectorAppr   string
	connectorNative bool
	connectorPTY    bool
	connectorNoCmd  bool
	roleArgs        []string
}

func parseAutostartArgs(args []string) (autostartCLIArgs, error) {
	parsed := autostartCLIArgs{action: "status", role: string(autostart.RoleServer)}
	actionSet := false
	readValue := func(i int, inline string, hasInline bool, name string) (string, int, error) {
		if hasInline {
			v := strings.TrimSpace(inline)
			if v == "" {
				return "", i, fmt.Errorf("%s requires a value", name)
			}
			return v, i, nil
		}
		if i+1 >= len(args) {
			return "", i, fmt.Errorf("%s requires a value", name)
		}
		return strings.TrimSpace(args[i+1]), i + 1, nil
	}
	for i := 0; i < len(args); i++ {
		tok := strings.TrimSpace(args[i])
		if tok == "" {
			continue
		}
		if tok == "--" {
			parsed.roleArgs = append(parsed.roleArgs, args[i+1:]...)
			break
		}
		if tok == "-h" || tok == "--help" || tok == "help" {
			parsed.help = true
			return parsed, nil
		}
		if strings.HasPrefix(tok, "--") {
			name, inline, hasInline := strings.Cut(tok, "=")
			switch name {
			case "--role":
				val, next, err := readValue(i, inline, hasInline, name)
				if err != nil {
					return parsed, err
				}
				parsed.role = val
				i = next
			case "--label":
				val, next, err := readValue(i, inline, hasInline, name)
				if err != nil {
					return parsed, err
				}
				parsed.label = val
				i = next
			case "--json":
				parsed.asJSON = true
			case "--prefer-schtasks":
				parsed.preferSchtasks = true
			case "--root":
				val, next, err := readValue(i, inline, hasInline, name)
				if err != nil {
					return parsed, err
				}
				parsed.connectorRoot = val
				i = next
			case "--server":
				val, next, err := readValue(i, inline, hasInline, name)
				if err != nil {
					return parsed, err
				}
				parsed.connectorServer = val
				i = next
			case "--state-dir":
				val, next, err := readValue(i, inline, hasInline, name)
				if err != nil {
					return parsed, err
				}
				parsed.connectorState = val
				i = next
			case "--approval":
				val, next, err := readValue(i, inline, hasInline, name)
				if err != nil {
					return parsed, err
				}
				parsed.connectorAppr = val
				i = next
			case "--native":
				parsed.connectorNative = true
			case "--isolated-pty":
				parsed.connectorPTY = true
			case "--no-command":
				parsed.connectorNoCmd = true
			default:
				return parsed, fmt.Errorf("unknown autostart option: %s", name)
			}
			continue
		}
		if !actionSet {
			actionSet = true
			switch tok {
			case "install", "uninstall", "remove", "status", "start", "stop", "restart", "render":
				parsed.action = tok
			default:
				parsed.action = "status"
			}
			continue
		}
		parsed.roleArgs = append(parsed.roleArgs, tok)
	}
	return parsed, nil
}

func writeAutostartUsage(out io.Writer) {
	out, helpDone := ofHelpOutput(out)
	defer helpDone()
	_, _ = fmt.Fprintln(out, "Usage:")
	_, _ = fmt.Fprintln(out, "  aih server autostart [status|install|uninstall|start|stop|restart|render] [--role server|connector|clipboard] [--label NAME] [--prefer-schtasks] [--json]")
	_, _ = fmt.Fprintln(out, "  Connector options: --root DIR [--server PROFILE] [--native --state-dir DIR] [--isolated-pty] [--approval all|destructive|never] [--no-command]")
	_, _ = fmt.Fprintln(out, "  Clipboard options: -- resident-run <role> <args...> [--auto-capture --capture-peer NODE_ID] [--auto-paste]")
}

func resolveAutostartRoleOptions(runtime commandRuntime, role autostart.ServiceRole, parsed autostartCLIArgs, requireBinary bool) (autostart.Options, error) {
	if role == autostart.RoleServer {
		opts, err := resolveAutostartOptionsWithBinary(runtime, requireBinary)
		if err != nil {
			return autostart.Options{}, err
		}
		if parsed.label != "" {
			opts.Label = parsed.label
		}
		return autostart.BuildRoleOptions(role, opts, parsed.roleArgs)
	}
	home, err := projectedhome.ResolveAIHome(runtime.lookupEnv, runtime.userHomeDir)
	if err != nil {
		return autostart.Options{}, err
	}
	hostHome := projectedhome.ResolveHostHome(runtime.lookupEnv, runtime.userHomeDir)
	if hostHome == "" {
		return autostart.Options{}, errors.New("autostart_host_home_unavailable")
	}
	cliBinary := resolveAutostartCLIBinary(runtime, home)
	if cliBinary == "" && requireBinary {
		return autostart.Options{}, errors.New("autostart_cli_binary_not_found")
	}
	roleArgs := make([]string, 0, len(parsed.roleArgs)+8)
	if role == autostart.RoleConnector {
		if parsed.connectorServer != "" {
			roleArgs = append(roleArgs, "--server", parsed.connectorServer)
		}
		if parsed.connectorRoot != "" {
			roleArgs = append(roleArgs, "--root", parsed.connectorRoot)
		}
		if parsed.connectorNative {
			roleArgs = append(roleArgs, "--native")
		}
		if parsed.connectorState != "" {
			roleArgs = append(roleArgs, "--state-dir", parsed.connectorState)
		}
		if parsed.connectorPTY {
			roleArgs = append(roleArgs, "--isolated-pty")
		}
		if parsed.connectorNoCmd {
			roleArgs = append(roleArgs, "--no-command")
		}
		if parsed.connectorAppr != "" {
			roleArgs = append(roleArgs, "--approval", parsed.connectorAppr)
		}
	}
	roleArgs = append(roleArgs, parsed.roleArgs...)
	if role == autostart.RoleClipboard && (parsed.action == "install" || parsed.action == "render") {
		roleArgs, err = clipboardServiceArgs(roleArgs)
		if err != nil {
			return autostart.Options{}, err
		}
	}
	label := strings.TrimSpace(parsed.label)
	if label == "" {
		label = autostart.DefaultLabelForRole(role)
	}
	base := autostart.Options{
		Label:        label,
		Home:         home,
		HostHome:     hostHome,
		ServerBinary: cliBinary,
	}
	return autostart.BuildRoleOptions(role, base, roleArgs)
}

func resolveAutostartCLIBinary(runtime commandRuntime, home string) string {
	candidates := []string{strings.TrimSpace(readEnv(runtime.lookupEnv, "AIH_EXECUTABLE"))}
	if raw, err := os.ReadFile(filepath.Join(home, "distribution-install.json")); err == nil && len(raw) <= 64*1024 {
		var receipt map[string]any
		if json.Unmarshal(raw, &receipt) == nil {
			candidates = append(candidates, textValue(receipt["launcher"]))
		}
	}
	if exe, err := os.Executable(); err == nil {
		if resolved, linkErr := filepath.EvalSymlinks(exe); linkErr == nil {
			exe = resolved
		}
		candidates = append(candidates, exe)
	}
	if found := firstExisting(candidates...); found != "" {
		return found
	}
	if resolved, err := exec.LookPath("aih"); err == nil {
		return resolved
	}
	return ""
}

func writeAutostartStatus(runtime commandRuntime, role autostart.ServiceRole, status autostart.Status) {
	if renderAutostartStatusHUD(runtime, role, status) {
		return
	}
	_, _ = fmt.Fprintf(runtime.stdout, "[aih] %s autostart status\n", role)
	backend := status.Backend
	if backend == "" {
		backend = autostartType()
	}
	_, _ = fmt.Fprintf(runtime.stdout, "  type: %s\n", backend)
	_, _ = fmt.Fprintf(runtime.stdout, "  installed: %t\n", status.Installed)
	_, _ = fmt.Fprintf(runtime.stdout, "  loaded: %t\n", status.Loaded)
	_, _ = fmt.Fprintf(runtime.stdout, "  file: %s\n", status.File)
	_, _ = fmt.Fprintf(runtime.stdout, "  label: %s\n", status.Label)
	if status.PID > 0 {
		_, _ = fmt.Fprintf(runtime.stdout, "  pid: %d\n", status.PID)
	}
	if status.LingerStatus != "" {
		_, _ = fmt.Fprintf(runtime.stdout, "  linger: %s\n", status.LingerStatus)
	}
	if status.Remediation != "" {
		_, _ = fmt.Fprintf(runtime.stdout, "  remediation: %s\n", status.Remediation)
	}
}

func autostartType() string {
	switch goruntime.GOOS {
	case "darwin":
		return "launchd"
	case "windows":
		return "windows-scheduled-task"
	default:
		return "systemd"
	}
}

func resolveAutostartOptions(runtime commandRuntime) (autostart.Options, error) {
	return resolveAutostartOptionsWithBinary(runtime, true)
}

// resolveAutostartOptionsLoose 允许 ServerBinary 缺失；status/stop 只需要
// label、home 和 pid，不应因为找不到 server 二进制而无法诊断。
func resolveAutostartOptionsLoose(runtime commandRuntime) (autostart.Options, error) {
	return resolveAutostartOptionsWithBinary(runtime, false)
}

func resolveAutostartOptionsWithBinary(runtime commandRuntime, requireBinary bool) (autostart.Options, error) {
	home, err := projectedhome.ResolveAIHome(runtime.lookupEnv, runtime.userHomeDir)
	if err != nil {
		return autostart.Options{}, err
	}
	hostHome := projectedhome.ResolveHostHome(runtime.lookupEnv, runtime.userHomeDir)
	if hostHome == "" {
		return autostart.Options{}, errors.New("autostart_host_home_unavailable")
	}
	receiptExecutable, receiptRoot := readInstallReceipt(home)
	// 仓库根目录的 aih-server 只是构建产物，不是 canonical 运行入口。
	// 优先选择 bin/native/<goos>-<goarch>/aih-server；若只能选到没有
	// build stamp 的 sibling，而同树里有已校验的 canonical 构建，则改用它。
	packagedBinary := packagedServerSibling("aih-server")
	siblingBinary := executableSibling("aih-server")
	serverBinary := firstExisting(
		strings.TrimSpace(readEnv(runtime.lookupEnv, "AIH_SERVER_BINARY")),
		receiptExecutable,
		packagedBinary,
		runtimeServerBinary(home),
		siblingBinary,
	)
	if serverBinary == "" {
		if resolved, lookupErr := exec.LookPath("aih-server"); lookupErr == nil {
			serverBinary = resolved
		}
	}
	if serverBinary == siblingBinary && packagedBinary != "" && packagedBinary != siblingBinary &&
		serverBinaryStamped(packagedBinary) && !serverBinaryStamped(siblingBinary) {
		serverBinary = packagedBinary
	}
	if serverBinary == "" && requireBinary {
		return autostart.Options{}, errors.New("autostart_server_binary_not_found")
	}
	webDir := ""
	candidates := []string{
		strings.TrimSpace(readEnv(runtime.lookupEnv, "AIH_WEB_DIR")),
	}
	if receiptRoot != "" {
		candidates = append(candidates, filepath.Join(receiptRoot, "web", "dist"))
	}
	candidates = append(candidates,
		filepath.Join(filepath.Dir(serverBinary), "web", "dist"),
		filepath.Join(filepath.Dir(serverBinary), "..", "web", "dist"),
		filepath.Join(filepath.Dir(serverBinary), "..", "..", "..", "web", "dist"),
	)
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if info, statErr := os.Stat(filepath.Join(candidate, "index.html")); statErr == nil && !info.IsDir() {
			webDir = candidate
			break
		}
	}
	label := strings.TrimSpace(readEnv(runtime.lookupEnv, "AIH_AUTOSTART_LABEL"))
	if label == "" {
		label = autostart.DefaultLabel
	}
	nodeBinary := strings.TrimSpace(readEnv(runtime.lookupEnv, "AIH_NODE_BIN"))
	if nodeBinary == "" {
		nodeBinary = runtimebin.ResolveNode("")
	}
	return autostart.Options{
		Label:          label,
		Home:           home,
		HostHome:       hostHome,
		ServerBinary:   serverBinary,
		WebDir:         webDir,
		NodeDependency: pluginhost.EnabledNodeDependency,
		NodeBinary:     nodeBinary,
	}, nil
}

// runtimeServerBinary 返回当前运行实例实际加载的 server 路径，作为
// autostart 解析的兜底：安装器没有 distribution receipt、CLI 旁边也没有
// sibling 时，status/restart 仍能拿到正在跑的 canonical 二进制。
func runtimeServerBinary(home string) string {
	raw, err := os.ReadFile(filepath.Join(home, "run", "go-server-runtime.json"))
	if err != nil || len(raw) > 64*1024 {
		return ""
	}
	var decoded struct {
		Executable string `json:"executable"`
	}
	if json.Unmarshal(raw, &decoded) != nil {
		return ""
	}
	value := strings.TrimSpace(decoded.Executable)
	if value == "" {
		return ""
	}
	if info, statErr := os.Stat(value); statErr != nil || !info.Mode().IsRegular() {
		return ""
	}
	return value
}

func readInstallReceipt(home string) (string, string) {
	raw, err := os.ReadFile(filepath.Join(home, "distribution-install.json"))
	if err != nil || len(raw) > 64*1024 {
		return "", ""
	}
	var decoded map[string]any
	if json.Unmarshal(raw, &decoded) != nil {
		return "", ""
	}
	if textValue(decoded["state"]) != "installed" {
		return "", ""
	}
	return textValue(decoded["executable"]), textValue(decoded["packageRoot"])
}

func readEnv(lookup func(string) (string, bool), key string) string {
	value, _ := lookup(key)
	return value
}

func textValue(value any) string {
	text, _ := value.(string)
	return strings.TrimSpace(text)
}

func packagedServerSibling(name string) string {
	executable, err := os.Executable()
	if err != nil {
		return ""
	}
	if resolved, linkErr := filepath.EvalSymlinks(executable); linkErr == nil {
		executable = resolved
	}
	candidate := filepath.Join(filepath.Dir(executable), "bin", "native", goruntime.GOOS+"-"+goruntime.GOARCH, name)
	if goruntime.GOOS == "windows" {
		candidate += ".exe"
	}
	if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
		return candidate
	}
	return ""
}

func executableSibling(name string) string {
	executable, err := os.Executable()
	if err != nil {
		return ""
	}
	if resolved, linkErr := filepath.EvalSymlinks(executable); linkErr == nil {
		executable = resolved
	}
	candidate := filepath.Join(filepath.Dir(executable), name)
	if goruntime.GOOS == "windows" {
		candidate += ".exe"
	}
	if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
		return candidate
	}
	return ""
}

// serverBinaryStamped 校验二进制与同目录 build stamp 的 sha256 是否一致。
// 只用于 autostart 选择运行入口，不参与其他构建流程。
func serverBinaryStamped(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	raw, err := os.ReadFile(path + ".build.json")
	if err != nil || len(raw) > 64*1024 {
		return false
	}
	var stamp struct {
		BinarySHA256 string `json:"binary_sha256"`
	}
	if json.Unmarshal(raw, &stamp) != nil {
		return false
	}
	expected := strings.ToLower(strings.TrimSpace(stamp.BinarySHA256))
	if expected == "" {
		return false
	}
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return false
	}
	return hex.EncodeToString(hash.Sum(nil)) == expected
}

func firstExisting(candidates ...string) string {
	for _, candidate := range candidates {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}
