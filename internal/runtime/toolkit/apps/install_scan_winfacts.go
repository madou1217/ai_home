package apps

import (
	"path/filepath"
	"strings"
	"sync"
)

type windowsRegistryFact struct {
	keyPath, name, owner, source, directory, icon, version, scope string
	msi                                                           bool
}
type windowsAppxFact struct{ display, executable, version string }

// The snapshot belongs to one host inventory build. A later install's
// verification starts a fresh scan, reflecting current registry state.
type windowsInstallFacts struct {
	arpOnce, appxOnce, codexStoreOnce sync.Once
	codexStore                        *DesktopRecord
	registry                          []windowsRegistryFact
	packages                          []windowsAppxFact
}

func registryDisplayMatches(display string, wanted []string) bool {
	lower := strings.ToLower(strings.TrimSpace(display))
	for _, n := range wanted {
		n = strings.ToLower(strings.TrimSpace(n))
		if n != "" && (n == lower || strings.HasPrefix(lower, n+" (")) {
			return true
		}
	}
	return false
}
func winNameMatches(names []string, path string) bool {
	for _, n := range names {
		if strings.EqualFold(filepath.Base(path), n) || strings.EqualFold(filepath.Base(path), n+".exe") {
			return true
		}
	}
	return false
}
func (f windowsRegistryFact) executable(names []string) string {
	if filepath.IsAbs(f.directory) {
		if p := findExecutableInDir(platformWindows, f.directory, names); p != "" {
			return p
		}
	}
	icon := strings.Trim(strings.Split(f.icon, ",")[0], "\" ")
	if filepath.IsAbs(icon) && winNameMatches(names, icon) {
		return icon
	}
	return ""
}

func (s *appInstallScan) registryFacts() []windowsRegistryFact {
	facts := s.winFacts
	facts.arpOnce.Do(func() { facts.registry = readWindowsRegistryFacts() })
	return facts.registry
}
func (s *appInstallScan) windowsInstallRecords(id string, names, displays []string) []AppInstallation {
	if id == "" && len(displays) == 0 {
		return nil
	}
	var out []AppInstallation
	for _, r := range s.registryFacts() {
		method := ""
		if id != "" && strings.EqualFold(id, r.owner) {
			method = "winget"
		} else if id == "" && registryDisplayMatches(r.name, displays) {
			method = "manual"
			if r.msi {
				method = "msi"
			}
		}
		if method != "" {
			if p := r.executable(names); p != "" {
				out = append(out, AppInstallation{Method: method, Path: p, Version: r.version, Scope: r.scope})
			}
		}
	}
	return out
}

func (s *appInstallScan) windowsPackagedApps(names, displays []string) []AppInstallation {
	if len(names) == 0 || len(displays) == 0 {
		return nil
	}
	facts := s.winFacts
	facts.appxOnce.Do(func() { facts.packages = readWindowsAppxFacts() })
	var out []AppInstallation
	for _, pkg := range facts.packages {
		if registryDisplayMatches(pkg.display, displays) && winNameMatches(names, pkg.executable) {
			out = append(out, AppInstallation{Method: "msix", Path: pkg.executable, Version: pkg.version})
		}
	}
	return out
}

func (s *appInstallScan) addScoped(install AppInstallation) {
	item := s.add(install.Method, install.Path, install.Version)
	if item == nil || install.Scope == "" {
		return
	}
	if item.Scope != "" && item.Scope != install.Scope {
		item.Scope = "ambiguous"
		return
	}
	item.Scope = install.Scope
}
