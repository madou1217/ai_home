package apps

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/codexhooks"
	"github.com/madou1217/ai_home/internal/runtime/codexruntime"
	"github.com/madou1217/ai_home/internal/runtime/installpath"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/environment"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/installsource"
)

type AppInstallMethodView struct {
	ID                string            `json:"id"`
	Label             string            `json:"label"`
	Package           string            `json:"package,omitempty"`
	AvailableVersion  string            `json:"availableVersion,omitempty"`
	PrepareManager    bool              `json:"prepareManager,omitempty"`
	Prerequisite      string            `json:"prerequisite,omitempty"`
	PrerequisiteURL   string            `json:"prerequisiteURL,omitempty"`
	InstallationIssue string            `json:"installationIssue,omitempty"`
	DuplicateCount    int               `json:"duplicateCount,omitempty"`
	Available         bool              `json:"available"`
	Installable       bool              `json:"installable"`
	Instances         []AppInstallation `json:"instances"`
}

type AppInstallSourceView struct {
	SelectedMethod string                 `json:"selectedMethod"`
	SelectedPath   string                 `json:"selectedPath,omitempty"`
	Methods        []AppInstallMethodView `json:"methods"`
}

var methodLabels = map[string]string{
	"npm": "npm", "pnpm": "pnpm", "yarn": "Yarn Classic", "bun": "Bun",
	"brew": "Homebrew", "winget": "WinGet", "msstore": "Microsoft Store", "scoop": "Scoop", "choco": "Chocolatey",
	"official": "官方安装器", "manual": "手动安装", "uv": "uv", "pip": "pip", "system": "系统包管理器",
	"deb": "Debian 软件包", "rpm": "RPM 软件包", "tui-profile": "TUI 配置", "msi": "Windows Installer (MSI)",
	"msix": "MSIX / AppX", "plugin": "插件安装器",
}

func methodLabel(id string) string { return nonEmpty(methodLabels[id], id) }

func supportedSourceTarget(appID string, opts Options) (*InstallTarget, error) {
	t := ResolveInstallTarget(InstallInput{AppID: appID})
	if t != nil {
		if t.Kind == "desktop" && getIDEClient(t.Provider) != nil {
			return t, nil
		}
		spec := getInstaller(t.Provider)
		def, ok := resolveProviderDefinition(resolveCatalog(opts), t.Provider)
		if t.Kind == "cli" && (spec != nil && (spec.CLI != nil || spec.ManagedApp != nil) || ok && def.CLI != nil) {
			return t, nil
		}
		if t.Kind == "desktop" && (spec != nil && len(spec.Desktop) > 0 || ok && def.Clients.Desktop) {
			return t, nil
		}
	}
	return nil, fmt.Errorf("未知受管应用 %q", appID)
}

func equalSourceEntry(a, b string, opts Options) bool {
	if resolvePlatform(opts) == platformWindows {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// recordedSourceEntry reports whether the selected path is still the instance
// recorded for this app. It proves ownership only: a present entry whose payload
// cannot run stays repairable, while a vanished or retargeted entry does not.
func recordedSourceEntry(provider, kind string, opts Options) bool {
	path := strings.TrimSpace(opts.InstallSourcePath)
	if path == "" || opts.InstallMethod == "" {
		return false
	}
	choice, err := installsource.Read(ResolveHostHome(opts), strings.ToLower(strings.TrimSpace(provider)), kind)
	if err != nil || choice == nil || choice.Path == "" || choice.Method != opts.InstallMethod {
		return false
	}
	if !equalSourceEntry(choice.Path, path, opts) {
		return false
	}
	_, err = choice.ExistingPath()
	return err == nil
}

// SelectedAppPath reports the Toolkit binding. A missing selected binary has
// an empty path and remains selected, so callers must not fall back to PATH.
func SelectedAppPath(provider, kind string, opts Options) (string, bool) {
	if opts.InstallMethod != "" {
		return installedSourcePath(provider, kind, opts.InstallMethod, opts), true
	}
	c, err := installsource.Read(ResolveHostHome(opts), strings.ToLower(strings.TrimSpace(provider)), kind)
	if err != nil {
		return "", true
	}
	if c == nil {
		return "", false
	}
	p, _ := c.ExistingPath()
	return p, true
}

func selectedPathForChoice(choice installsource.Choice) string {
	path, _ := choice.ExistingPath()
	return path
}

func appSourceCandidates(ctx context.Context, provider, kind string, opts Options) []AppInstallation {
	key := kind + ":" + provider
	if opts.installSourceScans != nil {
		if items, ok := opts.installSourceScans[key]; ok {
			return items
		}
	}
	items := ScanAppInstallations(ctx, provider, kind, opts)
	if opts.installSourceScans != nil {
		opts.installSourceScans[key] = items
	}
	return items
}

func selectDefaultSource(provider, kind string, plans []LifecyclePlan, items []AppInstallation, opts Options) (string, string) {
	if provider == "codex" && kind == "cli" {
		_, explicit := resolveEnvMap(opts)["AIH_CODEX_BINARY"]
		if !explicit {
			if _, receipt, err := codexruntime.Current(ResolveHostHome(opts)); err != nil || receipt != nil && receipt.Disabled && !receipt.Retired {
				return "npm", ""
			}
		}
	}
	if len(items) > 0 {
		// Prefer an existing installation whose method is actually managed by
		// one of this app's lifecycle plans (e.g. official/npm) over an
		// unmanaged manual entry (such as a bundled WorkBuddy.app CLI).
		planMethods := make(map[string]bool, len(plans))
		for _, plan := range plans {
			if method := installMethodForPlan(plan); method != "" {
				planMethods[method] = true
			}
		}
		for _, item := range items {
			if planMethods[item.Method] {
				return item.Method, item.Path
			}
		}
		return items[0].Method, items[0].Path
	}
	for _, plan := range plans {
		if method := installMethodForPlan(plan); method != "" && planManagerAvailable(opts, plan) {
			return method, ""
		}
	}
	for _, plan := range plans {
		if method := installMethodForPlan(plan); method != "" {
			return method, ""
		}
	}
	return "", ""
}

func selectedInstallSource(provider, kind string, opts Options) (string, string) {
	if opts.InstallMethod != "" {
		return opts.InstallMethod, opts.InstallSourcePath
	}
	choice, err := installsource.Read(ResolveHostHome(opts), provider, kind)
	if err != nil {
		return "", ""
	}
	if choice != nil {
		return choice.Method, selectedPathForChoice(*choice)
	}
	return selectDefaultSource(provider, kind, lifecycleInstallCatalog(provider, kind, opts), appSourceCandidates(context.Background(), provider, kind, opts), opts)
}

func installedSourcePath(provider, kind, method string, opts Options) string {
	items := appSourceCandidates(context.Background(), provider, kind, opts)
	pinned := opts.InstallSourcePath
	if opts.InstallMethod == "" {
		if c, err := installsource.Read(ResolveHostHome(opts), provider, kind); err != nil {
			return ""
		} else if c != nil && c.Method == method {
			pinned = c.Path
		}
	}
	for _, item := range items {
		if item.Method == method && (pinned == "" || equalSourceEntry(item.Path, pinned, opts)) {
			return item.Path
		}
	}
	return ""
}

// External installation may appear after a method-only selection. An install
// reuses that method's existing package rather than creating a second prefix.
func adoptExistingInstall(provider, kind, action string, opts Options) Options {
	if action == "install" && opts.InstallMethod != "" && opts.InstallSourcePath == "" {
		opts.InstallSourcePath = installedSourcePath(provider, kind, opts.InstallMethod, opts)
	}
	return opts
}

// PinInstallSource freezes the choice for a job, including retries using a
// different proxy. beginInstallSourceMutation checks it again under the lock.
func PinInstallSource(opts Options, provider, kind string) Options {
	opts.InstallMethod, opts.InstallSourcePath = selectedInstallSource(provider, kind, opts)
	return opts
}

func beginInstallSourceMutation(provider, kind string, opts Options) (Options, func(), error) {
	home := ResolveHostHome(opts)
	release, err := installsource.Acquire(home, provider, kind)
	if err != nil {
		return opts, nil, err
	}
	// Fail closed on unreadable settings; they are never permission to install again.
	choice, err := installsource.Read(home, provider, kind)
	if err == nil && choice != nil && choice.Path != "" {
		_, err = choice.ExistingPath()
		if err != nil {
			err = fmt.Errorf("所选安装实例已失效，请重新选择安装来源：%w", err)
		}
	}
	if err != nil {
		release()
		return opts, nil, err
	}
	fresh := opts
	fresh.InstallMethod = ""
	fresh.InstallSourcePath = ""
	fresh.installSourceScans = nil
	fresh = PinInstallSource(fresh, provider, kind)
	if opts.InstallMethod != "" && (fresh.InstallMethod != opts.InstallMethod || !equalSourceEntry(fresh.InstallSourcePath, opts.InstallSourcePath, opts)) {
		release()
		return opts, nil, errors.New("应用安装来源已更改，请按当前选择重新执行")
	}
	return fresh, release, nil
}

func recordSourceInstance(choice *installsource.Choice, method, path string, opts Options) error {
	real, err := installpath.Resolve(path)
	if err != nil {
		return err
	}
	known := choice.Instances[:0]
	for _, instance := range choice.Instances {
		if instance.Method != method && !equalSourceEntry(instance.Path, path, opts) {
			known = append(known, instance)
		}
	}
	choice.Instances = append(known, installsource.Instance{Method: method, Path: path, Resolved: real})
	return nil
}

func writeInstallChoice(provider, kind string, choice installsource.Choice, opts Options) error {
	home := ResolveHostHome(opts)
	// Both a freshly installed package and a manually chosen existing package
	// supersede the legacy private npm runtime.
	if provider == "codex" && kind == "cli" && choice.Method == "npm" && choice.Path != "" && !legacyCodexSelection(choice.Path, opts) {
		_, old, oldErr := codexruntime.Current(home)
		choice.RetireLegacyCodex = choice.RetireLegacyCodex || old != nil || oldErr != nil
	}
	if err := installsource.Write(home, provider, kind, choice); err != nil {
		return err
	}
	if provider == "codex" && kind == "cli" {
		if err := codexhooks.RebindExternalLauncher(home, opts.AIHomeDir, choice.Path); err != nil {
			return fmt.Errorf("安装方式已保存，AIH 启动器同步失败：%w", err)
		}
		if choice.RetireLegacyCodex {
			// Persistent retirement lets the collector retry in-use generations.
			_ = retireLegacyCodex(opts)
		}
	}
	return nil
}

func bindInstalledSource(provider, kind, method, path string, opts Options) error {
	if method == "" || path == "" {
		return errors.New("无法确认已安装的应用来源")
	}
	home := ResolveHostHome(opts)
	choice, err := installsource.Read(home, provider, kind)
	if err != nil {
		return err
	}
	if choice == nil {
		choice = &installsource.Choice{}
	}
	choice.Method = method
	choice.Path = path
	choice.Resolved = ""
	if err := recordSourceInstance(choice, method, path, opts); err != nil {
		return err
	}
	return writeInstallChoice(provider, kind, *choice, opts)
}

func clearInstalledSource(provider, kind, method string, opts Options) error {
	home := ResolveHostHome(opts)
	c, err := installsource.Read(home, provider, kind)
	if err != nil {
		return err
	}
	next := installsource.Choice{Method: method}
	if c != nil {
		next.RetireLegacyCodex = c.RetireLegacyCodex
		for _, i := range c.Instances {
			if !equalSourceEntry(i.Path, opts.InstallSourcePath, opts) {
				next.Instances = append(next.Instances, i)
			}
		}
	}
	return writeInstallChoice(provider, kind, next, opts)
}

func planManagerAvailable(opts Options, plan LifecyclePlan) bool {
	if plan.ID == "codex_standalone_uninstall" {
		return true
	}
	method := installMethodForPlan(plan)
	key := method + ":" + plan.Command
	if v, ok := opts.installManagers[key]; ok {
		return v
	}
	lookup := opts.LookPath
	if lookup == nil {
		lookup = exec.LookPath
	}
	_, err := lookup(plan.Command)
	available := err == nil
	if available && method == "npm" && resolvePlatform(opts) != platformWindows {
		// An npm shim cannot execute without its Node interpreter on PATH.
		_, nodeErr := sourceManagerNode(opts)
		available = nodeErr == nil
	}
	if resolvePlatform(opts) == platformWindows {
		switch method {
		case "npm":
			_, _, err = windowsCodexNPMCommand([]string{"--version"}, opts)
			available = err == nil
		case "pnpm", "yarn":
			_, _, err = windowsNodeManager(method, []string{"--version"}, opts)
			available = err == nil
		case "scoop":
			_, err = windowsNPMExecutable("scoop.exe", opts)
			if err != nil {
				_, err = windowsNPMExecutable("scoop.ps1", opts)
			}
			available = err == nil
		}
	}
	if available && (method == "yarn" || method == "pnpm") {
		probe := plan
		probe.Args = []string{"--version"}
		env := mergePlanEnv(opts.Env, map[string]string{"COREPACK_ENABLE_NETWORK": "0", "COREPACK_ENABLE_AUTO_PIN": "0"})
		res := runSourceManager(context.Background(), probe, opts, environment.ExecOptions{Timeout: 3 * time.Second, Env: env})
		available = res.OK && (method != "yarn" || strings.HasPrefix(strings.TrimSpace(res.Stdout), "1."))
	}
	if opts.installManagers != nil {
		opts.installManagers[key] = available
	}
	return available
}

func getSourceView(ctx context.Context, t *InstallTarget, opts Options) (AppInstallSourceView, error) {
	plans := lifecycleInstallCatalog(t.Provider, t.Kind, opts)
	items := appSourceCandidates(ctx, t.Provider, t.Kind, opts)
	view := AppInstallSourceView{Methods: []AppInstallMethodView{}}
	indices := make(map[string]int)
	row := func(id string) *AppInstallMethodView {
		i, ok := indices[id]
		if !ok {
			i = len(view.Methods)
			indices[id] = i
			view.Methods = append(view.Methods, AppInstallMethodView{ID: id, Label: methodLabel(id), Instances: []AppInstallation{}})
		}
		return &view.Methods[i]
	}
	c, err := installsource.Read(ResolveHostHome(opts), t.Provider, t.Kind)
	if err != nil {
		return view, err
	}
	if c == nil {
		view.SelectedMethod, view.SelectedPath = selectDefaultSource(t.Provider, t.Kind, plans, items, opts)
	} else {
		view.SelectedMethod = c.Method
	}
	want := view.SelectedPath
	if c != nil {
		want = selectedPathForChoice(*c)
	}
	view.SelectedPath = ""
	packagePlans := make(map[string]LifecyclePlan, len(plans))
	for _, plan := range plans {
		id := installMethodForPlan(plan)
		if id == "" {
			continue
		}
		r := row(id)
		if r.Installable {
			continue
		}
		r.Installable = true
		r.Available = planManagerAvailable(opts, plan)
		packagePlans[id] = plan
		if !r.Available {
			r.PrepareManager = canPrepareSourceManager(opts, plan)
			if !r.PrepareManager {
				r.Prerequisite = sourceManagerPrerequisite(plan)
				r.PrerequisiteURL = sourceManagerPrerequisiteURL(plan)
			}
		}
		if t.Provider == "codex" && t.Kind == "cli" && id == "official" {
			r.InstallationIssue = codexStandaloneIssue(opts)
		}
	}
	preferred := make(map[string]installsource.Instance)
	if c != nil {
		for _, instance := range c.Instances {
			preferred[instance.Method] = instance
		}
	}
	for _, item := range items {
		r := row(item.Method)
		active := item.Method == view.SelectedMethod && sameInstallationPath(item.Path, want)
		prior := preferred[item.Method]
		previous := item.Method != view.SelectedMethod && prior.Path != "" && sameInstallationPath(item.Path, prior.Path) && sameInstallationPath(item.Path, prior.Resolved)
		if active {
			view.SelectedPath = item.Path
		}
		if len(r.Instances) == 0 {
			r.Instances = append(r.Instances, item)
		} else {
			r.DuplicateCount++
			if active || previous {
				r.Instances[0] = item
			}
		}
		if !r.Installable {
			r.Available = true
		}
	}
	if view.SelectedMethod != "" {
		row(view.SelectedMethod)
	}
	// Slow repositories should not delay the other installation methods.
	// Shared package URLs are coalesced by installMethodPackage.
	factsCtx, cancelFacts := context.WithTimeout(ctx, 3*time.Second)
	defer cancelFacts()
	var fetched sync.WaitGroup
	for id, plan := range packagePlans {
		method := &view.Methods[indices[id]]
		fetched.Add(1)
		go func() {
			defer fetched.Done()
			method.Package, method.AvailableVersion = installMethodPackage(factsCtx, t.Provider, t.Kind, plan, opts)
		}()
	}
	fetched.Wait()
	return view, nil
}

func pluginInstallSource(appID string, opts Options) (AppInstallSourceView, bool) {
	app := findPluginApp(opts, appID)
	if app == nil {
		return AppInstallSourceView{}, false
	}
	status := opts.PluginApps.Snapshot()[app.AppID]
	row := AppInstallMethodView{ID: "plugin", Label: methodLabel("plugin"), Available: true, Installable: app.Capabilities.Install, Instances: []AppInstallation{}}
	path := ""
	if status.Installed {
		path = strings.TrimSpace(status.Executable)
		row.Instances = append(row.Instances, AppInstallation{Method: "plugin", Path: path, Version: status.Version})
	}
	return AppInstallSourceView{SelectedMethod: "plugin", SelectedPath: path, Methods: []AppInstallMethodView{row}}, true
}

func GetAppInstallSource(ctx context.Context, appID string, opts Options) (AppInstallSourceView, error) {
	t, err := supportedSourceTarget(appID, opts)
	if err != nil {
		if v, ok := pluginInstallSource(appID, opts); ok {
			return v, nil
		}
		return AppInstallSourceView{}, err
	}
	return getSourceView(ctx, t, opts)
}

func SetAppInstallSource(ctx context.Context, appID, method, path string, opts Options) (AppInstallSourceView, error) {
	t, err := supportedSourceTarget(appID, opts)
	if err != nil {
		if v, ok := pluginInstallSource(appID, opts); ok {
			if method == "plugin" && (path == "" || path == v.SelectedPath) {
				return v, nil
			}
			return v, errors.New("插件应用只支持其声明的安装来源")
		}
		return AppInstallSourceView{}, err
	}
	home := ResolveHostHome(opts)
	unlock, err := installsource.Acquire(home, t.Provider, t.Kind)
	if err != nil {
		return AppInstallSourceView{}, err
	}
	defer unlock()
	// Build the allow-list from host evidence and trusted installer descriptors.
	// A client-supplied path alone is never a valid launch target.
	opts.installSourceScans = make(map[string][]AppInstallation)
	view, readErr := getSourceView(ctx, t, opts)
	if ctx.Err() != nil {
		return AppInstallSourceView{}, ctx.Err()
	}
	if readErr != nil && len(view.Methods) == 0 {
		return view, readErr
	}
	for index := range view.Methods {
		m := &view.Methods[index]
		if m.ID != method {
			continue
		}
		var chosen string
		if path == "" && len(m.Instances) != 0 {
			chosen = m.Instances[0].Path
		} else if path != "" {
			for _, item := range appSourceCandidates(ctx, t.Provider, t.Kind, opts) {
				if item.Method == method && equalSourceEntry(item.Path, path, opts) {
					chosen = item.Path
					m.Instances = []AppInstallation{item}
					break
				}
			}
		}
		if chosen == "" && (path != "" || !m.Installable) {
			return view, errors.New("未发现所选安装实例")
		}
		if t.Kind == "cli" {
			if override, ok := resolveEnvMap(opts)["AIH_"+strings.ToUpper(t.Provider)+"_BINARY"]; ok && (chosen == "" || !equalSourceEntry(override, chosen, opts)) {
				return view, fmt.Errorf("AIH_%s_BINARY 已指定其他程序，请先调整该配置", strings.ToUpper(t.Provider))
			}
		}
		choice := installsource.Choice{Method: method, Path: chosen}
		if previous, err := installsource.Read(home, t.Provider, t.Kind); err == nil && previous != nil {
			choice.Instances = previous.Instances
			choice.RetireLegacyCodex = previous.RetireLegacyCodex
		}
		if chosen != "" {
			if err := recordSourceInstance(&choice, method, chosen, opts); err != nil {
				return view, err
			}
		}
		if err = writeInstallChoice(t.Provider, t.Kind, choice, opts); err != nil {
			return view, err
		}
		view.SelectedMethod = method
		view.SelectedPath = chosen
		return view, nil
	}
	return view, fmt.Errorf("%s 不支持安装来源 %q", appID, method)
}
