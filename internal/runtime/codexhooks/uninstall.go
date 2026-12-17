package codexhooks

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/codexruntime"
	"github.com/madou1217/ai_home/internal/runtime/configsnapshot"
)

// UninstallStep is a read-only observation until Apply is called under the
// install and writer leases. Do not use Activate/Deactivate or probe a shell:
// the current installation choice need not be the one we wrapped.
type UninstallStep struct {
	Detail string
	Apply  func() error
}

type hookRemoval struct {
	host, home                   string
	ownsHelper                   func(string) bool
	cli                          CLIHookState
	desktop                      DesktopHookState
	cliLauncher, desktopLauncher string
	steps, states                []UninstallStep
	checks                       []func() bool
}

// PlanUninstall only considers hooks for the default data home. The state files
// are discovery hints, never authority to overwrite an arbitrary target.
func PlanUninstall(host, home string, ownsHelper func(string) bool) ([]UninstallStep, error) {
	if !filepath.IsAbs(host) || home != filepath.Join(host, ".ai_home") || ownsHelper == nil {
		return nil, errors.New("无法确认 Codex Hook 数据目录")
	}
	name := "codex"
	if runtime.GOOS == "windows" {
		name = "codex.cmd"
	}
	p := hookRemoval{host: host, home: home, ownsHelper: ownsHelper,
		cliLauncher:     filepath.Join(codexruntime.Root(host), "bin", name),
		desktopLauncher: filepath.Join(home, "run", "codex", "desktop-cli")}
	if err := p.readState(CLIHookStateRelativePath, 1, &p.cli); err != nil {
		return nil, err
	}
	if err := p.readState(DesktopStateRelativePath, DesktopHookStateVersion, &p.desktop); err != nil {
		return nil, err
	}
	// Retire aliases before their destinations and disable state last. A
	// partial run is discoverable from the same state on the next invocation.
	if err := p.planCLI(); err != nil {
		return nil, err
	}
	if err := p.planDesktop(); err != nil {
		return nil, err
	}
	steps := append(p.steps, p.states...)
	if len(steps) > 0 {
		first := steps[0].Apply
		steps[0].Apply = func() error {
			for _, check := range p.checks {
				if !check() {
					return errors.New("Codex Hook 状态已变化，请重新预览")
				}
			}
			return first()
		}
	}
	return steps, nil
}

func (p *hookRemoval) readState(relative string, version int, state any) error {
	path := filepath.Join(p.home, relative)
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		p.checks = append(p.checks, func() bool { _, err := os.Lstat(path); return os.IsNotExist(err) })
		return nil
	}
	info, err := ownedHookFile(path)
	if err != nil {
		return err
	}
	s, err := configsnapshot.Read(path)
	if err != nil || s.Path != path || !s.Exists || json.Unmarshal(s.Content, state) != nil {
		return fmt.Errorf("无法核对 Codex Hook 状态：%s", path)
	}
	p.checks = append(p.checks, func() bool {
		current, err := ownedHookFile(path)
		if err != nil || !os.SameFile(current, info) {
			return false
		}
		after, err := configsnapshot.Read(path)
		return err == nil && after.Path == path && after.Mode == s.Mode && bytes.Equal(s.Content, after.Content)
	})
	var header struct {
		Version                              int
		Enabled                              bool
		TargetBinaryPath, UpstreamBinaryPath string
	}
	if json.Unmarshal(s.Content, &header) != nil || header.Version != version {
		return fmt.Errorf("不支持的 Codex Hook 状态：%s", path)
	}
	if !header.Enabled {
		return nil
	}
	if relative == DesktopStateRelativePath && p.desktop.GoBinaryPath != "" && !p.ownsHelper(p.desktop.GoBinaryPath) {
		return fmt.Errorf("Codex Desktop 状态属于其他安装：%s", path)
	}
	if !filepath.IsAbs(header.TargetBinaryPath) || !filepath.IsAbs(header.UpstreamBinaryPath) {
		return fmt.Errorf("Codex Hook 路径不完整：%s", path)
	}
	// Keep account selection, trace preferences, unknown fields and the
	// restoration paths. Only the enabled bit can cause automatic re-hooking.
	var fields map[string]json.RawMessage
	if json.Unmarshal(s.Content, &fields) != nil || string(fields["enabled"]) != "true" {
		return fmt.Errorf("无法核对 Codex Hook 启用标志：%s", path)
	}
	fields["enabled"] = json.RawMessage("false")
	next, err := json.MarshalIndent(fields, "", "  ")
	if err != nil {
		return err
	}
	p.states = append(p.states, UninstallStep{"停用 Codex Hook，保留原配置：" + path, func() error {
		if current, err := ownedHookFile(path); err != nil || !os.SameFile(current, info) {
			return configsnapshot.ErrChanged
		}
		_, err := configsnapshot.Update(path, func(current configsnapshot.Snapshot) ([]byte, bool, error) {
			if current.Path != path || current.Mode != s.Mode || !bytes.Equal(current.Content, s.Content) {
				return nil, false, configsnapshot.ErrChanged
			}
			return next, false, nil
		})
		return err
	}})
	return nil
}

func (p *hookRemoval) planCLI() error {
	svc := NewCLIHookService(CLIHookOptions{HostHomeDir: p.host, AIHomeDir: p.home})
	names := svc.candidateExecutableNames()
	paths := []string{p.cliLauncher}
	if path := p.cli.TargetBinaryPath; path != "" && (p.cli.UpstreamBinaryPath != "" || !IsCodexDesktopBinary(path)) {
		if !slices.Contains(names, filepath.Base(path)) || !p.inHome(path) {
			return fmt.Errorf("请先手动核对非用户目录或非常规 Codex CLI 入口：%s", path)
		}
		paths = append(paths, path)
	}
	// Match the installer's PATH aliases without executing a login shell or
	// searching the filesystem. Never claim system or other users' entries.
	for _, dir := range append(svc.effectivePathEntries(), svc.userCandidateDirs()...) {
		dir = filepath.Clean(dir)
		if !p.inHome(dir) {
			continue
		}
		for _, name := range names {
			paths = append(paths, filepath.Join(dir, name))
		}
	}
	slices.Sort(paths)
	owned := make(map[string]hookFile)
	var aliases []hookFile
	for _, path := range slices.Compact(paths) {
		f, err := p.inspect(path, WrapperMarkerCLI)
		if err != nil {
			return err
		}
		if f.path == "" {
			continue
		}
		if windowsNativeEntry(path) {
			return fmt.Errorf("请手动核对 Codex 原生入口，不能用脚本替代：%s", path)
		}
		if HasAliasWrapperMarkerLine(f.body) {
			aliases = append(aliases, f)
			continue
		}
		if err := p.wrapper(f, WrapperMarkerCLI); err != nil {
			return err
		}
		owned[path] = f
	}
	primary := p.steps
	p.steps = nil
	for _, alias := range aliases {
		dest := ReadAliasTarget(alias.body)
		canonical, ok := owned[dest]
		if !ok || alias.body != BuildAliasWrapperScript(alias.path, dest) {
			return fmt.Errorf("Codex 别名指向未知入口或已被修改，请手动核对：%s", alias.path)
		}
		// RepairManagedAliases can overwrite a former in-place wrapper. The
		// alias itself contains no evidence that the path was disposable.
		if alias.path == p.cliLauncher && dest == p.cli.TargetBinaryPath {
			if _, err := os.Lstat(BuildBackupPath(alias.path)); os.IsNotExist(err) {
				p.steps = append(p.steps, UninstallStep{"移除 Codex 外置别名：" + alias.path, func() error {
					if !canonical.matches(dest) {
						return configsnapshot.ErrChanged
					}
					return alias.retire(nil)
				}})
				continue
			}
		}
		if err := p.restore(alias, &canonical); err != nil {
			return err
		}
	}
	p.steps = append(p.steps, primary...)
	return nil
}

func (p *hookRemoval) inHome(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && isWithinHostBoundary(p.host, path)
}

func (p *hookRemoval) planDesktop() error {
	paths := []string{p.desktopLauncher}
	// An unsuccessful Desktop install can record a system bundle that was
	// never changed. It must not prevent uninstall of unrelated integrations.
	if path := p.desktop.TargetBinaryPath; path != "" && path != p.desktopLauncher && (p.desktop.Enabled || p.desktop.WrapperRevision != "" || p.inHome(path)) {
		if !p.inHome(path) || !IsCodexDesktopBinary(path) || filepath.Base(path) != "codex" {
			return fmt.Errorf("请先手动核对非用户目录或非常规 Codex Desktop 入口：%s", path)
		}
		paths = append(paths, path)
	}
	if runtime.GOOS == "darwin" {
		for _, name := range CodexDesktopBundleNames {
			for _, layout := range CodexDesktopLayouts {
				if layout.Platform == "darwin" {
					paths = append(paths, filepath.Join(p.host, "Applications", name, layout.BinarySubpath))
				}
			}
		}
	}
	slices.Sort(paths)
	for _, path := range slices.Compact(paths) {
		if err := p.planAppWrapper(path, WrapperMarkerDesktop); err != nil {
			return err
		}
	}
	// VS Code shares desktop state, but has no per-extension state record.
	svc := NewVscodeHookService(VscodeHookOptions{HostHomeDir: p.host, AIHomeDir: p.home})
	if svc.platform != "darwin" {
		return nil
	}
	roots := svc.resolveExtensionRoots()
	for i := range roots {
		roots[i] = filepath.Clean(roots[i])
	}
	slices.Sort(roots)
	for _, root := range slices.Compact(roots) {
		if !p.inHome(root) {
			return errors.New("请先手动核对用户目录以外的 VSCODE_EXTENSIONS，再卸载")
		}
		entries, err := hookDirectory(root)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if !entry.IsDir() || !isOpenAIChatGPTExtensionDir(entry.Name()) {
				continue
			}
			bin := filepath.Join(root, entry.Name(), "bin")
			platforms, err := hookDirectory(bin)
			if err != nil {
				return err
			}
			for _, platform := range platforms {
				if !platform.IsDir() || !strings.HasPrefix(platform.Name(), "macos-") {
					continue
				}
				path := filepath.Join(bin, platform.Name(), "codex")
				if err := p.planAppWrapper(path, WrapperMarkerVscode); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (p *hookRemoval) planAppWrapper(path, marker string) error {
	f, err := p.inspect(path, marker)
	if err != nil || f.path == "" {
		return err
	}
	return p.wrapper(f, marker)
}

// Decode only literal assignments from the generator, then require the entire
// generated script, not just a marker, pathname or a state-provided hash.
func (p *hookRemoval) wrapper(f hookFile, marker string) error {
	upstream, helper := wrapperPaths(f.body)
	target, recorded := p.cli.TargetBinaryPath, p.cli.UpstreamBinaryPath
	state := CLIHookStateRelativePath
	if marker != WrapperMarkerCLI {
		target, recorded = p.desktop.TargetBinaryPath, p.desktop.UpstreamBinaryPath
		state = DesktopStateRelativePath
	}
	opts := WrapperOptions{StateFilePath: filepath.Join(p.home, state), GoBinaryPath: helper, UpstreamBinaryPath: upstream}
	var expected string
	if marker == WrapperMarkerCLI {
		expected = BuildCLIWrapperScriptForTarget(f.path, opts)
	} else {
		expected = BuildCodexAppServerWrapperScript(marker, opts)
	}
	if !filepath.IsAbs(upstream) || expected != f.body || !p.ownsHelper(helper) || target == f.path && recorded != upstream {
		return fmt.Errorf("Codex 包装器已改动或不属于本次安装，未覆盖：%s", f.path)
	}
	if marker == WrapperMarkerCLI && f.path == target && p.cli.ResolvedTargetBinaryPath != "" && p.cli.ResolvedTargetBinaryPath != f.path {
		return fmt.Errorf("Codex 原始入口为链接，请手动恢复：%s", f.path)
	}
	if marker == WrapperMarkerDesktop && f.path == target && p.desktop.WrapperRevision != "" && p.desktop.WrapperRevision != sha256Hex([]byte(f.body)) {
		return fmt.Errorf("Codex Desktop 包装器与安装指纹不匹配：%s", f.path)
	}
	if f.path == p.cliLauncher || f.path == p.desktopLauncher {
		if f.path != target || upstream == f.path || upstream == BuildBackupPath(f.path) ||
			marker == WrapperMarkerDesktop && p.desktop.HookStrategy != HookStrategyExternalLauncher {
			return fmt.Errorf("Codex 外置启动器与原件路径冲突：%s", f.path)
		}
		p.steps = append(p.steps, UninstallStep{"移除 Codex 外置启动器（不改上游）：" + f.path, func() error {
			return f.retire(nil)
		}})
		return nil
	}
	if upstream != BuildBackupPath(f.path) {
		return fmt.Errorf("Codex 备份不在入口旁，请手动恢复原始链接：%s", f.path)
	}
	return p.restore(f, nil)
}

func wrapperPaths(body string) (upstream, helper string) {
	if strings.HasPrefix(body, "@echo off") {
		return ReadCmdSetVariable(body, WrapperUpstreamVar), ReadCmdSetVariable(body, "AIH_GO_CLI")
	}
	lines := strings.SplitN(body, "\n", 6)
	if len(lines) < 5 {
		return "", ""
	}
	helperLine, escaped := 4, `'\''`
	if strings.HasPrefix(lines[2], "$upstream = ") {
		helperLine, escaped = 3, "''"
	}
	decode := func(line string) string {
		_, quoted, _ := strings.Cut(line, "'")
		return strings.ReplaceAll(strings.TrimSuffix(quoted, "'"), escaped, "'")
	}
	return decode(lines[2]), decode(lines[helperLine])
}
