package main

import (
	"errors"
	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func validateNativeState(root, state string) (string, error) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		return "", errors.New("native write authority requires macOS, Linux or Windows")
	}
	if !filepath.IsAbs(state) {
		return "", errors.New("absolute, existing private state directory required")
	}
	info, err := os.Lstat(state)
	if err != nil || !info.IsDir() || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return "", errors.New("state directory must be private, existing and not a symlink")
	}
	if err = journal.ValidatePrivateDirectory(state); err != nil {
		return "", err
	}
	state, err = filepath.EvalSymlinks(state)
	if err != nil {
		return "", err
	}
	ri, err := os.Stat(root)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, state)
	if err != nil {
		return "", err
	}
	if rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))) {
		return "", errors.New("state directory must be outside exported root")
	}
	for p := state; ; p = filepath.Dir(p) {
		i, e := os.Stat(p)
		if e != nil {
			return "", e
		}
		if os.SameFile(i, ri) {
			return "", errors.New("state directory aliases exported root")
		}
		if filepath.Dir(p) == p {
			break
		}
	}
	return state, nil
}
