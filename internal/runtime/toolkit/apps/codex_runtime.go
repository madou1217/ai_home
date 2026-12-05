package apps

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/codexruntime"
	"github.com/madou1217/ai_home/internal/runtime/providercliupgrade"
)

// Old releases can still be launched until an explicit npm mutation succeeds.
// Their immutable prefix must never become the destination of an npm update.
func legacyCodexSelection(path string, opts Options) bool {
	if path == "" || !insideAppRoot(codexruntime.Root(ResolveHostHome(opts)), path) {
		return false
	}
	pathFromReceipt, _, err := codexruntime.Current(ResolveHostHome(opts))
	return err == nil && sameInstallationPath(pathFromReceipt, path)
}

// The prefix is determined by the selected manager, recorded on this command,
// then used for both package validation and exact optional-dependency repair.
func codexNPMTargetPrefix(ctx context.Context, plan LifecyclePlan, opts Options) (string, error) {
	prefix := ""
	for i, arg := range plan.Args {
		if arg == "--prefix" && i+1 < len(plan.Args) {
			prefix = plan.Args[i+1]
		}
	}
	if prefix == "" {
		query := plan
		query.Args = []string{"prefix", "--global"}
		for _, arg := range plan.Args {
			if strings.HasPrefix(arg, "--userconfig=") {
				query.Args = append(query.Args, arg)
			}
		}
		result := runSourceManager(ctx, query, opts, planExecOptions(15*time.Second, opts.Env, query.Env))
		if !result.OK {
			return "", fmt.Errorf("读取 npm 全局安装目录失败：%s", formatExecFailure(result))
		}
		prefix = strings.TrimSpace(result.Stdout)
	}
	if !filepath.IsAbs(prefix) || strings.ContainsAny(prefix, "\r\n\x00") {
		return "", fmt.Errorf("npm 未提供有效的全局安装目录")
	}
	if insideAppRoot(codexruntime.Root(ResolveHostHome(opts)), prefix) {
		return "", errors.New("npm 全局安装目录指向旧 AIH 运行目录，请调整 npm prefix")
	}
	return prefix, nil
}

// Homebrew casks and npm global installs can share the same public bin
// directory. A cask can keep its own payload without linking it. npm removes
// global bin names on upgrades even with --no-bin-links, so a new npm install
// uses an ordinary per-user prefix when the configured prefix is occupied.
func preserveSharedCodexBin(ctx context.Context, target *InstallTarget, plan *LifecyclePlan, opts Options) error {
	if target.Provider != "codex" || target.Kind != "cli" {
		return nil
	}
	var prefix, owner string
	switch opts.InstallMethod {
	case "npm":
		var err error
		prefix, err = codexNPMTargetPrefix(ctx, *plan, opts)
		if err != nil {
			return err
		}
		plan.Args = replaceCodexPrefix(plan.Args, prefix)
		if resolvePlatform(opts) == platformWindows {
			return nil
		}
		owner = filepath.Join(prefix, "lib", "node_modules", "@openai", "codex")
	case "brew":
		if target.Action == "uninstall" || resolvePlatform(opts) != platformMacOS {
			return nil
		}
		query := *plan
		query.Args = []string{"--prefix"}
		res := runSourceManager(ctx, query, opts, planExecOptions(10*time.Second, opts.Env, query.Env))
		prefix = strings.TrimSpace(res.Stdout)
		if !res.OK || !filepath.IsAbs(prefix) || strings.ContainsAny(prefix, "\r\n\x00") {
			return errors.New("无法确认所选 Homebrew 的安装目录")
		}
		owner = filepath.Join(prefix, "Caskroom", "codex")
	default:
		return nil
	}
	link := filepath.Join(prefix, "bin", "codex")
	if _, err := os.Lstat(link); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if insideAppRoot(owner, link) {
		return nil
	}
	if opts.InstallMethod == "brew" {
		plan.Args = append(plan.Args, "--no-binaries")
		return nil
	}
	if target.Action == "uninstall" || fileExists(filepath.Join(owner, "package.json")) {
		return fmt.Errorf("npm 安装和其他来源共用命令 %s，请确认该命令的归属后再更新或卸载", link)
	}
	userPrefix := filepath.Join(ResolveHostHome(opts), ".npm-global")
	userLink := filepath.Join(userPrefix, "bin", "codex")
	if !filepath.IsAbs(userPrefix) || sameInstallationPath(prefix, userPrefix) {
		return fmt.Errorf("npm 全局命令 %s 已被其他来源占用", link)
	}
	if _, err := os.Lstat(userLink); err == nil && !insideAppRoot(filepath.Join(userPrefix, "lib", "node_modules", "@openai", "codex"), userLink) {
		return fmt.Errorf("npm 的两个全局命令目录均已被其他来源占用：%s、%s", link, userLink)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	plan.Args = replaceCodexPrefix(plan.Args, userPrefix)
	return nil
}

func verifyCodexNPM(ctx context.Context, plan LifecyclePlan, opts Options) (string, error) {
	prefix, err := codexNPMTargetPrefix(ctx, plan, opts)
	if err != nil {
		return "", err
	}
	binary, err := codexruntime.NativeFromPrefix(prefix)
	var missing *codexruntime.MissingPlatformPackageError
	if errors.As(err, &missing) {
		// npm reports success when an optional install fails. Require exactly
		// the alias declared by this installed wrapper, in this same prefix.
		repair := plan
		modules := filepath.Join(prefix, "lib", "node_modules")
		if resolvePlatform(opts) == platformWindows {
			modules = filepath.Join(prefix, "node_modules")
		}
		repair.Args = replaceCodexPrefix(plan.Args, filepath.Join(modules, "@openai", "codex"))
		for i, arg := range repair.Args {
			if arg == "-g" || arg == "--global" {
				repair.Args[i] = "--no-global"
			}
		}
		repair.Args[2] = missing.InstallSpec
		repair.Args = append(repair.Args, "--no-save", "--package-lock=false")
		result := runSourceManager(ctx, repair, opts, planExecOptions(plan.Timeout, opts.Env, plan.Env))
		if !result.OK {
			return "", fmt.Errorf("Codex 平台包安装失败（%s）：%s", missing.InstallSpec, formatExecFailure(result))
		}
		binary, err = codexruntime.NativeFromPrefix(prefix)
	}
	if err != nil {
		return "", fmt.Errorf("Codex npm 安装校验失败：%w", err)
	}
	if probeCLILifecycleVersion(ctx, binary, opts) == "" {
		return "", errors.New("已选 npm 目录中的 Codex 无法输出版本")
	}
	boot := providercliupgrade.VerifyCodexAppServerBoot(ctx, providercliupgrade.CodexVerifyOptions{
		CLIPath: binary, GoOS: runtime.GOOS, NodeExecutable: opts.NodeExecPath, BaseEnv: resolveEnvMap(opts), Timeout: 12 * time.Second,
	})
	if boot.Verdict != providercliupgrade.VerdictPass {
		return "", fmt.Errorf("Codex npm 启动验证失败：%s", boot.Detail)
	}
	// Record the public entry discovered from this specific npm prefix.
	// Windows may resolve it to the native payload, POSIX to its JS launcher.
	scanOpts := opts
	scanOpts.Env = mergePlanEnv(opts.Env, map[string]string{"NPM_CONFIG_PREFIX": prefix})
	for _, item := range ScanAppInstallations(ctx, "codex", "cli", scanOpts) {
		if item.Method == "npm" && (sameInstallationPath(item.Path, binary) || sameInstallationPath(externalNPMPrefix(item.Path, "@openai/codex", opts), prefix)) {
			return item.Path, nil
		}
	}
	return "", errors.New("已安装的 Codex 无法关联到同一 npm 目录")
}

func retireLegacyCodex(opts Options) error {
	_, err := codexruntime.Retire(ResolveHostHome(opts))
	return err
}

func replaceCodexPrefix(args []string, prefix string) []string {
	out := make([]string, 0, len(args)+2)
	for i := 0; i < len(args); i++ {
		if args[i] == "--prefix" {
			i++
			continue
		}
		if strings.HasPrefix(args[i], "--prefix=") {
			continue
		}
		out = append(out, args[i])
	}
	return append(out, "--prefix", prefix)
}
