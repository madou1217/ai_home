//go:build darwin

package browsercookieimport

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	terminalCopyTimeout = 45 * time.Second
	terminalCopyPoll    = 100 * time.Millisecond
)

// copyProfilesViaTerminal asks the user's Terminal app to back up every profile
// cookie database of one browser. launchd services are blocked by macOS App
// Data protection, while Terminal already has the user's file access; the
// script runs without input and closes its own window.
func copyProfilesViaTerminal(ctx context.Context, browserID string) ([]string, func(), error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil, nil, ErrUnsupported
	}
	browser, ok := browserByID(browserID)
	if !ok {
		return nil, nil, ErrProfileNotFound
	}
	base := filepath.Join(home, browser.BaseDir)
	if info, err := os.Stat(base); err != nil || !info.IsDir() {
		return nil, nil, ErrProfileNotFound
	}
	out, err := os.MkdirTemp("", "aih-cookie-tabs-")
	if err != nil {
		return nil, nil, ErrProfileBusy
	}
	cleanup := func() { _ = os.RemoveAll(out) }
	script := filepath.Join(out, "collect.command")
	if err := os.WriteFile(script, []byte(collectScript(base, out)), 0o700); err != nil {
		cleanup()
		return nil, nil, ErrProfileBusy
	}
	runCtx, cancel := context.WithTimeout(ctx, terminalCopyTimeout)
	defer cancel()
	if err := exec.CommandContext(runCtx, "/usr/bin/open", "-a", "Terminal", script).Run(); err != nil {
		cleanup()
		return nil, nil, ErrProfileBusy
	}
	done := filepath.Join(out, "done")
	for {
		if _, err := os.Stat(done); err == nil {
			break
		}
		select {
		case <-runCtx.Done():
			cleanup()
			if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
				return nil, nil, ErrTabsUnavailable
			}
			return nil, nil, runCtx.Err()
		case <-time.After(terminalCopyPoll):
		}
	}
	matches, _ := filepath.Glob(filepath.Join(out, "*", "Cookies"))
	sort.Strings(matches)
	if len(matches) == 0 {
		cleanup()
		return nil, nil, ErrFilePermission
	}
	return matches, cleanup, nil
}

func collectScript(base, out string) string {
	return fmt.Sprintf(`#!/bin/sh
base=%s
out=%s
i=0
for dir in "$base"/*; do
  [ -d "$dir" ] || continue
  for rel in Cookies Network/Cookies; do
    src="$dir/$rel"
    [ -f "$src" ] || continue
    i=$((i+1))
    dest="$out/$i"
    mkdir -p "$dest"
    /usr/bin/sqlite3 "$src" ".backup '$dest/Cookies'" 2>/dev/null || cp "$src" "$dest/Cookies" 2>/dev/null
    [ -f "$src-wal" ] && cp "$src-wal" "$dest/Cookies-wal" 2>/dev/null
    [ -f "$src-shm" ] && cp "$src-shm" "$dest/Cookies-shm" 2>/dev/null
    printf '%%s' "$dir" > "$dest/profile.txt"
  done
done
printf 'done' > "$out/done"
osascript -e 'tell application "Terminal" to close front window' >/dev/null 2>&1 &
exit 0
`, shellQuote(base), shellQuote(out))
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}
