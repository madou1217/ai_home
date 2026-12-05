package codexruntime

import (
	"encoding/json"
	"github.com/madou1217/ai_home/internal/runtime/installpath"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type StandaloneRelease struct {
	Version string
	Entry   string
	Payload string
}

// InspectStandalone accepts only the installer's active release selected by
// its current symlink (NTFS junction on Windows). A manifest can describe a
// damaged installation; Payload is populated only for its active native file.
func InspectStandalone(root, triple, exe string) StandaloneRelease {
	current := filepath.Join(root, "current")
	link, err := os.Readlink(current)
	if err != nil {
		return StandaloneRelease{}
	}
	if !filepath.IsAbs(link) {
		link = filepath.Join(root, link)
	}
	release, err := installpath.Resolve(link)
	if err != nil || !sameStandaloneFile(current, release) {
		return StandaloneRelease{}
	}
	releases, err := installpath.Resolve(filepath.Join(root, "releases"))
	if err != nil || !sameStandalonePath(releases, filepath.Dir(release)) {
		return StandaloneRelease{}
	}
	meta := filepath.Join(release, "codex-package.json")
	info, err := os.Lstat(meta)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 65536 {
		return StandaloneRelease{}
	}
	f, err := os.Open(meta)
	if err != nil {
		return StandaloneRelease{}
	}
	defer f.Close()
	var m struct {
		LayoutVersion                        int
		Version, Target, Variant, Entrypoint string
	}
	if json.NewDecoder(io.LimitReader(f, 65537)).Decode(&m) != nil {
		return StandaloneRelease{}
	}
	if triple == "" || m.LayoutVersion != 1 || m.Variant != "codex" || m.Target != triple ||
		!npmExactVersion.MatchString(m.Version) || filepath.Base(release) != m.Version+"-"+triple ||
		filepath.ToSlash(filepath.FromSlash(m.Entrypoint)) != "bin/"+exe {
		return StandaloneRelease{}
	}
	selection := StandaloneRelease{Version: m.Version, Entry: filepath.Join(current, "bin", exe)}
	payload := filepath.Join(release, "bin", exe)
	info, err = os.Lstat(payload)
	if err == nil && info.Mode().IsRegular() && sameStandaloneFile(selection.Entry, payload) && NativeExecutable(payload) {
		actual, err := confinedExecutable(release, filepath.Join("bin", exe))
		if err == nil && sameStandalonePath(actual, payload) {
			selection.Payload = payload
		}
	}
	return selection
}

func sameStandaloneFile(a, b string) bool {
	ia, ea := os.Stat(a)
	ib, eb := os.Stat(b)
	return ea == nil && eb == nil && os.SameFile(ia, ib)
}
func sameStandalonePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// ResolveStandaloneSelection follows a previously accepted vendor entry across
// updates. An arbitrary symlink, a hook, or an entry moved to another root
// must never inherit a previously approved selection.
func ResolveStandaloneSelection(entry, previous string) (payload string, recognized bool) {
	_, triple, exe, err := npmHost()
	if err != nil || !filepath.IsAbs(entry) {
		return "", false
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(entry)))
	if filepath.Base(root) != "standalone" || filepath.Base(filepath.Dir(root)) != "packages" || !sameStandalonePath(entry, filepath.Join(root, "current", "bin", exe)) {
		return "", false
	}
	selected := InspectStandalone(root, triple, exe)
	if selected.Payload == "" {
		return "", true
	}
	if previous == "" || sameStandalonePath(previous, entry) || sameStandalonePath(previous, selected.Payload) {
		return selected.Payload, true
	}
	releases, err := installpath.Resolve(filepath.Join(root, "releases"))
	if err != nil {
		return "", true
	}
	oldRelease := filepath.Dir(filepath.Dir(previous))
	name := filepath.Base(oldRelease)
	suffix := "-" + triple
	if sameStandalonePath(previous, filepath.Join(oldRelease, "bin", exe)) && sameStandalonePath(filepath.Dir(oldRelease), releases) &&
		strings.HasSuffix(name, suffix) && npmExactVersion.MatchString(strings.TrimSuffix(name, suffix)) {
		return selected.Payload, true
	}
	return "", true
}
