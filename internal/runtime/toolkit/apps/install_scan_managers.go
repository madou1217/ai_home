package apps

import (
	"bytes"
	"context"
	"debug/pe"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/installpath"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/environment"
	"github.com/madou1217/ai_home/internal/wintext"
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
				s.scanWindowsPackage(method, plan.Args[1])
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
	// On macOS /home is an automounter: even a negative lookup under
	// /home/linuxbrew can block on directory services for every app.
	prefixes := []string{envLookup(s.env, "HOMEBREW_PREFIX"), "/opt/homebrew", "/usr/local"}
	if s.platform == platformLinux {
		prefixes = append(prefixes, "/home/linuxbrew/.linuxbrew")
	}
	for _, prefix := range uniqueStrings(prefixes) {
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
	if s.provider == "codex" && s.kind == "cli" && strings.EqualFold(id, "OpenAI.Codex") {
		s.scanWinGetCodex(id)
		return
	}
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
		bucket, name, ok := strings.Cut(pkg, "/")
		if ok && filepath.IsLocal(name) && filepath.Base(name) == name {
			for _, root := range s.scoopRoots() {
				s.scanScoopReceipt(root, bucket, name)
			}
		}
		return
	}
	root := chocolateyRoot(s.env)
	if !filepath.IsAbs(root) {
		return
	}
	s.scanChocolateyReceipt(root, pkg, true)
}

func chocolateyRoot(env map[string]string) string {
	return nonEmpty(envLookup(env, "ChocolateyInstall"), filepath.Join(envLookup(env, "ProgramData"), "chocolatey"))
}

func (s *appInstallScan) scoopRoots() []string {
	return uniqueStrings([]string{envLookup(s.env, "SCOOP"), filepath.Join(s.home, "scoop"), envLookup(s.env, "SCOOP_GLOBAL"), filepath.Join(envLookup(s.env, "ProgramData"), "scoop")})
}

// Scoop prefers its namespaced receipts. Only absence permits reading a
// previous-format filename. An invalid active receipt cannot authorize a shim.
func readScoopReceipt(release, name string, dst any) bool {
	p := filepath.Join(release, "scoop-"+name+".json")
	info, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		p = filepath.Join(release, name+".json")
		info, err = os.Lstat(p)
	}
	const limit = 1 << 20
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return false
	}
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit {
		return false
	}
	return json.Unmarshal(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}), dst) == nil
}

func (s *appInstallScan) scanScoopReceipt(root, bucket, name string) {
	pkgDir := filepath.Join(root, "apps", name)
	current := filepath.Join(pkgDir, "current")
	if !filepath.IsAbs(root) {
		return
	}
	if _, err := os.Readlink(current); err != nil {
		return
	}
	release, err := installpath.Resolve(current)
	pkgRoot, rootErr := installpath.Resolve(pkgDir)
	if err != nil || rootErr != nil || !equalSourceEntry(filepath.Dir(release), pkgRoot, s.opts) {
		return
	}
	var install struct{ Bucket, Architecture string }
	var manifest struct {
		Version      string
		Architecture map[string]json.RawMessage
	}
	if !readScoopReceipt(release, "install", &install) || !strings.EqualFold(install.Bucket, bucket) ||
		!readScoopReceipt(release, "manifest", &manifest) || manifest.Version == "" || !strings.EqualFold(filepath.Base(release), manifest.Version) {
		return
	}
	if install.Architecture == "" || len(manifest.Architecture) != 0 && len(manifest.Architecture[install.Architecture]) == 0 {
		return
	}
	if s.provider == "codex" && s.kind == "cli" {
		arch := map[string]string{"64bit": "x64", "arm64": "arm64"}[install.Architecture]
		if arch == "" || arch != resolveArch(s.opts) {
			return
		}
		var spec scoopCodexManifest
		if !readScoopReceipt(release, "manifest", &spec) {
			return
		}
		bin := spec.entry(s.opts)
		entry := filepath.Join(current, filepath.FromSlash(bin))
		if bin == "" || !insideAppRoot(release, entry) {
			return
		}
		exe, err := pe.Open(entry)
		if err != nil {
			return
		}
		machine := exe.Machine
		exe.Close()
		if (arch == "x64" && machine != pe.IMAGE_FILE_MACHINE_AMD64) || (arch == "arm64" && machine != pe.IMAGE_FILE_MACHINE_ARM64) {
			return
		}
		vendorFile := filepath.Join(release, "codex-package.json")
		if info, err := os.Lstat(vendorFile); !errors.Is(err, os.ErrNotExist) {
			var vendor struct {
				LayoutVersion                        int
				Version, Variant, Target, Entrypoint string
			}
			_, triple, _ := codexTarget(s.opts)
			if err != nil || !info.Mode().IsRegular() || !readInstallJSON(vendorFile, &vendor) || vendor.LayoutVersion != 1 ||
				vendor.Variant != "codex" || vendor.Target != triple || vendor.Version != spec.Version || vendor.Entrypoint != bin {
				return
			}
		}
		s.add("scoop", entry, spec.Version)
		return
	}
	s.add("scoop", s.packageExe(current), manifest.Version)
	for _, cmd := range s.names {
		shim := filepath.Join(root, "shims", strings.TrimSuffix(strings.ToLower(cmd), ".exe")+".shim")
		target := managerPathSetting(shim, "path", s.home)
		if insideAppRoot(release, target) {
			s.add("scoop", target, manifest.Version)
		}
	}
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
	if rec := codexStoreDesktop(s.ctx, s.opts); rec != nil {
		s.add("msstore", rec.ExecutablePath, rec.Version)
	}
}

// The Microsoft Store product is sold as ChatGPT. Its current signed package
// is named OpenAI.Codex, and its manifest also declares non-UI helper apps.
func codexStoreDesktop(ctx context.Context, opts Options) *DesktopRecord {
	facts := opts.winInstallFacts
	if facts == nil {
		facts = &windowsInstallFacts{}
	}
	facts.codexStoreOnce.Do(func() {
		const query = `
$families = @('OpenAI.Codex_2p2nqsd0c76g0', 'OpenAI.ChatGPT-Desktop_2p2nqsd0c76g0')
$packages = Get-AppxPackage -Name 'OpenAI.*' | Where-Object { $_.SignatureKind -eq 'Store' -and $families -contains $_.PackageFamilyName }
foreach ($family in $families) {
  $p = $packages | Where-Object { $_.PackageFamilyName -eq $family } | Sort-Object { [version]$_.Version } -Descending | Select-Object -First 1
  if (!$p) { continue }
  $app = (Get-AppxPackageManifest $p).Package.Applications.Application | Where-Object { [IO.Path]::GetFileName([string]$_.Executable) -in 'ChatGPT.exe','Codex.exe' } | Select-Object -First 1
  if ($app) {
    [Console]::WriteLine($p.InstallLocation)
    [Console]::WriteLine($app.Executable)
    [Console]::WriteLine($p.Version)
    break
  }
}`
		res := opts.exec().Run(ctx, windowsPowerShell, []string{"-NoProfile", "-NonInteractive", "-Command", wintext.PowerShell(query)}, environment.ExecOptions{Timeout: 5 * timeSecond})
		lines := strings.Split(strings.TrimSpace(wintext.Normalize(res.Stdout)), "\n")
		if !res.OK || len(lines) != 3 {
			return
		}
		root, entry := strings.TrimSpace(lines[0]), strings.TrimSpace(lines[1])
		if !filepath.IsAbs(root) || !filepath.IsLocal(entry) {
			return
		}
		path := filepath.Join(root, entry)
		if insideAppRoot(root, path) && validWindowsCodexDesktopEntry(path) {
			facts.codexStore = &DesktopRecord{Provider: "codex", ClientName: "ChatGPT", ExecutablePath: path, DisplayPath: path, Version: strings.TrimSpace(lines[2])}
		}
	})
	return facts.codexStore
}

// A saved manual desktop binding can predate the separation of CLI and GUI.
// Both used codex.exe, but console binaries and text shims cannot open the UI.
func validWindowsCodexDesktopEntry(path string) bool {
	name := filepath.Base(path)
	if !strings.EqualFold(name, "ChatGPT.exe") && !strings.EqualFold(name, "Codex.exe") {
		return false
	}
	exe, err := pe.Open(path)
	if err != nil {
		return false
	}
	defer exe.Close()
	switch header := exe.OptionalHeader.(type) {
	case *pe.OptionalHeader64:
		return header.Subsystem == pe.IMAGE_SUBSYSTEM_WINDOWS_GUI
	case *pe.OptionalHeader32:
		return header.Subsystem == pe.IMAGE_SUBSYSTEM_WINDOWS_GUI
	default:
		return false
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
