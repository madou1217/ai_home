//go:build darwin

package accountbrowserhost

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

//go:embed disclaim_exec_darwin.c
var disclaimExecSource string

var disclaimExecMu sync.Mutex

// newBrowserProcessCommand launches Chrome/Edge through an in-place disclaim
// launcher so the browser process keeps its own PID/PPID/PGID (supervisor and
// identifyProcess stay unchanged) while its TCC responsibility is its own
// bundle rather than AIH's service wrapper.
func newBrowserProcessCommand(exe string, args ...string) *exec.Cmd {
	if helper, err := ensureDisclaimExecHelper(); err == nil && helper != "" {
		argv := append([]string{exe}, args...)
		return exec.Command(helper, argv...)
	}
	// Toolchain unavailable: preserve original launch rather than failing start.
	return exec.Command(exe, args...)
}

func ensureDisclaimExecHelper() (string, error) {
	disclaimExecMu.Lock()
	defer disclaimExecMu.Unlock()

	// Prefer prebuilt helper next to binary when packaged.
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		for _, candidate := range []string{
			filepath.Join(dir, "aih-disclaim-exec"),
			filepath.Join(dir, "mac-desktop", "aih-disclaim-exec"),
		} {
			if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
				return candidate, nil
			}
		}
	}

	sum := sha256.Sum256([]byte(disclaimExecSource))
	cacheRoot, err := os.UserCacheDir()
	if err != nil || cacheRoot == "" {
		cacheRoot = os.TempDir()
	}
	cacheDir := filepath.Join(cacheRoot, "aih")
	finalPath := filepath.Join(cacheDir, "aih-disclaim-exec-"+hex.EncodeToString(sum[:8]))
	if info, err := os.Stat(finalPath); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
		return finalPath, nil
	}
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(cacheDir, ".disclaim-exec-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	srcPath := filepath.Join(stage, "disclaim_exec.c")
	binPath := filepath.Join(stage, "aih-disclaim-exec")
	if err := os.WriteFile(srcPath, []byte(disclaimExecSource), 0o600); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/xcrun", "clang", "-O2", "-Wall", "-o", binPath, srcPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", err
	} else {
		_ = out
	}
	if err := os.Chmod(binPath, 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(binPath, finalPath); err != nil {
		// Another process may have published the identical artifact first.
		if info, statErr := os.Stat(finalPath); statErr == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return finalPath, nil
		}
		return "", err
	}
	return finalPath, nil
}
