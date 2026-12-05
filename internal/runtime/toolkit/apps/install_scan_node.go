package apps

import (
	"bufio"
	"encoding/json"
	"github.com/madou1217/ai_home/internal/runtime/installpath"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/providercli"
)

// The bin can be shadowed in PATH by a different installer. Read the package's
// own bin declaration under each manager's global installation root instead.
type nodeInstallDir struct {
	method, modules, bin string
}

func (s *appInstallScan) scanNodePackages(packages, pathDirs []string) {
	if len(packages) == 0 {
		return
	}
	seen := make(map[nodeInstallDir]bool)
	for _, loc := range s.nodeInstallDirs(pathDirs) {
		if seen[loc] || !filepath.IsAbs(loc.modules) || !dirExists(loc.modules) {
			continue
		}
		seen[loc] = true
		var installed struct{ Dependencies, OptionalDependencies map[string]string }
		hasGlobalManifest := loc.method != "npm" && readInstallJSON(filepath.Join(filepath.Dir(loc.modules), "package.json"), &installed)
		for _, name := range packages {
			if hasGlobalManifest && installed.Dependencies[name] == "" && installed.OptionalDependencies[name] == "" {
				continue
			}
			if !npmPackageNameRe.MatchString(name) {
				continue
			}
			pkg := filepath.Join(loc.modules, filepath.FromSlash(name))
			var manifest struct {
				Name, Version string
				Bin           json.RawMessage
			}
			if !readInstallJSON(filepath.Join(pkg, "package.json"), &manifest) || manifest.Name != name {
				continue
			}
			var bins map[string]string
			if json.Unmarshal(manifest.Bin, &bins) != nil {
				var entry string
				if json.Unmarshal(manifest.Bin, &entry) != nil {
					continue
				}
				bins = map[string]string{filepath.Base(name): entry}
			}
			for _, binary := range s.names {
				entry := filepath.FromSlash(bins[binary])
				if entry == "" || !filepath.IsLocal(entry) {
					continue
				}
				file := filepath.Join(pkg, entry)
				if !insideAppRoot(pkg, file) || !fileExists(file) {
					continue
				}
				// Windows launches package-declared JS entries with Node and a separate
				// argv. Opaque batch/shim text cannot serve as a native executable.
				if s.platform == platformWindows && s.provider != "codex" && !strings.EqualFold(filepath.Ext(file), ".exe") && !providercli.IsNodeScriptEntry(file) {
					continue
				}
				linked := findExecutableInDir(s.platform, loc.bin, []string{binary})
				if sameInstallationPath(linked, file) {
					file = linked
				}
				s.add(loc.method, file, manifest.Version)
				s.rememberNodeShims(loc.bin, binary, file)
			}
		}
	}
}

func readInstallJSON(path string, dst any) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1024*1024 {
		return false
	}
	return json.NewDecoder(io.LimitReader(f, 1024*1024+1)).Decode(dst) == nil
}

// Manager configuration is host-specific. Read only path keys, never execute a
// package manager to enumerate apps: corepack may download a manager on first use.
func managerPathSetting(config, key, home string) string {
	return managerPathInSection(config, "", key, home)
}

func managerPathInSection(config, section, key, home string) string {
	f, err := os.Open(config)
	if err != nil {
		return ""
	}
	defer f.Close()
	scanner := bufio.NewScanner(io.LimitReader(f, 65536))
	current := ""
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			current = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		if current != section || !strings.HasPrefix(line, key) {
			continue
		}
		rest := strings.TrimPrefix(line, key)
		if rest == "" || !strings.ContainsRune(" =:\t", rune(rest[0])) {
			continue
		}
		v := strings.TrimSpace(rest)
		if strings.HasPrefix(v, "=") || strings.HasPrefix(v, ":") {
			v = strings.TrimSpace(v[1:])
		}
		v, _, _ = strings.Cut(v, " #")
		v = strings.Trim(strings.TrimSpace(v), "'\"")
		v = strings.ReplaceAll(v, "${HOME}", home)
		if strings.HasPrefix(v, "~/") || strings.HasPrefix(v, "~\\") {
			v = filepath.Join(home, v[2:])
		}
		if filepath.IsAbs(v) {
			return filepath.Clean(v)
		}
	}
	return ""
}

func (s *appInstallScan) nodeInstallDirs(pathDirs []string) []nodeInstallDir {
	var dirs []nodeInstallDir
	add := func(method, modules, bin string) {
		if filepath.IsAbs(modules) {
			dirs = append(dirs, nodeInstallDir{method, modules, bin})
		}
	}
	npmPrefix := func(prefix string) {
		if !filepath.IsAbs(prefix) {
			return
		}
		if s.platform == platformWindows {
			add("npm", filepath.Join(prefix, "node_modules"), prefix)
		} else {
			add("npm", filepath.Join(prefix, "lib", "node_modules"), filepath.Join(prefix, "bin"))
		}
	}
	npmrc := nonEmpty(envLookup(s.env, "NPM_CONFIG_USERCONFIG"), filepath.Join(s.home, ".npmrc"))
	for _, p := range []string{envLookup(s.env, "NPM_CONFIG_PREFIX"), managerPathSetting(npmrc, "prefix", s.home), filepath.Join(s.home, ".npm-global"), filepath.Join(s.home, ".local")} {
		npmPrefix(p)
	}
	for _, p := range pathDirs {
		if s.platform == platformWindows {
			npmPrefix(p)
		} else if filepath.Base(p) == "bin" {
			npmPrefix(filepath.Dir(p))
		}
	}
	roaming := nonEmpty(envLookup(s.env, "APPDATA"), filepath.Join(s.home, "AppData", "Roaming"))
	if s.platform == platformWindows {
		npmPrefix(filepath.Join(roaming, "npm"))
	}

	pnpmHomes := []string{envLookup(s.env, "PNPM_HOME"), filepath.Join(s.home, ".local", "share", "pnpm")}
	switch s.platform {
	case platformMacOS:
		pnpmHomes = append(pnpmHomes, filepath.Join(s.home, "Library", "pnpm"))
	case platformWindows:
		pnpmHomes = append(pnpmHomes, filepath.Join(s.localAppData(), "pnpm"))
	}
	xdg := nonEmpty(envLookup(s.env, "XDG_CONFIG_HOME"), filepath.Join(s.home, ".config"))
	pnpmConfig := filepath.Join(xdg, "pnpm")
	switch s.platform {
	case platformMacOS:
		pnpmConfig = filepath.Join(s.home, "Library", "Preferences", "pnpm")
	case platformWindows:
		pnpmConfig = filepath.Join(s.localAppData(), "pnpm", "config")
	}
	yaml := filepath.Join(pnpmConfig, "config.yaml")
	rc := filepath.Join(pnpmConfig, "rc")
	pnpmHomes = append(pnpmHomes, managerPathSetting(yaml, "pnpmHomeDir", s.home))
	pnpmGlobal := firstNonEmpty(envLookup(s.env, "NPM_CONFIG_GLOBAL_DIR"), managerPathSetting(yaml, "globalDir", s.home), managerPathSetting(rc, "global-dir", s.home), managerPathSetting(npmrc, "global-dir", s.home))
	pnpmBin := firstNonEmpty(envLookup(s.env, "NPM_CONFIG_GLOBAL_BIN_DIR"), managerPathSetting(yaml, "globalBinDir", s.home), managerPathSetting(rc, "global-bin-dir", s.home), managerPathSetting(npmrc, "global-bin-dir", s.home))
	for _, p := range uniqueStrings(pnpmHomes) {
		g := nonEmpty(pnpmGlobal, filepath.Join(p, "global"))
		bin := nonEmpty(pnpmBin, p)
		add("pnpm", filepath.Join(g, "node_modules"), bin)
		// pnpm has used numbered and versioned subdirectories for its globals.
		for _, pattern := range []string{"*/node_modules", "v11/*/node_modules"} {
			matches, _ := filepath.Glob(filepath.Join(g, pattern))
			if strings.HasPrefix(pattern, "v11/") {
				// Only the stable group link denotes a committed pnpm 11 global.
				// A detached generation can remain after interruption or update.
				var aliases []string
				for _, m := range matches {
					group := filepath.Dir(m)
					info, _ := os.Lstat(group)
					if info != nil && info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 && insideAppRoot(filepath.Join(g, "v11"), group) {
						aliases = append(aliases, m)
					}
				}
				matches = aliases
			}
			for _, m := range matches {
				if strings.HasPrefix(filepath.Base(filepath.Dir(m)), ".") {
					continue
				}
				binDir := bin
				if pnpmBin == "" && strings.HasPrefix(pattern, "v11/") {
					binDir = filepath.Join(p, "bin")
				}
				add("pnpm", m, binDir)
			}
		}
	}
	yarnrc := filepath.Join(s.home, ".yarnrc")
	yarnHomes := []string{envLookup(s.env, "YARN_GLOBAL_FOLDER"), managerPathSetting(yarnrc, "global-folder", s.home), filepath.Join(xdg, "yarn", "global"), filepath.Join(s.home, ".yarn", "global")}
	yarnBin := filepath.Join(s.home, ".yarn", "bin")
	if s.platform == platformWindows {
		yarnHomes = append(yarnHomes, filepath.Join(s.localAppData(), "Yarn", "Data", "global"))
		yarnBin = filepath.Join(s.localAppData(), "Yarn", "bin")
	}
	if prefix := nonEmpty(envLookup(s.env, "YARN_PREFIX"), managerPathSetting(yarnrc, "prefix", s.home)); filepath.IsAbs(prefix) {
		yarnBin = filepath.Join(prefix, "bin")
	}
	for _, p := range uniqueStrings(yarnHomes) {
		add("yarn", filepath.Join(p, "node_modules"), yarnBin)
	}
	bun := nonEmpty(envLookup(s.env, "BUN_INSTALL"), filepath.Join(s.home, ".bun"))
	bunConfig := filepath.Join(nonEmpty(envLookup(s.env, "XDG_CONFIG_HOME"), s.home), ".bunfig.toml")
	bunGlobal := firstNonEmpty(envLookup(s.env, "BUN_INSTALL_GLOBAL_DIR"), managerPathInSection(bunConfig, "install", "globalDir", s.home), filepath.Join(bun, "install", "global"))
	bunBin := firstNonEmpty(envLookup(s.env, "BUN_INSTALL_BIN"), managerPathInSection(bunConfig, "install", "globalBinDir", s.home), filepath.Join(bun, "bin"))
	add("bun", filepath.Join(bunGlobal, "node_modules"), bunBin)
	return dirs
}

// Match recognized manager shims to the verified package entry without ever
// launching or selecting the shell script. This preserves PATH priority on hosts
// with several installs and avoids listing npm/pnpm's shim as a second manual app.
func (s *appInstallScan) rememberNodeShims(dir, name, entry string) {
	if !filepath.IsAbs(dir) {
		return
	}
	exts := []string{""}
	if s.platform == platformWindows {
		exts = []string{".cmd", ".ps1", ".bat"}
	}
	actual, err := installpath.Resolve(entry)
	if err != nil {
		return
	}
	for _, ext := range exts {
		path := filepath.Join(dir, name+ext)
		if s.entryAliases[filepath.Clean(path)] != "" || sameInstallationPath(path, entry) {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Size() > 8192 {
			f.Close()
			continue
		}
		data, err := io.ReadAll(io.LimitReader(f, 8192))
		f.Close()
		if err != nil {
			continue
		}
		// Current cmd-shim records its real entry explicitly; accept only if
		// it is the same verified package file, never execute its contents.
		for _, line := range strings.Split(string(data), "\n") {
			_, target, ok := strings.Cut(strings.TrimSpace(line), "cmd-shim-target=")
			if ok && filepath.IsAbs(target) && sameInstallationPath(target, entry) {
				s.entryAliases[filepath.Clean(path)] = entry
				break
			}
		}
		text := strings.ReplaceAll(string(data), "\\", "/")
		base := filepath.ToSlash(dir)
		text = strings.NewReplacer("$basedir", base, "%dp0%", base, "%~dp0", base+"/", "${basedir}", base).Replace(text)
		for _, target := range []string{filepath.ToSlash(entry), filepath.ToSlash(actual)} {
			if s.platform == platformWindows {
				text = strings.ToLower(text)
				target = strings.ToLower(target)
			}
			if strings.Contains(text, target+"\"") || strings.Contains(text, target+"'") {
				s.entryAliases[filepath.Clean(path)] = entry
				break
			}
		}
	}
}
