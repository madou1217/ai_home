package main

import (
	"os"

	"github.com/madou1217/ai_home/internal/host/codexlocks"
)

// Resolve afresh for each takeover, independently of any previous list.
func codexThreadLockPaths(runtime commandRuntime, threadID string) []string {
	hostHome, hostErr := resolveCodexHostHome(runtime)
	if hostErr != nil {
		hostHome = ""
	}
	home, homeErr := resolveAIHomeDir(runtime)
	if homeErr != nil {
		home = ""
	}
	return codexlocks.Paths(codexlocks.Directories(home, hostHome), threadID)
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
