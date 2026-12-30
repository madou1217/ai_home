package apps

import (
	"context"
	"fmt"
	"github.com/madou1217/ai_home/internal/runtime/installpath"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/hostexec"
	"github.com/madou1217/ai_home/internal/runtime/codexruntime"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/environment"
)

// Package-manager .cmd shims cannot be launched using Windows CreateProcess.
// Resolve the manager's native executable or its installed Node/PowerShell entry,
// preserving separate argv for registry, package and prefix values.
func runSourceManager(ctx context.Context, plan LifecyclePlan, opts Options, execOpts environment.ExecOptions) environment.RunResult {
	if plan.ID == "codex_standalone_uninstall" {
		env := resolveEnvMap(opts)
		visible := envLookup(env, "CODEX_INSTALL_DIR")
		if visible == "" {
			if resolvePlatform(opts) == platformWindows {
				visible = filepath.Join(envLookup(env, "LOCALAPPDATA"), "Programs", "OpenAI", "Codex", "bin")
			} else {
				visible = filepath.Join(ResolveHostHome(opts), ".local", "bin")
			}
		}
		if err := codexruntime.UninstallStandalone(opts.InstallSourcePath, visible); err != nil {
			return environment.RunResult{Message: err.Error(), Stderr: err.Error()}
		}
		return environment.RunResult{OK: true}
	}
	cmd, args := plan.Command, plan.Args
	method := installMethodForPlan(plan)
	if execOpts.Dir == "" && (usesNodeForInstall(method) || method == "bun") {
		// Corepack and Yarn read the ambient checkout's packageManager field.
		// These are host-global jobs, independent of the caller's project.
		execOpts.Dir = os.TempDir()
	}
	if manager := opts.preparedManager; manager != nil && method == manager.method {
		cmd = manager.command
		args = append(append([]string(nil), manager.args...), args...)
	} else if resolvePlatform(opts) == platformWindows {
		var err error
		switch method {
		case "npm":
			cmd, args, err = windowsCodexNPMCommand(args, opts)
		case "pnpm", "yarn":
			cmd, args, err = windowsNodeManager(method, args, opts)
		case "scoop":
			cmd, err = windowsNPMExecutable("scoop.exe", opts)
			if err != nil {
				var script string
				script, err = windowsNPMExecutable("scoop.ps1", opts)
				if err == nil {
					cmd = windowsPowerShell
					args = append([]string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script}, args...)
				}
			}
		case "bun":
			cmd, err = windowsNPMExecutable("bun.exe", opts)
		}
		if err != nil {
			return environment.RunResult{SpawnFailed: true, Message: fmt.Sprintf("无法启动所选安装器 %s：%v", plan.Command, err)}
		}
	}
	result := opts.exec().Run(ctx, cmd, args, execOpts)
	if result.SpawnFailed {
		result.Message = fmt.Sprintf("无法启动所选安装器 %s：%s", plan.Command, formatExecFailure(result))
	}
	return result
}

func windowsNodeManager(method string, args []string, opts Options) (string, []string, error) {
	if native, err := windowsNPMExecutable(method+".exe", opts); err == nil {
		return native, args, nil
	}
	shim, err := windowsNPMExecutable(method+".cmd", opts)
	if err != nil {
		return "", nil, err
	}
	dir := filepath.Dir(shim)
	rels := []string{filepath.Join("node_modules", "corepack", "dist", method+".js")}
	if method == "pnpm" {
		rels = append([]string{filepath.Join("node_modules", "pnpm", "bin", "pnpm.cjs")}, rels...)
	} else {
		rels = append([]string{filepath.Join("node_modules", "yarn", "bin", "yarn.js"), "yarn.js"}, rels...)
	}
	for _, rel := range rels {
		entry := filepath.Join(dir, rel)
		if !fileExists(entry) {
			continue
		}
		node := filepath.Join(dir, "node.exe")
		if !isExecutableFile(platformWindows, node) {
			node = opts.NodeExecPath
			if node == "" {
				node, err = windowsNPMExecutable("node.exe", opts)
				if err != nil {
					return "", nil, err
				}
			}
			if !filepath.IsAbs(node) || !strings.EqualFold(filepath.Base(node), "node.exe") || !isExecutableFile(platformWindows, node) {
				return "", nil, fmt.Errorf("无有效的 node.exe 入口")
			}
		}
		return node, append([]string{entry}, args...), nil
	}
	return "", nil, fmt.Errorf("找不到 %s 安装的 Node 入口", method)
}

// A provider can have multiple global prefixes even for one manager. npm plans
// carry --prefix explicitly. Refuse a different pnpm/yarn/bun ownership root
// before a mutation, so verification cannot accidentally bless a second copy.
func scopeSourceManager(ctx context.Context, target *InstallTarget, plan *LifecyclePlan, opts Options) error {
	method, path := opts.InstallMethod, opts.InstallSourcePath
	if path == "" {
		return nil
	}
	if method == "choco" && target.Provider == "codex" && target.Kind == "cli" {
		root := chocolateyRoot(resolveEnvMap(opts))
		if installpath.ChocolateyCodexPackage(root, path) == "" {
			return fmt.Errorf("所选安装实例不属于当前 Chocolatey 安装目录：%s", path)
		}
		manager := filepath.Join(root, "choco.exe")
		if !isExecutableFile(resolvePlatform(opts), manager) {
			return fmt.Errorf("选定安装归属的 Chocolatey 不可用：%s", manager)
		}
		plan.Command = manager
		return nil
	}
	if method == "brew" {
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
		for _, marker := range []string{"/Cellar/", "/Caskroom/"} {
			if prefix, _, ok := strings.Cut(filepath.ToSlash(real), marker); ok {
				manager := filepath.Join(filepath.FromSlash(prefix), "bin", "brew")
				if !isExecutableFile(resolvePlatform(opts), manager) {
					return fmt.Errorf("选定安装归属的 Homebrew 不可用：%s", manager)
				}
				plan.Command = manager
				return nil
			}
		}
		return nil
	}
	if method != "pnpm" && method != "yarn" && method != "bun" {
		return nil
	}
	pkg := sourcePackageName(plan.Args[len(plan.Args)-1])
	query := *plan
	switch method {
	case "pnpm":
		query.Args = []string{"root", "--global"}
	case "yarn":
		query.Args = []string{"global", "dir"}
	case "bun":
		query.Args = []string{"pm", "bin", "--global"}
	}
	res := runSourceManager(ctx, query, opts, planExecOptions(8*time.Second, opts.Env, query.Env))
	dir := strings.TrimSpace(res.Stdout)
	if !res.OK || !filepath.IsAbs(dir) {
		return fmt.Errorf("无法确认 %s 的全局安装目录", method)
	}
	switch method {
	case "pnpm":
		if ownsNodePackageEntry(dir, pkg, path) {
			return nil
		}
		// pnpm 11 groups global packages below the reported versioned root.
		s := appInstallScan{opts: opts, platform: resolvePlatform(opts), home: ResolveHostHome(opts), env: resolveEnvMap(opts)}
		for _, location := range s.nodeInstallDirs(nil) {
			if location.method == "pnpm" && insideAppRoot(dir, location.modules) && ownsNodePackageEntry(location.modules, pkg, path) {
				return nil
			}
		}
	case "yarn":
		if ownsNodePackageEntry(filepath.Join(dir, "node_modules"), pkg, path) {
			return nil
		}
	}
	// Real global shims, including Windows .cmd wrappers, may sit outside
	// node_modules. Match the selected entry with this manager's own bin.
	if method != "bun" {
		if method == "pnpm" {
			query.Args = []string{"bin", "--global"}
		} else {
			query.Args = []string{"global", "bin"}
		}
		res = runSourceManager(ctx, query, opts, planExecOptions(8*time.Second, opts.Env, query.Env))
		dir = strings.TrimSpace(res.Stdout)
		if !res.OK || !filepath.IsAbs(dir) {
			return fmt.Errorf("无法确认 %s 的全局命令目录", method)
		}
	}
	spec := getInstaller(target.Provider)
	for _, name := range spec.CLI.BinaryNames {
		entry := findExecutableInDir(resolvePlatform(opts), dir, []string{name})
		if sameInstallationPath(entry, path) {
			return nil
		}
	}
	if method == "bun" {
		s := appInstallScan{opts: opts, platform: resolvePlatform(opts), home: ResolveHostHome(opts), env: resolveEnvMap(opts)}
		for _, location := range s.nodeInstallDirs(nil) {
			if location.method == "bun" && sameInstallationPath(dir, location.bin) && ownsNodePackageEntry(location.modules, pkg, path) {
				return nil
			}
		}
	}
	return fmt.Errorf("%s 当前全局目录与所选安装路径不匹配：%s", method, path)
}

// Yarn and Bun may hoist Codex's platform payload beside its wrapper; pnpm
// may junction it into a separate virtual-store sibling. Verify ownership via
// the exact main package dependency instead of trusting a shared parent path.
func ownsNodePackageEntry(modules, pkg, selected string) bool {
	dir := filepath.Join(modules, filepath.FromSlash(pkg))
	if insideAppRoot(dir, selected) {
		return true
	}
	if pkg == "@openai/codex" {
		native, err := codexruntime.NativeFromPackageDir(dir)
		return err == nil && sameInstallationPath(native, selected)
	}
	return false
}

// rewriteStaleHomebrewCaskInstall rewrites `brew install --cask <token>` to
// `brew reinstall --cask <token>` when the user manually deleted the .app bundle
// but Homebrew's Caskroom receipt remains behind (otherwise auto_updates casks
// exit 0 without restoring the app).
func rewriteStaleHomebrewCaskInstall(plan LifecyclePlan, target *InstallTarget, beforeSources []AppInstallation, opts Options) LifecyclePlan {
	if target == nil || target.Action != "install" || target.Kind != "desktop" {
		return plan
	}
	if resolvePlatform(opts) != platformMacOS || len(beforeSources) != 0 {
		return plan
	}
	switch opts.Executor.(type) {
	case nil, hostexec.Executor, *hostexec.Executor:
	default:
		return plan
	}
	if filepath.Base(strings.TrimSpace(plan.Command)) != "brew" {
		return plan
	}
	if len(plan.Args) < 3 || plan.Args[0] != "install" || plan.Args[1] != "--cask" {
		return plan
	}
	token := strings.TrimSpace(plan.Args[len(plan.Args)-1])
	if token == "" || strings.ContainsAny(token, "/\\") {
		return plan
	}
	if !hasHomebrewCaskroomReceipt(plan.Command, token) {
		return plan
	}
	updatedArgs := append([]string(nil), plan.Args...)
	updatedArgs[0] = "reinstall"
	plan.Args = updatedArgs
	return plan
}

func hasHomebrewCaskroomReceipt(brewCommand, token string) bool {
	var candidates []string
	if filepath.IsAbs(brewCommand) {
		prefix := filepath.Dir(filepath.Dir(filepath.Clean(brewCommand)))
		if prefix != "" {
			candidates = append(candidates, filepath.Join(prefix, "Caskroom", token))
		}
	}
	candidates = append(candidates,
		filepath.Join("/opt/homebrew/Caskroom", token),
		filepath.Join("/usr/local/Caskroom", token),
	)
	for _, candidate := range uniqueStrings(candidates) {
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return true
		}
	}
	return false
}

// Never use an installation which was already present under a different source
// or prefix as proof that this action succeeded.
func (m *JobManager) verifySourceMutation(ctx context.Context, target *InstallTarget, opts Options, before []AppInstallation) (string, error) {
	method, path := opts.InstallMethod, opts.InstallSourcePath
	for i := 0; i < m.verifyRetries; i++ {
		all := ScanAppInstallations(ctx, target.Provider, target.Kind, opts)
		selected := ""
		ambiguous := false
		for _, item := range all {
			// A native installer can create an ordinary untagged app bundle
			// or ARP entry. Attribute only a newly appeared candidate after a
			// successful recipe, and honor a path emitted by that installer.
			if item.Method != method {
				if item.Method != "manual" || target.Action == "uninstall" || (method != "official" && target.Kind != "desktop") || (target.Provider == "codex" && target.Kind == "cli" && method == "official") {
					continue
				}
				if opts.InstalledPath != "" && !sameInstallationPath(item.Path, opts.InstalledPath) {
					continue
				}
			}
			if sameInstallationPath(item.Path, path) {
				selected = item.Path
				ambiguous = false
				break
			}
			if target.Action == "uninstall" {
				continue
			}
			foundBefore := false
			for _, old := range before {
				if sameInstallationPath(item.Path, old.Path) {
					foundBefore = true
					break
				}
			}
			if !foundBefore {
				ambiguous = ambiguous || selected != ""
				selected = item.Path
			}
		}
		if target.Action == "uninstall" && selected == "" {
			return "", nil
		}
		if target.Action != "uninstall" && selected != "" && !ambiguous {
			if target.Kind == "cli" {
				if err := verifyInstalledCLIBinary(ctx, target, selected, opts); err != nil {
					return "", err
				}
			}
			return selected, nil
		}
		if i+1 < m.verifyRetries {
			if opts.Sleep != nil {
				if err := opts.Sleep(ctx, m.verifyRetryDelay); err != nil {
					return "", err
				}
			} else {
				timer := time.NewTimer(m.verifyRetryDelay)
				select {
				case <-ctx.Done():
					timer.Stop()
					return "", ctx.Err()
				case <-timer.C:
				}
			}
		}
	}
	return "", fmt.Errorf("%s命令已结束，但无法从所选来源 %s 验证 %s 的安装状态", lifecycleActionLabel(target.Action), method, target.Provider)
}
