// Package runtimebin resolves one canonical Node (and Python) interpreter for
// every process AIH spawns. Resolving through ambient PATH on each call let
// different plugins and different launch environments pick different node
// builds, each appearing as its own binary in macOS TCC privacy panels.
package runtimebin

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

var (
	nodeCache sync.Map // map[string]string keyed by explicit value
	pyCache   sync.Map
)

func isExecutable(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if runtime.GOOS != "windows" {
		return info.Mode()&0o111 != 0
	}
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".exe" || ext == ".cmd" || ext == ".bat"
}

func cleanAbs(path string) string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return ""
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return ""
	}
	return filepath.Clean(abs)
}

func bundledNode() string {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return ""
	}
	dir := filepath.Dir(exe)
	baseName := "node"
	if runtime.GOOS == "windows" {
		baseName = "node.exe"
	}
	// Distribution layout: <root>/bin/native/<target>/<server> and <root>/runtime/(bin/)node.
	relRoot := filepath.Clean(filepath.Join(dir, "..", "..", ".."))
	for _, candidate := range []string{
		filepath.Join(relRoot, "runtime", "bin", baseName),
		filepath.Join(relRoot, "runtime", baseName),
	} {
		if isExecutable(candidate) {
			return cleanAbs(candidate)
		}
	}
	return ""
}

// ResolveNode returns one stable absolute path to the Node binary.
// Explicit AIH_NODE_BIN (or caller explicit path) wins, then bundled runtime
// node, then stable unversioned system links (never resolving /opt/homebrew/bin
// into versioned Cellar directories), then PATH lookup.
func ResolveNode(explicit string) string {
	key := strings.TrimSpace(explicit)
	if cached, ok := nodeCache.Load(key); ok {
		return cached.(string)
	}
	resolved := ""
	if abs := cleanAbs(key); abs != "" && filepath.IsAbs(abs) && isExecutable(abs) && isNodeName(abs) {
		resolved = abs
	}
	if resolved == "" {
		if envVal, ok := os.LookupEnv("AIH_NODE_BIN"); ok {
			if abs := cleanAbs(envVal); abs != "" && filepath.IsAbs(abs) && isExecutable(abs) && isNodeName(abs) {
				resolved = abs
			}
		}
	}
	if resolved == "" {
		resolved = bundledNode()
	}
	if resolved == "" {
		for _, candidate := range stableNodeCandidates() {
			if isExecutable(candidate) {
				resolved = candidate
				break
			}
		}
	}
	if resolved == "" {
		if found, err := exec.LookPath("node"); err == nil && found != "" {
			// Keep symlink path (stable across Cellar version upgrades) when possible.
			resolved = cleanAbs(found)
		}
	}
	if resolved == "" {
		resolved = "node"
	}
	nodeCache.Store(key, resolved)
	return resolved
}

func isNodeName(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	return base == "node" || base == "node.exe" || base == "nodejs"
}

func stableNodeCandidates() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{"/opt/homebrew/bin/node", "/usr/local/bin/node"}
	case "linux":
		return []string{"/usr/local/bin/node", "/usr/bin/node", "/opt/homebrew/bin/node"}
	default:
		pf := os.Getenv("ProgramFiles")
		if pf != "" {
			return []string{filepath.Join(pf, "nodejs", "node.exe")}
		}
		return nil
	}
}

// ResolvePython resolves one Python 3 interpreter path for process plugins.
func ResolvePython(explicit string) string {
	key := strings.TrimSpace(explicit)
	if cached, ok := pyCache.Load(key); ok {
		return cached.(string)
	}
	resolved := ""
	if abs := cleanAbs(key); abs != "" && filepath.IsAbs(abs) && isExecutable(abs) {
		resolved = abs
	}
	if resolved == "" {
		var candidates []string
		if runtime.GOOS == "darwin" {
			candidates = []string{
				"/opt/homebrew/bin/python3",
				"/usr/local/bin/python3",
				"/Library/Developer/CommandLineTools/usr/bin/python3",
				"/usr/bin/python3",
			}
		} else if runtime.GOOS != "windows" {
			candidates = []string{"/usr/local/bin/python3", "/usr/bin/python3"}
		}
		for _, c := range candidates {
			if isExecutable(c) {
				resolved = c
				break
			}
		}
	}
	if resolved == "" {
		if found, err := exec.LookPath("python3"); err == nil && found != "" {
			resolved = cleanAbs(found)
		}
	}
	if resolved == "" {
		resolved = "python3"
	}
	pyCache.Store(key, resolved)
	return resolved
}

// PluginCommand maps bare interpreter names in plugin manifests (for example
// "node", "nodejs", "python3") to the single resolved interpreter path.
func PluginCommand(command string) string {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(command)))
	switch {
	case base == "node" || base == "nodejs" || base == "node.exe":
		return ResolveNode("")
	case base == "python" || base == "python3" || base == "python.exe" || base == "python3.exe" || strings.HasPrefix(base, "python3."):
		return ResolvePython("")
	default:
		return command
	}
}

// WithNodeEnv returns env with AIH_NODE_BIN pinned to nodePath and its directory
// prepended (deduplicated) to PATH so child "node"/"npx"/#!/usr/bin/env node
// lookups inside plugins also resolve to the exact same Node binary.
func WithNodeEnv(env []string, nodePath string) []string {
	if strings.TrimSpace(nodePath) == "" || !filepath.IsAbs(nodePath) {
		return env
	}
	nodePath = filepath.Clean(nodePath)
	dir := filepath.Dir(nodePath)

	pathKey := "PATH"
	existingPath := ""
	out := make([]string, 0, len(env)+2)
	for _, item := range env {
		name, val, ok := strings.Cut(item, "=")
		if !ok {
			continue
		}
		if strings.EqualFold(name, "AIH_NODE_BIN") {
			continue // rewritten below
		}
		if strings.EqualFold(name, "AIH_SERVER_NODE_EXEC") {
			continue
		}
		if strings.EqualFold(name, "PATH") || strings.EqualFold(name, "Path") {
			pathKey = name
			existingPath = val
			continue // rewritten below in original position
		}
		out = append(out, item)
	}

	dirs := []string{dir}
	for _, item := range filepath.SplitList(existingPath) {
		if strings.TrimSpace(item) == "" {
			continue
		}
		if filepath.Clean(item) != dir {
			dirs = append(dirs, item)
		}
	}
	joinedPath := strings.Join(dirs, string(os.PathListSeparator))

	out = append(out, "AIH_NODE_BIN="+nodePath)
	out = append(out, "AIH_SERVER_NODE_EXEC="+nodePath)
	out = append(out, pathKey+"="+joinedPath)
	return out
}
