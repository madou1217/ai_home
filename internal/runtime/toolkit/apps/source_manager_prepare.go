package apps

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/hostexec"
)

// Prepared tools are job-local. The application itself is installed with the
// manager's normal global package layout and remains usable after this directory
// is removed. Nothing private is published to PATH or to the source inventory.
type preparedInstallManager struct {
	method, command string
	args            []string
}

func sourceManagerPrerequisite(plan LifecyclePlan) string {
	switch installMethodForPlan(plan) {
	case "npm", "pnpm", "yarn":
		return "需要 Node.js 运行环境；安装任务可临时准备所选包管理器。"
	case "bun":
		return "安装任务可临时准备当前平台的 Bun 可执行程序。"
	case "brew":
		return "按 Homebrew 官方说明完成本机安装后，使用此方式继续。"
	case "winget", "msstore":
		return "安装或修复 Windows 应用安装程序（App Installer），然后使用此方式继续。"
	case "scoop":
		return "按 Scoop 官方说明在当前 Windows 用户下安装 Scoop。"
	case "choco":
		return "按 Chocolatey 官方说明安装命令行工具。"
	case "uv":
		return "按 uv 官方说明安装命令行工具。"
	default:
		return "此方式需要本机提供安装命令 " + plan.Command + "。"
	}
}

func sourceManagerPrerequisiteURL(plan LifecyclePlan) string {
	switch installMethodForPlan(plan) {
	case "npm", "pnpm", "yarn":
		return "https://nodejs.org/en/download"
	case "bun":
		return "https://bun.com/docs/installation"
	case "brew":
		return "https://brew.sh/"
	case "winget", "msstore":
		return "https://learn.microsoft.com/windows/package-manager/winget/"
	case "scoop":
		return "https://scoop.sh/"
	case "choco":
		return "https://chocolatey.org/install"
	case "uv":
		return "https://docs.astral.sh/uv/getting-started/installation/"
	}
	return ""
}

func sourceManagerNode(opts Options) (string, error) {
	if resolvePlatform(opts) == platformWindows {
		if filepath.IsAbs(opts.NodeExecPath) && strings.EqualFold(filepath.Base(opts.NodeExecPath), "node.exe") && isExecutableFile(platformWindows, opts.NodeExecPath) {
			return opts.NodeExecPath, nil
		}
		return windowsNPMExecutable("node.exe", opts)
	}
	if filepath.IsAbs(opts.NodeExecPath) && isExecutableFile(resolvePlatform(opts), opts.NodeExecPath) {
		return opts.NodeExecPath, nil
	}
	if opts.LookPath != nil {
		return opts.LookPath("node")
	}
	for _, dir := range filepath.SplitList(envLookup(resolveEnvMap(opts), "PATH")) {
		if filepath.IsAbs(dir) {
			p := filepath.Join(dir, "node")
			if isExecutableFile(resolvePlatform(opts), p) {
				return p, nil
			}
		}
	}
	return "", exec.ErrNotFound
}

func canPrepareSourceManager(opts Options, plan LifecyclePlan) bool {
	spec, ok := sourceManagerPackage(installMethodForPlan(plan), opts)
	if !ok {
		return false
	}
	if spec.native {
		return true
	}
	_, err := sourceManagerNode(opts)
	if err == nil {
		return true
	}
	_, ok = installNodeForPlan(plan, opts)
	return ok
}

func prepareSourceManager(ctx context.Context, plan LifecyclePlan, opts Options) (Options, func(), error) {
	done := func() {}
	// Remote executor ports only accept a command installed on their target.
	// The local host runner owns the temporary filesystem and verified artifact.
	switch opts.Executor.(type) {
	case nil, hostexec.Executor, *hostexec.Executor:
	default:
		return opts, done, nil
	}
	method := installMethodForPlan(plan)
	spec, supported := sourceManagerPackage(method, opts)
	if !supported {
		return opts, done, nil
	}
	command := ""
	nodeTarget := ""
	if !spec.native {
		var err error
		command, err = sourceManagerNode(opts)
		if err != nil {
			var allowed bool
			nodeTarget, allowed = installNodeForPlan(plan, opts)
			if !allowed {
				return opts, done, fmt.Errorf("%s：%s", method, sourceManagerPrerequisite(plan))
			}
		}
	}
	// A standalone pnpm command can run without a system Node. Keep the
	// selected working manager when Codex supplies its own native payload.
	if planManagerAvailable(opts, plan) {
		return opts, done, nil
	}
	staging, err := os.MkdirTemp("", "aih-install-tool-*")
	if err != nil {
		return opts, done, err
	}
	cleanup := func() { _ = os.RemoveAll(staging) }
	// Preparation shares a bounded budget across both verified archives.
	// A healthy slow transfer should last as long as its install plan allows.
	timeout := plan.Timeout
	if timeout <= 0 {
		timeout = defaultPlanExecTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client, err := sourceRegistryClient(opts, timeout)
	if err != nil {
		cleanup()
		return opts, done, err
	}
	defer client.CloseIdleConnections()
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" || (req.URL.Host != "registry.npmjs.org" && req.URL.Host != "nodejs.org") || len(via) > 3 {
			return fmt.Errorf("安装器下载重定向无效")
		}
		return nil
	}
	if nodeTarget != "" {
		command, err = prepareInstallNode(ctx, client, nodeTarget, staging, opts)
		if err != nil {
			cleanup()
			return opts, done, fmt.Errorf("准备 Node.js %s 失败：%w", installNodeVersion, err)
		}
		opts = withInstallNode(opts, command, method)
	}
	entry, err := unpackSourceManager(ctx, client, spec, staging, sourceManagerCacheFile(spec, opts))
	if err != nil {
		cleanup()
		return opts, done, fmt.Errorf("准备 %s %s 失败：%w", method, spec.version, err)
	}
	manager := &preparedInstallManager{method: method, command: command, args: []string{entry}}
	if spec.native {
		manager.command = entry
		manager.args = nil
	}
	opts.preparedManager = manager
	if method == "pnpm" {
		opts, err = withPreparedPNPMHome(opts)
		if err != nil {
			cleanup()
			return opts, done, err
		}
	}
	return opts, cleanup, nil
}

// A first global pnpm install needs a global bin path even if the user has
// never run pnpm setup. Use its native per-user location, honoring configured
// roots, and modify PATH only for the child job.
func withPreparedPNPMHome(opts Options) (Options, error) {
	env := resolveEnvMap(opts)
	home := ResolveHostHome(opts)
	if !filepath.IsAbs(home) {
		return opts, fmt.Errorf("无法确定 pnpm 的用户目录")
	}
	config := filepath.Join(nonEmpty(envLookup(env, "XDG_CONFIG_HOME"), filepath.Join(home, ".config")), "pnpm")
	pnpmHome := filepath.Join(home, ".local", "share", "pnpm")
	switch resolvePlatform(opts) {
	case platformMacOS:
		config = filepath.Join(home, "Library", "Preferences", "pnpm")
		pnpmHome = filepath.Join(home, "Library", "pnpm")
	case platformWindows:
		local := nonEmpty(envLookup(env, "LOCALAPPDATA"), filepath.Join(home, "AppData", "Local"))
		config = filepath.Join(local, "pnpm", "config")
		pnpmHome = filepath.Join(local, "pnpm")
	}
	yaml := filepath.Join(config, "config.yaml")
	homeDir := firstNonEmpty(envLookup(env, "PNPM_HOME"), managerPathSetting(yaml, "pnpmHomeDir", home), pnpmHome)
	if !filepath.IsAbs(homeDir) {
		return opts, fmt.Errorf("PNPM_HOME 必须为绝对路径")
	}
	npmrc := nonEmpty(envLookup(env, "NPM_CONFIG_USERCONFIG"), filepath.Join(home, ".npmrc"))
	bin := firstNonEmpty(envLookup(env, "NPM_CONFIG_GLOBAL_BIN_DIR"), managerPathSetting(yaml, "globalBinDir", home), managerPathSetting(filepath.Join(config, "rc"), "global-bin-dir", home), managerPathSetting(npmrc, "global-bin-dir", home), homeDir)
	if !filepath.IsAbs(bin) {
		return opts, fmt.Errorf("pnpm 全局命令目录必须为绝对路径")
	}
	// pnpm stores the physical virtual-store directory, then compares it as
	// a string on every update. Canonicalize symlinked temp/user prefixes
	// before the first install too, including not-yet-created descendants.
	homeDir, bin = physicalInstallDir(homeDir), physicalInstallDir(bin)
	globalDir := firstNonEmpty(envLookup(env, "NPM_CONFIG_GLOBAL_DIR"), managerPathSetting(yaml, "globalDir", home), managerPathSetting(filepath.Join(config, "rc"), "global-dir", home), managerPathSetting(npmrc, "global-dir", home))
	jobEnv := map[string]string{"PNPM_HOME": homeDir, "PATH": bin + string(os.PathListSeparator) + filepath.Join(homeDir, "bin") + string(os.PathListSeparator) + envLookup(env, "PATH")}
	if filepath.IsAbs(globalDir) {
		jobEnv["NPM_CONFIG_GLOBAL_DIR"] = physicalInstallDir(globalDir)
	}
	opts.Env = sourceToolEnv(opts, jobEnv)
	return opts, nil
}

func physicalInstallDir(dir string) string {
	dir = filepath.Clean(dir)
	if actual, err := filepath.EvalSymlinks(dir); err == nil {
		return actual
	}
	parent := filepath.Dir(dir)
	if parent == dir {
		return dir
	}
	return filepath.Join(physicalInstallDir(parent), filepath.Base(dir))
}

// Windows environment keys are case insensitive. The parent may spell PATH
// "Path"; emitting both lets the child arbitrarily keep the old value.
func sourceToolEnv(opts Options, overrides map[string]string) map[string]string {
	if resolvePlatform(opts) != platformWindows {
		return mergePlanEnv(opts.Env, overrides)
	}
	out := make(map[string]string, len(opts.Env)+len(overrides))
	for k, v := range opts.Env {
		out[k] = v
	}
	for key, value := range overrides {
		for k := range out {
			if strings.EqualFold(k, key) {
				delete(out, k)
			}
		}
		spelling := key
		for _, v := range os.Environ() {
			k, _, _ := strings.Cut(v, "=")
			if strings.EqualFold(k, key) {
				spelling = k
				break
			}
		}
		out[spelling] = value
	}
	return out
}
