package codexlocalappserver

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// PoolAncestryExclusions returns process roots that cannot establish terminal
// identity. Unlike SharedBackends, it reads every published backend regardless
// of lease count, without inspecting clients, probing endpoints or reaping.
func PoolAncestryExclusions(ctx context.Context, home string) (map[int]bool, error) {
	unverified := errors.New("cannot verify local Codex app-server pool state")
	if !filepath.IsAbs(home) || home != strings.TrimSpace(home) {
		return nil, unverified
	}
	root := poolRoot([]string{"AIH_HOME_DIR=" + home})
	info, err := os.Lstat(root)
	if os.IsNotExist(err) {
		return nil, ctx.Err() // This home has no pool.
	}
	if err != nil || !info.IsDir() {
		return nil, unverified
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, unverified
	}
	files := make(map[string]bool)
	for _, entry := range entries {
		key, suffix, _ := strings.Cut(entry.Name(), ".")
		if len(key) != 32 {
			continue
		}
		if _, err := hex.DecodeString(key); err != nil {
			continue
		}
		switch suffix {
		case "json", "leases":
			// A lease directory without its published state is ambiguous.
			files[key+".json"] = true
		case "lock":
			files[entry.Name()] = true
		}
	}
	excluded := make(map[int]bool)
	for name := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		path := filepath.Join(root, name)
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
			return nil, unverified
		}
		if strings.HasSuffix(name, ".lock") {
			// During warm-up the server PID is not published yet. Only the
			// lock owner's subtree is uncertain until publication completes.
			raw, err := os.ReadFile(path)
			owner, parseErr := strconv.Atoi(strings.TrimSpace(string(raw)))
			if err != nil || parseErr != nil || owner <= 1 {
				return nil, unverified
			}
			excluded[owner] = true
			continue
		}
		state, ok := readPoolState(path)
		if !ok || state.PID <= 1 {
			return nil, unverified
		}
		excluded[state.PID] = true
	}
	return excluded, ctx.Err()
}
