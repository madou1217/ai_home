package installsource

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/installpath"
)

// Older selections used the shared WinGet symlink. Windows can prevent
// elevated processes from following a link created by an ordinary user.
// Keep the originally bound payload only when the link still resolves to it.
func canonicalWinGetCodexPath(path, previous string) string {
	if runtime.GOOS != "windows" || previous == "" || strings.EqualFold(path, previous) {
		return path
	}
	roots := []string{filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "WinGet"), filepath.Join(os.Getenv("ProgramFiles"), "WinGet")}
	for _, root := range roots {
		if !filepath.IsAbs(root) || !strings.EqualFold(filepath.Clean(path), filepath.Join(root, "Links", "codex.exe")) {
			continue
		}
		actual, err := installpath.Resolve(path)
		if err == nil && filepath.IsAbs(previous) && strings.EqualFold(actual, previous) {
			return actual
		}
	}
	return path
}
