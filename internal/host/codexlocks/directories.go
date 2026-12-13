package codexlocks

import (
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/sessionscan/sessionread"
)

// Directories returns the unique writer-lock directories under the host
// ~/.codex plus each Native Direct account projection's .codex. Native Direct
// OAuth accounts keep their writer locks under
// run/auth-projections/codex/<acct>/.codex/thread-writer-locks, so a host-only
// lookup misses a live writer and starts a second one.
func Directories(aiHomeDir, hostHome string) []string {
	dirs := make([]string, 0, 8)
	seen := make(map[string]bool, 8)
	add := func(root string) {
		root = strings.TrimSpace(root)
		if root == "" {
			return
		}
		lockDir := filepath.Join(root, providerroot.ConfigDir("codex"), "thread-writer-locks")
		key := filepath.Clean(lockDir)
		if resolved, err := filepath.EvalSymlinks(lockDir); err == nil {
			key = resolved
		} else if base, err := filepath.EvalSymlinks(filepath.Dir(lockDir)); err == nil {
			key = filepath.Join(base, filepath.Base(lockDir))
		}
		if seen[key] {
			return
		}
		seen[key] = true
		dirs = append(dirs, lockDir)
	}
	add(hostHome)
	if strings.TrimSpace(aiHomeDir) == "" {
		return dirs
	}
	for _, ref := range sessionread.ListProviderAccountRefs(sessionread.Options{AIHomeDir: aiHomeDir}, "codex") {
		if accountRoot := sessionread.ResolveAccountRuntimeDir(aiHomeDir, "codex", ref); accountRoot != "" {
			add(accountRoot)
		}
	}
	return dirs
}

// Paths builds the lookup paths; callers must validate the thread ID first.
func Paths(dirs []string, threadID string) []string {
	threadID = strings.TrimSpace(threadID)
	if threadID == "" {
		return nil
	}
	paths := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		paths = append(paths, filepath.Join(dir, threadID+".lock"))
	}
	return paths
}
