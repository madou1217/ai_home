package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/sessionscan/sessionread"
)

// codexHomeRoots returns every Codex home a thread lock may live in: the host
// ~/.codex plus each Native Direct account projection's .codex. Native Direct
// OAuth accounts keep their writer locks under
// run/auth-projections/codex/<acct>/.codex/thread-writer-locks, so a host-only
// lookup misses a live writer and starts a second one.
func codexHomeRoots(runtime commandRuntime) []string {
	roots := make([]string, 0, 8)
	seen := make(map[string]bool, 8)
	add := func(root string) {
		root = strings.TrimSpace(root)
		if root == "" {
			return
		}
		codexDir := filepath.Join(root, providerroot.ConfigDir("codex"))
		key := filepath.Clean(codexDir)
		if resolved, err := filepath.EvalSymlinks(codexDir); err == nil {
			key = resolved
		}
		if seen[key] {
			return
		}
		seen[key] = true
		roots = append(roots, root)
	}
	if hostHome, err := resolveCodexHostHome(runtime); err == nil {
		add(hostHome)
	}
	aiHomeDir, err := resolveAIHomeDir(runtime)
	if err != nil || strings.TrimSpace(aiHomeDir) == "" {
		return roots
	}
	for _, ref := range sessionread.ListProviderAccountRefs(sessionread.Options{AIHomeDir: aiHomeDir}, "codex") {
		if accountRoot := sessionread.ResolveAccountRuntimeDir(aiHomeDir, "codex", ref); accountRoot != "" {
			add(accountRoot)
		}
	}
	return roots
}

// codexThreadLockPaths returns the unique writer-lock paths for one thread
// across the host and all account-scoped Codex homes.
func codexThreadLockPaths(runtime commandRuntime, threadID string) []string {
	return codexThreadLockPathsForRoots(codexHomeRoots(runtime), threadID)
}

func codexThreadLockPathsForRoots(roots []string, threadID string) []string {
	threadID = strings.TrimSpace(threadID)
	if threadID == "" {
		return nil
	}
	paths := make([]string, 0, 8)
	seen := make(map[string]bool, 8)
	for _, root := range roots {
		path := filepath.Join(root, providerroot.ConfigDir("codex"), "thread-writer-locks", threadID+".lock")
		key := path
		if resolved, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
			key = filepath.Join(resolved, filepath.Base(path))
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		paths = append(paths, path)
	}
	return paths
}

// scanCodexThreadLocks returns live lock holders and stale lock files. A lock
// file with no live holder is stale: Codex releases the flock on process exit,
// but a crash can leave the file behind.
func scanCodexThreadLocks(paths []string) (live []int, stale []string) {
	seen := make(map[int]bool, 4)
	for _, path := range paths {
		if _, err := os.Stat(path); err != nil {
			continue
		}
		pathLive := false
		for _, pid := range lockHolderPIDs(path) {
			if !processExists(pid) {
				continue
			}
			pathLive = true
			if !seen[pid] {
				seen[pid] = true
				live = append(live, pid)
			}
		}
		if !pathLive {
			stale = append(stale, path)
		}
	}
	return live, stale
}
