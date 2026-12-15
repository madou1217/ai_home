package legacy

import (
	"os"
	"syscall"
)

// In-place rewrites can preserve both size and mtime.
func sameClaudeChangeTime(a, b os.FileInfo) bool {
	first, ok1 := a.Sys().(*syscall.Stat_t)
	second, ok2 := b.Sys().(*syscall.Stat_t)
	return ok1 && ok2 && first.Ctimespec == second.Ctimespec
}
