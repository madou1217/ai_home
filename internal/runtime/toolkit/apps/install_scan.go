package apps

import (
	"context"
	"github.com/madou1217/ai_home/internal/runtime/installpath"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/runtime/codexruntime"
	"github.com/madou1217/ai_home/internal/runtime/providercli"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/installsource"
)

// AppInstallation is one launchable installation on this host. Method identifies
// its owner when package receipts or a provider-specific install root prove it.
type AppInstallation struct {
	Method  string `json:"method"`
	Path    string `json:"path"`
	Version string `json:"version,omitempty"`
	Scope   string `json:"scope,omitempty"`
}

type appInstallScan struct {
	entryAliases                   map[string]string
	winFacts                       *windowsInstallFacts
	record                         *installsource.Choice
	ctx                            context.Context
	opts                           Options
	provider, kind, platform, home string
	env                            map[string]string
	names                          []string
	plans                          []LifecyclePlan
	items                          []AppInstallation
}

func ScanAppInstallations(ctx context.Context, provider, kind string, opts Options) []AppInstallation {
	if ctx == nil {
		ctx = context.Background()
	}
	provider = strings.ToLower(strings.TrimSpace(provider))
	kind = strings.ToLower(strings.TrimSpace(kind))
	s := appInstallScan{ctx: ctx, opts: opts, provider: provider, kind: kind, platform: resolvePlatform(opts),
		home: ResolveHostHome(opts), env: resolveEnvMap(opts), items: []AppInstallation{}}
	s.entryAliases = map[string]string{}
	s.winFacts = opts.winInstallFacts
	if s.winFacts == nil {
		s.winFacts = &windowsInstallFacts{}
		s.opts.winInstallFacts = s.winFacts
	}
	if kind == "ide" {
		s.kind = "desktop"
	}
	s.record, _ = installsource.Read(s.home, provider, s.kind)
	if spec := getInstaller(provider); spec != nil && (kind == "cli" || kind == "desktop" || kind == "ide") {

		s.plans = lifecycleInstallCatalog(provider, s.kind, opts)
	}
	def, _ := resolveProviderDefinition(resolveCatalog(opts), provider)
	var legacy string
	switch s.kind {
	case "cli":
		legacy = s.scanCLI(def)
	case "desktop":
		legacy = s.scanDesktop(def)
	}
	// A successful Toolkit recipe can use the same native MSI or .app as a
	// vendor installer. Retain its observed owner while that exact entry exists.
	if s.record != nil {
		for i, item := range s.items {
			if item.Method != "manual" && item.Method != "msi" && item.Method != "msix" {
				continue
			}
			actual, err := installpath.Resolve(item.Path)
			if err != nil {
				continue
			}
			for _, inst := range s.record.Instances {
				if equalSourceEntry(item.Path, inst.Path, opts) && equalSourceEntry(actual, inst.Resolved, opts) {
					s.items[i].Method = inst.Method
					break
				}
			}
		}
	}
	if alias := s.entryAliases[filepath.Clean(legacy)]; alias != "" {
		legacy = alias
	}
	if legacy != "" {
		// Preserve the same effective installation for pre-existing configurations.
		if i := slices.IndexFunc(s.items, func(a AppInstallation) bool { return sameInstallationPath(a.Path, legacy) }); i > 0 {
			item := s.items[i]
			copy(s.items[1:i+1], s.items[:i])
			s.items[0] = item
		}
	}
	return s.items
}

func sameInstallationPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	left, err := os.Stat(a)
	if err != nil {
		return false
	}
	right, err := os.Stat(b)
	return err == nil && os.SameFile(left, right)
}

func (s *appInstallScan) add(method, location, version string) *AppInstallation {
	if !filepath.IsAbs(location) || s.ctx.Err() != nil {
		return nil
	}
	isBundle := s.kind == "desktop" && s.platform == platformMacOS && strings.HasSuffix(strings.ToLower(location), ".app") && dirExists(location)
	if s.kind == "cli" && s.platform == platformWindows && s.provider != "codex" {
		ext := strings.ToLower(filepath.Ext(location))
		if ext != ".exe" && ext != ".com" && !providercli.IsNodeScriptEntry(location) {
			return nil
		}
	}
	if !isBundle && !isExecutableFile(s.platform, location) {
		return nil
	}
	if s.provider == "codex" && s.kind == "desktop" && s.platform == platformWindows && !validWindowsCodexDesktopEntry(location) {
		return nil
	}
	if s.provider == "codex" && s.kind == "cli" {
		// Wrappers and the backup they kept are AIH implementation files. A
		// package manager must have its own public, working entry to count.
		if codexInternalEntry(location) {
			return nil
		}
		// Reject broken wrapper aliases and use the same upstream/Windows-native
		// resolution as launch, without consulting the persisted default source.
		verified, err := providercli.ResolveCodexBinaryWithOptions(providercli.CodexBinaryOptions{
			SkipInstallSource: true,
			HostHomeDir:       s.home,
			LookupEnv:         func(key string) (string, bool) { return location, key == "AIH_CODEX_BINARY" },
			LookPath:          func(p string) (string, error) { return p, nil },
		})
		if err != nil || codexInternalEntry(verified) {
			return nil
		}
		if !sameInstallationPath(verified, location) {
			if s.platform == platformWindows || !providercli.IsNodeScriptEntry(location) {
				location = verified
			} else {
				s.entryAliases[filepath.Clean(verified)] = location
			}
		}
	}
	for i := range s.items {
		if sameInstallationPath(s.items[i].Path, location) {
			if s.items[i].Method == "manual" && method != "manual" {
				s.items[i].Method = method
			}
			if s.items[i].Version == "" {
				s.items[i].Version = version
			}
			return &s.items[i]
		}
	}
	s.items = append(s.items, AppInstallation{Method: method, Path: filepath.Clean(location), Version: version})
	return &s.items[len(s.items)-1]
}

func (s *appInstallScan) scanCLI(def providers.Definition) string {
	spec := getInstaller(s.provider)
	var dirs, packages []string
	if spec != nil && spec.CLI != nil {
		s.names = append(s.names, spec.CLI.BinaryNames...)
		packages = append(packages, spec.CLI.Pkg)
		packages = append(packages, spec.CLI.LegacyNpmPackages...)
		if spec.CLI.CollectPathEntries != nil {
			dirs = append(dirs, spec.CLI.CollectPathEntries(s.opts)...)
		}
	}
	if def.CLI != nil {
		s.names = append(s.names, def.CLI.BinaryName)
		packages = append(packages, def.CLI.Package)
	}
	s.names = uniqueStrings(s.names)
	if len(s.names) == 0 {
		s.names = []string{s.provider}
	}
	legacy := resolveLegacyProviderCLIPath(s.provider, s.opts)
	if s.provider == "codex" {
		if current, rec, err := codexruntime.Current(s.home); err == nil && current != "" && rec != nil {
			s.add("npm", current, rec.Current.Version)
		}
	}
	dirs = append(dirs, filepath.SplitList(envLookup(s.env, "PATH", "Path"))...)
	dirs = append(dirs, filepath.Join(s.home, ".local", "bin"), filepath.Join(s.home, "bin"))
	if s.platform != platformWindows {
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin", "/usr/bin")
	}
	s.scanNodePackages(uniqueStrings(packages), dirs)
	s.scanPlatformManagers()
	var vendorRoots []string
	if def.CLI != nil && def.CLI.InstallRoot != nil && len(*def.CLI.InstallRoot) > 0 {
		vendorRoots = append(vendorRoots, filepath.Join(append([]string{s.home}, (*def.CLI.InstallRoot)...)...))
	}
	switch s.provider {
	case "codex":
		for _, root := range codexStandaloneRoots(s.opts) {
			if inst, _ := inspectCodexStandalone(root, s.opts); inst != nil {
				s.add(inst.Method, inst.Path, inst.Version)
			}
		}
	case "claude":
		vendorRoots = append(vendorRoots, filepath.Join(s.home, ".local", "share", "claude", "versions"))
	case "codebuddy", "codebuddycn":
		vendorRoots = append(vendorRoots, filepath.Join(s.home, ".local", "share", "codebuddy", "versions"))
		if s.platform == platformWindows {
			vendorRoots = append(vendorRoots,
				filepath.Join(s.localAppData(), "codebuddy"),
				filepath.Join(s.localAppData(), "Programs", "CodeBuddy"),
			)
		}
	}
	for _, dir := range uniqueStrings(dirs) {
		if !filepath.IsAbs(dir) {
			continue
		}
		if path := findExecutableInDir(s.platform, dir, s.names); path != "" {
			s.addPathCandidate(path, vendorRoots)
		}
	}
	s.addPathCandidate(legacy, vendorRoots)
	return legacy
}

func insideAppRoot(root, path string) bool {
	if root == "" || path == "" {
		return false
	}
	root, err := installpath.Resolve(root)
	if err != nil {
		return false
	}
	path, err = installpath.Resolve(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !filepath.IsAbs(rel) && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (s *appInstallScan) addPathCandidate(path string, vendorRoots []string) {
	if s.entryAliases[filepath.Clean(path)] != "" {
		return
	}
	if !filepath.IsAbs(path) {
		return
	}
	if s.provider == "codex" {
		// Only the active manifest can identify a standalone release; PATH
		// aliases, historical releases and private npm generations cannot.
		if codexInternalEntry(path) || insideAppRoot(codexruntime.Root(s.home), path) {
			return
		}
		for _, root := range codexStandaloneRoots(s.opts) {
			if insideAppRoot(root, path) {
				return
			}
		}
		if s.platform == platformWindows && insideAppRoot(filepath.Join(s.localAppData(), "Programs", "OpenAI", "Codex"), path) {
			return
		}
		if s.platform == platformWindows {
			// WinGet's shared CLI alias is backed by the package registration.
			// Its scan already handled the registered owner and a stale alias
			// must not reappear as a manual installation.
			for _, root := range []string{filepath.Join(s.localAppData(), "Microsoft", "WinGet"), filepath.Join(envLookup(s.env, "ProgramFiles"), "WinGet")} {
				if insideAppRoot(filepath.Join(root, "Packages", "OpenAI.Codex_Microsoft.Winget.Source_8wekyb3d8bbwe"), path) {
					return
				}
				if equalSourceEntry(path, filepath.Join(root, "Links", "codex.exe"), s.opts) {
					if _, err := os.Readlink(path); err == nil {
						return
					}
				}
			}
			if equalSourceEntry(filepath.Dir(path), filepath.Join(chocolateyRoot(s.env), "bin"), s.opts) {
				if target, shim := installpath.ChocolateyShimTarget(path); shim {
					for _, item := range s.items {
						if item.Method == "choco" && sameInstallationPath(target, item.Path) {
							s.entryAliases[filepath.Clean(path)] = item.Path
							break
						}
					}
					return
				}
			}
			for _, root := range s.scoopRoots() {
				if !filepath.IsAbs(root) {
					continue
				}
				if insideAppRoot(filepath.Join(root, "apps", "codex"), path) ||
					equalSourceEntry(filepath.Dir(path), filepath.Join(root, "shims"), s.opts) && fileExists(filepath.Join(root, "shims", "codex.shim")) {
					return
				}
			}
		}
		// The managed Node package has already been checked above, including
		// its bin declaration and platform-specific payload. A loose script
		// with that filename cannot establish a second manual installation.
		if !codexruntime.NativeExecutable(path) {
			return
		}
	}
	method := "manual"
	for _, root := range vendorRoots {
		if insideAppRoot(root, path) {
			method = "official"
			break
		}
	}
	s.add(method, path, "")
}

func (s *appInstallScan) localAppData() string {
	return nonEmpty(envLookup(s.env, "LOCALAPPDATA"), filepath.Join(s.home, "AppData", "Local"))
}

func (s *appInstallScan) scanDesktop(def providers.Definition) string {
	var bundleNames, paths, displays []string
	var cfg *providers.DesktopPlatform
	var legacy *DesktopRecord
	if ide := getIDEClient(s.provider); ide != nil {
		displays = ide.WindowsDisplayNames
		s.names = append(s.names, ide.WindowsExecutableNames...)
		if s.platform == platformMacOS {
			s.names = ide.MacExecutableNames
			bundleNames = ide.MacBundleNames
		}
		if s.platform == platformLinux {
			s.names = ide.LinuxExecutableNames
		}
		if s.platform == platformWindows {
			for _, parent := range []string{filepath.Join(s.localAppData(), "Programs"), envLookup(s.env, "ProgramFiles"), envLookup(s.env, "ProgramFiles(x86)")} {
				if !filepath.IsAbs(parent) {
					continue
				}
				for _, dir := range ide.WindowsProgramNames {
					for _, name := range s.names {
						paths = append(paths, filepath.Join(parent, dir, name))
					}
				}
			}
		}
		legacy = findLegacyIDEClientRecord(s.ctx, ide, s.opts)
	} else if cfg = resolveDesktopConfig(def, s.platform); cfg != nil {
		displays = cfg.DisplayNames
		s.names = cfg.ExecNames
		bundleNames = cfg.BundleNames
		for _, raw := range cfg.InstallPaths {
			paths = append(paths, expandDesktopToken(raw, s.opts))
		}
		legacy = findLegacyDesktopClientRecord(s.ctx, s.provider, s.opts)
	}
	if s.platform == platformMacOS {
		for _, name := range bundleNames {
			paths = append(paths, filepath.Join("/Applications", name), filepath.Join(s.home, "Applications", name))
		}
	}
	if s.platform == platformLinux {
		for _, dir := range filepath.SplitList(envLookup(s.env, "PATH")) {
			for _, name := range s.names {
				paths = append(paths, filepath.Join(dir, name))
			}
		}
	}
	s.scanPlatformManagers()
	if s.platform == platformWindows {
		for _, item := range s.windowsInstallRecords("", s.names, displays) {
			s.addScoped(item)
		}
		for _, item := range s.windowsPackagedApps(s.names, displays) {
			s.add(item.Method, item.Path, item.Version)
		}
	}
	if s.record != nil {
		for _, record := range s.record.Instances {
			paths = append(paths, s.boundDesktopPath(record.Path, bundleNames))
		}
	}
	if s.opts.InstalledPath != "" {
		paths = append(paths, s.boundDesktopPath(s.opts.InstalledPath, bundleNames))
	}
	for _, p := range uniqueStrings(paths) {
		if !s.addLinuxOwned(p) {
			s.add("manual", p, "")
		}
	}
	if legacy != nil {
		path := firstNonEmpty(legacy.BundlePath, legacy.ExecutablePath, legacy.DisplayPath)
		s.add("manual", path, legacy.Version)
		return path
	}
	return ""
}

func (s *appInstallScan) boundDesktopPath(p string, bundles []string) string {
	if !filepath.IsAbs(p) {
		return ""
	}
	base := filepath.Base(p)
	for _, n := range append(slices.Clone(s.names), bundles...) {
		if strings.EqualFold(base, n) || strings.EqualFold(base, n+".app") {
			return p
		}
	}
	if s.platform == platformMacOS && dirExists(p) && strings.HasSuffix(strings.ToLower(p), ".app") {
		for _, n := range s.names {
			if isExecutableFile(s.platform, filepath.Join(p, "Contents", "MacOS", n)) {
				return p
			}
		}
	}
	return ""
}
