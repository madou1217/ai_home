package pluginhost

import (
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/madou1217/ai_home/internal/pluginerr"
	"github.com/madou1217/ai_home/internal/runtime/runtimebin"
)

const (
	codeProcessSandboxUnavailable = "plugin_sandbox_backend_unavailable"
	codeProcessSandboxPolicy      = "plugin_sandbox_policy_unsupported"
	codeProcessSandboxState       = "plugin_sandbox_state_invalid"
	codeProcessSandboxRuntime     = "plugin_sandbox_runtime_unsupported"
	codeProcessSandboxStart       = "plugin_sandbox_start_failed"
	codeProcessSandboxPipe        = "plugin_sandbox_pipe_failed"
)

// processSandboxPolicy is deliberately narrower than a host capability grant.
// In particular, an HTTPS origin is not a raw socket grant, and state is never
// the artifact directory. No configuration value adds filesystem/network rights.
type processSandboxPolicy struct {
	artifact   string
	entry      string
	state      string
	readState  bool
	writeState bool
}

func resolveProcessPluginCommand(spec PluginSpec) string {
	argv := spec.ExecArgv
	if len(argv) == 0 {
		argv = []string{spec.EntryPath}
	}
	command := argv[0]
	if strings.HasPrefix(command, "./") || strings.HasPrefix(command, "../") {
		command = filepath.Join(spec.Directory, command)
	}
	return runtimebin.PluginCommand(command)
}

// validateProcessPluginAdmission verifies that a process plugin declares
// contributions, satisfies the sandbox policy, and can bind its runtime
// interpreter on the current platform before entering HybridHost.Prepare.
func validateProcessPluginAdmission(spec PluginSpec) error {
	if len(manifestContributions(spec.Manifest)) == 0 {
		return pluginerr.New("plugin_process_contributions_missing", "process 插件没有声明 contributes")
	}
	policy, err := processSandboxPolicyFor(spec)
	if err != nil {
		return err
	}
	return platformProcessSandboxCheck(policy, resolveProcessPluginCommand(spec))
}

// newProcessSandboxCommand is the only process-plugin spawn constructor.
// A non-nil cleanup is an ownership transfer even when Cmd is nil and err is
// non-nil. After Start it must not run until the original Cmd has been waited.
func newProcessSandboxCommand(spec PluginSpec, command string, args, env []string) (*exec.Cmd, func() error, error) {
	policy, err := processSandboxPolicyFor(spec)
	if err != nil {
		return nil, nil, err
	}
	return platformProcessSandboxCommand(policy, command, args, env)
}

// Policy resources can exist before a Cmd does. Failed removals remain retryable;
// an unconfirmed Close retains the original file and error, not a reopened FD.
type processSandboxResources struct {
	mu             sync.Mutex
	directory      string
	profile        string
	file           *os.File
	closeAttempted bool
	closeErr       error
}

func (owned *processSandboxResources) closeFile() error {
	owned.mu.Lock()
	defer owned.mu.Unlock()
	return owned.closeFileLocked()
}

func (owned *processSandboxResources) closeFileLocked() error {
	if owned.file != nil && !owned.closeAttempted {
		owned.closeAttempted = true
		owned.closeErr = owned.file.Close()
		if owned.closeErr == nil {
			owned.file = nil
		}
	}
	return owned.closeErr
}

func (owned *processSandboxResources) cleanup() error {
	owned.mu.Lock()
	defer owned.mu.Unlock()
	if err := owned.closeFileLocked(); err != nil {
		return err // Do not unlink a policy whose original close is UNKNOWN.
	}
	if owned.profile != "" {
		if err := os.Remove(owned.profile); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		owned.profile = ""
	}
	if owned.directory != "" {
		if err := os.Remove(owned.directory); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		owned.directory = ""
	}
	return nil
}

func processSandboxPolicyFor(spec PluginSpec) (processSandboxPolicy, error) {
	var policy processSandboxPolicy
	artifact, err := processSandboxDirectory(spec.Directory)
	if err != nil {
		return policy, pluginerr.New(codeProcessSandboxPolicy, "插件目录不是可绑定的只读 artifact 目录")
	}
	entry, err := filepath.EvalSymlinks(spec.EntryPath)
	if err != nil || !filepath.IsAbs(entry) || !processSandboxWithin(artifact, entry) || entry == artifact {
		return policy, pluginerr.New(codeProcessSandboxPolicy, "插件入口不在已绑定的 artifact 目录内")
	}
	info, err := os.Stat(entry)
	if err != nil || !info.Mode().IsRegular() || !processSandboxSafePath(entry) {
		return policy, pluginerr.New(codeProcessSandboxPolicy, "插件入口不是可绑定的普通文件")
	}
	policy.artifact, policy.entry = artifact, entry
	permissions, exists := spec.Manifest["permissions"]
	if !exists || permissions == nil {
		return policy, nil
	}
	object, ok := permissions.(map[string]any)
	if !ok {
		return policy, pluginerr.New(codeProcessSandboxPolicy, "插件权限不是 canonical permissions 对象")
	}
	for name := range object {
		switch name {
		case "network", "filesystem", "secrets", "environment", "installers", "accountRequest", "translationEndpoint":
		case "proxyBridge":
			// No native network rights are added to the child. The separately
			// owned host service uses only actual accepted/private scope.
			if spec.bridgeAdmission == nil || !processBridgeDeclared(spec.Manifest) {
				return policy, pluginerr.New("plugin_host_permission_denied", "proxyBridge 缺少实际受信制品与已确认权限绑定")
			}
		case "processSnapshot":
			if _, ok := object[name].(bool); !ok {
				return policy, pluginerr.New(codeProcessSandboxPolicy, "processSnapshot 不是 canonical boolean")
			}
			if processSnapshotDeclared(spec.Manifest) && !validProcessBrokerAdmission(spec) {
				return policy, pluginerr.New("plugin_host_permission_denied", "processSnapshot 缺少原安装制品与真实确认绑定")
			}
		default:
			return policy, pluginerr.New(codeProcessSandboxPolicy, "插件权限需要尚未接线的隔离 backend 或 host broker")
		}
	}
	origins, err := processSandboxStrings(object["network"])
	if err != nil {
		return policy, pluginerr.New(codeProcessSandboxPolicy, "network 权限不是 HTTPS origin 列表")
	}
	for _, origin := range origins {
		parsed, err := url.Parse(origin)
		if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Path != "" && parsed.Path != "/") {
			return policy, pluginerr.New(codeProcessSandboxPolicy, "network 权限不是 HTTPS origin 列表")
		}
	}
	if len(origins) != 0 {
		// Seatbelt IP/port filters cannot enforce HTTPS origin semantics. A
		// separately authorized, origin-checking broker is required; never
		// reopen arbitrary network*, DNS, Unix sockets or loopback here.
		return policy, pluginerr.New(codeProcessSandboxPolicy, "HTTPS origin 权限需要已确认的 host broker，不能转为原生 socket 许可")
	}
	if installers, exists := object["installers"]; exists {
		flag, ok := installers.(bool)
		if !ok || flag {
			return policy, pluginerr.New(codeProcessSandboxPolicy, "安装器权限需要独立的 host broker，不能扩为任意进程或文件权限")
		}
	}
	for _, name := range []string{"secrets", "environment"} {
		if _, err := processSandboxStrings(object[name]); err != nil {
			return policy, pluginerr.New(codeProcessSandboxPolicy, "插件权限列表不是 canonical 字符串列表")
		}
	}
	filesystem, exists := object["filesystem"]
	if !exists || filesystem == nil {
		return policy, nil
	}
	fs, ok := filesystem.(map[string]any)
	if !ok {
		return policy, pluginerr.New(codeProcessSandboxPolicy, "filesystem 权限不是 canonical 对象")
	}
	for direction, value := range fs {
		if direction != "read" && direction != "write" {
			return policy, pluginerr.New(codeProcessSandboxPolicy, "filesystem 只接受 read/write state 权限")
		}
		scopes, err := processSandboxStrings(value)
		if err != nil {
			return policy, pluginerr.New(codeProcessSandboxPolicy, "filesystem 权限不是 state 列表")
		}
		for _, scope := range scopes {
			if scope != "state" {
				return policy, pluginerr.New(codeProcessSandboxPolicy, "filesystem 只允许 state，不接受 artifact 或任意路径")
			}
			if direction == "read" {
				policy.readState = true
			} else {
				policy.writeState = true
			}
		}
	}
	if policy.readState || policy.writeState {
		if spec.views.Publisher == "" {
			return policy, pluginerr.New(codeProcessSandboxState, "state 尚未通过宿主签名与权限确认绑定")
		}
		state, err := processSandboxDirectory(spec.StateDir)
		if err != nil || processSandboxWithin(artifact, state) || processSandboxWithin(state, artifact) {
			return policy, pluginerr.New(codeProcessSandboxState, "state 必须是独立于 artifact 的已绑定私有目录")
		}
		info, err := os.Stat(state)
		if err != nil || info.Mode().Perm()&0o077 != 0 {
			return policy, pluginerr.New(codeProcessSandboxState, "state 目录必须保持私有权限")
		}
		policy.state = state
	}
	return policy, nil
}

func processSandboxStrings(value any) ([]string, error) {
	if value == nil {
		return nil, nil
	}
	switch list := value.(type) {
	case []string:
		return list, nil
	case []any:
		out := make([]string, 0, len(list))
		for _, value := range list {
			item, ok := value.(string)
			if !ok {
				return nil, pluginerr.New(codeProcessSandboxPolicy, "权限列表项必须是字符串")
			}
			out = append(out, item)
		}
		return out, nil
	default:
		return nil, pluginerr.New(codeProcessSandboxPolicy, "权限必须是字符串列表")
	}
}

func processSandboxDirectory(value string) (string, error) {
	if value == "" || !filepath.IsAbs(value) || !processSandboxSafePath(value) {
		return "", pluginerr.New(codeProcessSandboxPolicy, "隔离目录必须是固定绝对路径")
	}
	path, err := filepath.EvalSymlinks(value)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || path == string(filepath.Separator) || !processSandboxSafePath(path) || info.Mode().Perm()&0o022 != 0 {
		return "", pluginerr.New(codeProcessSandboxPolicy, "隔离目录类型或权限不可绑定")
	}
	return path, nil
}

func processSandboxWithin(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func processSandboxSafePath(path string) bool {
	return utf8.ValidString(path) && !strings.ContainsFunc(path, func(r rune) bool { return r < 0x20 || r == 0x7f })
}
