package providercli

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/runtime/codexruntime"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/installsource"
)

// CodexBinaryOptions adapts host discovery to the shared safe resolver.
type CodexBinaryOptions struct {
	HostHomeDir       string
	SkipInstallSource bool
	LookupEnv         func(string) (string, bool)
	LookPath          func(string) (string, error)
}

// ResolveCodexBinary is the canonical resolver for CLI and app-server launches.
// It inspects installed candidates only; no shell, installer, or download is run.
func ResolveCodexBinary(hostHomeDir string) (string, error) {
	return ResolveCodexBinaryWithOptions(CodexBinaryOptions{HostHomeDir: hostHomeDir})
}

// ResolveCodexBinaryWithOptions shares availability semantics with the toolkit.
func ResolveCodexBinaryWithOptions(options CodexBinaryOptions) (string, error) {
	resolver := defaultBinaryResolver()
	resolver.skipInstallSource = options.SkipInstallSource
	if options.LookupEnv != nil {
		resolver.lookupEnv = options.LookupEnv
	}
	if options.LookPath != nil {
		resolver.lookPath = options.LookPath
	}
	return resolver.resolveCodexBinary("codex", options.HostHomeDir)
}

func (resolver binaryResolver) resolveCodexBinary(binary, hostHomeDir string) (string, error) {
	if hostHomeDir == "" {
		hostHomeDir, _ = resolver.lookupEnv("AIH_HOST_HOME")
	}
	override, hasOverride := resolver.lookupEnv("AIH_CODEX_BINARY")
	if path, chosen, err := resolver.toolkitCLIPath("codex", hostHomeDir); chosen || err != nil {
		target, selectedErr := resolver.resolveSelectedCodex(path, err, override, hasOverride)
		if selectedErr == nil {
			return target, nil
		}
		var unavailable *CodexBinaryError
		if !errors.As(selectedErr, &unavailable) || unavailable.Code != CodeCodexOfficialCLIMissing {
			return "", selectedErr
		}
		// The selected installation exists but its payload cannot run (for
		// example an npm package that lost its platform package). A launcher
		// must not dead-end every session while another verified installation
		// is present: continue with the remaining candidates, report the
		// broken selection, and keep its reason if nothing else works.
		if !resolver.recoverUnavailableSelection {
			return "", selectedErr
		}
		target, fallbackErr := resolver.discoverCodex(binary, hostHomeDir, override, hasOverride)
		if target != "" {
			resolver.reportSelectionRecovery(selectedErr, target)
			return target, nil
		}
		if fallbackErr == nil {
			fallbackErr = selectedErr
		}
		return "", fallbackErr
	}
	return resolver.discoverCodex(binary, hostHomeDir, override, hasOverride)
}

// resolveSelectedCodex resolves only the installation selected in the Toolkit.
// An untrusted hook or a rewritten entry stays authoritative: those failures are
// returned as-is and are never bypassed by discovery.
func (resolver binaryResolver) resolveSelectedCodex(path string, err error, override string, hasOverride bool) (string, error) {
	path, err = resolver.checkToolkitOverride(path, err, override, hasOverride)
	if err != nil {
		return "", err
	}
	target, err := resolveCodexHook(path)
	if err != nil {
		return "", err
	}
	if installsource.CodexBackupPath(target) {
		return "", &CodexBinaryError{Code: CodeCodexOfficialCLIMissing, Message: "所选 Codex 的发行入口已被包装，请通过该方式修复安装", Path: path, Action: "repair_install_source"}
	}
	return target, nil
}

// reportSelectionRecovery names the broken selection, the executable actually
// used and the command that repairs the selection.
func (resolver binaryResolver) reportSelectionRecovery(selectedErr error, target string) {
	if resolver.warn == nil {
		return
	}
	// The typed message already names the repair command; keep the warning to
	// "which entry is broken, why, and what runs instead".
	var typed *CodexBinaryError
	if errors.As(selectedErr, &typed) && typed.Path != "" {
		resolver.warn("[aih] 已选择的 Codex 安装来源不可用（" + typed.Path + "）：" + typed.Message + "；本次改用 " + target + "。")
		return
	}
	resolver.warn("[aih] 已选择的 Codex 安装来源不可用：" + selectedErr.Error() + "；本次改用 " + target + "。")
}

// discoverCodex resolves Codex without consulting the Toolkit selection: an
// explicit override, an activated managed runtime, a discovery hint and finally
// PATH plus known install locations. Candidates whose payload is unavailable are
// skipped so one broken installation cannot hide a healthy one.
func (resolver binaryResolver) discoverCodex(binary, hostHomeDir, override string, hasOverride bool) (string, error) {
	if hasOverride {
		var err error
		if override == "" || override != strings.TrimSpace(override) {
			err = errors.New("AIH_CODEX_BINARY 必须非空且没有首尾空格")
		} else {
			var resolved string
			resolved, err = resolver.lookPath(override)
			if err == nil {
				resolved, err = resolveCodexHook(resolved)
				if err == nil {
					return resolved, nil
				}
			}
		}
		return "", &CodexBinaryError{
			Code:    CodeCodexBinaryOverrideInvalid,
			Message: "AIH_CODEX_BINARY 配置的 Codex CLI 不可用；请修正或移除该显式配置: " + err.Error(),
			Action:  "fix_binary_override",
			cause:   err,
		}
	}
	if binary == "" {
		binary = "codex"
	}
	// A caller-selected command/path is also authoritative, not a discovery hint.
	if binary != "codex" {
		resolved, err := resolver.lookPath(binary)
		if err != nil {
			return "", err
		}
		return resolveCodexHook(resolved)
	}

	// A successfully activated managed install is authoritative. Legacy PATH
	// wrappers must not shadow a newer version selected by application management.
	if managed, receipt, err := codexruntime.Current(hostHomeDir); err != nil {
		return "", &CodexBinaryError{Code: CodeCodexManagedRuntimeInvalid, Message: "Codex 运行环境需要修复；请在应用管理中点击安装并修复（保留配置及旧版本）",
			Path: codexruntime.Root(hostHomeDir), Action: "repair_managed_runtime", cause: err}
	} else if receipt != nil && receipt.Disabled && !receipt.Retired {
		return "", codexOfficialCLIMissing("")
	} else if managed != "" {
		return managed, nil
	}

	var legacyHookPath string
	seen := make(map[string]bool)
	tryResolved := func(resolved string) (string, error) {
		key := codexCandidateKey(resolved)
		if seen[key] {
			return "", nil
		}
		seen[key] = true
		target, err := resolveCodexHook(resolved)
		var missing *codexHookUpstreamMissing
		if errors.As(err, &missing) {
			if legacyHookPath == "" {
				legacyHookPath = missing.path
			}
			return "", nil
		}
		var unavailable *CodexBinaryError
		if errors.As(err, &unavailable) && unavailable.Code == CodeCodexOfficialCLIMissing {
			return "", nil
		}
		return target, err
	}
	// Node may see a login-shell install that is absent from a service PATH.
	// This is a fallback discovery hint, never an explicit user selection.
	if hint, ok := resolver.lookupEnv("AIH_CODEX_DISCOVERED_BINARY"); ok && filepath.IsAbs(hint) {
		if resolved, hintErr := resolver.lookPath(hint); hintErr == nil {
			if target, resolveErr := tryResolved(resolved); target != "" || resolveErr != nil {
				return target, resolveErr
			}
		}
	}
	resolved, err := resolver.lookPath(binary)
	if err == nil {
		if target, resolveErr := tryResolved(resolved); target != "" || resolveErr != nil {
			return target, resolveErr
		}
	} else if !errors.Is(err, exec.ErrNotFound) && !errors.Is(err, fs.ErrNotExist) {
		// In particular, preserve exec.ErrDot rather than trusting a relative PATH.
		return "", err
	}
	for _, candidate := range resolver.codexCandidatePaths(hostHomeDir) {
		resolved, err := resolver.lookPath(candidate)
		if err != nil {
			continue
		}
		if target, resolveErr := tryResolved(resolved); target != "" || resolveErr != nil {
			return target, resolveErr
		}
	}
	return "", codexOfficialCLIMissing(legacyHookPath)
}

func (resolver binaryResolver) codexCandidatePaths(hostHomeDir string) []string {
	pathEnv, _ := resolver.lookupEnv("PATH")
	dirs := filepath.SplitList(pathEnv)
	home := strings.TrimSpace(hostHomeDir)
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home != "" {
		if runtime.GOOS == "windows" {
			dirs = append(dirs, filepath.Join(home, "AppData", "Local", "aih-cli", "codex"))
		} else {
			dirs = append(dirs, filepath.Join(home, ".local", "share", "aih-cli", "codex", "bin"))
		}
		dirs = append(dirs,
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, providerroot.ConfigDir("codex"), "packages", "standalone", "current", "bin"),
		)
		if runtime.GOOS == "windows" {
			localAppData, _ := resolver.lookupEnv("LOCALAPPDATA")
			if localAppData == "" {
				localAppData = filepath.Join(home, "AppData", "Local")
			}
			appData, _ := resolver.lookupEnv("APPDATA")
			if appData == "" {
				appData = filepath.Join(home, "AppData", "Roaming")
			}
			dirs = append(dirs,
				filepath.Join(localAppData, "codex", "packages", "standalone", "current", "bin"),
				filepath.Join(localAppData, "Programs", "OpenAI", "Codex", "bin"),
				filepath.Join(appData, "npm"),
				filepath.Join(localAppData, "pnpm"),
				filepath.Join(localAppData, "Microsoft", "WinGet", "Links"),
			)
		} else {
			dirs = append(dirs,
				filepath.Join(home, ".npm-global", "bin"),
				filepath.Join(home, ".volta", "bin"),
				filepath.Join(home, ".local", "share", "pnpm"),
			)
			if runtime.GOOS == "darwin" {
				dirs = append(dirs, filepath.Join(home, "Library", "pnpm"))
			}
		}
	}
	if runtime.GOOS != "windows" {
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
	}
	names := []string{"codex"}
	if runtime.GOOS == "windows" {
		extEnv, _ := resolver.lookupEnv("PATHEXT")
		if extEnv == "" {
			extEnv = ".COM;.EXE;.BAT;.CMD"
		}
		for _, ext := range strings.Split(extEnv, ";") {
			if strings.HasPrefix(ext, ".") && !strings.ContainsAny(ext, `/\`) {
				names = append(names, "codex"+ext)
			}
		}
	}
	var candidates []string
	seen := make(map[string]bool)
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) {
			continue
		}
		for _, name := range names {
			candidate := filepath.Join(dir, name)
			key := codexCandidateKey(candidate)
			if !seen[key] {
				seen[key] = true
				candidates = append(candidates, candidate)
			}
		}
	}
	return candidates
}
