package apps

import (
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/toolkit/environment"
)

// Scanning is read-only. A manager on PATH, or a package ID in the catalog,
// by itself does not establish that the manager installed the application.
func (s *appInstallScan) scanPlatformManagers() {
	for _, plan := range s.plans {
		method := installMethodForPlan(plan)
		switch method {
		case "brew":
			s.scanHomebrew(plan)
		case "winget":
			s.scanWinGet(plan)
		case "scoop", "choco":
			if len(plan.Args) >= 2 {
				s.scanWindowsPackage(method, filepath.Base(filepath.FromSlash(plan.Args[1])))
			}
		case "msstore":
			s.scanStore(plan)
		case "uv":
			if len(plan.Args) > 0 {
				pkg := plan.Args[len(plan.Args)-1]
				root := nonEmpty(envLookup(s.env, "UV_TOOL_DIR"), filepath.Join(s.home, ".local", "share", "uv", "tools"))
				if s.platform == platformWindows {
					root = nonEmpty(envLookup(s.env, "UV_TOOL_DIR"), filepath.Join(s.roamingAppData(), "uv", "tools"))
				}
				tool := filepath.Join(root, pkg)
				if fileExists(filepath.Join(tool, "uv-receipt.toml")) {
					s.add("uv", s.packageExe(tool), "")
				}
			}
		}
	}
}

func (s *appInstallScan) roamingAppData() string {
	return nonEmpty(envLookup(s.env, "APPDATA"), filepath.Join(s.home, "AppData", "Roaming"))
}

func (s *appInstallScan) packageExe(root string) string {
	if !dirExists(root) {
		return ""
	}
	for _, dir := range []string{root, filepath.Join(root, "bin"), filepath.Join(root, "tools"), filepath.Join(root, "Scripts"), filepath.Join(root, "app")} {
		if p := findExecutableInDir(s.platform, dir, s.names); p != "" && insideAppRoot(root, p) {
			return p
		}
	}
	return ""
}

func (s *appInstallScan) scanHomebrew(plan LifecyclePlan) {
	if s.platform != platformMacOS && s.platform != platformLinux || len(plan.Args) < 2 {
		return
	}
	pkg := filepath.Base(plan.Args[len(plan.Args)-1])
	for _, prefix := range uniqueStrings([]string{envLookup(s.env, "HOMEBREW_PREFIX"), "/opt/homebrew", "/usr/local", "/home/linuxbrew/.linuxbrew"}) {
		if !filepath.IsAbs(prefix) {
			continue
		}
		if !slices.Contains(plan.Args, "--cask") {
			opt := filepath.Join(prefix, "opt", pkg)
			if insideAppRoot(filepath.Join(prefix, "Cellar", pkg), opt) {
				if real, err := filepath.EvalSymlinks(opt); err == nil && fileExists(filepath.Join(real, "INSTALL_RECEIPT.json")) {
					s.add("brew", s.packageExe(opt), filepath.Base(real))
				}
			}
			continue
		}
		cask := filepath.Join(prefix, "Caskroom", pkg)
		// The manager's latest install receipt selects the active version;
		// unrelated files left in Caskroom are not installation records.
		version := activeCaskVersion(cask, pkg)
		if version == "" {
			continue
		}
		root := filepath.Join(cask, version)
		payloads, _ := os.ReadDir(root)
		for _, payload := range payloads {
			path := filepath.Join(root, payload.Name())
			if s.kind == "desktop" && strings.HasSuffix(strings.ToLower(payload.Name()), ".app") {
				real, err := filepath.EvalSymlinks(path)
				if err == nil && dirExists(real) {
					s.add("brew", real, version)
				}
			}
		}
		if s.kind == "cli" {
			// Cask binary artifacts may be renamed, for example codex-$target.
			linked := findExecutableInDir(s.platform, filepath.Join(prefix, "bin"), s.names)
			if insideAppRoot(root, linked) {
				s.add("brew", linked, version)
			}
			s.add("brew", s.packageExe(root), version)
			for _, payload := range payloads {
				if !payload.IsDir() && s.provider == "codex" && strings.HasPrefix(payload.Name(), "codex-") &&
					(strings.HasSuffix(payload.Name(), "-apple-darwin") || strings.HasSuffix(payload.Name(), "-unknown-linux-musl")) {
					s.add("brew", filepath.Join(root, payload.Name()), version)
				}
			}
		}
	}
}

func activeCaskVersion(root, pkg string) string {
	var selected, newest string
	for _, ext := range []string{".json", ".rb"} {
		records, _ := filepath.Glob(filepath.Join(root, ".metadata", "*", "*", "Casks", pkg+ext))
		for _, p := range records {
			stampDir := filepath.Dir(filepath.Dir(p))
			stamp := filepath.Base(stampDir)
			version := filepath.Base(filepath.Dir(stampDir))
			if stamp > newest && dirExists(filepath.Join(root, version)) {
				selected, newest = version, stamp
			}
		}
	}
	return selected
}

func (s *appInstallScan) scanWinGet(plan LifecyclePlan) {
	if s.platform != platformWindows {
		return
	}
	var id string
	for i, arg := range plan.Args {
		if arg == "--id" && i+1 < len(plan.Args) {
			id = plan.Args[i+1]
			break
		}
	}
	if id == "" {
		return
	}
	base := filepath.Join(s.localAppData(), "Microsoft", "WinGet")
	system := filepath.Join(envLookup(s.env, "ProgramFiles"), "WinGet")
	for _, source := range []struct{ dir, scope string }{{base, "user"}, {system, "machine"}} {
		dir := source.dir
		packages, _ := filepath.Glob(filepath.Join(dir, "Packages", id+"_*"))
		for _, pkg := range packages {
			s.addScoped(AppInstallation{Method: "winget", Path: s.packageExe(pkg), Scope: source.scope})
			links := findExecutableInDir(s.platform, filepath.Join(dir, "Links"), s.names)
			if insideAppRoot(pkg, links) {
				s.addScoped(AppInstallation{Method: "winget", Path: links, Scope: source.scope})
			}
		}
	}
	for _, entry := range s.windowsInstallRecords(id, s.names, nil) {
		s.addScoped(entry)
	}
}

func (s *appInstallScan) scanWindowsPackage(method, pkg string) {
	if s.platform != platformWindows || pkg == "" {
		return
	}
	if method == "scoop" {
		for _, root := range uniqueStrings([]string{envLookup(s.env, "SCOOP"), filepath.Join(s.home, "scoop"), envLookup(s.env, "SCOOP_GLOBAL"), filepath.Join(envLookup(s.env, "ProgramData"), "scoop")}) {
			p := filepath.Join(root, "apps", pkg, "current")
			var manifest struct{ Version string }
			if !filepath.IsAbs(p) || !readInstallJSON(filepath.Join(p, "manifest.json"), &manifest) {
				continue
			}
			s.add("scoop", s.packageExe(p), manifest.Version)
			for _, name := range s.names {
				shim := filepath.Join(root, "shims", strings.TrimSuffix(strings.ToLower(name), ".exe")+".shim")
				target := managerPathSetting(shim, "path", s.home)
				if insideAppRoot(p, target) {
					s.add("scoop", target, manifest.Version)
				}
			}
		}
		return
	}
	root := nonEmpty(envLookup(s.env, "ChocolateyInstall"), filepath.Join(envLookup(s.env, "ProgramData"), "chocolatey"))
	if !filepath.IsAbs(root) {
		return
	}
	s.scanChocolateyReceipt(root, pkg, true)
}

func readReceiptXML(file string, dst any) bool {
	f, err := os.Open(file)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1024*1024 {
		return false
	}
	return xml.NewDecoder(io.LimitReader(f, 1024*1024+1)).Decode(dst) == nil
}
func (s *appInstallScan) scanChocolateyReceipt(root, pkg string, followInstaller bool) {
	p := filepath.Join(root, "lib", pkg)
	var metadata struct {
		ID           string `xml:"metadata>id"`
		Version      string `xml:"metadata>version"`
		Dependencies []struct {
			ID string `xml:"id,attr"`
		} `xml:"metadata>dependencies>dependency"`
	}
	if !readReceiptXML(filepath.Join(p, pkg+".nuspec"), &metadata) || !strings.EqualFold(metadata.ID, pkg) || !filepath.IsLocal(metadata.Version) {
		return
	}
	s.add("choco", s.packageExe(p), metadata.Version)
	folder := filepath.Join(root, ".chocolatey", pkg+"."+metadata.Version)
	// Chocolatey records the actual ARP keys changed by MSI/NSIS installations.
	// Correlate that evidence with the still-present registered executable.
	var snapshot struct {
		Keys []struct {
			Path string `xml:"KeyPath"`
		} `xml:"keys>key"`
	}
	if readReceiptXML(filepath.Join(folder, ".registry"), &snapshot) {
		for _, key := range snapshot.Keys {
			for _, r := range s.registryFacts() {
				if strings.EqualFold(r.keyPath, key.Path) {
					s.add("choco", r.executable(s.names), r.version)
				}
			}
		}
	}
	if followInstaller {
		for _, dep := range metadata.Dependencies {
			if strings.EqualFold(dep.ID, pkg+".install") {
				s.scanChocolateyReceipt(root, pkg+".install", false)
				break
			}
		}
	}
}

func (s *appInstallScan) scanStore(plan LifecyclePlan) {
	if s.platform != platformWindows || s.kind != "desktop" || s.provider != "codex" || !slices.Contains(plan.Args, "9PLM9XGG6VKS") {
		return
	}
	// Registered AppX packages carry their launch executable in the manifest.
	// WindowsApps may be unreadable even when this user's package is installed.
	const query = `$p=Get-AppxPackage -Name OpenAI.ChatGPT-Desktop | Where-Object { $_.SignatureKind -eq 'Store' -and $_.PackageFamilyName -eq 'OpenAI.ChatGPT-Desktop_2p2nqsd0c76g0' } | Select-Object -First 1; if ($p) { $a=(Get-AppxPackageManifest $p).Package.Applications.Application | Select-Object -First 1; if ($a.Executable) { [Console]::WriteLine($p.InstallLocation); [Console]::WriteLine($a.Executable); [Console]::WriteLine($p.Version) } }`
	res := s.opts.exec().Run(s.ctx, windowsPowerShell, []string{"-NoProfile", "-NonInteractive", "-Command", query}, environment.ExecOptions{Timeout: 3 * timeSecond})
	lines := strings.Split(strings.TrimSpace(res.Stdout), "\n")
	if res.OK && len(lines) == 3 && filepath.IsLocal(strings.TrimSpace(lines[1])) {
		s.add("msstore", filepath.Join(strings.TrimSpace(lines[0]), strings.TrimSpace(lines[1])), strings.TrimSpace(lines[2]))
	}
}

func (s *appInstallScan) addLinuxOwned(p string) bool {
	if s.platform != platformLinux || !filepath.IsAbs(p) || !fileExists(p) {
		return false
	}
	var packages []string
	if spec := getInstaller(s.provider); spec != nil {
		if d := spec.Desktop[platformLinux]; d != nil {
			packages = append(packages, d.LinuxPackages...)
		}
		if spec.IDEClient != nil {
			packages = append(packages, spec.IDEClient.LinuxRepo.PackageName)
		}
	}
	packages = uniqueStrings(packages)
	if len(packages) == 0 {
		return false
	}
	for _, plan := range s.plans {
		method := installMethodForPlan(plan)
		if method != "deb" && method != "rpm" && method != "system" {
			continue
		}
		type query struct {
			command string
			args    []string
		}
		var commands []query
		if method == "system" || method == "deb" {
			commands = append(commands, query{"dpkg-query", []string{"-S", p}})
		}
		if method == "system" || method == "rpm" {
			commands = append(commands, query{"rpm", []string{"-qf", p, "--qf", "%{NAME}"}})
		}
		for _, q := range commands {
			res := s.opts.exec().Run(s.ctx, q.command, q.args, environment.ExecOptions{Timeout: 2 * timeSecond})
			owner := strings.TrimSpace(res.Stdout)
			if q.command == "dpkg-query" {
				owner, _, _ = strings.Cut(owner, ":")
			}
			if res.OK && slices.Contains(packages, owner) {
				s.add(method, p, "")
				return true
			}
		}
	}
	return false
}
