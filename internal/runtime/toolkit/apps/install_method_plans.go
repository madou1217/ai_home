package apps

import (
	"context"
	"github.com/madou1217/ai_home/internal/runtime/installpath"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/codexruntime"
)

func installMethodForPlan(plan LifecyclePlan) string {
	command := strings.ToLower(basePlatformPath(platformWindows, plan.Command))
	command = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(command, ".exe"), ".cmd"), ".ps1")
	switch command {
	case "brew", "npm", "pnpm", "yarn", "bun", "uv", "scoop", "choco":
		return command
	case "winget":
		if argsMention(plan.Args, "msstore") {
			return "msstore"
		}
		return "winget"
	}
	switch {
	case strings.HasSuffix(plan.ID, "_linux_deb"):
		return "deb"
	case strings.HasSuffix(plan.ID, "_linux_rpm"):
		return "rpm"
	case strings.HasPrefix(plan.ID, "dsh_tui_"):
		return "tui-profile"
	case strings.Contains(plan.ID, "_linux_") && !strings.Contains(plan.ID, "official"):
		return "system"
	default:
		return "official"
	}
}

// lifecycleInstallCatalog lists real distribution recipes. Package managers
// are alternatives selected before execution, never an ordered retry list.
func lifecycleInstallCatalog(provider, kind string, opts Options) []LifecyclePlan {
	// List package identities once. The selected lifecycle plan applies its version.
	opts.InstallVersion = ""
	spec := getInstaller(provider)
	if spec == nil {
		return nil
	}
	plans := catalogLifecyclePlans(provider, kind, "install", opts, "", nil)
	platform := resolvePlatform(opts)
	if kind == "cli" && spec.CLI != nil {
		if pkg := registryInstallPackage(provider, platform, resolveArch(opts)); pkg != "" {
			foundNPM := false
			for _, plan := range plans {
				if isNPMCommand(plan.Command) {
					foundNPM = true
					break
				}
			}
			if !foundNPM {
				plans = append(plans, jsManagerPlan("npm", "install", pkg, opts, ""))
			}
			for _, method := range []string{"pnpm", "yarn", "bun"} {
				plans = append(plans, jsManagerPlan(method, "install", pkg, opts, ""))
			}
		}
		if provider == "codex" {
			switch platform {
			case platformMacOS:
				plans = append(plans, buildCaskPlan("codex", ""))
			case platformWindows:
				plans = append(plans, buildWingetPlan("OpenAI.Codex", "", "winget", opts))
			}
			if platform == platformWindows {
				plans = append(plans, buildPowerShellScriptPlan("codex_windows_official", "Codex 官方独立安装器", "https://chatgpt.com/codex/install.ps1", []string{"chatgpt.com"}, opts))
			} else {
				plans = append(plans, buildPosixScriptPlan("codex_posix_official", "Codex 官方独立安装器", "https://chatgpt.com/codex/install.sh", []string{"chatgpt.com"}, nil))
			}
		}
	}
	if platform == platformMacOS {
		// These distribution identifiers have been verified against Homebrew's
		// formula/cask metadata. A binary name alone is not a package mapping.
		if formula := map[string]string{"cli:pi": "pi-coding-agent", "cli:cline": "cline", "cli:kimi": "kimi-cli"}[kind+":"+provider]; formula != "" {
			plans = append(plans, buildBrewFormulaPlan(formula, ""))
		}
		if cask := map[string]string{"cli:kiro": "kiro-cli", "desktop:kiro": "kiro", "desktop:qoder": "qoder", "desktop:kimi": "kimi", "desktop:agy": "antigravity", "desktop:codebuddy": "codebuddy"}[kind+":"+provider]; cask != "" {
			plans = append(plans, buildCaskPlan(cask, ""))
		}
	}
	if platform == platformWindows {
		for _, entry := range windowsPackageSources[kind+":"+provider] {
			plans = append(plans, windowsManagerPlan(entry[0], "install", entry[1]))
		}
	}
	return filterValidPlans(plans)
}

// Distribution identifiers come from Scoop's Main/Extras manifests and the
// Chocolatey community catalog; never derive a package name from display text.
var windowsPackageSources = map[string][][2]string{
	"cli:codex":        {{"scoop", "main/codex"}, {"choco", "codex"}},
	"cli:claude":       {{"scoop", "main/claude-code"}, {"choco", "claude-code"}},
	"cli:opencode":     {{"scoop", "main/opencode"}},
	"desktop:claude":   {{"choco", "claude"}},
	"desktop:vscode":   {{"scoop", "extras/vscode"}, {"choco", "vscode"}},
	"desktop:cursor":   {{"scoop", "extras/cursor"}},
	"desktop:windsurf": {{"scoop", "extras/windsurf"}},
}

func windowsManagerPlan(method, action, pkg string) LifecyclePlan {
	command, verb := method, action
	if method == "choco" {
		command = "choco.exe"
		if action == "update" {
			verb = "upgrade"
		}
	} else if action != "install" {
		_, name, ok := strings.Cut(pkg, "/")
		if ok {
			pkg = name
		}
	}
	args := []string{verb, pkg}
	if method == "choco" {
		args = append(args, "-y")
	}
	return LifecyclePlan{ID: method + "_" + action, Label: method + " " + lifecycleActionLabel(action) + " " + pkg, Command: command, Args: args, Timeout: packagePlanTimeout}
}

func usesNodeForInstall(method string) bool {
	return method == "npm" || method == "pnpm" || method == "yarn"
}

// sourcePackageName strips the optional version from a validated npm spec.
func sourcePackageName(spec string) string {
	if i := strings.LastIndexByte(spec, '@'); i > 0 {
		return spec[:i]
	}
	return spec
}

func jsManagerPlan(method, action, pkg string, opts Options, installedPath string) LifecyclePlan {
	if !npmPackageNameRe.MatchString(pkg) {
		return LifecyclePlan{}
	}
	if opts.InstallVersion != "" && (action == "uninstall" || !codexruntime.IsExactNPMVersion(opts.InstallVersion)) {
		return LifecyclePlan{}
	}
	if method == "npm" {
		var plan LifecyclePlan
		switch action {
		case "install":
			plan = buildNpmPlan(pkg, opts)
		case "update":
			plan = buildNpmUpdatePlan(pkg, opts)
		case "uninstall":
			plan = buildNpmUninstallPlan(pkg, opts)
		default:
			return LifecyclePlan{}
		}
		if opts.InstallVersion != "" {
			plan.Args[2] = pkg + "@" + opts.InstallVersion
		}
		if installedPath != "" {
			prefix := externalNPMPrefix(installedPath, pkg, opts)
			if prefix == "" {
				return LifecyclePlan{}
			}
			plan.Args = append(plan.Args, "--prefix", prefix)
		}
		return plan
	}
	verb := "add"
	if action == "uninstall" {
		verb = "remove"
	}
	if opts.InstallVersion != "" {
		pkg += "@" + opts.InstallVersion
	} else if action == "update" {
		pkg += "@latest"
	}
	args := []string{verb, "--global", pkg}
	if method == "pnpm" && sourcePackageName(pkg) == "@openai/codex" {
		// Drop unreferenced versions from this installation’s virtual store
		// during the transaction. pnpm retains referenced packages and its shared store.
		args = []string{verb, "--global", "--config.modules-cache-max-age=0", pkg}
	}
	if method == "yarn" {
		args = []string{"global", verb, pkg}
	}
	return LifecyclePlan{ID: method + "_" + action, Label: method + " " + lifecycleActionLabel(action) + " " + pkg, Command: method, Args: args, Timeout: packagePlanTimeout}
}

func externalNPMPrefix(path, pkg string, opts Options) string {
	// A selected shim can point to a JS launcher or a nested native payload.
	platform := resolvePlatform(opts)
	candidates := []string{path}
	if real, err := installpath.Resolve(path); err == nil {
		candidates = append([]string{real}, candidates...)
	}
	for _, candidate := range candidates {
		slash := strings.ReplaceAll(candidate, "\\", "/")
		marker := "/node_modules/" + pkg + "/"
		idx := strings.Index(strings.ToLower(slash), strings.ToLower(marker))
		hoistedPlatform := false
		if idx < 0 && pkg == "@openai/codex" {
			host, _, _ := codexTarget(opts)
			if host != "" {
				marker = "/node_modules/@openai/codex-" + host + "/"
				idx = strings.Index(strings.ToLower(slash), strings.ToLower(marker))
				hoistedPlatform = idx >= 0
			}
		}
		if idx < 0 {
			continue
		}
		prefix := filepath.FromSlash(slash[:idx])
		if platform != platformWindows {
			if filepath.Base(prefix) != "lib" {
				continue
			}
			prefix = filepath.Dir(prefix)
		}
		if hoistedPlatform {
			native, err := codexruntime.NativeFromPrefix(prefix)
			if err != nil || !sameInstallationPath(native, path) {
				continue
			}
		}
		if prefix != "" {
			return prefix
		}
	}
	// Windows npm puts .cmd/.ps1 launchers beside the global node_modules.
	if platform == platformWindows {
		prefix := dirPlatformPath(platform, path)
		if fileExists(joinPlatformPath(platform, prefix, "node_modules", pkg, "package.json")) {
			return prefix
		}
	}
	return ""
}

func ResolveLifecyclePlans(provider, kind, action string, opts Options, installedPath string, record *DesktopRecord) []LifecyclePlan {
	provider, kind, action = strings.ToLower(strings.TrimSpace(provider)), strings.ToLower(strings.TrimSpace(kind)), strings.ToLower(strings.TrimSpace(action))
	method, path := selectedInstallSource(provider, kind, opts)
	if opts.InstallVersion != "" && !(usesNodeForInstall(method) || method == "bun") {
		return nil
	}
	for _, install := range lifecycleInstallCatalog(provider, kind, opts) {
		if installMethodForPlan(install) != method {
			continue
		}
		plan := sourceLifecyclePlan(provider, kind, action, method, path, install, record, opts)
		if path != "" && method == "winget" {
			candidates := appSourceCandidates(context.Background(), provider, kind, opts)
			var scope string
			var owned []AppInstallation
			for _, c := range candidates {
				if c.Method != method {
					continue
				}
				owned = append(owned, c)
				if sameInstallationPath(c.Path, path) {
					scope = c.Scope
				}
			}
			if scope == "ambiguous" {
				return nil
			}
			for _, c := range owned {
				if !sameInstallationPath(c.Path, path) && (scope == "" || c.Scope == "" || c.Scope == scope) {
					return nil
				}
			}
			if scope == "user" || scope == "machine" {
				plan.Args = append(plan.Args, "--scope", scope)
			}
		}
		if path != "" && method == "scoop" {
			env := resolveEnvMap(opts)
			root := nonEmpty(envLookup(env, "SCOOP_GLOBAL"), filepath.Join(envLookup(env, "ProgramData"), "scoop"))
			if filepath.IsAbs(root) && insideAppRoot(root, path) {
				plan.Args = append(plan.Args, "--global")
			}
		}
		return filterValidPlans([]LifecyclePlan{plan})
	}
	return nil
}

func sourceLifecyclePlan(provider, kind, action, method, path string, install LifecyclePlan, record *DesktopRecord, opts Options) LifecyclePlan {
	switch method {
	case "npm", "pnpm", "yarn", "bun":
		pkg := install.Args[len(install.Args)-1]
		if method == "npm" {
			pkg = install.Args[2]
		}
		if provider == "codex" && method == "npm" && action != "uninstall" && legacyCodexSelection(path, opts) {
			// Adopt a regular existing npm installation when upgrading an old
			// AIH release. Never rewrite the immutable generation in place.
			path = ""
			for _, item := range appSourceCandidates(context.Background(), provider, kind, opts) {
				if item.Method == "npm" && !legacyCodexSelection(item.Path, opts) {
					path = item.Path
					break
				}
			}
		}
		return jsManagerPlan(method, action, pkg, opts, path)
	case "scoop", "choco":
		return windowsManagerPlan(method, action, install.Args[1])
	case "winget", "msstore":
		if action == "install" {
			return install
		}
		var id, source string
		for i := 1; i+1 < len(install.Args); i++ {
			switch install.Args[i] {
			case "--id":
				id = install.Args[i+1]
			case "--source":
				source = install.Args[i+1]
			}
		}
		if action == "update" {
			return buildWingetUpdatePlan(id, "", source, opts)
		}
		if action == "uninstall" {
			p := buildWingetUninstallPlan(id, "")
			if source != "" {
				p.Args = append(p.Args, "--source", source)
			}
			return p
		}
	case "brew":
		p := install
		p.Args = append([]string(nil), install.Args...)
		if action == "update" {
			p.Args[0] = "upgrade"
		} else if action == "uninstall" {
			p.Args[0] = "uninstall"
		}
		if action != "install" && len(p.Args) == 2 {
			// An installed formula can come from either homebrew/core or a
			// vendor tap. Homebrew resolves its installed receipt by short name.
			p.Args[1] = filepath.Base(p.Args[1])
		}
		p.Label = "Homebrew " + lifecycleActionLabel(action) + " " + p.Args[len(p.Args)-1]
		return p
	case "uv":
		if action == "install" {
			return install
		}
		pkg := install.Args[len(install.Args)-1]
		verb := action
		if action == "update" {
			verb = "upgrade"
		}
		install.Args = []string{"tool", verb, pkg}
		install.Label = "uv " + lifecycleActionLabel(action) + " " + pkg
		return install
	}
	if action == "install" {
		return install
	}
	if method == "official" && kind == "cli" && provider == "claude" && action == "update" && path != "" {
		return LifecyclePlan{ID: "claude_native_update", Label: "Claude Code 官方原生更新", Command: path, Args: []string{"update"}, Timeout: defaultPlanTimeout}
	}
	if action == "uninstall" && method == "official" && kind == "cli" && provider == "codex" && path != "" {
		return LifecyclePlan{ID: "codex_standalone_uninstall", Label: "卸载所选 Codex 官方发行版", Command: "toolkit:uninstall-standalone", Args: []string{path}, Timeout: defaultPlanTimeout}
	}
	for _, p := range catalogLifecyclePlans(provider, kind, action, opts, path, record) {
		if strings.Contains(p.ID, "_managed_") {
			continue
		}
		if installMethodForPlan(p) == method {
			return p
		}
	}
	if action == "update" {
		return install
	}
	if action == "uninstall" && method == "official" && path != "" {
		if resolvePlatform(opts) == platformWindows && kind == "desktop" {
			return LifecyclePlan{}
		}
		files, trees := []string{path}, []string(nil)
		if kind == "desktop" && strings.HasSuffix(strings.ToLower(path), ".app") {
			files, trees = nil, []string{path}
		}
		return buildManagedPathCleanupPlan(provider+"_source_uninstall", "卸载选定的 "+provider, files, trees, opts)
	}
	return LifecyclePlan{}
}
