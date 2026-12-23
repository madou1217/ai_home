//go:build darwin

package accountbrowserview

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"time"
)

// sessionProfileInUse reports whether a process still carries one of these
// exact user-data directories. It guards delete after the stream's normal
// shutdown; any inspection failure fails closed.
func sessionProfileInUse(sessionDirs []string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "/bin/ps", "-axo", "command=").Output()
	if err != nil {
		return true
	}
	for _, dir := range sessionDirs {
		if bytes.Contains(output, []byte("--user-data-dir="+filepath.Join(dir, "user-data"))) {
			return true
		}
	}
	return false
}
